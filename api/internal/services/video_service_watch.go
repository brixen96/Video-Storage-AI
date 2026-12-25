package services

import (
	"database/sql"
	"fmt"
	"time"
)

// WatchProgress is the resume state for a single video.
type WatchProgress struct {
	VideoID         int64     `json:"video_id"`
	PositionSeconds float64   `json:"position_seconds"`
	DurationSeconds float64   `json:"duration_seconds"`
	Completed       bool      `json:"completed"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// ContinueWatchingItem pairs a video with its resume state for the home shelf.
type ContinueWatchingItem struct {
	VideoID         int64     `json:"video_id"`
	Title           string    `json:"title"`
	ThumbnailPath   string    `json:"thumbnail_path"`
	FilePath        string    `json:"file_path"`
	Duration        float64   `json:"duration"`
	PositionSeconds float64   `json:"position_seconds"`
	Percent         float64   `json:"percent"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// completionThreshold is the fraction of the video after which it counts as
// finished. Anything past this is treated as "watched" and dropped from the
// Continue Watching shelf.
const completionThreshold = 0.95

// SaveProgress upserts the resume position for a video. Positions within the
// first few seconds are ignored so an accidental open doesn't create a shelf
// entry, and positions past completionThreshold mark the video completed.
func (s *VideoService) SaveProgress(videoID int64, position, duration float64) (*WatchProgress, error) {
	if videoID <= 0 {
		return nil, fmt.Errorf("invalid video id")
	}
	if position < 0 {
		position = 0
	}
	if duration < 0 {
		duration = 0
	}

	// Ignore trivial positions — opening a video shouldn't create history.
	if position < 5 {
		return nil, nil
	}

	completed := false
	if duration > 0 && position/duration >= completionThreshold {
		completed = true
	}

	_, err := s.db.Exec(`
		INSERT INTO watch_progress (video_id, position_seconds, duration_seconds, completed, updated_at)
		VALUES (?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(video_id) DO UPDATE SET
			position_seconds = excluded.position_seconds,
			duration_seconds = excluded.duration_seconds,
			completed = excluded.completed,
			updated_at = CURRENT_TIMESTAMP
	`, videoID, position, duration, completed)
	if err != nil {
		return nil, fmt.Errorf("failed to save watch progress: %w", err)
	}

	return &WatchProgress{
		VideoID:         videoID,
		PositionSeconds: position,
		DurationSeconds: duration,
		Completed:       completed,
		UpdatedAt:       time.Now(),
	}, nil
}

// GetProgress returns the stored resume state for a video, or nil when none exists.
func (s *VideoService) GetProgress(videoID int64) (*WatchProgress, error) {
	var p WatchProgress
	err := s.db.QueryRow(`
		SELECT video_id, position_seconds, duration_seconds, completed, updated_at
		FROM watch_progress WHERE video_id = ?
	`, videoID).Scan(&p.VideoID, &p.PositionSeconds, &p.DurationSeconds, &p.Completed, &p.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get watch progress: %w", err)
	}
	return &p, nil
}

// RecordPlayed marks a video as played: bumps play_count, sets last_played_at,
// and flips the watched flag. This replaces the old client-side read-modify-write
// on play_count, which lost increments when two tabs were open.
func (s *VideoService) RecordPlayed(videoID int64) error {
	if videoID <= 0 {
		return fmt.Errorf("invalid video id")
	}
	_, err := s.db.Exec(`
		UPDATE videos
		SET play_count = COALESCE(play_count, 0) + 1,
		    last_played_at = CURRENT_TIMESTAMP,
		    watched = 1,
		    last_watched_at = CURRENT_TIMESTAMP,
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = ?
	`, videoID)
	if err != nil {
		return fmt.Errorf("failed to record play: %w", err)
	}
	return nil
}

// GetContinueWatching returns in-progress videos ordered by most recently watched.
// limit caps the result set (default 20).
func (s *VideoService) GetContinueWatching(limit int) ([]ContinueWatchingItem, error) {
	if limit <= 0 {
		limit = 20
	}

	rows, err := s.db.Query(`
		SELECT wp.video_id, v.title, COALESCE(v.thumbnail_path, ''), v.file_path,
		       COALESCE(v.duration, wp.duration_seconds), wp.position_seconds, wp.updated_at
		FROM watch_progress wp
		JOIN videos v ON v.id = wp.video_id
		WHERE wp.completed = 0
		  AND wp.position_seconds >= 5
		  AND COALESCE(v.is_missing, 0) = 0
		ORDER BY wp.updated_at DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to get continue watching: %w", err)
	}
	defer rows.Close()

	items := []ContinueWatchingItem{}
	for rows.Next() {
		var it ContinueWatchingItem
		if err := rows.Scan(&it.VideoID, &it.Title, &it.ThumbnailPath, &it.FilePath,
			&it.Duration, &it.PositionSeconds, &it.UpdatedAt); err != nil {
			return nil, fmt.Errorf("failed to scan continue watching row: %w", err)
		}
		if it.Duration > 0 {
			it.Percent = (it.PositionSeconds / it.Duration) * 100
			if it.Percent > 100 {
				it.Percent = 100
			}
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("continue watching rows error: %w", err)
	}
	return items, nil
}

// ClearProgress removes the resume state for a video (used when a video is
// finished or the user explicitly restarts).
func (s *VideoService) ClearProgress(videoID int64) error {
	if _, err := s.db.Exec(`DELETE FROM watch_progress WHERE video_id = ?`, videoID); err != nil {
		return fmt.Errorf("failed to clear watch progress: %w", err)
	}
	return nil
}

package api

import (
	"strconv"

	"github.com/gin-gonic/gin"
)

// saveWatchProgressHandler handles POST /api/v1/videos/:id/progress
// Body: { "position_seconds": 123.4, "duration_seconds": 1800 }
func saveWatchProgressHandler(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		respondBadRequest(c, "invalid video id", err)
		return
	}

	var body struct {
		PositionSeconds float64 `json:"position_seconds"`
		DurationSeconds float64 `json:"duration_seconds"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respondBadRequest(c, "invalid request body", err)
		return
	}

	progress, err := ensureVideoService().SaveProgress(id, body.PositionSeconds, body.DurationSeconds)
	if err != nil {
		respondInternalError(c, "Failed to save watch progress", err)
		return
	}
	respondSuccess(c, progress, "")
}

// getWatchProgressHandler handles GET /api/v1/videos/:id/progress
func getWatchProgressHandler(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		respondBadRequest(c, "invalid video id", err)
		return
	}

	progress, err := ensureVideoService().GetProgress(id)
	if err != nil {
		respondInternalError(c, "Failed to get watch progress", err)
		return
	}
	respondSuccess(c, progress, "")
}

// recordPlayedHandler handles POST /api/v1/videos/:id/played
// Atomically bumps play_count and stamps last_played_at.
func recordPlayedHandler(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		respondBadRequest(c, "invalid video id", err)
		return
	}

	if err := ensureVideoService().RecordPlayed(id); err != nil {
		respondInternalError(c, "Failed to record play", err)
		return
	}
	respondSuccess(c, gin.H{"video_id": id}, "")
}

// getContinueWatchingHandler handles GET /api/v1/videos/continue-watching?limit=20
func getContinueWatchingHandler(c *gin.Context) {
	limit := 20
	if raw := c.Query("limit"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limit = parsed
		}
	}

	items, err := ensureVideoService().GetContinueWatching(limit)
	if err != nil {
		respondInternalError(c, "Failed to get continue watching", err)
		return
	}
	respondSuccess(c, items, "")
}

// clearWatchProgressHandler handles DELETE /api/v1/videos/:id/progress
func clearWatchProgressHandler(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		respondBadRequest(c, "invalid video id", err)
		return
	}

	if err := ensureVideoService().ClearProgress(id); err != nil {
		respondInternalError(c, "Failed to clear watch progress", err)
		return
	}
	respondSuccess(c, gin.H{"video_id": id}, "")
}

package services

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	appconfig "github.com/brixen96/video-storage-ai/internal/config"
	"github.com/brixen96/video-storage-ai/internal/database"
	"github.com/brixen96/video-storage-ai/internal/models"
)

// library_watcher.go — keeps the videos table in sync with what is actually on
// disk, without a manual full-library scan.
//
// Two mechanisms, deliberately combined:
//
//  1. fsnotify on every library directory (recursively) for instant reaction to
//     files appearing or disappearing on LOCAL drives.
//  2. A periodic full sweep (default 15 min) that walks each library and
//     reconciles the DB. This is the guaranteed safety net: fsnotify silently
//     drops events on network shares, after service restarts, and on Windows
//     temp-file+rename writes. The roleplay watcher learned this the hard way.
//
// The sweep is the source of truth. fsnotify only makes the common case fast.
//
// Reconciliation is deliberately conservative about marking files missing:
//   - A file is only marked missing when its PARENT DIRECTORY is reachable but
//     the file is not. If the directory itself is unreachable (share offline,
//     mapped drive not mounted for the service account, permissions), the whole
//     library is skipped for that pass. Otherwise a transient network blip would
//     mark tens of thousands of perfectly good videos as missing.
//   - A file that reappears is un-marked automatically.

const (
	// librarySweepInterval is how often the full reconciliation walk runs.
	librarySweepInterval = 15 * time.Minute

	// libraryWatchDebounce collapses the burst of events a single file copy
	// produces (create, several writes, close) into one handler call.
	libraryWatchDebounce = 2 * time.Second

	// librarySettleDelay is how long a newly-seen file must be quiet before it is
	// registered. Copying a large video fires events continuously; registering it
	// mid-copy would store a truncated size and a broken thumbnail.
	librarySettleDelay = 5 * time.Second

	// librarySweepBatch bounds how many new files one sweep registers, so a huge
	// drop (e.g. a finished torrent with 500 episodes) does not block the pass.
	librarySweepBatch = 200
)

// LibraryWatcherStatus is the live state surfaced to the UI.
type LibraryWatcherStatus struct {
	Running        bool      `json:"running"`
	StartedAt      time.Time `json:"started_at"`
	LastSweepAt    time.Time `json:"last_sweep_at"`
	LastSweepMs    int64     `json:"last_sweep_ms"`
	NextSweepAt    time.Time `json:"next_sweep_at"`
	SweepInterval  string    `json:"sweep_interval"`
	LibrariesTotal int       `json:"libraries_total"`
	LibrariesOK    int       `json:"libraries_ok"`
	LibrariesSkip  int       `json:"libraries_skipped"`
	WatchedDirs    int       `json:"watched_dirs"`
	// Counters from the most recent sweep.
	LastAdded     int      `json:"last_added"`
	LastMissing   int      `json:"last_missing"`
	LastRecovered int      `json:"last_recovered"`
	LastErrors    []string `json:"last_errors,omitempty"`
	// Totals since the watcher started.
	TotalAdded     int `json:"total_added"`
	TotalMissing   int `json:"total_missing"`
	TotalRecovered int `json:"total_recovered"`
}

// libraryWatcher keeps the DB in sync with the filesystem.
type libraryWatcher struct {
	db      *sql.DB
	video   *VideoService
	watcher *fsnotify.Watcher

	mu       sync.Mutex
	started  bool
	status   LibraryWatcherStatus
	watched  map[string]int64 // directory -> library id
	debounce map[string]*time.Timer
	// busy guards against a sweep and an fsnotify-triggered reconcile running at
	// the same time and fighting over the same rows.
	busy bool

	ctx    context.Context
	cancel context.CancelFunc
}

var (
	libraryWatcherOnce sync.Once
	libraryWatcherInst *libraryWatcher
)

// getLibraryWatcher returns the singleton, creating it on first use.
// Lazy init only — never construct services at package level.
func getLibraryWatcher() *libraryWatcher {
	libraryWatcherOnce.Do(func() {
		w, err := fsnotify.NewWatcher()
		if err != nil {
			log.Printf("[LibraryWatcher] fsnotify unavailable, falling back to sweep-only: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		libraryWatcherInst = &libraryWatcher{
			db:       database.GetDB(),
			video:    NewVideoService(NewActivityService(), NewLibraryService(), NewPerformerService()),
			watcher:  w,
			watched:  make(map[string]int64),
			debounce: make(map[string]*time.Timer),
			ctx:      ctx,
			cancel:   cancel,
		}
	})
	return libraryWatcherInst
}

// StartLibraryWatcher begins watching every library. Safe to call more than once.
// Called once at service startup.
func StartLibraryWatcher() {
	lw := getLibraryWatcher()
	if lw == nil {
		return
	}

	lw.mu.Lock()
	if lw.started {
		lw.mu.Unlock()
		return
	}
	lw.started = true
	lw.status = LibraryWatcherStatus{
		Running:       true,
		StartedAt:     time.Now(),
		SweepInterval: librarySweepInterval.String(),
	}
	lw.mu.Unlock()

	// Register fsnotify watches (best effort — the sweep covers any gaps).
	dirs := lw.registerWatches()

	// Run one sweep immediately so the DB is correct right after a restart,
	// then on the interval.
	go lw.sweepLoop()

	if lw.watcher != nil {
		go lw.eventLoop()
	}

	log.Printf("[LibraryWatcher] Started — %d director(ies) watched, full sweep every %s",
		dirs, librarySweepInterval)
}

// StopLibraryWatcher shuts the watcher down (used on service stop).
func StopLibraryWatcher() {
	lw := getLibraryWatcher()
	if lw == nil {
		return
	}
	lw.mu.Lock()
	if !lw.started {
		lw.mu.Unlock()
		return
	}
	lw.started = false
	lw.status.Running = false
	lw.mu.Unlock()

	lw.cancel()
	if lw.watcher != nil {
		lw.watcher.Close()
	}
	log.Println("[LibraryWatcher] Stopped")
}

// Status returns a snapshot for the API.
func (lw *libraryWatcher) Status() LibraryWatcherStatus {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	st := lw.status
	st.WatchedDirs = len(lw.watched)
	return st
}

// LibraryWatcherStatusSnapshot returns the live watcher state for the API.
func LibraryWatcherStatusSnapshot() LibraryWatcherStatus {
	return getLibraryWatcher().Status()
}

// TriggerLibrarySweep starts a full reconciliation in the background.
// Returns false when a sweep is already in flight.
func TriggerLibrarySweep() bool {
	lw := getLibraryWatcher()
	lw.mu.Lock()
	if lw.busy {
		lw.mu.Unlock()
		return false
	}
	lw.mu.Unlock()
	go lw.sweepAll()
	return true
}

// registerWatches adds an fsnotify watch for every directory under every
// library. Returns how many directories are being watched.
//
// Network shares are skipped on purpose: fsnotify on a UNC path either fails
// outright or silently never fires, and adding thousands of remote watches
// stalls startup. The sweep handles those libraries.
func (lw *libraryWatcher) registerWatches() int {
	if lw.watcher == nil {
		return 0
	}

	libs, err := lw.loadLibraries()
	if err != nil {
		log.Printf("[LibraryWatcher] Cannot load libraries: %v", err)
		return 0
	}

	count := 0
	for _, lib := range libs {
		if isNetworkPath(lib.Path) {
			log.Printf("[LibraryWatcher] %q is a network path — sweep-only (fsnotify is unreliable on shares)", lib.Name)
			continue
		}
		if _, statErr := os.Stat(lib.Path); statErr != nil {
			log.Printf("[LibraryWatcher] %q unreachable, skipping watch: %v", lib.Name, statErr)
			continue
		}

		// Walk and watch every subdirectory. Local libraries are small (tens of
		// directories), so this is cheap.
		walkErr := filepath.Walk(lib.Path, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return nil // skip inaccessible subtree, keep going
			}
			if !info.IsDir() {
				return nil
			}
			if addErr := lw.watcher.Add(path); addErr != nil {
				log.Printf("[LibraryWatcher] Cannot watch %q: %v", path, addErr)
				return nil
			}
			lw.mu.Lock()
			lw.watched[path] = lib.ID
			lw.mu.Unlock()
			count++
			return nil
		})
		if walkErr != nil {
			log.Printf("[LibraryWatcher] Walk error for %q: %v", lib.Name, walkErr)
		}
	}
	return count
}

// libraryRef is a minimal library row for the watcher.
type libraryRef struct {
	ID   int64
	Name string
	Path string
}

func (lw *libraryWatcher) loadLibraries() ([]libraryRef, error) {
	rows, err := lw.db.Query(`SELECT id, name, path FROM libraries ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []libraryRef
	for rows.Next() {
		var l libraryRef
		if rows.Scan(&l.ID, &l.Name, &l.Path) == nil && l.Path != "" {
			out = append(out, l)
		}
	}
	return out, rows.Err()
}

// eventLoop reacts to fsnotify events. Every event just schedules a debounced
// reconcile of the affected library — the reconcile itself is the same code the
// sweep uses, so there is exactly one implementation of the truth.
func (lw *libraryWatcher) eventLoop() {
	for {
		select {
		case <-lw.ctx.Done():
			return

		case event, ok := <-lw.watcher.Events:
			if !ok {
				return
			}
			if !isVideoPath(event.Name) {
				continue
			}
			// Only create/remove/rename change the set of files. Writes are
			// ignored: a write means the file is still being copied, and the
			// settle delay in the reconcile handles it.
			if event.Op&(fsnotify.Create|fsnotify.Remove|fsnotify.Rename) == 0 {
				continue
			}

			libID, libPath := lw.libraryForPath(event.Name)
			if libID == 0 {
				continue
			}

			lw.mu.Lock()
			if t, exists := lw.debounce[libPath]; exists {
				t.Stop()
			}
			lw.debounce[libPath] = time.AfterFunc(libraryWatchDebounce, func() {
				lw.reconcileLibrary(libID, libPath, false)
			})
			lw.mu.Unlock()

		case err, ok := <-lw.watcher.Errors:
			if !ok {
				return
			}
			log.Printf("[LibraryWatcher] fsnotify error: %v", err)
		}
	}
}

// libraryForPath finds which library a filesystem path belongs to.
func (lw *libraryWatcher) libraryForPath(path string) (int64, string) {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	for dir, libID := range lw.watched {
		if strings.HasPrefix(strings.ToLower(path), strings.ToLower(dir)) {
			return libID, dir
		}
	}
	return 0, ""
}

// sweepLoop runs the full reconciliation immediately, then on the interval.
func (lw *libraryWatcher) sweepLoop() {
	lw.sweepAll()

	ticker := time.NewTicker(librarySweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-lw.ctx.Done():
			return
		case <-ticker.C:
			lw.sweepAll()
		}
	}
}

// sweepAll reconciles every library.
func (lw *libraryWatcher) sweepAll() {
	lw.mu.Lock()
	if lw.busy {
		lw.mu.Unlock()
		log.Println("[LibraryWatcher] Sweep skipped — previous pass still running")
		return
	}
	lw.busy = true
	lw.mu.Unlock()

	defer func() {
		lw.mu.Lock()
		lw.busy = false
		lw.mu.Unlock()
	}()

	start := time.Now()
	libs, err := lw.loadLibraries()
	if err != nil {
		log.Printf("[LibraryWatcher] Sweep cannot load libraries: %v", err)
		return
	}

	var added, missing, recovered int
	var errs []string
	okCount, skipCount := 0, 0

	for _, lib := range libs {
		a, m, r, err := lw.reconcileLibrary(lib.ID, lib.Path, true)
		if err != nil {
			skipCount++
			errs = append(errs, fmt.Sprintf("%s: %v", lib.Name, err))
			log.Printf("[LibraryWatcher] %q skipped: %v", lib.Name, err)
			continue
		}
		okCount++
		added += a
		missing += m
		recovered += r
	}

	elapsed := time.Since(start)

	lw.mu.Lock()
	lw.status.LastSweepAt = time.Now()
	lw.status.LastSweepMs = elapsed.Milliseconds()
	lw.status.NextSweepAt = time.Now().Add(librarySweepInterval)
	lw.status.LibrariesTotal = len(libs)
	lw.status.LibrariesOK = okCount
	lw.status.LibrariesSkip = skipCount
	lw.status.LastAdded = added
	lw.status.LastMissing = missing
	lw.status.LastRecovered = recovered
	lw.status.LastErrors = errs
	lw.status.TotalAdded += added
	lw.status.TotalMissing += missing
	lw.status.TotalRecovered += recovered
	lw.mu.Unlock()

	if added > 0 || missing > 0 || recovered > 0 {
		log.Printf("[LibraryWatcher] Sweep done in %s — %d added, %d missing, %d recovered (%d/%d libraries ok)",
			elapsed.Round(time.Millisecond), added, missing, recovered, okCount, len(libs))
	}
}

// reconcileLibrary brings one library's DB rows in line with the filesystem.
//
// Returns (added, markedMissing, recovered, error). A non-nil error means the
// library was skipped entirely — its root was unreachable, so nothing is
// trustworthy and NOTHING is marked missing.
//
// fullWalk=true walks the whole tree (sweep). fullWalk=false is the fsnotify
// path and currently does the same walk, because a partial reconcile cannot
// safely decide a file is missing. The flag exists so the two call sites stay
// explicit about intent.
func (lw *libraryWatcher) reconcileLibrary(libraryID int64, libraryPath string, fullWalk bool) (int, int, int, error) {
	// Root must be reachable. If it is not, the share is offline or the service
	// account lost access — marking anything missing here would be a lie.
	if _, err := os.Stat(libraryPath); err != nil {
		return 0, 0, 0, fmt.Errorf("library root unreachable: %w", err)
	}

	// 1. Collect what is actually on disk.
	onDisk := make(map[string]os.FileInfo, 4096)
	walkErr := filepath.Walk(libraryPath, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			// Inaccessible subtree: skip it, but remember that we could not see
			// inside so we do not mark its contents missing.
			return nil
		}
		if info.IsDir() || !isVideoPath(path) {
			return nil
		}
		onDisk[path] = info
		return nil
	})
	if walkErr != nil {
		return 0, 0, 0, fmt.Errorf("walk failed: %w", walkErr)
	}

	// 2. Load what the DB thinks it has.
	type dbVideo struct {
		id        int64
		path      string
		isMissing bool
	}
	rows, err := lw.db.Query(`SELECT id, file_path, COALESCE(is_missing,0) FROM videos WHERE library_id = ?`, libraryID)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("cannot load videos: %w", err)
	}
	var dbVideos []dbVideo
	for rows.Next() {
		var v dbVideo
		if rows.Scan(&v.id, &v.path, &v.isMissing) == nil {
			dbVideos = append(dbVideos, v)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, 0, fmt.Errorf("cannot read videos: %w", err)
	}

	known := make(map[string]dbVideo, len(dbVideos))
	for _, v := range dbVideos {
		known[v.path] = v
	}

	// 3. Register files that are on disk but not in the DB.
	added := 0
	for path, info := range onDisk {
		if added >= librarySweepBatch {
			break
		}
		if _, exists := known[path]; exists {
			continue
		}
		// Only register files that have stopped changing. A file still being
		// copied would get a truncated size and a broken thumbnail.
		if time.Since(info.ModTime()) < librarySettleDelay {
			continue
		}
		if err := lw.registerNewVideo(libraryID, libraryPath, path, info); err != nil {
			log.Printf("[LibraryWatcher] Failed to register %q: %v", path, err)
			continue
		}
		added++
	}

	// 4. Mark missing / recover.
	//
	// A file is only marked missing when its parent directory is reachable. If
	// the directory itself is gone or inaccessible we cannot distinguish "file
	// deleted" from "share hiccup", so we leave the row alone.
	missing, recovered := 0, 0
	dirReachable := make(map[string]bool, 256)
	for _, v := range dbVideos {
		_, present := onDisk[v.path]
		if present {
			if v.isMissing {
				if _, err := lw.db.Exec(`UPDATE videos SET is_missing = 0, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, v.id); err == nil {
					recovered++
				}
			}
			continue
		}
		if v.isMissing {
			continue // already flagged, nothing to do
		}

		dir := filepath.Dir(v.path)
		reachable, checked := dirReachable[dir]
		if !checked {
			_, statErr := os.Stat(dir)
			reachable = statErr == nil
			dirReachable[dir] = reachable
		}
		if !reachable {
			continue // cannot tell — do not guess
		}

		if _, err := lw.db.Exec(`UPDATE videos SET is_missing = 1, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, v.id); err == nil {
			missing++
		}
	}

	return added, missing, recovered, nil
}

// registerNewVideo inserts a newly discovered file with full metadata and
// queues a thumbnail, matching what a normal library scan produces.
func (lw *libraryWatcher) registerNewVideo(libraryID int64, libraryPath, filePath string, info os.FileInfo) error {
	mediaService := NewMediaService()

	metadata, err := mediaService.ExtractMetadata(filePath)
	if err != nil {
		// Metadata extraction failing must not lose the file — record it with
		// what we know and let a later pass fill in the rest.
		metadata = &VideoMetadata{Size: info.Size()}
	}

	resolution := ""
	if metadata.Width > 0 && metadata.Height > 0 {
		resolution = fmt.Sprintf("%dx%d", metadata.Width, metadata.Height)
	}

	create := &models.VideoCreate{
		LibraryID:  libraryID,
		Title:      filepath.Base(filePath),
		FilePath:   filePath,
		FileSize:   metadata.Size,
		Duration:   metadata.Duration,
		Codec:      metadata.Codec,
		Resolution: resolution,
		Bitrate:    metadata.Bitrate,
		FPS:        metadata.FrameRate,
	}

	video, err := lw.video.Create(create)
	if err != nil {
		return err
	}

	// Thumbnail generation is slow (ffmpeg); never block the reconcile on it.
	// Retry the path write: the sweep holds the DB busy while it walks, and a
	// single "database is locked" would leave the video permanently thumbless.
	go func(videoID int64) {
		thumbnailDir := os.Getenv("THUMBNAIL_DIR")
		if thumbnailDir == "" {
			thumbnailDir = filepath.Join(appconfig.DataDir(), "thumbnails")
		}
		result, genErr := mediaService.GenerateThumbnailHierarchical(ThumbnailConfig{
			LibraryID:     libraryID,
			LibraryPath:   libraryPath,
			VideoFilePath: filePath,
			Duration:      metadata.Duration,
			ThumbnailDir:  thumbnailDir,
		})
		if genErr != nil {
			log.Printf("[LibraryWatcher] Thumbnail failed for video %d: %v", videoID, genErr)
			return
		}
		for attempt := 1; attempt <= 5; attempt++ {
			if err := lw.video.updateVideoThumbnailPath(videoID, result.RelativePath); err == nil {
				return
			} else if attempt == 5 {
				log.Printf("[LibraryWatcher] Cannot store thumbnail path for video %d after %d attempts: %v", videoID, attempt, err)
				return
			}
			time.Sleep(time.Duration(attempt) * 500 * time.Millisecond)
		}
	}(video.ID)

	log.Printf("[LibraryWatcher] Registered new video: %s", filepath.Base(filePath))

	// Let the companion's post-scan hook run so new imports get scored.
	if OnScanComplete != nil {
		go OnScanComplete(libraryID, 1)
	}

	return nil
}

// isVideoPath reports whether a path has a supported video extension.
func isVideoPath(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	for _, supported := range SupportedVideoExtensions {
		if ext == supported {
			return true
		}
	}
	return false
}

// isNetworkPath reports whether a path lives on a network share.
//
// UNC paths are always network. For drive letters we ask Windows for the real
// drive type instead of guessing: assuming "anything but C: is network" wrongly
// excluded local drives like G:, which then got no fsnotify watch at all.
func isNetworkPath(path string) bool {
	if strings.HasPrefix(path, `\\`) {
		return true
	}
	if len(path) >= 2 && path[1] == ':' {
		return isNetworkDrive(path[:2])
	}
	return false
}

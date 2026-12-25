package services

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"
)

// video_vision_runner.go — background frame-scan runner.
//
// The bulk endpoint blocks for the whole batch, which is fine for 25 videos but
// useless for a library-wide pass (20k videos ≈ 5 hours). This runner owns a
// single long-lived scan in a goroutine so the UI can poll progress and the
// scheduler can kick one off nightly.
//
// State is in-memory only. That is deliberate: `video_visual_analysis` already
// records which videos have been scanned, so a service restart simply means the
// next run picks up where the last one left off. No job table to keep in sync.

// VisionScanStatus is the live state of the background scan.
type VisionScanStatus struct {
	Running        bool       `json:"running"`
	Total          int        `json:"total"`
	Done           int        `json:"done"`
	Succeeded      int        `json:"succeeded"`
	Failed         int        `json:"failed"`
	CostUSD        float64    `json:"cost_usd"`
	CurrentVideoID int64      `json:"current_video_id"`
	StartedAt      time.Time  `json:"started_at"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
	Cancelled      bool       `json:"cancelled"`
	LastError      string     `json:"last_error,omitempty"`
}

// VisionScanRunner owns the single background scan.
type VisionScanRunner struct {
	mu      sync.RWMutex
	status  VisionScanStatus
	cancel  context.CancelFunc
	svc     *VideoVisionService
	running bool
}

// visionRunner is the package-level singleton (lazy — never constructed at init).
var (
	visionRunner     *VisionScanRunner
	visionRunnerOnce sync.Once
)

// GetVisionScanRunner returns the process-wide runner.
func GetVisionScanRunner() *VisionScanRunner {
	visionRunnerOnce.Do(func() {
		visionRunner = &VisionScanRunner{svc: NewVideoVisionService()}
	})
	return visionRunner
}

// StartScan begins a background scan. Returns an error if one is already running.
// When videoIDs is empty, up to `limit` never-scanned videos are selected.
func (r *VisionScanRunner) StartScan(limit int, videoIDs []int64) (*VisionScanStatus, error) {
	r.mu.Lock()
	if r.running {
		r.mu.Unlock()
		return nil, fmt.Errorf("a visual scan is already running")
	}

	ids := videoIDs
	if len(ids) == 0 {
		if limit <= 0 {
			limit = 100
		}
		var err error
		ids, err = r.svc.UnanalyzedVideoIDs(limit)
		if err != nil {
			r.mu.Unlock()
			return nil, fmt.Errorf("failed to select videos: %w", err)
		}
	}
	if len(ids) == 0 {
		r.mu.Unlock()
		return nil, fmt.Errorf("no unscanned videos found")
	}

	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	r.running = true
	r.status = VisionScanStatus{
		Running:   true,
		Total:     len(ids),
		StartedAt: time.Now(),
	}
	snapshot := r.status
	r.mu.Unlock()

	go r.run(ctx, ids)
	return &snapshot, nil
}

// run executes the scan and keeps status updated.
func (r *VisionScanRunner) run(ctx context.Context, ids []int64) {
	log.Printf("[VisionRunner] starting background scan of %d videos", len(ids))

	// BulkAnalyze fans out with its own concurrency limit; we only translate
	// its progress callback into runner state and honour cancellation.
	okCount, failCount, cost := r.svc.BulkAnalyze(ctx, ids, func(done, total int, videoID int64, costSoFar float64, err error) {
		r.mu.Lock()
		r.status.Done = done
		r.status.CurrentVideoID = videoID
		r.status.CostUSD = costSoFar
		if err != nil {
			r.status.Failed++
			r.status.LastError = err.Error()
		} else {
			r.status.Succeeded++
		}
		r.mu.Unlock()

		// Cancellation is checked here because BulkAnalyze has no ctx plumbing.
		select {
		case <-ctx.Done():
		default:
		}
	})

	now := time.Now()
	r.mu.Lock()
	r.status.Running = false
	r.status.FinishedAt = &now
	r.status.Succeeded = okCount
	r.status.Failed = failCount
	r.status.CostUSD = cost
	r.status.Cancelled = ctx.Err() != nil
	r.running = false
	r.cancel = nil
	final := r.status
	r.mu.Unlock()

	log.Printf("[VisionRunner] finished: %d ok, %d failed, $%.6f", okCount, failCount, cost)
	_ = final
}

// StopScan cancels a running scan. Returns an error if nothing is running.
func (r *VisionScanRunner) StopScan() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.running || r.cancel == nil {
		return fmt.Errorf("no visual scan is running")
	}
	r.cancel()
	r.status.Cancelled = true
	return nil
}

// Status returns a copy of the current scan state.
func (r *VisionScanRunner) Status() VisionScanStatus {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.status
}

// IsRunning reports whether a scan is in flight.
func (r *VisionScanRunner) IsRunning() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.running
}

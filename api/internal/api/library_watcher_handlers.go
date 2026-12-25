package api

import (
	"github.com/gin-gonic/gin"

	"github.com/brixen96/video-storage-ai/internal/services"
)

// library_watcher_handlers.go — status and manual trigger for the library
// watcher that keeps the videos table in sync with disk.

// getLibraryWatcherStatus handles GET /api/v1/library-watcher/status
func getLibraryWatcherStatus(c *gin.Context) {
	respondSuccess(c, services.LibraryWatcherStatusSnapshot(), "")
}

// triggerLibrarySweep handles POST /api/v1/library-watcher/sweep
// Runs a full reconciliation in the background and returns immediately.
func triggerLibrarySweep(c *gin.Context) {
	if !services.TriggerLibrarySweep() {
		respondBadRequest(c, "A sweep is already running", nil)
		return
	}
	respondSuccess(c, gin.H{"status": "sweeping"}, "Library sweep started")
}

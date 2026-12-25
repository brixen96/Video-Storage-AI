package api

import (
	"strconv"

	"github.com/brixen96/video-storage-ai/internal/services"
	"github.com/gin-gonic/gin"
)

// video_vision_handlers.go — frame-scan analysis + the human review queue.
// Nothing here applies a tag without an explicit approve call.

var videoVisionService *services.VideoVisionService

// ensureVideoVisionService lazily initialises the vision service.
func ensureVideoVisionService() *services.VideoVisionService {
	if videoVisionService == nil {
		videoVisionService = services.NewVideoVisionService()
	}
	return videoVisionService
}

// analyzeVideoVisuallyHandler handles POST /api/v1/videos/:id/visual-analyze
// Extracts frames, runs the vision model, and queues tag suggestions.
func analyzeVideoVisuallyHandler(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		respondBadRequest(c, "invalid video id", err)
		return
	}

	result, err := ensureVideoVisionService().AnalyzeVideo(id)
	if err != nil {
		respondInternalError(c, "Failed to analyze video visually", err)
		return
	}
	respondSuccess(c, result, "Visual analysis complete — suggestions queued for review")
}

// getVideoVisualAnalysisHandler handles GET /api/v1/videos/:id/visual-analysis
func getVideoVisualAnalysisHandler(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		respondBadRequest(c, "invalid video id", err)
		return
	}

	analysis, err := ensureVideoVisionService().GetAnalysis(id)
	if err != nil {
		respondInternalError(c, "Failed to get visual analysis", err)
		return
	}
	if analysis == nil {
		respondSuccess(c, nil, "No visual analysis stored for this video")
		return
	}
	respondSuccess(c, analysis, "")
}

// bulkVisualAnalyzeHandler handles POST /api/v1/videos/visual-analyze
// Body: {"video_ids": [1,2,3]} or {"limit": 50} to auto-pick unanalyzed videos.
func bulkVisualAnalyzeHandler(c *gin.Context) {
	var req struct {
		VideoIDs []int64 `json:"video_ids"`
		Limit    int     `json:"limit"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		respondBadRequest(c, "invalid request body", err)
		return
	}

	svc := ensureVideoVisionService()
	ids := req.VideoIDs
	if len(ids) == 0 {
		limit := req.Limit
		if limit <= 0 {
			limit = 25
		}
		var err error
		ids, err = svc.UnanalyzedVideoIDs(limit)
		if err != nil {
			respondInternalError(c, "Failed to select videos to analyze", err)
			return
		}
	}
	if len(ids) == 0 {
		respondSuccess(c, gin.H{"analyzed": 0, "failed": 0, "cost_usd": 0}, "No videos to analyze")
		return
	}

	okCount, failCount, cost := svc.BulkAnalyze(c.Request.Context(), ids, nil)
	respondSuccess(c, gin.H{
		"analyzed": okCount,
		"failed":   failCount,
		"cost_usd": cost,
		"total":    len(ids),
	}, "Bulk visual analysis complete")
}

// getVisualSuggestionsHandler handles GET /api/v1/visual-tags/suggestions
// Query: limit, offset, min_confidence
func getVisualSuggestionsHandler(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))
	minConf, _ := strconv.ParseFloat(c.DefaultQuery("min_confidence", "0"), 64)

	suggestions, total, err := ensureVideoVisionService().GetPendingSuggestions(limit, offset, minConf)
	if err != nil {
		respondInternalError(c, "Failed to get suggestions", err)
		return
	}
	respondSuccess(c, gin.H{
		"suggestions": suggestions,
		"total":       total,
		"limit":       limit,
		"offset":      offset,
	}, "")
}

// reviewVisualSuggestionsHandler handles POST /api/v1/visual-tags/review
// Body: {"ids": [1,2,3], "approve": true}
func reviewVisualSuggestionsHandler(c *gin.Context) {
	var req struct {
		IDs     []int64 `json:"ids"`
		Approve bool    `json:"approve"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		respondBadRequest(c, "invalid request body", err)
		return
	}
	if len(req.IDs) == 0 {
		respondBadRequest(c, "ids is required", nil)
		return
	}

	applied, err := ensureVideoVisionService().ReviewSuggestions(req.IDs, req.Approve)
	if err != nil {
		respondInternalError(c, "Failed to review suggestions", err)
		return
	}

	action := "rejected"
	if req.Approve {
		action = "approved"
	}
	respondSuccess(c, gin.H{
		"reviewed": len(req.IDs),
		"applied":  applied,
		"action":   action,
	}, "Suggestions "+action)
}

// getVisionStatsHandler handles GET /api/v1/visual-tags/stats
func getVisionStatsHandler(c *gin.Context) {
	stats, err := ensureVideoVisionService().VisionStats()
	if err != nil {
		respondInternalError(c, "Failed to get vision stats", err)
		return
	}
	respondSuccess(c, stats, "")
}

// getTagSummariesHandler handles GET /api/v1/visual-tags/tag-summary
// Groups the pending queue by tag so it can be reviewed in bulk.
func getTagSummariesHandler(c *gin.Context) {
	summaries, err := ensureVideoVisionService().GetTagSummaries()
	if err != nil {
		respondInternalError(c, "Failed to summarise tags", err)
		return
	}
	respondSuccess(c, gin.H{"tags": summaries, "count": len(summaries)}, "")
}

// reviewByTagHandler handles POST /api/v1/visual-tags/review-by-tag
// Body: {"tag_name": "Big Tits", "content_type": "regular", "approve": true, "min_confidence": 0.8}
// Approves/rejects every pending suggestion for that tag IN THAT CONTENT TYPE.
// content_type is required because tag names are not unique across categories.
func reviewByTagHandler(c *gin.Context) {
	var req struct {
		TagName       string  `json:"tag_name"`
		ContentType   string  `json:"content_type"`
		Approve       bool    `json:"approve"`
		MinConfidence float64 `json:"min_confidence"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		respondBadRequest(c, "invalid request body", err)
		return
	}
	if req.TagName == "" {
		respondBadRequest(c, "tag_name is required", nil)
		return
	}
	if req.ContentType == "" {
		req.ContentType = "regular"
	}

	applied, err := ensureVideoVisionService().ReviewByTag(req.TagName, req.ContentType, req.Approve, req.MinConfidence)
	if err != nil {
		respondInternalError(c, "Failed to review tag", err)
		return
	}

	action := "rejected"
	if req.Approve {
		action = "approved"
	}
	respondSuccess(c, gin.H{
		"tag_name":     req.TagName,
		"content_type": req.ContentType,
		"applied":      applied,
		"action":       action,
	}, "Bulk "+action+" complete")
}

// startVisionScanHandler handles POST /api/v1/visual-tags/scan/start
// Body: {"limit": 100} or {"video_ids": [1,2,3]}
// Kicks off a background scan and returns immediately — poll /scan/status.
func startVisionScanHandler(c *gin.Context) {
	var req struct {
		Limit    int     `json:"limit"`
		VideoIDs []int64 `json:"video_ids"`
	}
	// Body is optional — an empty body means "scan the default batch".
	_ = c.ShouldBindJSON(&req)

	status, err := services.GetVisionScanRunner().StartScan(req.Limit, req.VideoIDs)
	if err != nil {
		respondBadRequest(c, "Failed to start visual scan", err)
		return
	}
	respondSuccess(c, status, "Visual scan started")
}

// getVisionScanStatusHandler handles GET /api/v1/visual-tags/scan/status
func getVisionScanStatusHandler(c *gin.Context) {
	respondSuccess(c, services.GetVisionScanRunner().Status(), "")
}

// stopVisionScanHandler handles POST /api/v1/visual-tags/scan/stop
func stopVisionScanHandler(c *gin.Context) {
	if err := services.GetVisionScanRunner().StopScan(); err != nil {
		respondBadRequest(c, "Failed to stop visual scan", err)
		return
	}
	respondSuccess(c, services.GetVisionScanRunner().Status(), "Visual scan stopping")
}

package api

import (
	"strconv"

	"github.com/gin-gonic/gin"
)

// getVideoChaptersHandler handles GET /api/v1/videos/:id/chapters
func getVideoChaptersHandler(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		respondBadRequest(c, "invalid video id", err)
		return
	}

	chapters, err := ensureVideoService().GetChapters(id)
	if err != nil {
		respondInternalError(c, "Failed to get chapters", err)
		return
	}
	respondSuccess(c, chapters, "")
}

// detectVideoChaptersHandler handles POST /api/v1/videos/:id/chapters
// Runs ffmpeg scene detection and replaces the stored chapters.
func detectVideoChaptersHandler(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		respondBadRequest(c, "invalid video id", err)
		return
	}

	chapters, err := ensureVideoService().DetectScenesForVideo(id)
	if err != nil {
		respondInternalError(c, "Failed to detect scenes", err)
		return
	}
	respondSuccess(c, chapters, "")
}

// generateTrickplayHandler handles POST /api/v1/videos/:id/trickplay
// Builds a 10×10 sprite sheet for scrub-bar hover previews.
func generateTrickplayHandler(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		respondBadRequest(c, "invalid video id", err)
		return
	}

	path, err := ensureVideoService().GenerateTrickplay(id)
	if err != nil {
		respondInternalError(c, "Failed to generate trickplay", err)
		return
	}
	respondSuccess(c, gin.H{"video_id": id, "trickplay_path": path}, "")
}

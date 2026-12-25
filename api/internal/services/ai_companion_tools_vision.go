package services

import (
	"context"
	"fmt"
	"strings"
)

// ai_companion_tools_vision.go — frame-scan ("read the video") tools.
//
// The companion can trigger a visual scan and inspect the review queue, but it
// can NEVER apply a tag on its own: applying requires an explicit approval call
// from Brix in the review UI. That is a deliberate safety boundary — a vision
// model mis-reading a frame should not silently rewrite 20k videos' tags.

func (s *AICompanionService) registerVisionTools() {
	// ── analyze_video_visually ────────────────────────────────────────────────
	s.registerTool(lmToolDefinition{
		Type: "function", Function: lmToolFunction{
			Name: "analyze_video_visually",
			Description: "Scan a video's actual frames with a vision model to detect what is visually present: body type, breast size, hair colour, clothing, footwear (heels), setting, and sexual acts. " +
				"Results are stored and converted into tag SUGGESTIONS that Brix must approve in the review queue — this tool never applies tags itself. " +
				"Costs roughly $0.0001 per video. Use when Brix asks to find videos by physical appearance or clothing.",
			Parameters: map[string]interface{}{"type": "object", "properties": map[string]interface{}{
				"video_id": map[string]interface{}{"type": "number", "description": "ID of the video to scan"},
			}, "required": []string{"video_id"}},
		},
	}, func(args map[string]interface{}) (interface{}, error) {
		videoID := int64(floatArg(args, "video_id", 0))
		if videoID == 0 {
			return map[string]interface{}{"error": "video_id required"}, nil
		}

		svc := NewVideoVisionService()
		result, err := svc.AnalyzeVideo(videoID)
		if err != nil {
			return map[string]interface{}{"error": err.Error()}, nil
		}

		return map[string]interface{}{
			"video_id":         result.VideoID,
			"analysis":         result.Analysis,
			"frames":           result.Frames,
			"cost_usd":         result.CostUSD,
			"model":            result.Model,
			"suggestions":      result.Suggestions,
			"suggestion_count": len(result.Suggestions),
			"note":             "These are SUGGESTIONS only. Brix must approve them in the review queue before any tag is applied.",
		}, nil
	})

	// ── bulk_visual_scan ──────────────────────────────────────────────────────
	s.registerTool(lmToolDefinition{
		Type: "function", Function: lmToolFunction{
			Name: "bulk_visual_scan",
			Description: "Frame-scan a batch of videos with the vision model and queue tag suggestions for review. " +
				"Omit video_ids to automatically pick the newest videos that have never been scanned. " +
				"Processes up to 200 videos per call and reports progress. Nothing is tagged until Brix approves.",
			Parameters: map[string]interface{}{"type": "object", "properties": map[string]interface{}{
				"video_ids": map[string]interface{}{
					"type":        "array",
					"items":       map[string]interface{}{"type": "number"},
					"description": "Explicit video IDs to scan. Omit to auto-select unscanned videos.",
				},
				"limit": map[string]interface{}{
					"type":        "number",
					"description": "When auto-selecting, how many videos to scan (default 25, max 200)",
				},
			}},
		},
	}, func(args map[string]interface{}) (interface{}, error) {
		svc := NewVideoVisionService()

		var ids []int64
		if raw, ok := args["video_ids"].([]interface{}); ok {
			for _, v := range raw {
				if f, ok := v.(float64); ok && f > 0 {
					ids = append(ids, int64(f))
				}
			}
		}

		if len(ids) == 0 {
			limit := intArg(args, "limit", 25)
			if limit > 200 {
				limit = 200
			}
			var err error
			ids, err = svc.UnanalyzedVideoIDs(limit)
			if err != nil {
				return map[string]interface{}{"error": err.Error()}, nil
			}
		}
		if len(ids) == 0 {
			return map[string]interface{}{"analyzed": 0, "note": "No unscanned videos found"}, nil
		}

		okCount, failCount, cost := svc.BulkAnalyze(context.Background(), ids, func(done, total int, videoID int64, costSoFar float64, err error) {
			status := "ok"
			if err != nil {
				status = "failed: " + err.Error()
			}
			s.ReportProgress(map[string]interface{}{
				"type":     "visual_scan",
				"done":     done,
				"total":    total,
				"video_id": videoID,
				"cost_usd": costSoFar,
				"status":   status,
			})
		})

		return map[string]interface{}{
			"analyzed": okCount,
			"failed":   failCount,
			"total":    len(ids),
			"cost_usd": cost,
			"note":     "Suggestions are queued for Brix's review. No tags were applied.",
		}, nil
	})

	// ── get_visual_tag_suggestions ────────────────────────────────────────────
	s.registerTool(lmToolDefinition{
		Type: "function", Function: lmToolFunction{
			Name: "get_visual_tag_suggestions",
			Description: "List tag suggestions produced by frame scans that are still awaiting Brix's review, highest confidence first. " +
				"Use to summarise what the vision scan found before Brix decides what to approve.",
			Parameters: map[string]interface{}{"type": "object", "properties": map[string]interface{}{
				"limit": map[string]interface{}{"type": "number", "description": "Max suggestions to return (default 30)"},
				"min_confidence": map[string]interface{}{
					"type":        "number",
					"description": "Only return suggestions at or above this confidence (0.0-1.0, default 0)",
				},
			}},
		},
	}, func(args map[string]interface{}) (interface{}, error) {
		limit := intArg(args, "limit", 30)
		minConf := 0.0
		if v, ok := args["min_confidence"].(float64); ok {
			minConf = v
		}

		suggestions, total, err := NewVideoVisionService().GetPendingSuggestions(limit, 0, minConf)
		if err != nil {
			return map[string]interface{}{"error": err.Error()}, nil
		}

		// Group by tag AND content type so the model can summarise counts without
		// reading 30 rows. The content type matters: the same tag name exists in
		// several taxonomies, and they are separate review decisions.
		counts := map[string]int{}
		for _, sg := range suggestions {
			key := sg.TagName
			if sg.ContentType != "" {
				key = sg.TagName + " (" + sg.ContentType + ")"
			}
			counts[key]++
		}

		return map[string]interface{}{
			"suggestions":   suggestions,
			"total_pending": total,
			"returned":      len(suggestions),
			"by_tag":        counts,
			"note":          "Nothing here is applied yet — Brix approves or rejects these in the review queue.",
		}, nil
	})

	// ── get_vision_scan_stats ─────────────────────────────────────────────────
	s.registerTool(lmToolDefinition{
		Type: "function", Function: lmToolFunction{
			Name:        "get_vision_scan_stats",
			Description: "Report frame-scan coverage: how many videos have been visually analyzed, how many remain, how many suggestions are pending/approved/rejected, and total spend so far.",
			Parameters:  map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
		},
	}, func(args map[string]interface{}) (interface{}, error) {
		stats, err := NewVideoVisionService().VisionStats()
		if err != nil {
			return map[string]interface{}{"error": err.Error()}, nil
		}
		return stats, nil
	})

	// ── find_videos_by_visual_tags ────────────────────────────────────────────
	// The payoff tool: once tags are approved, this answers "find videos where
	// she has big tits and heels" with a plain SQL join — no new search tech.
	s.registerTool(lmToolDefinition{
		Type: "function", Function: lmToolFunction{
			Name: "find_videos_by_visual_tags",
			Description: "Find videos that carry ALL of the given tags (AND logic). Use for appearance/clothing queries like 'big tits and heels'. " +
				"Only APPROVED tags count — pending suggestions are not included. Returns video id, title, thumbnail and rating.",
			Parameters: map[string]interface{}{"type": "object", "properties": map[string]interface{}{
				"tags": map[string]interface{}{
					"type":        "array",
					"items":       map[string]interface{}{"type": "string"},
					"description": "Tag names that must ALL be present (e.g. [\"Big Tits\",\"Heels\"])",
				},
				"limit": map[string]interface{}{"type": "number", "description": "Max videos to return (default 25)"},
			}, "required": []string{"tags"}},
		},
	}, func(args map[string]interface{}) (interface{}, error) {
		tags := bArgStrList(args, "tags")
		if len(tags) == 0 {
			return map[string]interface{}{"error": "tags is required"}, nil
		}
		limit := intArg(args, "limit", 25)
		if limit > 200 {
			limit = 200
		}

		placeholders := make([]string, len(tags))
		qArgs := make([]interface{}, 0, len(tags)+1)
		for i, t := range tags {
			placeholders[i] = "?"
			qArgs = append(qArgs, t)
		}
		qArgs = append(qArgs, len(tags), limit)

		query := fmt.Sprintf(`
			SELECT v.id, v.title, COALESCE(v.thumbnail_path,''), COALESCE(v.rating,0),
			       COALESCE(v.duration,0), COALESCE(v.resolution,'')
			FROM videos v
			JOIN video_tags vt ON vt.video_id = v.id
			JOIN tags t ON t.id = vt.tag_id
			WHERE t.name IN (%s)
			  AND COALESCE(v.is_missing,0) = 0
			GROUP BY v.id
			HAVING COUNT(DISTINCT t.name) = ?
			ORDER BY v.rating DESC, v.id DESC
			LIMIT ?`, strings.Join(placeholders, ","))

		rows, err := s.db.Query(query, qArgs...)
		if err != nil {
			return map[string]interface{}{"error": err.Error()}, nil
		}
		defer rows.Close()

		var videos []map[string]interface{}
		for rows.Next() {
			var id int64
			var title, thumb, resolution string
			var rating int
			var duration float64
			if err := rows.Scan(&id, &title, &thumb, &rating, &duration, &resolution); err != nil {
				continue
			}
			videos = append(videos, map[string]interface{}{
				"video_id":       id,
				"title":          title,
				"thumbnail_path": thumb,
				"rating":         rating,
				"duration":       duration,
				"resolution":     resolution,
			})
		}
		if videos == nil {
			videos = []map[string]interface{}{}
		}

		return map[string]interface{}{
			"tags":   tags,
			"count":  len(videos),
			"videos": videos,
			"note":   "Only approved tags are searched. If results are thin, check the review queue for pending suggestions.",
		}, nil
	})
}

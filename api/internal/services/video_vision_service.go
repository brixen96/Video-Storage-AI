package services

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/brixen96/video-storage-ai/internal/database"
)

// video_vision_service.go — frame-scan ("read the video") analysis.
//
// Extracts a handful of frames with ffmpeg, sends them to a vision model, and
// stores the structured result. Tags are NOT applied automatically: every
// derived tag lands in visual_tag_suggestions as 'pending' and waits for Brix
// to approve it in the review queue.
//
// MODEL CHOICE IS LOAD-BEARING. Benchmarked against real library content:
//   - qwen/qwen3.8-omni-flash  → Alibaba content-inspection filter rejects
//     explicit frames (~60% failure). Unusable for this library.
//   - google/gemini-2.5-flash-lite → 403 blocked on explicit frames.
//   - openai/gpt-4o-mini → accepts the image but refuses to describe it
//     ("I'm sorry, I can't assist with that").
//   - mistralai/mistral-small-3.2-24b-instruct → accepts explicit frames AND
//     returns clean structured JSON. Also the cheapest of the four.
// Do not "upgrade" this model without re-running that benchmark.

// visionModel is the frame-analysis model. See the note above before changing.
const visionModel = "mistralai/mistral-small-3.2-24b-instruct"

// visionFrameCount is how many frames are sampled per video. 3 is the sweet
// spot: enough to catch a change of setting or act, cheap enough that a full
// library pass costs a couple of dollars.
const visionFrameCount = 3

// visionFrameWidth is the downscale width. 512px keeps small details (footwear,
// jewellery) legible while cutting image tokens ~4x versus 1080p.
const visionFrameWidth = 512

// visionFrameQuality is the JPEG quality for extracted frames (2 = best).
const visionFrameQuality = 5

// visionMaxTokens bounds the JSON response.
const visionMaxTokens = 900

// visionTimeout bounds a single vision call.
const visionTimeout = 120 * time.Second

// visionConcurrency is how many videos are analyzed in parallel during a bulk
// run. Kept modest so ffmpeg decode + network don't saturate the box.
const visionConcurrency = 4

// flexStrings is a []string that also accepts a bare JSON string.
//
// This is not defensive paranoia — it is a measured requirement. Vision models
// are inconsistent about array-vs-scalar depending on how many frames they are
// given: mistral-small-3.2 returns "footwear": "barefoot" for a single frame
// but ["none_visible"] for three. A plain []string field fails the whole
// response with "cannot unmarshal string into Go struct field", which would
// silently lose an entire scan on any video where only one frame extracted.
type flexStrings []string

func (f *flexStrings) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*f = nil
		return nil
	}
	// Array form — the expected shape.
	if strings.HasPrefix(trimmed, "[") {
		var arr []string
		if err := json.Unmarshal(data, &arr); err != nil {
			return err
		}
		*f = arr
		return nil
	}
	// Scalar form — wrap it.
	var single string
	if err := json.Unmarshal(data, &single); err != nil {
		return err
	}
	if strings.TrimSpace(single) == "" {
		*f = nil
		return nil
	}
	*f = []string{single}
	return nil
}

// VisualAnalysis is the structured result of a frame scan.
type VisualAnalysis struct {
	PeopleCountMax int         `json:"people_count_max"`
	Genders        flexStrings `json:"genders"`
	Footwear       flexStrings `json:"footwear"`
	HeelsConf      float64     `json:"heels_confidence"`
	BreastSize     string      `json:"breast_size"`
	BodyType       string      `json:"body_type"`
	HairColor      string      `json:"hair_color"`
	Clothing       flexStrings `json:"clothing"`
	Settings       flexStrings `json:"settings"`
	ActsVisible    flexStrings `json:"acts_visible"`
	Explicit       bool        `json:"explicit_content"`
	Confidence     float64     `json:"confidence"`
}

// VisualTagSuggestion is one row of the review queue.
type VisualTagSuggestion struct {
	ID         int64   `json:"id"`
	VideoID    int64   `json:"video_id"`
	VideoTitle string  `json:"video_title,omitempty"`
	Thumbnail  string  `json:"thumbnail_path,omitempty"`
	TagName    string  `json:"tag_name"`
	// ContentType is the video's own content type (regular/zoo/3d). The tag
	// name alone is ambiguous — the library has the same name in several
	// categories — so the UI shows which taxonomy this suggestion belongs to.
	ContentType string  `json:"content_type,omitempty"`
	Confidence  float64 `json:"confidence"`
	Reason      string  `json:"reason"`
	Status      string  `json:"status"`
	CreatedAt   string  `json:"created_at,omitempty"`
}

// VisualScanResult reports what a single-video scan produced.
type VisualScanResult struct {
	VideoID     int64                 `json:"video_id"`
	Analysis    VisualAnalysis        `json:"analysis"`
	Suggestions []VisualTagSuggestion `json:"suggestions"`
	// Skipped lists attributes the model detected that have NO matching tag in
	// the library. Surfaced so Brix can see "the model saw heels but you have no
	// Heels tag" instead of silently losing the information.
	Skipped []string `json:"skipped,omitempty"`
	Frames  int      `json:"frames_analyzed"`
	CostUSD float64  `json:"cost_usd"`
	Model   string   `json:"model"`
}

// VideoVisionService performs frame-scan analysis and manages the review queue.
type VideoVisionService struct {
	db *sql.DB
}

// NewVideoVisionService creates a new vision service.
func NewVideoVisionService() *VideoVisionService {
	return &VideoVisionService{db: database.GetDB()}
}

// visionPrompt is the extraction instruction. It is deliberately strict about
// "not_visible" — the model must never guess, because a guessed tag would land
// in the review queue looking authoritative.
const visionPrompt = `These are %d frames sampled from ONE adult video, in chronological order.
Report ONLY what is visually verifiable. Output valid JSON only, no prose.

{
  "people_count_max": <int>,
  "genders": ["female"|"male"],
  "footwear": ["heels"|"barefoot"|"sneakers"|"boots"|"none_visible"],
  "heels_confidence": <0.0-1.0>,
  "breast_size": "small"|"medium"|"large"|"not_visible",
  "body_type": "petite"|"slim"|"athletic"|"curvy"|"not_visible",
  "hair_color": "blonde"|"brunette"|"red"|"black"|"not_visible",
  "clothing": ["list of garments actually visible"],
  "settings": ["distinct locations seen"],
  "acts_visible": ["sexual acts clearly depicted"],
  "explicit_content": true|false,
  "confidence": <0.0-1.0>
}
Use "not_visible" / "none_visible" when the frames do not clearly show it. Never guess.`

// AnalyzeVideo extracts frames from one video, runs the vision model, stores
// the raw analysis, and queues tag suggestions for review.
func (s *VideoVisionService) AnalyzeVideo(videoID int64) (*VisualScanResult, error) {
	var filePath string
	var duration float64
	err := s.db.QueryRow(`SELECT file_path, COALESCE(duration, 0) FROM videos WHERE id = ?`, videoID).
		Scan(&filePath, &duration)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("video %d not found", videoID)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load video %d: %w", videoID, err)
	}
	if filePath == "" {
		return nil, fmt.Errorf("video %d has no file path", videoID)
	}
	if _, statErr := os.Stat(filePath); statErr != nil {
		return nil, fmt.Errorf("video file not accessible: %w", statErr)
	}

	frames, cleanup, err := extractVisionFrames(filePath, duration)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	analysis, cost, err := s.callVisionModelWithRetry(frames)
	if err != nil {
		return nil, err
	}

	raw, _ := json.Marshal(analysis)
	if _, err := s.db.Exec(`
		INSERT INTO video_visual_analysis (video_id, analysis, model, frames_analyzed, cost_usd)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(video_id) DO UPDATE SET
			analysis = excluded.analysis,
			model = excluded.model,
			frames_analyzed = excluded.frames_analyzed,
			cost_usd = excluded.cost_usd,
			created_at = CURRENT_TIMESTAMP`,
		videoID, string(raw), visionModel, len(frames), cost); err != nil {
		return nil, fmt.Errorf("failed to store visual analysis: %w", err)
	}
	s.db.Exec(`UPDATE videos SET visual_analyzed_at = CURRENT_TIMESTAMP WHERE id = ?`, videoID)

	suggestions, skipped := s.queueSuggestions(videoID, analysis)

	log.Printf("[Vision] video %d: %d frames, %d suggestions, %d skipped (no matching tag), $%.6f",
		videoID, len(frames), len(suggestions), len(skipped), cost)
	return &VisualScanResult{
		VideoID:     videoID,
		Analysis:    analysis,
		Suggestions: suggestions,
		Skipped:     skipped,
		Frames:      len(frames),
		CostUSD:     cost,
		Model:       visionModel,
	}, nil
}

// extractVisionFrames samples visionFrameCount frames spread across the middle
// of the video (skipping intros/credits) and returns their temp file paths.
// The returned cleanup func removes every temp file.
func extractVisionFrames(filePath string, duration float64) ([]string, func(), error) {
	if duration <= 0 {
		// Fall back to a single early frame rather than failing outright.
		duration = 60
	}

	var paths []string
	cleanup := func() {
		for _, p := range paths {
			os.Remove(p)
		}
	}

	for i := 0; i < visionFrameCount; i++ {
		// Spread samples across 15% → 85% of the runtime.
		offset := duration * (0.15 + float64(i)/float64(visionFrameCount)*0.70)
		tmp, err := os.CreateTemp("", "vsai-vframe-*.jpg")
		if err != nil {
			cleanup()
			return nil, func() {}, fmt.Errorf("create temp frame: %w", err)
		}
		tmpPath := tmp.Name()
		tmp.Close()

		cmd := exec.Command("ffmpeg",
			"-hide_banner",
			"-ss", fmt.Sprintf("%.3f", offset),
			"-i", filePath,
			"-frames:v", "1",
			"-an",
			"-vf", fmt.Sprintf("scale=%d:-2", visionFrameWidth),
			// yuvj420p is REQUIRED: the mjpeg encoder rejects non-full-range YUV
			// ("Non full-range YUV is non-standard") and writes zero bytes.
			"-pix_fmt", "yuvj420p",
			"-q:v", fmt.Sprintf("%d", visionFrameQuality),
			"-y",
			tmpPath,
		)
		cmd.Stderr = io.Discard
		cmd.Run() // exit code ignored — validated by file size below

		info, statErr := os.Stat(tmpPath)
		if statErr != nil || info.Size() < 1024 {
			os.Remove(tmpPath)
			continue // skip a frame we could not extract
		}
		paths = append(paths, tmpPath)
	}

	if len(paths) == 0 {
		return nil, func() {}, fmt.Errorf("could not extract any frames from %q", filePath)
	}
	return paths, cleanup, nil
}

// callVisionModel sends the frames to the vision model and parses the JSON.
// Returns the analysis and the reported cost in USD.
func (s *VideoVisionService) callVisionModel(framePaths []string) (VisualAnalysis, float64, error) {
	var analysis VisualAnalysis

	cfg := s.aiConfig()
	if cfg.APIKey == "" {
		return analysis, 0, fmt.Errorf("no API key configured")
	}

	content := make([]map[string]interface{}, 0, len(framePaths)+1)
	for _, p := range framePaths {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		b64 := base64.StdEncoding.EncodeToString(data)
		content = append(content, map[string]interface{}{
			"type":      "image_url",
			"image_url": map[string]string{"url": "data:image/jpeg;base64," + b64},
		})
	}
	if len(content) == 0 {
		return analysis, 0, fmt.Errorf("no readable frames")
	}
	content = append(content, map[string]interface{}{
		"type": "text",
		"text": fmt.Sprintf(visionPrompt, len(framePaths)),
	})

	reqBody := map[string]interface{}{
		"model": visionModel,
		"messages": []map[string]interface{}{
			{"role": "user", "content": content},
		},
		"max_tokens":  visionMaxTokens,
		"temperature": 0.1,
	}
	body, err := json.Marshal(reqBody)
	if err != nil {
		return analysis, 0, fmt.Errorf("failed to build vision request: %w", err)
	}

	url := strings.TrimSuffix(cfg.APIURL, "/") + "/v1/chat/completions"
	client := &http.Client{Timeout: visionTimeout}
	req, err := http.NewRequest("POST", url, bytes.NewReader(body))
	if err != nil {
		return analysis, 0, fmt.Errorf("failed to create vision request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	req.Header.Set("HTTP-Referer", "https://video-storage-ai.com")
	req.Header.Set("X-Title", "Video Storage AI")

	resp, err := client.Do(req)
	if err != nil {
		return analysis, 0, fmt.Errorf("vision request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return analysis, 0, fmt.Errorf("failed to read vision response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return analysis, 0, fmt.Errorf("vision API error (status %d): %s", resp.StatusCode, truncate(string(respBody), 300))
	}

	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			Cost float64 `json:"cost"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return analysis, 0, fmt.Errorf("failed to parse vision response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return analysis, 0, fmt.Errorf("vision model returned no choices")
	}

	text := stripJSONFence(parsed.Choices[0].Message.Content)
	if err := json.Unmarshal([]byte(text), &analysis); err != nil {
		return analysis, parsed.Usage.Cost, fmt.Errorf("vision model returned unparseable JSON: %w", err)
	}
	return analysis, parsed.Usage.Cost, nil
}

// callVisionModelWithRetry wraps callVisionModel with one retry on empty or
// unparseable output. Vision models occasionally return prose or a truncated
// object; a single retry recovers most of those without doubling normal cost
// (the retry only fires on failure, so the average stays ~1.05 calls/video).
func (s *VideoVisionService) callVisionModelWithRetry(framePaths []string) (VisualAnalysis, float64, error) {
	analysis, cost, err := s.callVisionModel(framePaths)
	if err == nil {
		return analysis, cost, nil
	}

	log.Printf("[Vision] first attempt failed (%v) — retrying once", err)
	retryAnalysis, retryCost, retryErr := s.callVisionModel(framePaths)
	if retryErr != nil {
		// Report the original error: it is the more informative of the two.
		return analysis, cost + retryCost, fmt.Errorf("%w (retry also failed: %v)", err, retryErr)
	}
	return retryAnalysis, cost + retryCost, nil
}

// stripJSONFence removes ```json ... ``` wrappers that models add despite being
// told to output raw JSON.
func stripJSONFence(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "```") {
		return s
	}
	if i := strings.Index(s, "\n"); i >= 0 {
		s = s[i+1:]
	}
	s = strings.TrimSuffix(strings.TrimSpace(s), "```")
	return strings.TrimSpace(s)
}

// aiConfig reads the provider config directly (the vision service is not the
// companion, so it cannot use AICompanionService.GetAIConfig).
func (s *VideoVisionService) aiConfig() struct {
	APIURL string
	APIKey string
} {
	out := struct {
		APIURL string
		APIKey string
	}{APIURL: "https://openrouter.ai/api"}
	if err := s.db.QueryRow(`SELECT COALESCE(api_url, 'https://openrouter.ai/api'), COALESCE(api_key, '') FROM ai_config WHERE id = 1`).
		Scan(&out.APIURL, &out.APIKey); err != nil {
		log.Printf("[Vision] failed to read ai_config: %v", err)
	}
	if out.APIURL == "" {
		out.APIURL = "https://openrouter.ai/api"
	}
	return out
}

// queueSuggestions converts an analysis into pending review-queue rows.
//
// IMPORTANT: only tags that ALREADY EXIST in the tags table are suggested.
// The vision model can describe things the library has no tag for ("curvy",
// "heels", "pool"); inventing those tags would quietly pollute the taxonomy
// with one-off names. Anything without a matching existing tag is dropped and
// reported back in the scan result so Brix can see what was skipped.
func (s *VideoVisionService) queueSuggestions(videoID int64, a VisualAnalysis) ([]VisualTagSuggestion, []string) {
	type cand struct {
		name   string
		conf   float64
		reason string
	}
	var cands []cand

	// Body / appearance attributes.
	switch strings.ToLower(a.BreastSize) {
	case "large":
		cands = append(cands, cand{"Big Tits", 0.85, "Large breasts clearly visible in the sampled frames"})
	case "small":
		cands = append(cands, cand{"Small Tits", 0.75, "Small breasts visible in the sampled frames"})
	}
	switch strings.ToLower(a.BodyType) {
	case "petite":
		cands = append(cands, cand{"Petite", 0.8, "Petite build — small frame relative to the scene"})
	}
	switch strings.ToLower(a.HairColor) {
	case "blonde":
		cands = append(cands, cand{"Blonde", 0.85, "Blonde hair visible in the sampled frames"})
	case "brunette":
		cands = append(cands, cand{"Brunette", 0.85, "Brunette hair visible in the sampled frames"})
	case "red":
		cands = append(cands, cand{"Redhead", 0.85, "Red hair visible in the sampled frames"})
	}

	// Footwear — gated on the model's own confidence. Feet are out of frame most
	// of the time, and a low-confidence guess would flood the queue with noise.
	for _, f := range a.Footwear {
		if strings.EqualFold(f, "heels") && a.HeelsConf >= 0.6 {
			cands = append(cands, cand{"Heels", a.HeelsConf,
				fmt.Sprintf("Heels visible on the performer (model confidence %.0f%%)", a.HeelsConf*100)})
		}
	}

	// Settings.
	for _, st := range a.Settings {
		switch strings.ToLower(strings.TrimSpace(st)) {
		case "outdoor", "outside", "garden", "beach", "forest", "balcony", "patio":
			cands = append(cands, cand{"Outdoor", 0.7, "Scene takes place outdoors"})
		}
	}

	// Acts.
	for _, act := range a.ActsVisible {
		lower := strings.ToLower(strings.TrimSpace(act))
		switch {
		case strings.Contains(lower, "oral") || strings.Contains(lower, "blowjob") || strings.Contains(lower, "fellatio"):
			cands = append(cands, cand{"Blowjob", 0.8, "Oral sex depicted in the sampled frames"})
			cands = append(cands, cand{"Oral", 0.8, "Oral sex depicted in the sampled frames"})
		case strings.Contains(lower, "doggy"):
			cands = append(cands, cand{"Doggy Style", 0.8, "Doggy style position depicted"})
		case strings.Contains(lower, "missionary"):
			cands = append(cands, cand{"Missionary", 0.8, "Missionary position depicted"})
		case strings.Contains(lower, "cowgirl"):
			cands = append(cands, cand{"Cowgirl", 0.75, "Cowgirl position depicted"})
		case strings.Contains(lower, "reverse cowgirl"):
			cands = append(cands, cand{"Reverse Cowgirl", 0.75, "Reverse cowgirl position depicted"})
		case strings.Contains(lower, "creampie"):
			cands = append(cands, cand{"Creampie", 0.8, "Creampie depicted"})
		case strings.Contains(lower, "facial"):
			cands = append(cands, cand{"Facial", 0.8, "Facial depicted"})
		case strings.Contains(lower, "squirt"):
			cands = append(cands, cand{"Squirting", 0.8, "Squirting depicted"})
		case strings.Contains(lower, "cumshot"):
			cands = append(cands, cand{"Cumshot", 0.8, "Cumshot depicted"})
		case strings.Contains(lower, "vaginal"):
			cands = append(cands, cand{"Vaginal", 0.8, "Vaginal sex depicted"})
		case strings.Contains(lower, "standing"):
			cands = append(cands, cand{"Standing", 0.7, "Sex performed standing"})
		case strings.Contains(lower, "spooning"):
			cands = append(cands, cand{"Spooning", 0.7, "Spooning position depicted"})
		case strings.Contains(lower, "sitting"):
			cands = append(cands, cand{"Sitting", 0.7, "Sex performed seated"})
		}
	}

	// Deduplicate by tag name, keeping the highest confidence.
	best := map[string]cand{}
	for _, c := range cands {
		if prev, ok := best[c.name]; !ok || c.conf > prev.conf {
			best[c.name] = c
		}
	}

	// Filter to tags that actually exist in the library, IN THE VIDEO'S OWN
	// CONTENT TYPE. This is the whole point of the function: never invent
	// taxonomy, and never cross-contaminate categories.
	//
	// Category is part of a tag's identity here, not decoration. "Blowjob"
	// exists only as a zoo tag; applying it to a regular video would be wrong
	// even though the name matches. Same for Amateur (zoo + regular) and BBC
	// (3d + regular), where a name-only lookup picks whichever row SQLite
	// happens to return first.
	contentType := s.videoContentType(videoID)
	existing, err := s.existingTagsByCategory()
	if err != nil {
		log.Printf("[Vision] failed to load existing tags, skipping suggestion queue: %v", err)
		return nil, nil
	}
	allowed := existing[contentType]

	names := make([]string, 0, len(best))
	var skipped []string
	for n := range best {
		if _, ok := allowed[strings.ToLower(n)]; ok {
			names = append(names, n)
		} else {
			skipped = append(skipped, fmt.Sprintf("%s (no %s tag)", n, contentType))
			log.Printf("[Vision] video %d: dropping suggestion %q — no matching tag in the %q content type", videoID, n, contentType)
		}
	}
	sort.Strings(names)
	sort.Strings(skipped)

	var out []VisualTagSuggestion
	for _, n := range names {
		c := best[n]
		// ON CONFLICT keeps an already-reviewed decision intact: re-scanning a
		// video must not resurrect a tag Brix rejected.
		res, err := s.db.Exec(`
			INSERT INTO visual_tag_suggestions (video_id, tag_name, confidence, reason, status)
			VALUES (?, ?, ?, ?, 'pending')
			ON CONFLICT(video_id, tag_name) DO UPDATE SET
				confidence = excluded.confidence,
				reason = excluded.reason
			WHERE visual_tag_suggestions.status = 'pending'`,
			videoID, c.name, c.conf, c.reason)
		if err != nil {
			log.Printf("[Vision] failed to queue suggestion %q for video %d: %v", c.name, videoID, err)
			continue
		}
		id, _ := res.LastInsertId()
		out = append(out, VisualTagSuggestion{
			ID:          id,
			VideoID:     videoID,
			TagName:     c.name,
			ContentType: contentType,
			Confidence:  c.conf,
			Reason:      c.reason,
			Status:      "pending",
		})
	}
	return out, skipped
}

// videoContentType returns a video's content type, defaulting to 'regular'.
// Used to scope tag matching to the right taxonomy.
func (s *VideoVisionService) videoContentType(videoID int64) string {
	var ct string
	if err := s.db.QueryRow(`SELECT COALESCE(content_type, 'regular') FROM videos WHERE id = ?`, videoID).
		Scan(&ct); err != nil || strings.TrimSpace(ct) == "" {
		return "regular"
	}
	return strings.TrimSpace(ct)
}

// existingTagsByCategory returns category -> set of lowercase tag names.
// Loaded per scan (not cached) so a tag added in the Tags page is usable
// immediately without a service restart.
//
// Keyed by category because the library legitimately has the SAME tag name in
// different content types (Amateur as zoo + regular, BBC as 3d + regular, Dog
// as zoo + 3d, High Heels in all three). A flat name set would let a zoo-only
// tag like "Blowjob" be applied to a regular video.
func (s *VideoVisionService) existingTagsByCategory() (map[string]map[string]struct{}, error) {
	rows, err := s.db.Query(`SELECT name, COALESCE(category, 'regular') FROM tags`)
	if err != nil {
		return nil, fmt.Errorf("failed to load tags: %w", err)
	}
	defer rows.Close()

	out := make(map[string]map[string]struct{}, 4)
	for rows.Next() {
		var name, category string
		if err := rows.Scan(&name, &category); err != nil {
			continue
		}
		category = strings.TrimSpace(category)
		if category == "" {
			category = "regular"
		}
		if out[category] == nil {
			out[category] = make(map[string]struct{}, 64)
		}
		out[category][strings.ToLower(strings.TrimSpace(name))] = struct{}{}
	}
	return out, rows.Err()
}

// BulkAnalyze scans many videos, reporting progress. Returns counts.
// onProgress receives the running cost total so callers can show live spend.
// Cancelling ctx stops scheduling new videos; in-flight ones finish (a vision
// call cannot be interrupted mid-request without wasting the tokens already
// spent, so we let it complete and simply stop picking up more work).
func (s *VideoVisionService) BulkAnalyze(ctx context.Context, videoIDs []int64, onProgress func(done, total int, videoID int64, costSoFar float64, err error)) (int, int, float64) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, visionConcurrency)

	okCount, failCount := 0, 0
	var totalCost float64
	done := 0

	for _, id := range videoIDs {
		// Acquire the slot HERE, in the dispatch loop, not inside the goroutine.
		// If the semaphore were acquired inside the goroutine, the loop would
		// spawn every worker instantly and cancellation could never stop the
		// dispatch — the ctx check below would always see a clean context.
		// Blocking here means the loop advances at the rate work completes, so
		// ctx.Err() is re-checked between every dispatch.
		sem <- struct{}{}
		if ctx.Err() != nil {
			<-sem
			break
		}

		wg.Add(1)
		go func(vid int64) {
			defer wg.Done()
			defer func() { <-sem }()

			res, err := s.AnalyzeVideo(vid)

			mu.Lock()
			done++
			if err != nil {
				failCount++
			} else {
				okCount++
				totalCost += res.CostUSD
			}
			d := done
			cost := totalCost
			mu.Unlock()

			if onProgress != nil {
				onProgress(d, len(videoIDs), vid, cost, err)
			}
		}(id)
	}
	wg.Wait()
	return okCount, failCount, totalCost
}

// GetPendingSuggestions returns the review queue, highest confidence first.
func (s *VideoVisionService) GetPendingSuggestions(limit, offset int, minConfidence float64) ([]VisualTagSuggestion, int, error) {
	if limit <= 0 {
		limit = 50
	}
	if minConfidence <= 0 {
		minConfidence = 0
	}

	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM visual_tag_suggestions WHERE status = 'pending' AND confidence >= ?`, minConfidence).
		Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("failed to count suggestions: %w", err)
	}

	rows, err := s.db.Query(`
		SELECT s.id, s.video_id, COALESCE(v.title, ''), COALESCE(v.thumbnail_path, ''),
		       COALESCE(v.content_type, 'regular'),
		       s.tag_name, s.confidence, s.reason, s.status, s.created_at
		FROM visual_tag_suggestions s
		JOIN videos v ON v.id = s.video_id
		WHERE s.status = 'pending' AND s.confidence >= ?
		ORDER BY s.confidence DESC, s.id ASC
		LIMIT ? OFFSET ?`, minConfidence, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to query suggestions: %w", err)
	}
	defer rows.Close()

	var out []VisualTagSuggestion
	for rows.Next() {
		var sg VisualTagSuggestion
		if err := rows.Scan(&sg.ID, &sg.VideoID, &sg.VideoTitle, &sg.Thumbnail, &sg.ContentType,
			&sg.TagName, &sg.Confidence, &sg.Reason, &sg.Status, &sg.CreatedAt); err != nil {
			log.Printf("[Vision] failed to scan suggestion: %v", err)
			continue
		}
		out = append(out, sg)
	}
	return out, total, rows.Err()
}

// ReviewSuggestions approves or rejects queue rows. Approving applies the tag
// to video_tags (creating the tag if it does not exist yet).
func (s *VideoVisionService) ReviewSuggestions(ids []int64, approve bool) (int, error) {
	if len(ids) == 0 {
		return 0, fmt.Errorf("no suggestion ids provided")
	}
	status := "rejected"
	if approve {
		status = "approved"
	}

	applied := 0
	for _, id := range ids {
		var videoID int64
		var tagName string
		err := s.db.QueryRow(`SELECT video_id, tag_name FROM visual_tag_suggestions WHERE id = ? AND status = 'pending'`, id).
			Scan(&videoID, &tagName)
		if err == sql.ErrNoRows {
			continue // already reviewed
		}
		if err != nil {
			return applied, fmt.Errorf("failed to load suggestion %d: %w", id, err)
		}

		if approve {
			// Resolve the tag inside the VIDEO's own content type. A name-only
			// lookup could attach a zoo tag to a regular video.
			tagID, err := s.lookupTagID(tagName, s.videoContentType(videoID))
			if err != nil {
				return applied, err
			}
			if _, err := s.db.Exec(`INSERT OR IGNORE INTO video_tags (video_id, tag_id) VALUES (?, ?)`, videoID, tagID); err != nil {
				return applied, fmt.Errorf("failed to apply tag %q to video %d: %w", tagName, videoID, err)
			}
			applied++
		}

		if _, err := s.db.Exec(`UPDATE visual_tag_suggestions SET status = ?, reviewed_at = CURRENT_TIMESTAMP WHERE id = ?`, status, id); err != nil {
			return applied, fmt.Errorf("failed to update suggestion %d: %w", id, err)
		}
	}
	return applied, nil
}

// ReviewByTag approves or rejects EVERY pending suggestion for one tag name
// WITHIN ONE CONTENT TYPE.
//
// This is the scale escape hatch. A full library scan produces tens of
// thousands of suggestions; approving them card-by-card is not a workflow
// anyone would finish. Reviewing per-tag ("yes, all 4,000 'Big Tits' calls are
// right") is the only shape that actually works at 20k videos.
//
// contentType is required because tag names are not unique across categories:
// "Amateur" exists as both zoo and regular, so a name-only bulk approve would
// mix two different taxonomies in one action.
//
// minConfidence lets Brix say "approve everything above 80%" and leave the
// uncertain tail for individual review.
func (s *VideoVisionService) ReviewByTag(tagName, contentType string, approve bool, minConfidence float64) (int, error) {
	tagName = strings.TrimSpace(tagName)
	if tagName == "" {
		return 0, fmt.Errorf("tag_name is required")
	}
	contentType = strings.TrimSpace(contentType)
	if contentType == "" {
		contentType = "regular"
	}
	if minConfidence < 0 {
		minConfidence = 0
	}

	status := "rejected"
	if approve {
		status = "approved"
	}

	// Collect the ids first so we can apply tags and update status atomically
	// per row without holding a read cursor open across writes.
	rows, err := s.db.Query(`
		SELECT s.id, s.video_id
		FROM visual_tag_suggestions s
		JOIN videos v ON v.id = s.video_id
		WHERE s.tag_name = ?
		  AND COALESCE(v.content_type, 'regular') = ?
		  AND s.status = 'pending'
		  AND s.confidence >= ?`,
		tagName, contentType, minConfidence)
	if err != nil {
		return 0, fmt.Errorf("failed to query suggestions for %q: %w", tagName, err)
	}
	type pair struct{ id, videoID int64 }
	var pairs []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.id, &p.videoID); err == nil {
			pairs = append(pairs, p)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(pairs) == 0 {
		return 0, nil
	}

	var tagID int64
	if approve {
		tagID, err = s.lookupTagID(tagName, contentType)
		if err != nil {
			return 0, err
		}
	}

	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("failed to begin review transaction: %w", err)
	}
	defer tx.Rollback()

	applyStmt, err := tx.Prepare(`INSERT OR IGNORE INTO video_tags (video_id, tag_id) VALUES (?, ?)`)
	if err != nil {
		return 0, fmt.Errorf("failed to prepare tag insert: %w", err)
	}
	defer applyStmt.Close()

	statusStmt, err := tx.Prepare(`UPDATE visual_tag_suggestions SET status = ?, reviewed_at = CURRENT_TIMESTAMP WHERE id = ?`)
	if err != nil {
		return 0, fmt.Errorf("failed to prepare status update: %w", err)
	}
	defer statusStmt.Close()

	applied := 0
	for _, p := range pairs {
		if approve {
			if _, err := applyStmt.Exec(p.videoID, tagID); err != nil {
				return applied, fmt.Errorf("failed to apply %q to video %d: %w", tagName, p.videoID, err)
			}
			applied++
		}
		if _, err := statusStmt.Exec(status, p.id); err != nil {
			return applied, fmt.Errorf("failed to update suggestion %d: %w", p.id, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return applied, fmt.Errorf("failed to commit review: %w", err)
	}

	log.Printf("[Vision] bulk %s %q: %d suggestions", status, tagName, len(pairs))
	return applied, nil
}

// TagSummary is one row of the per-tag review overview.
type TagSummary struct {
	TagName string `json:"tag_name"`
	// ContentType scopes the row. The same tag name can exist in several
	// content types, and each is a separate taxonomy decision.
	ContentType   string  `json:"content_type"`
	Pending       int     `json:"pending"`
	AvgConfidence float64 `json:"avg_confidence"`
	MinConfidence float64 `json:"min_confidence"`
	MaxConfidence float64 `json:"max_confidence"`
	SampleVideoID int64   `json:"sample_video_id"`
	SampleTitle   string  `json:"sample_title"`
	SampleThumb   string  `json:"sample_thumbnail"`
}

// GetTagSummaries groups the pending queue by tag AND content type so Brix can
// review in bulk without mixing taxonomies.
func (s *VideoVisionService) GetTagSummaries() ([]TagSummary, error) {
	rows, err := s.db.Query(`
		SELECT s.tag_name,
		       COALESCE(v.content_type, 'regular') AS content_type,
		       COUNT(*) AS pending,
		       AVG(s.confidence) AS avg_conf,
		       MIN(s.confidence) AS min_conf,
		       MAX(s.confidence) AS max_conf
		FROM visual_tag_suggestions s
		JOIN videos v ON v.id = s.video_id
		WHERE s.status = 'pending'
		GROUP BY s.tag_name, COALESCE(v.content_type, 'regular')
		ORDER BY pending DESC`)
	if err != nil {
		return nil, fmt.Errorf("failed to summarise tags: %w", err)
	}
	defer rows.Close()

	var out []TagSummary
	for rows.Next() {
		var t TagSummary
		if err := rows.Scan(&t.TagName, &t.ContentType, &t.Pending, &t.AvgConfidence, &t.MinConfidence, &t.MaxConfidence); err != nil {
			continue
		}
		// Grab one representative video so the UI can show a thumbnail.
		s.db.QueryRow(`
			SELECT s.video_id, COALESCE(v.title,''), COALESCE(v.thumbnail_path,'')
			FROM visual_tag_suggestions s
			JOIN videos v ON v.id = s.video_id
			WHERE s.tag_name = ?
			  AND COALESCE(v.content_type, 'regular') = ?
			  AND s.status = 'pending'
			ORDER BY s.confidence DESC
			LIMIT 1`, t.TagName, t.ContentType).Scan(&t.SampleVideoID, &t.SampleTitle, &t.SampleThumb)
		out = append(out, t)
	}
	return out, rows.Err()
}

// lookupTagID returns the id of an EXISTING tag by name AND category.
// It never creates a tag: the vision feature is only allowed to apply tags that
// already exist in the library taxonomy. If a suggestion somehow references a
// tag that has since been deleted, approval fails loudly rather than silently
// inventing a new tag.
//
// The category is required, not optional. Tag names are NOT unique across
// content types (Amateur, BBC, Dog, High Heels all exist in more than one), so
// a name-only lookup would return an arbitrary row and could attach a zoo tag
// to a regular video.
func (s *VideoVisionService) lookupTagID(name, category string) (int64, error) {
	if strings.TrimSpace(category) == "" {
		category = "regular"
	}
	var id int64
	err := s.db.QueryRow(`
		SELECT id FROM tags
		WHERE LOWER(name) = LOWER(?) AND COALESCE(category, 'regular') = ?`,
		strings.TrimSpace(name), category).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, fmt.Errorf("tag %q does not exist in the %q content type — create it on the Tags page first", name, category)
	}
	if err != nil {
		return 0, fmt.Errorf("failed to look up tag %q in %q: %w", name, category, err)
	}
	return id, nil
}

// GetAnalysis returns the stored raw analysis for a video, if any.
func (s *VideoVisionService) GetAnalysis(videoID int64) (map[string]interface{}, error) {
	var raw, model string
	var frames int
	var cost float64
	var createdAt string
	err := s.db.QueryRow(`SELECT analysis, model, frames_analyzed, cost_usd, created_at FROM video_visual_analysis WHERE video_id = ?`, videoID).
		Scan(&raw, &model, &frames, &cost, &createdAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load analysis: %w", err)
	}
	var analysis map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &analysis); err != nil {
		return nil, fmt.Errorf("stored analysis is corrupt: %w", err)
	}
	return map[string]interface{}{
		"video_id":        videoID,
		"analysis":        analysis,
		"model":           model,
		"frames_analyzed": frames,
		"cost_usd":        cost,
		"created_at":      createdAt,
	}, nil
}

// UnanalyzedVideoIDs returns videos that have never been frame-scanned, newest first.
func (s *VideoVisionService) UnanalyzedVideoIDs(limit int) ([]int64, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.Query(`
		SELECT id FROM videos
		WHERE visual_analyzed_at IS NULL
		  AND COALESCE(is_missing, 0) = 0
		ORDER BY id DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to query unanalyzed videos: %w", err)
	}
	defer rows.Close()

	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	return ids, rows.Err()
}

// VisionStats summarises scan coverage for the UI.
func (s *VideoVisionService) VisionStats() (map[string]interface{}, error) {
	var analyzed, pending, approved, rejected int
	s.db.QueryRow(`SELECT COUNT(*) FROM video_visual_analysis`).Scan(&analyzed)
	s.db.QueryRow(`SELECT COUNT(*) FROM visual_tag_suggestions WHERE status = 'pending'`).Scan(&pending)
	s.db.QueryRow(`SELECT COUNT(*) FROM visual_tag_suggestions WHERE status = 'approved'`).Scan(&approved)
	s.db.QueryRow(`SELECT COUNT(*) FROM visual_tag_suggestions WHERE status = 'rejected'`).Scan(&rejected)

	var totalVideos int
	s.db.QueryRow(`SELECT COUNT(*) FROM videos WHERE COALESCE(is_missing,0) = 0`).Scan(&totalVideos)

	var totalCost float64
	s.db.QueryRow(`SELECT COALESCE(SUM(cost_usd), 0) FROM video_visual_analysis`).Scan(&totalCost)

	return map[string]interface{}{
		"videos_analyzed":  analyzed,
		"videos_total":     totalVideos,
		"videos_remaining": totalVideos - analyzed,
		"pending":          pending,
		"approved":         approved,
		"rejected":         rejected,
		"total_cost_usd":   totalCost,
		"model":            visionModel,
		"frames_per_video": visionFrameCount,
	}, nil
}

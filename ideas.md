# Ideas & Feature Roadmap

> Living document. Add ideas freely; move to "In Progress" when work starts.

---

## ✅ Visual Frame-Scan + Tag Review Queue — **DONE 2026-12-21**

The AI Companion can now "read" a video: extract frames → vision model → structured
attributes → **tag suggestions that Brix approves before anything is applied**.

### Model choice is load-bearing (benchmarked on real library content)
| Model | Explicit frames | Structured JSON | Cost /1M in–out |
|---|---|---|---|
| `mistralai/mistral-small-3.2-24b-instruct` | ✅ all passed | ✅ clean | **$0.075 / $0.20** |
| `openai/gpt-4o-mini` | ⚠️ describes then refuses | ❌ refuses | $0.15 / $0.60 |
| `google/gemini-2.5-flash-lite` | ❌ 403 blocked | — | $0.10 / $0.40 |
| `qwen/qwen3.8-omni-flash` | ❌ ~60% content-filtered | ✅ | $0.15 / $0.47 |

**Do not change `visionModel` without re-running that benchmark.** Qwen (the model
`ImageValidator` uses) is rejected by Alibaba's `data_inspection_failed` filter on
explicit frames — unusable for this library.

### What shipped
- Migration 74: `video_visual_analysis` (raw JSON per video), `visual_tag_suggestions`
  (the review queue), `videos.visual_analyzed_at`
- `video_vision_service.go` — 3 frames @ 512px, `-pix_fmt yuvj420p` (mjpeg rejects
  non-full-range YUV), strict "never guess" prompt, `ON CONFLICT ... WHERE status='pending'`
  so re-scanning never resurrects a rejected tag
- Endpoints: `POST /videos/:id/visual-analyze`, `GET /videos/:id/visual-analysis`,
  `POST /videos/visual-analyze` (bulk), `GET /visual-tags/suggestions`,
  `POST /visual-tags/review`, `GET /visual-tags/stats`
- 5 companion tools: `analyze_video_visually`, `bulk_visual_scan`,
  `get_visual_tag_suggestions`, `get_vision_scan_stats`, `find_videos_by_visual_tags`
- `VisualTagReviewPage.vue` at `/visual-tags` — card grid, confidence badges,
  bulk approve/reject, scan modal
- Files: `video_vision_service.go`, `video_vision_handlers.go`,
  `ai_companion_tools_vision.go`, `VisualTagReviewPage.vue`

### Measured cost
**$0.000093 per video** (3 frames). 20k videos ≈ **$1.90** for a full pass.
~3s/video at 4-way concurrency ≈ 4–5 hours overnight.

### Background scan runner (2026-12-21)
- `video_vision_runner.go` — single long-lived scan in a goroutine, in-memory state
  (no job table: `video_visual_analysis` already records what's been scanned, so a
  restart just resumes where it left off)
- `POST /visual-tags/scan/start` (returns immediately), `GET /visual-tags/scan/status`
  (poll), `POST /visual-tags/scan/stop`
- Live cost tracking via the `BulkAnalyze` progress callback
- **Cancellation bug found and fixed**: the semaphore was acquired *inside* the
  goroutine, so the dispatch loop spawned all workers instantly and `ctx.Err()` never
  saw a cancelled context. Moved the acquire into the dispatch loop — now cancel
  stops dispatch between videos (verified: 4 in-flight finished, 16 skipped).
- Scheduler job type `visual_scan` — nightly runs; `TimeoutMinutes` reused as batch size
- Player page: **"Scan Frames"** button next to "Detect Scenes"
- Review page: live progress bar, Stop button, resumes polling if a scan is already
  running when the page loads

### Review-at-scale + parser hardening (2026-12-21)
- **`flexStrings`** — a `[]string` that also accepts a bare JSON string. Measured
  need: `mistral-small-3.2` returns `"footwear": "barefoot"` for ONE frame but
  `["none_visible"]` for three. A plain `[]string` fails the whole response with
  "cannot unmarshal string into Go struct field", silently losing a scan on any video
  where only one frame extracted. Applied to genders/footwear/clothing/settings/acts.
- **One retry on empty/unparseable output** (`callVisionModelWithRetry`) — same
  hardening as the storyboard path. Only fires on failure, so average stays ~1.05 calls.
- **Review by tag** — `GET /visual-tags/tag-summary` + `POST /visual-tags/review-by-tag`.
  Approving 40k suggestions card-by-card is not a workflow anyone finishes; per-tag
  bulk review with a confidence threshold is the only shape that works at 20k videos.
  Verified: approving "Big Tits" at min_conf 0.8 applied 3 of 6 and correctly left the
  3 low-confidence rows pending.

### Model benchmark (2026-12-21, 14 candidates, real explicit frames)
All 14 accepted explicit content — the NSFW filter problem is specific to Alibaba/Qwen
and Google, not OpenRouter generally. Best alternatives to the current model:
| Model | Cost/video | Speed | Notes |
|---|---|---|---|
| `mistral-small-3.2-24b-instruct` (current) | $0.000087 | 2.6s | honest, accurate |
| `tencent/hy4-flash` | $0.000047 | 1.4s | cheapest + fastest, untested at scale |
| `deepseek/deepseek-v4.1-flash-1214` | $0.000071 | 2.6s | best act detail |
| `mistral-small-2603` | $0.000192 | 1.1s | **rejected — hallucinates heels** |
| `mistral-5-nano`/`-5-flash`/`glm-5.3-flash`/`muse-ember`/`inkling-2-mini` | — | — | empty fields |

### Known limits (honest)
- **Heels recall is poor** — feet are out of frame most of the time. Gated on
  `heels_confidence >= 0.6` so it stays high-precision/low-recall rather than noisy.
  **Verified 2026-12-21**: `mistral-small-2603` reported heels at 1.0 confidence on
  frames where her feet were not visible at all — a hallucination. The honest models
  (mistral-small-3.2, nova-lite, hy4-flash) all correctly said `none_visible`.
  Heels needs a dedicated object detector, not a better LLM.
- **Performer identification from frames is NOT reliable.** An LLM describes a woman
  accurately but hallucinates names. Real face matching needs embeddings
  (InsightFace/ArcFace → cosine match against enrolled photos) — separate project.
- Bulk scan is synchronous per request (max 200/call). Library-wide needs the
  background job queue from Phase B's known gaps.
- **Resolved 2026-12-21**: the background runner above covers library-wide scanning.
---

## 🚧 IN PROGRESS — Major Feature Wave (started 2026-12-08)

Nine features, sequenced so each phase ships working and nothing blocks the next.
Each phase ends with `go build -tags sqlite_fts5 ./...` + `npm run build` verified.

> **PAUSED 2026-12-14** — switched to the Bannerlord mini companion. Phases C–F below are still queued.

### ✅ Phase A — Watch state foundation — **DONE 2026-12-08**
- Migration 71: `watch_progress` table (video_id PK, position, duration, completed, updated_at)
- `POST /videos/:id/progress`, `GET /videos/:id/progress`, `DELETE /videos/:id/progress`
- `POST /videos/:id/played` — atomic `play_count + 1` + `last_played_at` (killed the client-side read-modify-write race)
- `GET /videos/continue-watching`
- Player: resume on load, save every 10s (debounced, skips <3s moves), flush on unmount, clear on end
- HomePage: "Continue Watching" shelf with progress bars
- Files: `video_service_watch.go`, `video_watch_handlers.go`, `HomePage.vue`, `VideoPlayerPage.vue`

### ✅ Phase B — Real scene detection + trickplay — **DONE 2026-12-08**
- Migration 72: `video_chapters` table + `videos.trickplay_path`
- **Deleted the fake `analyzeVideoScenes()`** (was hardcoded intro/main/outro with a "in production this would use FFmpeg" comment)
- Real ffmpeg scene detection: `fps=5, scale=320, select='gt(scene,0.7)'` → 69 chapters on a 23-min episode in 39s
- `maxChapters = 120` with shortest-neighbour merging
- Trickplay: 10×10 sprite sheet (160×90 tiles), stored under `%APPDATA%\Video Storage AI\trickplay\<id>.jpg`
- `GET/POST /videos/:id/chapters`, `POST /videos/:id/trickplay`
- Player: clickable chapter strip with active highlight + hover tooltip + "Detect Scenes" button
- Files: `video_service_scenes.go`, `video_scene_handlers.go`, `video_player_page.css`

**Known gaps from Phase B:**
- Scene detection is ~40s/video — on-demand only. Library-wide needs a background job queue.
- Trickplay sprite is generated but **not rendered** — native `<video>` controls can't do custom hover previews. Needs a custom control bar (fold into Phase C).

### ⬜ Phase C — Semantic search — NOT STARTED
- Embed title + tags + performer names, store vectors in SQLite
- "More like this" on the player page (replaces the current performer/folder heuristic in `loadRelatedVideos`)
- AI tool: `find_similar_videos`
- **Also fold in:** custom player control bar so trickplay hover previews actually render
- Embedding provider: **undecided** (user said "you decide") — candidates: OpenRouter embeddings, local `all-MiniLM`, or Titan

### ⬜ Phase D — Polish — NOT STARTED
- PWA: `manifest.json` + service worker (app shell + thumbnail cache). No `public/manifest.json` or `sw.js` exists yet.
- Smart collections: rule-based `video_lists` (e.g. "All 4K HEVC from performer X this year", "Unwatched > 20 min") that re-evaluate on open

### ⬜ Phase E — Bigger bets — NOT STARTED
- **Transcription** — whisper.cpp, background queue. **Scope: ONLY videos in the "Edited" library** (user decision).
- **Librarian agent** — long-running overnight backlog worker (clean untagged videos, merge duplicate performers, propose folder reorg) with a morning review queue. `companion_tasks` + `companion_plans` already exist.
- **Duplicate consolidation** — three separate implementations exist (`AIService.DetectDuplicates`, `VideoService.FindDuplicates`, `VideoScraperService.FindDuplicates`). Unify onto one scorer.

### ⬜ Phase F — Watch analytics dashboard — NOT STARTED
- Watch time by month, top performers by plays, library growth over time, stale libraries, unwatched backlog
- Pure SQL on `play_count` / `last_watched_at` / `created_at` / `watch_progress`

---

## 🎭 Bannerlord Mini Companion — **DONE 2026-12-14**

Focus: the RP mini-chat (`CompanionMiniChat.vue`, 1,064 lines) + `scope='rp'` backend.
Four features picked by the user, plus two supporting additions.

### ✅ Draft variants as separate cards
- `draftVariants(msg)` splits a response into option cards, each with its own copy button + char count
- **False-positive guards:** prefers explicit markers (`## Option 1`, `**Draft 2:**`, `Option A`); falls back to numbered lines only when there are 2–5; rejects the split if any chunk is under 40 chars

### ✅ Mark draft as used (feedback loop)
- `PATCH /ai/chat/messages/:id/used` — flags the draft actually pasted in-game
- **Only one draft per scope stays marked** — marking a new one clears the previous
- Persisted in `ai_chat_messages.used`, restored on reload
- **NOT yet fed back into the prompt** — follow-up would pair the used draft with the NPC's actual reply

### ✅ Storyboards persist across reloads
- `POST /ai/chat/storyboard` attaches the shot list to the latest assistant message
- `ai_chat_messages.storyboard` column stores the JSON
- `loadRpHistory()` restores `storyboard` + `used` per message

### ✅ Per-NPC focus chips
- Focus chips scoped by NPC (`string_id` → `file_path` → `global`); switching NPCs swaps the chip set

### ✅ Bonus — copy button + live character counter
- Copy button on every assistant message
- Char counter: yellow <1600, green 1600–2048, **red >2048** (the hard in-game limit)

### Backend
- **Migration 73** — `ai_chat_messages.storyboard` + `.used`
- `GetChatHistoryScoped` returns `used`/`storyboard`; new `AttachStoryboardToMessage`, `MarkMessageUsed`
- 2 new handlers + 2 routes

### Files
`CompanionMiniChat.vue`, `src/services/api.js`, `ai_companion_service.go`, `ai_companion_handlers.go`, `router.go`, `database_migrations.go`

---

## 🔍 Audit findings (2026-12-08) — context for the above

| Finding | Evidence |
|---|---|
| Scene detection was simulated | `ai_service.go` `analyzeVideoScenes()` returned hardcoded scenes — **fixed in Phase B** |
| `last_played_at` never written | 0 write sites in backend — **fixed in Phase A** |
| `play_count` incremented client-side | `VideoPlayerPage.vue` full-row PUT read-modify-write — **fixed in Phase A** |
| No resume playback | 0 matches for continue-watching — **fixed in Phase A** |
| No semantic search | 0 matches for embedding/vector/cosine |
| No transcription | 0 matches for whisper/transcript/subtitle |
| No PWA | no `public/manifest.json`, no `sw.js` |
| ffmpeg already wired | 53 references; `video_quality_service.go` does frame extraction + Laplacian sharpness |

---

## 💡 Backlog (unsequenced)

- Editlist named sublists
- Playlists
- Select scrapers to auto-scrape on startup for new videos
  - Add newest scraped videos to homepage
- Refactor `AIService.calculateMatch` onto shared `performer_match.go` scorer
- AMO unlisted signing of the Firefox extension (zip verified byte-identical 2026-12-07, still unsigned)
- mp4/H.264 preview pipeline (superseded by HEVC fix — verify before acting)
- Vision feature (visual search / performer ID from frames) — PAUSED. Candidate `qwen3.8-omni-flash` ($0.15/$0.47), pilot ~$3-8; multimodal embeddings phase 2.

---

## 📌 Standing notes

- **Deploy**: user runs `build.bat` (needs elevation). Build = deploy; a stale service process is the #1 "why isn't my fix working" cause.
- **Ports**: API **3001**, Web **3000**, Vue dev **8081**. Services run as LocalSystem → they read `C:\Windows\system32\config\systemprofile\AppData\Roaming\Video Storage AI\config.json`, NOT the user profile copy.
- **Never** use `Set-Content -Encoding UTF8` in PowerShell 5.1 — it writes a BOM and corrupts JSON/UTF-8. Use `[IO.File]::WriteAllText` with `UTF8Encoding($false)`.


# AI Companion — Architecture Reference

## Tool Expansion Wave (2026-10-30, after chat-export review)

Five gaps identified from Emil's real chat export + service inventory (rich
services with zero tool surface). All registered via `buildToolRegistry`:

1. **Performer resolver** (`ai_companion_tools_performers.go` + shared
   `performer_match.go`): `resolve_performer_from_filename` (scored candidates,
   `ambiguous` flag when top-2 within 0.05) and `link_performers_from_filenames`
   (batch, dry-run default, min_score 0.9, skips ambiguous). The shared scorer
   `scorePerformerMatch` normalizes separators (Crystal.Rush → crystal rush),
   matches whole words, Levenshtein fallback ≥0.85 — also the intended scorer
   for `AIService.calculateMatch` (not yet refactored onto it).
2. **JDownloader control** (`ai_companion_tools_jdownloader.go`): `jd_get_queue`
   (packages/links/speed/state), `jd_control` (start/stop/pause/resume/
   speed-limit/cleanup), `jd_send_links` (uses model `AutoStart`),
   `jd_linkgrabber_action` (move/remove/clear). Service had 17+ methods, only
   status was exposed before.
3. **Backups** (`ai_companion_tools_backup.go`): `create_backup` (pairs with
   bulk moves — "back it up first"), `list_backups`, `get_backup_stats`.
4. **Scheduler** (`ai_companion_tools_scheduler.go`): `list_scheduled_jobs`,
   `create_scheduled_job` (8 valid job types, interval/cron/once),
   `manage_scheduled_job` (enable/disable/delete/run_now). Reaches the api-layer
   singleton via `SetSchedulerAccess` closure (registered in
   `ensureSchedulerService`); new public `SchedulerService.RunJobNow`.
5. **New imports** (`ai_companion_tools_imports.go`): `get_new_imports` —
   videos added in the last N hours with performer resolution + scored
   `suggested_dest` per file (ready_to_file / ambiguous / needs_metadata).
   Closes the download→organize loop with #1 and `batch_move_by_pattern`.

Frontend labels for all 15 new tools in `src/composables/ai/constants.js`
(TOOL_LABELS). Tool count: 87 → 102 → **105** (create_performers,
review_rp_draft, ask_model).

**Tool truncation fix (2026-10-31)**: both tool loops truncated the sorted
tool list to **40** — with 100+ tools, everything alphabetically after
`get_library_videos` (jd_*, list_scheduled_jobs, resolve_performer…,
save_memory, scrape_url, suggest_*, update_*) was INVISIBLE to the model.
Cap raised to 150 (safety valve only) with a loud warning log. This likely
explained assorted "why didn't it use X tool" mysteries.

**Follow-up (same day, from first E2E test):**
- `create_performers` (16th tool, count → 103): batch-register new performers
  with case-insensitive dedupe. The E2E test revealed the resolver can only
  match against EXISTING performers — a fresh folder full of unregistered
  names (Marsha May, Madison Ivy, …) resolves to nothing. The Companion reads
  names from filenames itself, registers them, then re-runs link + move.
- **Backup bug fixed**: `PRAGMA database_list` was scanned with
  `Scan(nil, nil, &dbPath)` — untyped nil destinations → `sql: Scan error …
  destination not a pointer`. Both occurrences (CreateBackup + Restore) now
  scan into real `(&seq, &dbName, &dbPath)` pointers.

## Navbar Companion Modal — THE one chat (2026-10-30 makeover)

Emil's rule: **only ONE chat** — the big modal opened from the navbar. The
floating bottom-right bubble and the AI page Chat tab are GONE.

- **NavBar brand zone**: `Video Storage AI` text + logo removed; kept = version
  badge + WS dot + new **AI Companion section** (status dot polling
  `aiAPI.getStatus()` every 120s + on WS reconnect, unread badge, `Chat`
  button → `toggleChat({open:true})`).
- **Modal presentation**: `AICompanionChat` root gets `:class="modal-open"` when
  open — a `.companion-backdrop` overlay + CSS recentering (`.chat-window` →
  fixed inset-center, `min(1500px, 96vw) × 94vh`, z-index 1080 above the sticky
  navbar). Backdrop click closes. Floating toggle button removed from template.
- **useChatUI is now a real singleton**: `isOpen`/`unreadCount`/
  `companionConnected` moved to MODULE scope (mirrors useChatHistory) so the
  navbar badge/status and widget share the same refs; `toggleChat` still resets
  the unread count on open.
- **Openers**: navbar button, `Ctrl+Shift+A`, and the shared
  `window.dispatchEvent(new CustomEvent('open-ai-chat', {detail:{message}}))`
  pattern (ScraperPage Ask AI + Bannerlord journal recap both use it — open +
  prefill + auto-send, handled inside the component).
- **AI page Chat tab → `Inspector` tab** (key `activeTab = 'inspector'`): the
  chat section was deleted; the sidebar (Session / Controls / Memory /
  RP watcher) survives, centered at `max-width: 1000px`. The Memory sub-tab
  still hosts the **Core Profile** editor.
- **Session diagnostics survive**: new shared reactive `streamDiagnostics`
  (exported from `useChatStreaming.js`) — `streamMessage` records tokens,
  request_info and tool_calls UNCONDITIONALLY (not via caller hooks), reset per
  stream. Inspector reads it as `lastRun`; the widget's stream feeds it.
- **Superseded approaches:**
  - Floating chat bubble (bottom-right robot button + 450×700 window)
  - AI page Chat tab conversation UI (and its page-local `lastRun`/`sendMessage`)
  - Per-page `useChatUI` refs (state was per-call → navbar could never see it)

## 3-Layer Memory System ("Know Brix", 2026-10-30)

All local SQLite — nothing leaves the PC. NSFW-aware by design: this is an adult
content library app, so tastes/boundaries are first-class profile sections and
both extraction prompts are told to capture them honestly.

1. **Core profile** — `user_profile` memory (category `profile`, importance 10,
   source `profile`), seeded with a section skeleton (Tastes / Favorite
   performers / Go-to sites / Boundaries / Communication style / Projects).
   Rendered by `GetProfileBlock()` as `## About Brix` in EVERY system prompt
   (both `ChatLLM` and `ChatLLMStream`), capped at 6000 chars. Editable in
   AIPage → Memory tab (dedicated card, PUT `/ai/memories/:id`).
2. **Relevant recall** — `GetRelevantMemoriesBlock(message)` runs on every
   turn: sanitizes the message into a safe FTS5 OR-query (raw text would be
   implicit AND → recall would silently die), takes top 5 by rank+importance,
   injects `## Relevant memories`, bumps `hit_count`/`last_used_at`.
   Excludes `app_profile`/`user_profile` (already injected separately).
3. **Auto-capture** — `ExtractMemoriesAfterTurn(user, assistant)` fires async
   after EVERY main-scope turn (handler, post-persist; RP scope never
   extracted — roleplay dialogue ≠ real taste). Lightweight LLM pass returns
   compact JSON facts → rows with `source:'auto'`, keys slugged `auto_*` so
   repeats refresh instead of duplicating. Skips exchanges < 40 chars.

**Consolidation** (`runMemoryConsolidation`, every 6h, independent of
supervisor autonomy mode): decays importance −1 for memories unused 30d
(floor 1, never `app_profile`/`user_profile`/importance ≥ 8); promotes
memories with `hit_count ≥ 3` into the profile via LLM merge; distills recent
browser downloads/history (via the bridge) into a `browser_patterns` memory
(`source:'browser'`, distilled sentences — never raw URL dumps).

**Migration 70**: `memories` += `source` (manual/auto/browser/profile),
`hit_count`, `last_used_at`. New file: `ai_companion_service_memory.go`.

**Superseded approaches:**
- Passive-only memory (model must call `recall_memories` to remember anything)
  — replaced by automatic per-turn injection; the tool still exists for deep search.
- Raw FTS match on user text — implicit-AND semantics broke recall; replaced by
  sanitized OR-query (`ftsOrQuery`).

## Composable Map (`src/composables/ai/`)
| File | Responsibility |
|---|---|
| constants.js | Static data: prompts, commands, labels, rules, welcome message |
| useChatHistory.js | Message state, persistence, search, stats, prompt history |
| useChatStreaming.js | SSE streaming, tool progress, abort, follow-up derivation |
| useChatInput.js | Textarea, slash commands, @mentions, keyboard |
| useChatUI.js | Panels, memory, context stats, scrolling, shortcuts |
| useEntityContext.js | Page detection, entity cards, greetings |
| useVideoCards.js | Rating, favorite, navigate, compare |
| useVoiceInput.js | Web Speech API |

Component: `AICompanionChat.vue` — 919 lines (refactored down from 1,830; template 531, script 387).

## Key Design Decisions (refactor 2026-06-16)
- `useChatInput.handleInputKeydown` takes callbacks via options object, component wraps with `sendCompanionMessage`
- `useEntityContext.setupWatchers` takes refs as args (chatHistory, unreadCount, isOpen) to avoid circular deps
- `useChatUI.toggleChat` is a setter from outside, wired after construction
- `reactToMessage` uses dynamic import for `aiAPI.saveMemory` to avoid circular dependency

## Bannerlord RP Mini-Chat (`CompanionMiniChat.vue`, 2026-10-13/14 redesign)
- **Separate RP thread (memory)**: mini-chat has its OWN `rpHistory` ref (NOT the shared `useChatHistory` singleton). Persists via `scope='rp'` — stream request carries `{scope}`, migration 69 added `ai_chat_messages.scope` (default 'main'), `GetChatHistoryScoped`/`SaveChatMessageScoped`/`ClearChatHistoryScoped` filter it, prune is per-500-per-scope. Loads on mount via `aiAPI.getRpHistory()`. Main chat Clear never touches RP.
- **Auto → Manual**: file changes NO LONGER make the Companion act. `BannerlordPanel` only reloads the dialogue view and passes `npcResponded` (newest entry is the NPC's) as a prop; the header **"NPC Responded!"** button is the manual trigger (old "Generate response" button + Auto toggle removed). Button pulses green (`has-update`) until clicked or the NPC turn passes.
- **Context freshness (2026-11-16 fix, `a2e85cf`)**: `npcContexts` (RP context per NPC path) is DISPLAY-ONLY — `refreshNpcContexts()` force-refetches every current NPC's context right before each `send()` and before "NPC Responded!", so the SYSTEM context block always carries the LATEST ConversationHistory/mood/relation. The old cache was fetched once and never invalidated: the panel's dialogue refreshed live via websocket but the model kept answering from the first-open snapshot (Companion cited the OLD Rhagaea thread while the panel showed the new campaign). Also: `watch(selectedCampaign)` now `closeDialogue()`s on switch — an open conversation pointed at the previous campaign's NPC, and same-name NPCs (Empress Rhagaea in both campaigns) made the header look identical.
- **RP companion identity (2026-11-17 fix, `726bde9`)**: `scope='rp'` now gets its OWN system prompt + whitelisted tools in `ChatLLMStream` — before this, the mini companion shared the main companion's identity ("AI Companion for Video Storage" + app context) and all 107 video-library tools, so it had ZERO Bannerlord tools and answered "my toolset is all video-library, browser, scraper stuff" when asked about the NPC's file. New file `ai_companion_tools_bannerlord.go`:
  - `rpSystemPrompt()` — Bannerlord RP partner persona (write only for Emil, ground in dialogue, no video-library role).
  - `filterRPTools()` whitelist: `list_bannerlord_campaigns`, `find_bannerlord_npc`, `get_bannerlord_npc_context` (fresh disk read: ConversationHistory last 12 + mood/relation/task + RP rules + player description), `review_rp_draft`, `ask_model`, `generate_image_prompts`. Scraper/JDownloader/library tools excluded — that's the main companion's job.
  - Intent pre-detection (scraper/scrape directives) main-scope only.
  - Context block now includes `NPC file: <path>` per NPC so the model can call `get_bannerlord_npc_context` directly when her latest in-game reply matters (fixes "drafting blind" — the model's own diagnosis in the chat log).
- **Modes → Add-ons**: `addOn` ref (`''` = normal chat, the default; fresh localStorage key `rp_companion_addon`). Chips: Improve / OOC / Plan — **NO "Write" chip and NO "Chat" chip** (both Emil decisions): writing the next in-game response is the DEFAULT plain-chat behavior — the default framing tells the model to switch into RP style when asked; nothing highlighted = normal chat.
- **Length**: dynamic only — min-len input + Dynamic toggle removed. Cap is **per paste-able in-game text unit**: `MAX_RESPONSE_LENGTH=2048` hard cap + `TARGET_RESPONSE_LENGTH=1800` target (fixes drafts stalling at ~400 chars — verified in DB data, it was model default not a stale setting). Target line emitted for improve/autoreact/ooc AND for plain chat (chat replies uncapped, drafted in-game text targeted).
- **Single streaming bubble**: typing dots render INSIDE the empty streaming placeholder (`msg.streaming && !msg.content`) — the old standalone `v-if="isStreaming"` bubble caused a duplicate header-only bubble (same bug fixed in `AIPage.vue` chat tab).
- **Master-orchestrated model calls (2026-10-31, v2)**: the configured chat model (`deepseek/deepseek-v4-flash-0731` in App settings) is the MASTER — it generates drafts itself and calls other models as TOOLS inside the tool loop (synchronous: it waits, or does other work between calls). New file `ai_companion_tools_models.go`:
  - `review_rp_draft(draft, focus, scene, nsfw)` → **nsfw gate**: `nsfw=true` (explicit adult drafts only) → V3.2 Exp; otherwise the MASTER's own model — V3.2 is reserved for NSFW. Returns structured JSON feedback (verdict/feedback/length_ok/pov_ok/focus_used). The mini-chat's REVIEW WORKFLOW context line instructs: draft → review → revise, per option, present only revised versions, never mention the review step.
  - `ask_model(model, prompt, system, max_tokens)` → generic cross-model call — the future vision/image path plugs in here (image_url content parts) with no new plumbing.
  - `callModel()` shared helper: synchronous, 180s timeout (raised from 90s — detailed storyboards request up to 12000 output tokens, ~80-120s of generation at DeepSeek speeds), non-streaming, returns first choice. Frontend axios calls to `/ai/storyboard`, `/ai/storyboard/character-sheet`, `/ai/thread-scenes` carry a 200s per-request timeout (default is 60s).
- **Storyboard (image-gen prompts, 2026-11-03)**: turns an RP response/scene into a shot list of ComfyUI/Voxta prompts — `ai_companion_tools_storyboard.go`:
  - `generate_image_prompts(scene, focus, shots)` tool → master calls it mid-stream; result pushed to the UI via a `tool_progress` event with `type:"storyboard"` (the tool result itself only returns to the LLM). `POST /ai/storyboard` (`aiStoryboard` handler) = the direct button path, same `GenerateImagePrompts()` service method, no tool loop.
  - Output JSON: `character_sheet` (verbatim appearance line repeated in EVERY positive prompt — the face-consistency trick) + `shots[]` (`id/title/positive/negative`). Negative = quality baseline + shot-specific.
  - **Pony Realism V2.3 ULTRA format (2026-11-04)**: prompts target Brix's stack (ponyXL/SDXL, Euler a, 35 steps, CFG 6, Age Slider + Breast Size Slider LoRAs). `ponyStyleBlock()` = shared format rules: `score_9, score_8_up, score_7_up` prefix, danbooru tags (lowercase/underscores), `female/male` NOT `woman/man`, `(tag:1.5)` weights, camera/style tags (85mm_lens, film_grain_cinematic…), negative baseline starts `score_1, score_2, score_3`. Used by BOTH storyboard and character-sheet prompts.
  - **Identity lock — `POST /ai/storyboard/character-sheet`** (`GenerateCharacterSheet(name, description)`): dedicated generator for a STABLE Pony-format identity line (face/hair/eyes/build/signature outfit ONLY — never pose/setting/lighting, which break identity lock). UI: "Identity lock" row inside every storyboard card (name input + Generate sheet button) in both CompanionMiniChat and BannerlordPanel; stored per-message/per-entry as `characterSheet`.
  - Both generators call `callModelEffort(..., "none")` + retry ×2 (reasoning tokens ate the budget → empty/truncated JSON, ~2/3 failure rate — see Hard-Won Lessons).
  - **Detail upgrade (2026-11-04)**: system prompt now has explicit DETAIL REQUIREMENTS — every positive prompt must include quality prefix, verbatim character sheets, shot type/lens/angle, named setting props/materials, exact pose/limb positioning, facial detail, concrete action verbs, lighting source/direction/quality, color palette/mood, style tags → target 45-90 tags; negatives need ≥6 shot-specific undesired elements; 8-14 shots. FULL-PROMPT RULE: every positive prompt complete & paste-ready on its own (never "same as above"/truncated). `max_tokens` raised 4000 → 12000 (long prompts overflowed the old budget → truncated JSON). Tool note now instructs the companion to post the FULL positive + negative prompt verbatim for EVERY shot (UI cards already render full text — no CSS truncation on `.sb-prompt-text`).
  - UI (`CompanionMiniChat.vue`): 🎬 **Storyboard** button under every completed response + a 🎬 Storyboard quick chip (storyboards the latest response); shot cards render with per-prompt copy buttons (positive/negative separate — ComfyUI wants them in separate boxes) + copy-all. Storyboards are NOT persisted (regenerate after reload). `onStoryboard` hook in `useChatStreaming.js` intercepts the storyboard progress event. BannerlordPanel: same cards per conversation-history entry (index-keyed, reset on close). Shared styles: `src/styles/components/storyboard.css`.
  - **Superseded**: the hardcoded post-stream `ReviewRPDraft` pass + `review_started`/`review_done` SSE events + ✦/reviewing UI (removed — review now happens mid-loop before the final text streams).
- **Thread scene list (2026-11-04)**: AI breakdown of scenes found in a scraped Simpcity thread — `ai_companion_tools_scenes.go`:
  - `list_thread_scenes(thread_id)` tool → reads `scraped_posts` (post_number/author/plain_text, capped at 400 newest posts, 1200 chars each), master model returns `{"scenes":[{id,title,description,posts[]}]}`. Result pushed via `tool_progress` with `type:"thread_scenes"` (unknown types fall through to `onToolProgress` safely). `POST /ai/thread-scenes` (`aiThreadScenes` handler) = direct button path, same `GenerateThreadScenes()` method.
  - Hardened like the storyboard path: `callModelEffort(..., "none")` + retry ×2 (empty output AND unparseable JSON).
  - UI: 📋 **AI Scene List** button in the thread page header (`ScraperThreadPage.vue`) → modal with numbered scene cards (title, description, post numbers) + Copy List + Regenerate. Not persisted (regenerate after reload).
- **Simpcity thread page — hide images + auto-remove dead links (2026-11-04)**:
  - **Hide images**: "Hide Images" toggle in the filters bar (persisted `thread_hide_images` in localStorage). Hides the attachment gallery AND inline `<img>` in post HTML (`.hide-inline-images` class → `:deep(img){display:none}`) via the `hideImages` prop on `ThreadPostCard.vue`.
  - **Dead links auto-removed**: `ThreadPostCard` filters `visibleLinks` = links where `status !== 'dead' && 'expired'` — dead/expired links vanish from the display automatically (DB untouched; health badges in the post header still count ALL links). Posts whose links are ALL dead/expired were already hidden by `filteredPosts`.
  - **Auto-verify on open**: thread page fires `POST /scraper/threads/:id/verify-links?stale_days=7` on mount. `VerifyThreadLinks(threadID, staleDays)` (signature changed — scheduler passes `0` = verify all) only checks links never checked or checked >N days ago; handler skips starting a task entirely when nothing is stale (no activity-log spam). WS `link_verification_complete` reloads statuses → hidden links update live.
- **Context window usage pill**: mini-chat header shows 🧠 tokens after each turn. Backend stream loop now emits `request_prompt_tokens` (THIS request's prompt size — the old `prompt_tokens` is cumulative across tool-loop iterations and misreports context usage).
- **Focus chips — strengthened (v2)**: the FOCUS line went from a soft "weave in where it fits" to a HARD directive — every draft MUST include each active chip at least once, adapting HOW not WHETHER (only a genuinely impossible scene skips one). First version was prompt-compliance-soft and chips were being ignored.
- **Focus chips**: multi-select row under Add-ons (`Tits, High Heels, Eyes, Legs, Lips` defaults + custom `＋` adder, persisted `rp_focus_chips`/`rp_focus_active`). Active chips ride the stream request (`focus: []`) → FOCUS line in context (weave 1-3 touches WHERE THE SCENE FITS, interpretation examples) + the review pass re-checks them.
- **Min length**: `MIN_RESPONSE_LENGTH=1600` — generated drafts (autoreact + plain-chat drafting + improve) aim 1800 / floor 1600 / cap 2048; **OOC messages excluded** (natural length, target-only) — they're 1-2 sentences by nature. Revived from Emil's original ask after drafts kept stalling at a uniform short length.
- **POV standing line**: every context block (all add-ons + plain chat) now states — writes ONLY for Emil, never AS an NPC, never NPC dialogue FOR THE GAME (prediction of NPC behavior is fine). Enforced again in the review prompt.
- One-click generation survives as the ✍️ **Write reply** quick chip (sends through plain chat).

## Visual Frame-Scan Tag Suggestions (2026-12-21, category fix 2026-12-25)

Vision analysis of 3 sampled frames per video → tag suggestions in a review queue.
Nothing is ever auto-applied. Full implementation notes live in repo memory
(`/memories/repo/architecture.md`); the load-bearing points:

- **Model is `mistralai/mistral-small-3.2-24b-instruct`** — benchmarked against 14
  candidates on real explicit frames. Qwen is rejected by Alibaba's content filter
  (~60% fail), Gemini 403s, GPT-4o-mini refuses to describe. Do not change without
  re-running that benchmark.
- **Tag category is part of a tag's identity.** The library has the same tag name in
  multiple content types (`Amateur` zoo+regular, `BBC` 3d+regular, `Dog` zoo+3d,
  `High Heels` all three). Matching is therefore **strict same-category**: a regular
  video only ever gets regular tags. `Blowjob` exists only as a zoo tag, so it is
  dropped for regular videos and reported in `Skipped` as `Blowjob (no regular tag)`.
  A name-only lookup was ambiguous and could apply a 3d tag to a regular video.
- **Never invent taxonomy.** `lookupTagID(name, category)` never creates a tag; if a
  suggestion references a deleted tag, approval fails loudly.
- **Review is per-tag, not per-card.** A full scan yields tens of thousands of rows;
  `POST /visual-tags/review-by-tag` takes `{tag_name, content_type, approve,
  min_confidence}` and settles a whole tag in one transaction.
- **`flexStrings`** accepts array OR bare string — mistral returns `"footwear":
  "barefoot"` for one frame but `["none_visible"]` for three, and a plain `[]string`
  would fail the entire response.
- **ffmpeg needs `-pix_fmt yuvj420p`** or the mjpeg encoder writes 0 bytes.
- Cost measured at **$0.00009/video** (3 frames @ 512px) — a 20k library pass ≈ $1.90.

## Abandoned / Superseded Approaches (don't revisit)
- Background task queue — superseded by SSE streaming + progress callbacks
- `run_analysis_in_background` — superseded by proactive insights system
- WebSocket streaming for chat — SSE streaming used instead (WS hub exists for other features)
- Vision tag matching by name only — superseded by strict same-content-type matching
  (see above); a name-only lookup silently crossed taxonomies
- Auto-react on file change (`autoReactKey` watcher) — acted on EVERY file change; superseded by the manual "NPC Responded!" button
- Companion modes as mutually-exclusive forced framing — superseded by add-ons with normal chat as default
- Min-length input + Dynamic toggle in the mini-chat — dynamic is now the only mode
- "Write" as an add-on — writing in-game responses is the default plain-chat behavior (Emil: shouldn't need a toggle)
- Mini-chat sharing the `useChatHistory` singleton with the main chat — superseded by its own `rpHistory` + `scope='rp'` persistence

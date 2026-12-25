# Browser Extension (Firefox Bridge)

Lets the AI Companion see and work with Emil's **real Firefox**: current page,
open tabs, downloads, history, bookmarks — plus actions (navigate, click, type,
scroll). The user keeps his normal Firefox: real logins, bookmarks, extensions.
The extension only ever talks to the local backend (`localhost:3001`).

## Architecture

```
Firefox (MV3 extension)                     Go backend                      Vue frontend
extension/background.js  --WebSocket-->  services/browser_bridge.go
extension/content.js     <---commands---     |  request/reply (correlation ids)
        |                                   |  caches: tab state, frame, bookmarks
        |                                   |  broadcasts browser_state -> websocket hub
        |                                   +--> ai_companion_tools_browser.go (10 tools)
        |                                   +--> api/browser_ws_handler.go (/api/v1/browser/*)
        |                                                        |
        |                                                        +--> useBrowserView.js -> AIPage "Browser" tab
        |                                                              (live screenshot every 3.5s while open)
```

Files:

| File | Role |
|---|---|
| `extension/manifest.json` | MV3, permissions, gecko id, data-collection declaration |
| `extension/background.js` | WebSocket bridge, tab tracking, command executor, alarms keep-alive |
| `extension/content.js` | DOM snapshots with CSS selectors + click/type/scroll |
| `api/internal/services/browser_bridge.go` | Conn manager, pending-request replay, state/frame/bookmark cache |
| `api/internal/services/ai_companion_tools_browser.go` | The 10 `browser_*` tools |
| `api/internal/api/browser_ws_handler.go` | `/browser/ws`, `/browser/status`, `/browser/screenshot` (GET cached, POST fresh) |
| `src/composables/ai/useBrowserView.js` | Frontend live view state |
| `src/views/AIPage.vue` | Browser tab (7th tab) |

## Message protocol

Extension → backend (JSON envelopes):

- `{"type":"hello","data":{version,ua}}` — sent on connect + every keepalive alarm
- `{"type":"tab_state","data":{tabs:[BrowserTabInfo],active}}` — debounced 300ms on every tab change
- `{"type":"bookmarks","data":[BrowserBookmark]}` — pushed ≤1s after any bookmark change
- `{"type":"result","id":"brN","ok":true,"data":...}` / `{"ok":false,"error":"..."}` — reply to a command

Backend → extension:

- `{"type":"command","id":"brN","action":"...","args":{...}}`

Pending commands younger than 20s are **replayed on reconnect** — an MV3
background-suspension blip cannot eat an in-flight AI action. Commands time out
at 8–12s with a retry-friendly error.

## Tools (all `browser_*`, registered via `registerBrowserTools()`)

| Tool | Kind | Notes |
|---|---|---|
| `browser_status` | read | connected? active tab, open tabs, last error |
| `browser_read` | read | DOM snapshot (≤600 elements, selectors) + body text; also captures screenshot for the Browser panel |
| `browser_downloads` | read | Firefox `downloads.search`, newest first |
| `browser_history` | read | history search, days/limit |
| `browser_bookmarks` | read | local cache (3000 newest), auto-fills via `bookmarks_get` |
| `browser_navigate` | action | URL, bare domain → https, phrase → DuckDuckGo search |
| `browser_history_nav` | action | back / forward / reload |
| `browser_click` | action | CSS selector from a fresh `browser_read` |
| `browser_type` | action | native value setter (React/Vue safe), `submit` uses `form.requestSubmit()` |
| `browser_scroll` | action | page-level: down/up/top/bottom |

**Safety**: `supervisorProposalTools` is an allowlist — browser tools are
therefore never auto-proposed by the Companion Supervisor. Tool descriptions
instruct: act only on what Brix asked for, never confirm purchases/deletions/
account changes unless explicitly told, `submit=true` only when asked.

## Browser tab (frontend)

- Status badge (extension connected/offline), manual Refresh, live capture every 3.5s while the tab is open
- Screenshot from `POST /api/v1/browser/screenshot` (fresh capture) — `GET` serves the cached frame
- Side panel: active page title/URL + open tab list
- `browser_state` arrives over the existing `/api/v1/ws` hub (case added in `websocket.js`)

## Gotchas (learned the hard way)

- **Override the default CSP or `ws://` gets force-upgraded to `wss://`.**
  Firefox MV3's default CSP is `script-src 'self'; upgrade-insecure-requests;`
  — the latter silently rewrites `ws://127.0.0.1:3001/...` to `wss://...`, our
  plain-HTTP backend refuses TLS, and the socket dies with **close code 1015**
  plus console noise `Content-Security-Policy: Upgrading insecure request`.
  Fix (MDN-documented opt-out): `"content_security_policy":
  {"extension_pages": "script-src 'self'"}` — a policy that excludes
  `upgrade-insecure-requests`. Data still only travels to loopback.
- **Use `127.0.0.1`, NEVER `localhost`, in the bridge URL.** The API binds
  `127.0.0.1:3001` (IPv4 loopback only); `localhost` resolves to `::1` first,
  so WS attempts hit v6 → connection refused → *zero server-side logs* and a
  permanently `connected:false` status. Browsers/axios keep working (they race
  both families), which makes the bug look extension-specific. Symptom signature:
  `/browser/status` fine, but no `GET /browser/ws` line ever appears in logs.
- **Firefox MV3 background is an event page**, not a service worker: use
  `"background": {"scripts": [...]}`. It suspends → `browser.alarms` (0.5min)
  reconnects; backend replays recent pending commands on reconnect.
- **`downloads.query` does not exist in Firefox** — use `downloads.search`.
  web-ext lint catches this.
- **MV3 requires** `browser_specific_settings.gecko.id` and
  `data_collection_permissions` (since Nov 2025). Data to localhost still
  leaves the browser → declare honestly: browsingActivity, websiteContent,
  websiteActivity, bookmarksInfo, searchTerms. `strict_min_version` 140 +
  `gecko_android` 142 (Mozilla's recommended combo, lint-clean).
- **`captureVisibleTab`** only captures the *active* tab of a window and fails
  on privileged pages (`about:*`, `moz-extension:`) — errors surface as friendly
  tool messages, last good frame is kept.
- **Multi-monitor/multi-window**: `tabs.query({active:true})` matches every
  normal window (first hit may be on another monitor) — always anchor to
  `windows.getLastFocused({populate:true, windowTypes:["normal"]})` for both
  capture target and the reported `active` tab.
- **Selectors go stale after navigation** — tool descriptions force
  `browser_read` before acting.
- **Content script injection fallback**: pages loaded before install get
  `browser.scripting.executeScript` on first command.
- **web-ext lint = the verification gate** (0 errors / 0 warnings), same spirit
  as `go build` + `npm run build`.

## Testing (dev)

1. Backend + frontend running (or services up).
2. `about:debugging` → This Firefox → Load Temporary Add-on → pick `extension/manifest.json`.
3. Console of background shows nothing fatal; `GET :3001/api/v1/browser/status` shows `connected:true`.
4. AI → Browser tab shows live screenshots; ask the Companion "what page am I on?".

## Release / signing (AMO unlisted)

Temporary add-ons vanish when Firefox closes. Signing makes the install permanent.

### One-time setup

1. Open <https://addons.mozilla.org/developers/addon/api/key/> and sign in with
   your Mozilla account.
2. Click **Generate new credentials**. You get a **JWT issuer** and **JWT secret**.
3. Put them in the environment (never in a file):

```powershell
$env:WEB_EXT_API_KEY    = "user:12345678:123"
$env:WEB_EXT_API_SECRET = "your-secret-here"
```

### Sign

```powershell
cd extension
.\sign-extension.ps1
```

The script lints, builds, signs, and reports the `.xpi` path + SHA256. It fails
fast with instructions if credentials are missing.

Manual equivalent:

```powershell
npx web-ext sign --config .web-ext-config.cjs
```

### Install the signed .xpi

1. Firefox → `about:addons`
2. Gear icon (top right) → **Install Add-on From File...**
3. Pick `extension/web-ext-artifacts/*.xpi`

It now survives Firefox restarts.

### Re-signing after a change

AMO rejects a version that already exists. Bump `version` in `manifest.json`
first (e.g. `1.0.0` → `1.0.1`), then re-run the script.

### Notes

- `channel: "unlisted"` = self-distributed, no public AMO listing, no full review
  queue. Correct for a personal bridge extension.
- `web-ext lint` must be clean (0 errors / 0 warnings) before signing — same gate
  as `go build` and `npm run build`.
- **Packaging**: `web-ext` has no `include` option and rejects `ignoreFiles` inside
  the config's `build` block. Pass it as a CLI flag instead:
  `--ignore-files "sign-extension.ps1" ".web-ext-config.cjs"`. Without it, dev
  tooling ships inside the xpi. The script already does this.
- **Clock skew is the #1 signing failure.** AMO rejects JWTs whose `iat` is more
  than ~60s off, reporting `Unauthorized / JWT iat is invalid` — which reads like a
  bad API key. The script checks drift against Google's HTTP `Date` header before
  uploading and prints the exact `w32tm` fix commands if it's off.
- `*.xpi`, `web-ext-artifacts/`, and `.amo-upload-uuid` are gitignored. Never commit
  signed artifacts or credentials.
- Override the backend URL if needed:
  `browser.storage.local.set({ bridgeUrl: "ws://host:port/api/v1/browser/ws" })`.

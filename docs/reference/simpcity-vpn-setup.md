# Simpcity Scraper — VPN / Proxy Setup

## Status: WORKING (verified 2026-12-25)

```
Fetching thread information...          ← browser bridge fetch
Scraping page 1 → Found 20 posts on page 1/5
Scraping page 2 → Found 20 posts on page 2/5
Scraping page 3 → Found 20 posts on page 3/5
Scraping page 4 → Found 20 posts on page 4/5
Scraping page 5
[completed] Successfully scraped thread
```

`last_scraped_at` updated, 90 posts stored. The scraper reads simpcity.cr through
your Firefox browser.

## TL;DR

**The scraper fetches pages through your Firefox browser.** A plain HTTP client
cannot reach simpcity.cr — DDoS-Guard fingerprints far beyond TLS. The browser
can, so the scraper asks the extension to do the fetch.

**Requirements:**
1. ProtonVPN **desktop app** connected (system-wide tunnel)
2. Firefox open with the VideoStorageAI extension loaded
3. Logged into simpcity.cr in that Firefox

---

## Why a plain HTTP client cannot work

Measured on 2026-12-25, ProtonVPN connected (IP `212.102.51.50`), logged-in session:

| Attempt | Result |
|---|---|
| Plain Go client, no cookies | **403** (902-byte DDoS-Guard page) |
| Plain Go client + real `__ddg8_`/`__ddg9_`/`__ddg10_` cookies | **403** |
| `utls` Chrome 120 TLS fingerprint | **403** |
| `utls` Firefox 120 TLS fingerprint | **403** |
| **Real browser, same IP, same cookies** | **200, 183 KB, full thread list** |

The server negotiates **ALPN `h2`**; a raw HTTP/1.1 request over that connection
is silently ignored (0 bytes). DDoS-Guard fingerprints beyond TLS — likely HTTP/2
frame ordering and header casing — which `utls` alone does not replicate.

**Conclusion: the browser is the only reliable transport.**

### Dead domains (do not use)

| Domain | Status |
|---|---|
| `simpcity.cr` | Only live domain |
| `simpcity.su` | DNS does not resolve |
| `simpcity.is` | Invalid certificate |
| `simpcity.pw` | Wrong certificate |
| `simpcity.cc` | Parked — redirects to a crypto casino |

---

## How the browser fetch works

```
ScraperService.fetchPageHTML(url)
  ├─ 1. Bridge connected?  → extension fetch_html (target-origin tab, real cookies)
  └─ 2. Otherwise          → plain HTTP (works for unprotected sites)
```

- `extension/background.js` → `fetch_html` action. **Finds or creates a tab on the
  target origin** (`findTabForOrigin` → `tabs.create` + `waitForTabReady`), because a
  content script on a different origin is blocked by CORS. Closes the tab it created.
- `extension/content.js` → `doFetchHtml()` runs `fetch(url, {credentials:'include'})`
  in page context, so the request carries the real session and browser fingerprint.
- `api/internal/services/scraper_fetch.go` → `fetchPageHTML()` picks the transport.

If the bridge is connected but the fetch fails, the error is surfaced rather than
silently retried over plain HTTP (which would just produce a confusing 403).

---

## Setup

1. **Connect the VPN.** ProtonVPN **desktop app** (the Firefox extension only
   tunnels Firefox, not the API service).

```powershell
# Should show a Proton adapter with Status = Up
Get-NetAdapter | Where-Object { $_.InterfaceDescription -match 'Proton' } | Select Name, Status

# Should show a DIFFERENT IP than your real one
Invoke-RestMethod "https://api.ipify.org?format=json"
```

2. **Load the extension** in Firefox:

`about:debugging#/runtime/this-firefox` → **Load Temporary Add-on…** →
pick `extension/manifest.json`

It appears as **"VideoStorageAI Companion Bridge"**. Verify:

```powershell
Invoke-RestMethod "http://127.0.0.1:3001/api/v1/browser/status"
# → "connected": true
```

⚠️ **Temporary add-ons vanish when Firefox closes.** Reload after every restart.
For a permanent install the zip must be signed via AMO (unlisted) — see
`docs/reference/browser-extension.md`.

3. **Log into simpcity.cr** in that Firefox.

4. Scrape. The log shows which transport was used:

```
[Scraper] fetched https://simpcity.cr/threads/... via browser bridge (status 200, 183134 bytes)
```

---

## Optional: pin only the scraper to a proxy

If you want the rest of the app on your normal connection, set
`SCRAPER_PROXY_URL`. Only the plain-HTTP fallback uses it.

```ini
SCRAPER_PROXY_URL=socks5://127.0.0.1:1080
SCRAPER_PROXY_URL=http://user:pass@host:8080
```

Supported: `http://`, `https://`, `socks5://`, `socks5h://`

---

## Reading cookies (if you still need them)

Firefox's cookie viewer is a table widget that blocks text selection, so
Ctrl+A / copy does not work there. Use DevTools instead:

1. `F12` → **Network** tab → reload the page.
2. Click the top request (the page itself).
3. **Request Headers** → find `Cookie:` → right-click → **Copy value**.

Note: `xf_session` and `xf_user` are **HttpOnly**, so `document.cookie` will not
show them — DevTools is the only way to read them.

---

## Diagnosing "auth is wrong"

| Message | Meaning |
|---|---|
| `blocked by DDoS-Guard (HTTP 403)` | No browser bridge — load the extension in Firefox |
| `origin returned HTTP 504` | IP block — connect the desktop VPN |
| `NetworkError when attempting to fetch resource` | CORS — the fetch ran on the wrong origin (fixed: `fetch_html` now uses a target-origin tab) |
| `Cookie saved but appears to be invalid` | The site was reached and rejected the session — the cookie really is bad/expired |

Before this change, all of these reported "invalid cookie", which sent us chasing
the wrong problem for days.

---

## LAN access while on VPN

ProtonVPN's "Allow LAN connections" is a **PRO feature**. On the free tier, LAN
access is blocked while connected. Workarounds:

- Disconnect the VPN when you need LAN access (scraping pauses)
- Use a second machine for LAN services
- Upgrade to ProtonVPN Plus if you need both simultaneously



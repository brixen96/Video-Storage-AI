package services

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

// scraper_fetch.go — page fetching with a browser-bridge fallback.
//
// WHY THIS EXISTS
//
// simpcity.cr sits behind DDoS-Guard, which fingerprints far beyond TLS. Verified
// on 2026-12-25 with ProtonVPN connected and a logged-in session:
//
//	plain Go client, no cookies          → 403 (902-byte DDoS-Guard page)
//	plain Go client + real __ddg cookies → 403
//	utls Chrome 120 TLS fingerprint      → 403
//	utls Firefox 120 TLS fingerprint     → 403
//	real browser, same IP, same cookies  → 200, 183KB, full thread list
//
// So the ONLY reliable way to read the site is to ask the browser to do it. The
// Firefox extension already has a bridge (browser_bridge.go); this file adds a
// fetch path that goes through it and falls back to plain HTTP when the bridge
// is unavailable (other sites, or Firefox not running).

// bridgeFetchTimeout bounds a single browser fetch. Generous because the page
// has to load through a real browser, including any challenge round-trip.
const bridgeFetchTimeout = 90 * time.Second

// bridgeFetchResult is what the extension's fetch_html action returns.
type bridgeFetchResult struct {
	OK       bool   `json:"ok"`
	Status   int    `json:"status"`
	FinalURL string `json:"final_url"`
	HTML     string `json:"html"`
	Length   int    `json:"length"`
}

// fetchPageHTML retrieves a page's HTML, preferring the browser bridge.
//
// Order of preference:
//  1. Browser bridge (passes DDoS-Guard, carries the real session)
//  2. Plain HTTP client (works for sites without bot protection)
//
// Returns the HTML, the final URL after redirects, and the HTTP status.
func (s *ScraperService) fetchPageHTML(rawURL string) (string, string, int, error) {
	// Try the browser first — it is the only path that works for simpcity.cr.
	if html, finalURL, status, err := s.fetchViaBridge(rawURL); err == nil {
		return html, finalURL, status, nil
	} else if !isBridgeUnavailable(err) {
		// The bridge was connected but the fetch itself failed (timeout, bad
		// status). Surface that rather than silently retrying over plain HTTP,
		// which would just produce a confusing 403.
		return "", "", 0, err
	} else {
		log.Printf("[Scraper] browser bridge unavailable (%v) — falling back to direct HTTP", err)
	}

	return s.fetchViaHTTP(rawURL)
}

// fetchViaBridge asks the Firefox extension to fetch the URL in page context.
func (s *ScraperService) fetchViaBridge(rawURL string) (string, string, int, error) {
	bridge := GetBrowserBridge()
	if !bridge.Status().Connected {
		return "", "", 0, errBridgeNotConnected
	}

	raw, err := bridge.Request("fetch_html", map[string]interface{}{
		"url":        rawURL,
		"timeout_ms": int(bridgeFetchTimeout / time.Millisecond),
	}, bridgeFetchTimeout)
	if err != nil {
		return "", "", 0, fmt.Errorf("browser fetch failed: %w", err)
	}

	var res bridgeFetchResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", "", 0, fmt.Errorf("browser fetch returned unparseable result: %w", err)
	}
	if !res.OK {
		return "", "", 0, fmt.Errorf("browser fetch reported failure")
	}
	if res.Status >= 400 {
		return "", "", res.Status, fmt.Errorf("browser fetch got HTTP %d for %s", res.Status, rawURL)
	}
	if strings.TrimSpace(res.HTML) == "" {
		return "", "", res.Status, fmt.Errorf("browser fetch returned an empty body for %s", rawURL)
	}

	finalURL := res.FinalURL
	if finalURL == "" {
		finalURL = rawURL
	}
	log.Printf("[Scraper] fetched %s via browser bridge (status %d, %d bytes)", rawURL, res.Status, len(res.HTML))
	return res.HTML, finalURL, res.Status, nil
}

// errBridgeNotConnected signals "no browser available" so the caller can fall
// back to plain HTTP instead of failing outright.
var errBridgeNotConnected = fmt.Errorf("browser bridge not connected")

// isBridgeUnavailable reports whether the error means "no browser to use"
// (fall back) rather than "the browser tried and failed" (surface it).
func isBridgeUnavailable(err error) bool {
	if err == nil {
		return false
	}
	if err == errBridgeNotConnected {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "extension not connected") ||
		strings.Contains(msg, "not connected")
}

// fetchViaHTTP is the original direct-HTTP path, kept for sites that do not
// fingerprint clients.
func (s *ScraperService) fetchViaHTTP(rawURL string) (string, string, int, error) {
	req, err := http.NewRequest("GET", rawURL, nil)
	if err != nil {
		return "", "", 0, fmt.Errorf("failed to create request: %w", err)
	}
	if s.sessionCookie != "" {
		req.Header.Set("Cookie", s.sessionCookie)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.5")
	req.Header.Set("Accept-Encoding", "identity")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", "", 0, fmt.Errorf("failed to fetch page: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", "", resp.StatusCode, fmt.Errorf("failed to read response: %w", err)
	}

	finalURL := rawURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}

	if resp.StatusCode == http.StatusForbidden {
		return "", finalURL, resp.StatusCode, fmt.Errorf(
			"blocked by DDoS-Guard (HTTP 403) — the server cannot reach this site directly. " +
				"Open Firefox with the VideoStorageAI extension connected so the scraper can fetch through the browser")
	}
	if resp.StatusCode >= 400 {
		return "", finalURL, resp.StatusCode, fmt.Errorf("HTTP %d fetching %s", resp.StatusCode, rawURL)
	}

	return string(body), finalURL, resp.StatusCode, nil
}

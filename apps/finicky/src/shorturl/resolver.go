package shorturl

import (
	"embed"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

//go:embed shortener_domains.json
var shortenerDomainsFS embed.FS

// Common URL shortener domains
var (
	shortenerDomains []string
	shortenerSet     map[string]struct{}
)

func init() {
	// Load shortener domains from embedded JSON file
	data, err := shortenerDomainsFS.ReadFile("shortener_domains.json")
	if err != nil {
		slog.Error("Failed to read shortener domains file", "error", err)
		shortenerDomains = []string{}
		shortenerSet = map[string]struct{}{}
		return
	}

	if err := json.Unmarshal(data, &shortenerDomains); err != nil {
		slog.Error("Failed to parse shortener domains JSON", "error", err)
		shortenerDomains = []string{}
		shortenerSet = map[string]struct{}{}
		return
	}

	shortenerSet = make(map[string]struct{}, len(shortenerDomains))
	for _, d := range shortenerDomains {
		shortenerSet[strings.ToLower(d)] = struct{}{}
	}
}

// extractHost returns the lowercase hostname[:port] from a URL string without
// allocating a full net/url.URL struct on the non-shortener fast path.
func extractHost(rawURL string) string {
	idx := strings.Index(rawURL, "://")
	if idx < 0 {
		return ""
	}
	rest := rawURL[idx+3:]
	if slash := strings.IndexAny(rest, "/?#"); slash >= 0 {
		rest = rest[:slash]
	}
	if at := strings.LastIndexByte(rest, '@'); at >= 0 {
		rest = rest[at+1:]
	}
	if colon := strings.LastIndexByte(rest, ':'); colon >= 0 && !strings.Contains(rest[colon:], "]") {
		rest = rest[:colon]
	}
	return strings.ToLower(rest)
}

func isShortenerHost(host string) bool {
	if host == "" {
		return false
	}
	if _, ok := shortenerSet[host]; ok {
		return true
	}
	for {
		dot := strings.IndexByte(host, '.')
		if dot < 0 || dot+1 >= len(host) {
			return false
		}
		host = host[dot+1:]
		if _, ok := shortenerSet[host]; ok {
			return true
		}
	}
}

// ResolveURL resolves a potentially shortened URL to its final destination by following HTTP redirects, so
// the matcher can match the final URL instead of the short URL.
func ResolveURL(originalURL string) (string, error) {
	host := extractHost(originalURL)
	if host == "" {
		return originalURL, nil
	}

	if !isShortenerHost(host) {
		return originalURL, nil
	}

	slog.Debug("URL host looks like a short URL", "host", host)

	var lastUrl string

	// Helper to get the best available URL
	getReturnUrl := func() string {
		if lastUrl != "" && lastUrl != originalURL {
			slog.Debug("Falling back to last known URL from redirects", "url", lastUrl)
			return lastUrl
		}
		return originalURL
	}

	// Create a client with a timeout
	client := &http.Client{
		Timeout: 750 * time.Millisecond,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			lastUrl = req.URL.String()
			slog.Debug("Redirected to", "url", lastUrl)
			// Allow up to 3 redirects
			if len(via) >= 3 {
				return fmt.Errorf("stopped after 3 redirects")
			}
			return nil
		},
	}

	// Make a HEAD request first to follow redirects without downloading content
	req, err := http.NewRequest("HEAD", originalURL, nil)
	if err != nil {
		return originalURL, fmt.Errorf("failed to create request: %v", err)
	}
	req.Header.Set("User-Agent", "Finicky/4.0")

	resp, err := client.Do(req)

	if err != nil {
		slog.Debug("Failed to make HEAD request", "url", originalURL, "error", err)
	}

	if resp != nil {
		// If we got a successful response, return the final URL
		if resp.StatusCode == http.StatusOK {
			slog.Debug("Got a successful response", "url", resp.Request.URL.String())
			return resp.Request.URL.String(), nil
		}

		if resp.Body != nil {
			resp.Body.Close()
		}
	}

	// If HEAD request failed, try GET as fallback
	req, err = http.NewRequest("GET", originalURL, nil)
	if err != nil {
		return getReturnUrl(), fmt.Errorf("failed to create GET request: %v", err)
	}
	req.Header.Set("User-Agent", "Finicky/4.0")

	resp, err = client.Do(req)

	if err != nil {
		return getReturnUrl(), fmt.Errorf("failed to make GET request: %v", err)
	}

	if resp != nil {
		if resp.StatusCode == http.StatusOK {
			slog.Debug("Got a successful response", "url", resp.Request.URL.String())
			return resp.Request.URL.String(), nil
		}

		if resp.Body != nil {
			resp.Body.Close()
		}
	}

	// If both HEAD and GET failed, return original URL
	return getReturnUrl(), fmt.Errorf("failed to resolve URL: no response received")
}

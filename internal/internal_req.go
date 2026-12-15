package internal

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/teacat/chaturbate-dvr/server"
)

// Req represents an HTTP client with customized settings.
type Req struct {
	client *http.Client
}

// NewReq creates a new HTTP client with specific transport configurations.
func NewReq() *Req {
	return &Req{
		client: &http.Client{
			Transport: newStreamTransport(),
		},
	}
}

type streamTransport struct {
	standard, media *http.Transport
	h3              *mediaHTTP3

	// uTLS transports are created lazily so the web UI toggle applies to
	// clients that already exist (channels create one client per monitor).
	utlsOnce                sync.Once
	utlsStandard, utlsMedia *http.Transport
}

func newStreamTransport() *streamTransport {
	// Some mmcdn edges have rejected TLS 1.3 or HTTP/2 requests.
	// Use the compatible handshake on the first request (LL-HLS tokens can
	// be single-use), without changing negotiation for the room API.
	media := http.DefaultTransport.(*http.Transport).Clone()
	media.TLSClientConfig = &tls.Config{MaxVersion: tls.VersionTLS12}
	media.ForceAttemptHTTP2 = false
	return &streamTransport{standard: CreateTransport(), media: media, h3: sharedMediaHTTP3}
}

// active returns the transport set selected by the current configuration.
func (t *streamTransport) active() *streamTransport {
	if !useUTLS() {
		return t
	}
	t.utlsOnce.Do(func() {
		t.utlsStandard = newUTLSTransport(0, nil)
		t.utlsMedia = newUTLSTransport(tls.VersionTLS12, nil)
	})
	return &streamTransport{standard: t.utlsStandard, media: t.utlsMedia}
}

func (t *streamTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	active := t.active()
	if isMediaHost(req.URL.Hostname()) {
		req = stripMediaCookie(req)
		if pool := t.mediaHTTP3Pool(); pool != nil && req.URL.Scheme == "https" && req.Method == http.MethodGet && req.Body == nil {
			return pool.roundTrip(req, active.media)
		}
		return active.media.RoundTrip(req)
	}
	return active.standard.RoundTrip(req)
}

func isMediaHost(host string) bool {
	return strings.HasSuffix(strings.ToLower(host), ".live.mmcdn.com")
}

// stripMediaCookie removes the room cookie before a request goes to the media
// CDN so session cookies do not leak to mmcdn. X-Requested-With is kept: mmcdn
// returns 403 for browser User-Agents when that header is missing.
func stripMediaCookie(req *http.Request) *http.Request {
	if req.Header.Get("Cookie") == "" {
		return req
	}
	clone := req.Clone(req.Context())
	clone.Header.Del("Cookie")
	return clone
}

// CreateTransport initializes a custom HTTP transport.
func CreateTransport() *http.Transport {
	// The DefaultTransport allows user changes the proxy settings via environment variables
	// such as HTTP_PROXY, HTTPS_PROXY.
	defaultTransport := http.DefaultTransport.(*http.Transport)
	return defaultTransport.Clone()
}

// Get sends an HTTP GET request and returns the response as a string.
func (h *Req) Get(ctx context.Context, url string) (string, error) {
	resp, err := h.GetBytes(ctx, url)
	if err != nil {
		return "", fmt.Errorf("get bytes: %w", err)
	}
	return string(resp), nil
}

// GetBytes sends an HTTP GET request and returns the response as a byte slice.
func (h *Req) GetBytes(ctx context.Context, url string) ([]byte, error) {
	req, cancel, err := CreateRequest(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("new request: %w", err)
	}
	defer cancel()

	resp, err := h.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("client do: %w", err)
	}
	defer resp.Body.Close()

	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	// Check for Cloudflare protection
	if strings.Contains(string(b), "<title>Just a moment...</title>") {
		return nil, ErrCloudflareBlocked
	}
	// Check for Age Verification
	if strings.Contains(string(b), "Verify your age") {
		return nil, ErrAgeVerification
	}

	// CDN error pages are not media. Reject them so segment downloads retry
	// without appending the response body or advancing the playlist sequence.
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		if resp.StatusCode == http.StatusForbidden && isMediaHost(resp.Request.URL.Hostname()) {
			// Signed playlist URLs and arbitrary error bodies can contain secrets.
			details := resp.Request.URL.Hostname()
			if resp.Proto != "" {
				details += ", " + resp.Proto
			}
			if resp.TLS != nil {
				details += ", " + tls.VersionName(resp.TLS.Version)
			} else if useUTLS() {
				details += ", uTLS"
			}
			if reason, ok := resp.Request.Context().Value(h3SkipKey{}).(string); ok {
				details += ", HTTP/3 skipped: " + reason
			} else if resp.ProtoMajor != 3 {
				if cfg := server.ConfigSnapshot(); cfg == nil || !cfg.HTTP3 {
					details += ", HTTP/3 off"
				} else if proxyConfigured() {
					details += ", HTTP/3 disabled by proxy"
				}
			}
			if strings.TrimSpace(string(b)) == "w3: Forbidden" {
				details += ", w3: Forbidden"
			}
			return nil, fmt.Errorf("unexpected HTTP status: 403 Forbidden (%s)", details)
		}
		return nil, fmt.Errorf("unexpected HTTP status: %s", resp.Status)
	}

	return b, nil
}

// Head sends an HTTP HEAD request and returns the status code.
func (h *Req) Head(ctx context.Context, url string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, "HEAD", url, nil)
	if err != nil {
		return 0, err
	}
	SetRequestHeaders(req)

	resp, err := h.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	return resp.StatusCode, nil
}

// CreateRequest constructs an HTTP GET request with necessary headers.
func CreateRequest(ctx context.Context, url string) (*http.Request, context.CancelFunc, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second) // timed out after 10 seconds

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, cancel, err
	}
	SetRequestHeaders(req)
	return req, cancel, nil
}

// SetRequestHeaders applies necessary headers to the request.
func SetRequestHeaders(req *http.Request) {
	req.Header.Set("X-Requested-With", "XMLHttpRequest") // So Cloudflare would likely accept the request, and no Age Verification

	cfg := server.ConfigSnapshot()
	if cfg == nil {
		return
	}
	if cfg.UserAgent != "" {
		req.Header.Set("User-Agent", cfg.UserAgent)
	}
	if cfg.Cookies != "" {
		cookies := ParseCookies(cfg.Cookies)
		for name, value := range cookies {
			req.AddCookie(&http.Cookie{Name: name, Value: value})
		}
	}
}

// ParseCookies converts a cookie string into a map.
func ParseCookies(cookieStr string) map[string]string {
	cookies := make(map[string]string)
	pairs := strings.Split(cookieStr, ";")

	// Iterate over each cookie pair and extract key-value pairs
	for _, pair := range pairs {
		parts := strings.SplitN(strings.TrimSpace(pair), "=", 2)
		if len(parts) == 2 {
			// Trim spaces around key and value
			key := strings.TrimSpace(parts[0])
			value := strings.TrimSpace(parts[1])
			// Store cookie name and value in the map
			cookies[key] = value
		}
	}
	return cookies
}

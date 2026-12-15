package internal

import (
	"context"
	"crypto/tls"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"github.com/teacat/chaturbate-dvr/server"
)

// Playlist and segment fetches use different Req instances. Share the pool
// and handshake cooldowns across them, keyed by the original HTTPS authority.
var sharedMediaHTTP3 = &mediaHTTP3{transport: &http3.Transport{
	Dial:       dialMediaQUIC,
	QUICConfig: &quic.Config{HandshakeIdleTimeout: 3 * time.Second, MaxIdleTimeout: 30 * time.Second},
}}

var http3ProxyWarning sync.Once

func (t *streamTransport) mediaHTTP3Pool() *mediaHTTP3 {
	cfg := server.ConfigSnapshot()
	if cfg == nil || !cfg.HTTP3 {
		return nil
	}
	if proxyConfigured() {
		http3ProxyWarning.Do(func() { log.Print("HTTP/3 disabled because a proxy environment variable is set") })
		return nil
	}
	return t.h3
}

type mediaHTTP3 struct {
	transport  http.RoundTripper
	mu         sync.Mutex
	retryAfter map[string]time.Time
}

type h3SkipKey struct{}

// Only this error guarantees that no HTTP request was sent.
type h3DialError struct{ error }

func (e *h3DialError) Unwrap() error { return e.error }

func dialMediaQUIC(ctx context.Context, addr string, tc *tls.Config, qc *quic.Config) (*quic.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, err := quic.DialAddr(ctx, addr, tc, qc)
	if err != nil {
		return nil, &h3DialError{err}
	}
	log.Printf("media connection to %s negotiated HTTP/3", addr)
	return conn, nil
}

func (h *mediaHTTP3) cooldown(authority string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.retryAfter == nil {
		h.retryAfter = make(map[string]time.Time)
	}
	now := time.Now()
	if len(h.retryAfter) >= 256 {
		for host, until := range h.retryAfter {
			if !now.Before(until) {
				delete(h.retryAfter, host)
			}
		}
		if len(h.retryAfter) >= 256 {
			return
		}
	}
	h.retryAfter[authority] = now.Add(time.Minute)
}

func (h *mediaHTTP3) roundTrip(req *http.Request, tcp http.RoundTripper) (*http.Response, error) {
	authority := strings.ToLower(req.URL.Host)
	h.mu.Lock()
	until := h.retryAfter[authority]
	h.mu.Unlock()
	reason := "QUIC cooldown"
	if !time.Now().Before(until) {
		resp, err := h.transport.RoundTrip(req)
		if err == nil || req.Context().Err() != nil {
			return resp, err
		}
		h.cooldown(authority)
		var dialErr *h3DialError
		if !errors.As(err, &dialErr) {
			// A signed URL may be single-use. Never replay after sending it.
			return nil, err
		}
		reason = "QUIC handshake failed"
		log.Printf("HTTP/3 handshake failed for %s (%v), using TCP for one minute", authority, dialErr)
	}
	return tcp.RoundTrip(req.WithContext(context.WithValue(req.Context(), h3SkipKey{}, reason)))
}

package internal

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"github.com/teacat/chaturbate-dvr/entity"
	"github.com/teacat/chaturbate-dvr/server"
)

func TestHTTP3Selection(t *testing.T) {
	clearProxyEnv(t)
	previous := server.Config
	server.Config = &entity.Config{}
	t.Cleanup(func() { server.Config = previous })
	tr := newStreamTransport()
	if tr.mediaHTTP3Pool() != nil {
		t.Fatal("disabled setting ignored")
	}
	server.UpdateSettings("", "", false, true)
	if tr.mediaHTTP3Pool() != sharedMediaHTTP3 {
		t.Fatal("existing client did not enable HTTP/3")
	}
	server.UpdateSettings("", "", false, false)
	if tr.mediaHTTP3Pool() != nil {
		t.Fatal("existing client did not disable HTTP/3")
	}
	server.UpdateSettings("", "", false, true)
	t.Setenv("HTTPS_PROXY", "http://localhost:8080")
	if tr.mediaHTTP3Pool() != nil {
		t.Fatal("HTTP/3 must not bypass proxy")
	}
}

func TestHTTP3MediaReuse(t *testing.T) {
	clearProxyEnv(t)
	previous := server.Config
	server.Config = &entity.Config{Cookies: "private=secret", HTTP3: true}
	t.Cleanup(func() { server.Config = previous })
	var tcpCalls, connections, requests atomic.Int32
	tcp := localTLSClient(t, func(w http.ResponseWriter, r *http.Request) {
		tcpCalls.Add(1)
		io.WriteString(w, "#EXTM3U\n")
	})
	fixture := httptest.NewTLSServer(http.NotFoundHandler())
	roots := rootPool(fixture)
	cert := fixture.TLS.Certificates
	fixture.Close()
	udp, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	srv := &http3.Server{
		TLSConfig:   &tls.Config{Certificates: cert},
		ConnContext: func(ctx context.Context, _ *quic.Conn) context.Context { connections.Add(1); return ctx },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			if r.ProtoMajor != 3 || r.TLS.NegotiatedProtocol != "h3" || r.Header.Get("Cookie") != "" {
				t.Error("unexpected media protocol or cookie")
			}
			switch r.URL.Path {
			case "/deny":
				http.Error(w, "Forbidden", 403)
			case "/video.m4s", "/audio.m4s":
				w.Write([]byte{0, 1, 2})
			default:
				io.WriteString(w, "#EXTM3U\n")
			}
		}),
	}
	go srv.Serve(udp)
	defer srv.Close()
	h3 := &http3.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "example.com"},
		Dial: func(ctx context.Context, _ string, tc *tls.Config, qc *quic.Config) (*quic.Conn, error) {
			return dialMediaQUIC(ctx, udp.LocalAddr().String(), tc, qc)
		}}
	defer h3.Close()
	pool := &mediaHTTP3{transport: h3}
	base := tcp.Transport.(*streamTransport)
	get := func(path string) {
		t.Helper()
		// Each step gets a new client, as happens between master and media.
		tr := &streamTransport{standard: base.standard, media: base.media, h3: pool}
		client := &Req{client: &http.Client{Transport: tr}}
		b, e := client.GetBytes(context.Background(), "https://edge.test.live.mmcdn.com/"+path+"?token=private")
		if path == "deny" {
			if e == nil || b != nil || !strings.Contains(e.Error(), "403") || strings.Contains(e.Error(), "private") {
				t.Fatalf("denial: %v, %q", e, b)
			}
			if requests.Load() > 0 && (!strings.Contains(e.Error(), "HTTP/3.0") || strings.Contains(e.Error(), "skipped")) {
				t.Fatalf("wrong HTTP/3 diagnostic: %v", e)
			}
		} else if e != nil {
			t.Fatal(e)
		}
	}
	for _, path := range []string{"master.m3u8", "video.m3u8", "audio.m3u8", "video.m4s", "audio.m4s", "deny"} {
		get(path)
	}
	if connections.Load() != 1 || requests.Load() != 6 || tcpCalls.Load() != 0 {
		t.Fatalf("QUIC connections=%d HTTP/3 requests=%d TCP requests=%d", connections.Load(), requests.Load(), tcpCalls.Load())
	}
}

type testRoundTripper func(*http.Request) (*http.Response, error)

func (f testRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHTTP3FailureDoesNotReplay(t *testing.T) {
	req := httptest.NewRequest("GET", "https://example.org/media", nil)
	failed := errors.New("UDP unavailable")
	h := &mediaHTTP3{transport: testRoundTripper(func(*http.Request) (*http.Response, error) { return nil, failed })}
	calls := 0
	tcp := testRoundTripper(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, Request: r}, nil
	})
	if _, err := h.roundTrip(req, tcp); !errors.Is(err, failed) || calls != 0 {
		t.Fatal("unexpected retry")
	}
	for range 2 {
		if _, err := h.roundTrip(req, tcp); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Fatal("expected TCP during cooldown")
	}
}

func TestHTTP3DialFallback(t *testing.T) {
	req, _ := http.NewRequest("GET", "https://example.org/media", nil)
	var attempts atomic.Int32
	tr := &http3.Transport{Dial: func(context.Context, string, *tls.Config, *quic.Config) (*quic.Conn, error) {
		attempts.Add(1)
		return nil, &h3DialError{context.DeadlineExceeded}
	}}
	defer tr.Close()
	h := &mediaHTTP3{transport: tr}
	for _, want := range []string{"QUIC handshake failed", "QUIC cooldown"} {
		resp, err := h.roundTrip(req, testRoundTripper(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 403, Request: r}, nil
		}))
		if err != nil || resp.StatusCode != 403 || resp.Request.Context().Value(h3SkipKey{}) != want || attempts.Load() != 1 {
			t.Fatalf("fallback %s: %v, %v", want, resp, err)
		}
	}
}

func TestHTTP3CooldownFailures(t *testing.T) {
	for _, tc := range []struct {
		name     string
		body     bool
		failure  error
		cooldown bool
	}{
		{"header timeout", false, context.DeadlineExceeded, true},
		{"header cancellation", false, context.Canceled, false},
		{"body reset", true, io.ErrUnexpectedEOF, true},
		{"body timeout", true, context.DeadlineExceeded, true},
		{"body cancellation", true, context.Canceled, false},
		{"complete body", true, io.EOF, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "https://example.org/media", nil)
			switch tc.failure {
			case context.DeadlineExceeded:
				ctx, cancel := context.WithDeadline(req.Context(), time.Now().Add(-time.Second))
				defer cancel()
				req = req.WithContext(ctx)
			case context.Canceled:
				ctx, cancel := context.WithCancel(req.Context())
				cancel()
				req = req.WithContext(ctx)
			}
			h := &mediaHTTP3{transport: testRoundTripper(func(r *http.Request) (*http.Response, error) {
				if !tc.body {
					return nil, tc.failure
				}
				body := io.MultiReader(strings.NewReader("data"), iotest.ErrReader(tc.failure))
				return &http.Response{StatusCode: 200, Body: io.NopCloser(body)}, nil
			})}
			resp, err := h.roundTrip(req, testRoundTripper(func(*http.Request) (*http.Response, error) {
				t.Fatal("unexpected replay over TCP")
				return nil, nil
			}))
			want := tc.failure
			if tc.body {
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				var data []byte
				data, err = io.ReadAll(resp.Body)
				if string(data) != "data" {
					t.Fatal("lost partial data")
				}
				if want == io.EOF {
					want = nil
				}
			}
			if !errors.Is(err, want) {
				t.Fatalf("got %v, want %v", err, want)
			}
			if got := time.Now().Before(h.retryAfter[req.URL.Host]); got != tc.cooldown {
				t.Fatalf("cooldown=%t, want %t", got, tc.cooldown)
			}
		})
	}
}

func TestHTTP3CooldownCapacity(t *testing.T) {
	h := &mediaHTTP3{retryAfter: make(map[string]time.Time)}
	now := time.Now()
	for i := range 256 {
		h.retryAfter[strconv.Itoa(i)] = now.Add(time.Second + time.Duration(i)*time.Millisecond)
	}
	h.cooldown("1")
	if len(h.retryAfter) != 256 || !h.retryAfter["1"].After(now.Add(59*time.Second)) {
		t.Fatal("refresh should not evict other entries")
	}
	h.cooldown("new")
	if len(h.retryAfter) != 256 || !h.retryAfter["new"].After(now.Add(59*time.Second)) {
		t.Fatal("new cooldown missing or cache over capacity")
	}
	if _, ok := h.retryAfter["0"]; ok {
		t.Fatal("earliest expiry should be evicted")
	}
}

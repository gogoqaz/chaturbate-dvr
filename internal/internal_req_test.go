package internal

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/teacat/chaturbate-dvr/entity"
	"github.com/teacat/chaturbate-dvr/server"
)

func TestGetBytesRejectsHTTPErrorBodies(t *testing.T) {
	previous := server.Config
	server.Config = &entity.Config{}
	t.Cleanup(func() { server.Config = previous })

	for _, status := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte("upstream error page"))
			}))
			defer srv.Close()

			body, err := NewReq().GetBytes(context.Background(), srv.URL)
			if err == nil || body != nil {
				t.Fatalf("GetBytes() = %q, %v; HTTP %d must not become recording data", body, err, status)
			}
			if errors.Is(err, ErrPrivateStream) {
				t.Fatalf("HTTP %d incorrectly classified as private stream", status)
			}
			if !strings.Contains(err.Error(), http.StatusText(status)) {
				t.Fatalf("error = %v, want HTTP status for diagnosis", err)
			}
		})
	}
}

func TestGetBytesPreservesMediaAndProtectionErrors(t *testing.T) {
	previous := server.Config
	server.Config = &entity.Config{}
	t.Cleanup(func() { server.Config = previous })

	for _, tt := range []struct {
		name   string
		status int
		body   []byte
		want   error
	}{
		{"binary media", http.StatusOK, []byte{0, 0xff, 1, 0xfe}, nil},
		{"partial media", http.StatusPartialContent, []byte{0, 0xff}, nil},
		{"Cloudflare", http.StatusServiceUnavailable, []byte("<title>Just a moment...</title>"), ErrCloudflareBlocked},
		{"age verification", http.StatusForbidden, []byte("Verify your age"), ErrAgeVerification},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write(tt.body)
			}))
			defer srv.Close()
			body, err := NewReq().GetBytes(context.Background(), srv.URL)
			if !errors.Is(err, tt.want) {
				t.Fatalf("GetBytes() error = %v, want %v", err, tt.want)
			}
			if tt.want == nil && !bytes.Equal(body, tt.body) {
				t.Fatalf("body = %v, want %v", body, tt.body)
			}
			if tt.want != nil && body != nil {
				t.Fatalf("protection error returned recording data: %q", body)
			}
		})
	}
}

func localTLSClient(t *testing.T, handler http.HandlerFunc) *http.Client {
	t.Helper()
	srv := httptest.NewUnstartedServer(handler)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)

	tr := newStreamTransport()
	for _, transport := range []*http.Transport{tr.standard, tr.media} {
		transport.Proxy = nil
		transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		}
		transport.TLSClientConfig.RootCAs = srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
		transport.TLSClientConfig.ServerName = "example.com"
		t.Cleanup(transport.CloseIdleConnections)
	}

	return &http.Client{Transport: tr}
}

func TestMediaForbiddenDiagnostics(t *testing.T) {
	previous := server.Config
	server.Config = &entity.Config{}
	t.Cleanup(func() { server.Config = previous })
	req := &Req{client: localTLSClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/known" {
			http.Error(w, "w3: Forbidden", http.StatusForbidden)
			return
		}
		http.Error(w, "secret body", http.StatusForbidden)
	})}
	const base = "unexpected HTTP status: 403 Forbidden (edge9-nrt.live.mmcdn.com, HTTP/1.1, TLS 1.2, HTTP/3 off"
	for path, want := range map[string]string{"known": base + ", w3: Forbidden)", "unknown": base + ")"} {
		body, err := req.GetBytes(context.Background(), "https://edge9-nrt.live.mmcdn.com/"+path+"?token=secret")
		if body != nil || err == nil || err.Error() != want {
			t.Errorf("%s: got %q, %v, want no data and %q", path, body, err, want)
		}
	}
}

func TestStreamTransportNegotiation(t *testing.T) {
	client := localTLSClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	for _, tt := range []struct {
		host    string
		version uint16
		proto   int
	}{
		{"edge9-nrt.live.mmcdn.com", tls.VersionTLS12, 1},
		{"chaturbate.com", tls.VersionTLS13, 2},
		{"edge.live.mmcdn.com.example.org", tls.VersionTLS13, 2},
	} {
		t.Run(tt.host, func(t *testing.T) {
			resp, err := client.Get("https://" + tt.host + "/")
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.TLS.Version != tt.version || resp.ProtoMajor != tt.proto {
				t.Fatalf("negotiated %s %s, want %s HTTP/%d", tls.VersionName(resp.TLS.Version), resp.Proto, tls.VersionName(tt.version), tt.proto)
			}
		})
	}
}

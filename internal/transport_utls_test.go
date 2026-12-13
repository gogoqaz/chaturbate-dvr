package internal

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"testing"

	utls "github.com/refraction-networking/utls"
	"github.com/teacat/chaturbate-dvr/entity"
	"github.com/teacat/chaturbate-dvr/server"
)

func rootPool(srv *httptest.Server) *x509.CertPool {
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	return roots
}

func TestUTLSDialerNegotiation(t *testing.T) {
	previous := server.Config
	t.Cleanup(func() { server.Config = previous })

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	srv.EnableHTTP2 = true
	srv.TLS = &tls.Config{NextProtos: []string{"h2", "http/1.1"}}
	srv.StartTLS()
	defer srv.Close()

	for _, tt := range []struct {
		name        string
		fingerprint string
		maxVersion  uint16
		wantVersion uint16
	}{
		{"chrome tls1.3", "chrome", 0, tls.VersionTLS13},
		{"firefox tls1.3", "firefox", 0, tls.VersionTLS13},
		{"chrome tls1.2", "chrome", tls.VersionTLS12, tls.VersionTLS12},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server.Config = &entity.Config{UTLS: true, UTLSFingerprint: tt.fingerprint}
			transport := newUTLSTransport(tt.maxVersion, rootPool(srv))
			defer transport.CloseIdleConnections()
			if transport.DialTLSContext == nil {
				t.Fatal("uTLS dialer not configured")
			}

			conn, err := transport.DialTLSContext(context.Background(), "tcp", srv.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()

			state := conn.(*utls.UConn).ConnectionState()
			if state.Version != tt.wantVersion {
				t.Fatalf("negotiated %s, want %s", tls.VersionName(state.Version), tls.VersionName(tt.wantVersion))
			}
			if state.NegotiatedProtocol != "http/1.1" {
				t.Fatalf("negotiated ALPN %q, want %q", state.NegotiatedProtocol, "http/1.1")
			}
		})
	}
}

func TestTransportVerifiesCertificates(t *testing.T) {
	previous := server.Config
	server.Config = &entity.Config{}
	t.Cleanup(func() { server.Config = previous })

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	if body, err := NewReq().GetBytes(context.Background(), srv.URL); err == nil {
		t.Fatalf("Go transport accepted an untrusted certificate: %q", body)
	}

	transport := newUTLSTransport(0, nil)
	defer transport.CloseIdleConnections()
	conn, err := transport.DialTLSContext(context.Background(), "tcp", srv.Listener.Addr().String())
	if err == nil {
		conn.Close()
		t.Fatal("uTLS transport accepted an untrusted certificate")
	}
}

func clearProxyEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"HTTP_PROXY", "http_proxy",
		"HTTPS_PROXY", "https_proxy",
		"ALL_PROXY", "all_proxy",
	} {
		t.Setenv(key, "")
	}
}

func TestStreamTransportUsesUTLS(t *testing.T) {
	clearProxyEnv(t)
	previous := server.Config
	server.Config = &entity.Config{UTLS: true, UTLSFingerprint: "chrome"}
	t.Cleanup(func() { server.Config = previous })

	tr := newStreamTransport()
	active := tr.active()
	if active.standard.DialTLSContext == nil || active.media.DialTLSContext == nil {
		t.Fatal("uTLS dialer not configured on both transports")
	}
}

func TestUseUTLSDisabledByProxy(t *testing.T) {
	clearProxyEnv(t)
	previous := server.Config
	server.Config = &entity.Config{UTLS: true, UTLSFingerprint: "chrome"}
	t.Cleanup(func() { server.Config = previous })
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:8080")

	if useUTLS() {
		t.Fatal("useUTLS() = true with HTTPS_PROXY set, want false")
	}
}

func TestMediaRequestHeaders(t *testing.T) {
	previous := server.Config
	server.Config = &entity.Config{Cookies: "session=secret", UserAgent: "DVRTest"}
	t.Cleanup(func() { server.Config = previous })

	seen := make(chan http.Header, 1)
	client := localTLSClient(t, func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Clone()
		w.WriteHeader(http.StatusNoContent)
	})

	for _, tt := range []struct {
		host       string
		wantCookie bool
		wantXHR    bool
	}{
		{"edge9-nrt.live.mmcdn.com", false, true},
		{"chaturbate.com", true, true},
	} {
		t.Run(tt.host, func(t *testing.T) {
			req, cancel, err := CreateRequest(context.Background(), "https://"+tt.host+"/")
			if err != nil {
				cancel()
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			cancel()
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()

			headers := <-seen
			if got := headers.Get("Cookie") != ""; got != tt.wantCookie {
				t.Errorf("Cookie present = %t, want %t", got, tt.wantCookie)
			}
			if got := headers.Get("X-Requested-With") != ""; got != tt.wantXHR {
				t.Errorf("X-Requested-With present = %t, want %t", got, tt.wantXHR)
			}
			if headers.Get("User-Agent") != "DVRTest" {
				t.Errorf("User-Agent = %q, want %q", headers.Get("User-Agent"), "DVRTest")
			}
		})
	}
}

func TestUTLSClientGet(t *testing.T) {
	previous := server.Config
	server.Config = &entity.Config{UTLS: true, UTLSFingerprint: "chrome"}
	t.Cleanup(func() { server.Config = previous })

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	roots := rootPool(srv)
	req := &Req{client: &http.Client{Transport: newUTLSTransport(0, roots)}}

	body, err := req.GetBytes(context.Background(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "ok" {
		t.Fatalf("body = %q, want %q", body, "ok")
	}
}

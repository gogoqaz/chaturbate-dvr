package internal

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	utls "github.com/refraction-networking/utls"
	"github.com/teacat/chaturbate-dvr/server"
)

// defaultUTLSFingerprint is used when --utls is enabled without a valid
// --utls-fingerprint value.
const defaultUTLSFingerprint = "chrome"

var (
	proxyWarning       sync.Once
	fingerprintWarning sync.Once
	utlsEnabledLog     sync.Once
)

// useUTLS reports whether the uTLS network implementation is enabled.
func useUTLS() bool {
	cfg := server.ConfigSnapshot()
	if cfg == nil || !cfg.UTLS {
		return false
	}
	// Leave proxy routing to Go. ALL_PROXY disables the custom dialer
	// but does not configure a route in http.ProxyFromEnvironment.
	if proxyConfigured() {
		proxyWarning.Do(func() {
			log.Printf("utls: proxy environment detected; using Go TLS because uTLS does not support proxies")
		})
		return false
	}
	utlsEnabledLog.Do(func() {
		fingerprint := cfg.UTLSFingerprint
		if fingerprint == "" {
			fingerprint = defaultUTLSFingerprint
		}
		log.Printf("utls: enabled (fingerprint %q)", fingerprint)
	})
	return true
}

// proxyConfigured reports whether a proxy is configured through the
// environment. NoProxy is not considered: if any proxy can apply, uTLS is
// disabled to keep proxy behavior consistent.
func proxyConfigured() bool {
	for _, key := range []string{
		"HTTP_PROXY", "http_proxy",
		"HTTPS_PROXY", "https_proxy",
		"ALL_PROXY", "all_proxy",
	} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return true
		}
	}
	return false
}

// newUTLSTransport builds a transport whose TLS handshakes go through uTLS
// using the configured fingerprint. maxVersion caps the negotiated TLS version
// when non-zero.
func newUTLSTransport(maxVersion uint16, rootCAs *x509.CertPool) *http.Transport {
	newTransport := http.DefaultTransport.(*http.Transport).Clone()
	newTransport.TLSClientConfig = &tls.Config{
		MaxVersion: maxVersion,
		RootCAs:    rootCAs,
	}

	fingerprint := defaultUTLSFingerprint
	if cfg := server.ConfigSnapshot(); cfg != nil && cfg.UTLSFingerprint != "" {
		fingerprint = cfg.UTLSFingerprint
	}
	helloID, err := resolveUTLSFingerprint(fingerprint)
	if err != nil {
		fingerprintWarning.Do(func() {
			log.Printf("utls: %v, falling back to %q", err, defaultUTLSFingerprint)
		})
		helloID, _ = resolveUTLSFingerprint(defaultUTLSFingerprint)
	}

	// A custom TLS dialer is not recognized as a TLS connection by
	// net/http's HTTP/2 machinery, so the uTLS path is HTTP/1.1 only.
	newTransport.ForceAttemptHTTP2 = false
	newTransport.DialTLSContext = newUTLSDialer(helloID, maxVersion, rootCAs, newTransport.TLSHandshakeTimeout)
	return newTransport
}

// resolveUTLSFingerprint maps a config value to a uTLS ClientHello preset.
func resolveUTLSFingerprint(fingerprint string) (utls.ClientHelloID, error) {
	switch strings.ToLower(strings.TrimSpace(fingerprint)) {
	case "", defaultUTLSFingerprint:
		return utls.HelloChrome_Auto, nil
	case "firefox":
		return utls.HelloFirefox_Auto, nil
	case "safari":
		return utls.HelloSafari_Auto, nil
	case "ios":
		return utls.HelloIOS_Auto, nil
	case "edge":
		return utls.HelloEdge_Auto, nil
	case "android":
		return utls.HelloAndroid_11_OkHttp, nil
	default:
		return utls.ClientHelloID{}, fmt.Errorf("unknown fingerprint %q", fingerprint)
	}
}

// newUTLSDialer returns a dial function that performs a uTLS handshake with the
// given fingerprint. maxVersion caps the TLS version when non-zero.
func newUTLSDialer(helloID utls.ClientHelloID, maxVersion uint16, rootCAs *x509.CertPool, timeout time.Duration) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		rawConn, err := (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}

		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			rawConn.Close()
			return nil, fmt.Errorf("split host: %w", err)
		}

		spec, err := utls.UTLSIdToSpec(helloID)
		if err != nil {
			rawConn.Close()
			return nil, fmt.Errorf("utls spec: %w", err)
		}
		// net/http only speaks HTTP/1.1 over a custom TLS dialer, and mmcdn
		// rejects HTTP/2, so pin ALPN instead of letting the preset offer h2.
		for _, ext := range spec.Extensions {
			switch ext := ext.(type) {
			case *utls.ALPNExtension:
				ext.AlpnProtocols = []string{"http/1.1"}
			case *utls.SupportedVersionsExtension:
				if maxVersion != 0 {
					ext.Versions = []uint16{maxVersion}
				}
			}
		}
		if maxVersion != 0 {
			spec.TLSVersMin = maxVersion
			spec.TLSVersMax = maxVersion
		}

		uconn := utls.UClient(rawConn, &utls.Config{
			ServerName: host,
			RootCAs:    rootCAs,
		}, utls.HelloCustom)
		if err := uconn.ApplyPreset(&spec); err != nil {
			rawConn.Close()
			return nil, fmt.Errorf("utls apply preset: %w", err)
		}
		// net/http detaches the dial context from request deadlines and
		// leaves the TLS handshake to custom dialers.
		handshakeCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		if err := uconn.HandshakeContext(handshakeCtx); err != nil {
			rawConn.Close()
			return nil, fmt.Errorf("utls handshake: %w", err)
		}
		return uconn, nil
	}
}

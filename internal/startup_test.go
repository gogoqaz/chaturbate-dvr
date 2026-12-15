package internal

import (
	"bytes"
	"log"
	"strings"
	"testing"

	"github.com/teacat/chaturbate-dvr/entity"
)

func TestStartupDiagnostics(t *testing.T) {
	clearProxyEnv(t)
	const secret = "do-not-share"
	cfg := &entity.Config{Version: "dev", HTTP3: true, UTLS: true, UTLSFingerprint: secret, Cookies: secret, UserAgent: secret, Domain: secret, Pattern: secret, OutputDir: secret, AdminUsername: secret, AdminPassword: secret, Resolution: 1080, Framerate: 30}
	check := func(want ...string) {
		t.Helper()
		var b bytes.Buffer
		LogStartup(log.New(&b, "", 0), cfg)
		got := b.String()
		if strings.Contains(got, secret) {
			t.Fatal("sensitive value in startup log")
		}
		for _, v := range want {
			if !strings.Contains(got, v) {
				t.Errorf("missing %q in %s", v, got)
			}
		}
	}
	check("mode=web", "http3=on utls=on fingerprint=chrome proxy_env=none", "cookies_set=true custom_user_agent=true", "resolution=1080p fps=30")
	t.Setenv("https_proxy", "http://user:"+secret+"@localhost:1234")
	cfg.Username = secret
	cfg.UTLSFingerprint = " Safari "
	check("mode=cli", "http3=disabled-by-proxy utls=disabled-by-proxy fingerprint=safari proxy_env=https_proxy")
	cfg.HTTP3 = false
	cfg.UTLS = false
	check("http3=off utls=off")
}

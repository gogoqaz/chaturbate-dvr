package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/teacat/chaturbate-dvr/entity"
	"github.com/teacat/chaturbate-dvr/server"
)

func TestUpdateConfigUTLS(t *testing.T) {
	gin.SetMode(gin.TestMode)

	previous := server.Config
	server.Config = &entity.Config{UTLSFingerprint: "firefox"}
	t.Cleanup(func() { server.Config = previous })

	r := gin.New()
	r.POST("/update_config", UpdateConfig)

	form := strings.NewReader("cookies=session%3Dsecret&user_agent=DVRTest&utls=true")
	req := httptest.NewRequest(http.MethodPost, "/update_config", form)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusFound {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusFound)
	}
	if !server.Config.UTLS {
		t.Fatal("UTLS = false, want true")
	}
	if server.Config.UTLSFingerprint != "firefox" {
		t.Fatalf("UTLSFingerprint = %q, want %q", server.Config.UTLSFingerprint, "firefox")
	}
}

func TestUpdateConfigDisablesUTLS(t *testing.T) {
	gin.SetMode(gin.TestMode)

	previous := server.Config
	server.Config = &entity.Config{UTLS: true, UTLSFingerprint: "chrome"}
	t.Cleanup(func() { server.Config = previous })

	r := gin.New()
	r.POST("/update_config", UpdateConfig)

	req := httptest.NewRequest(http.MethodPost, "/update_config", strings.NewReader(""))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusFound {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusFound)
	}
	if server.Config.UTLS {
		t.Fatal("UTLS = true, want false")
	}
}

type settingsManager struct{ server.IManager }

func (settingsManager) ChannelInfo() []*entity.ChannelInfo { return nil }

func TestWebHTTP3Settings(t *testing.T) {
	previous, manager := server.Config, server.Manager
	server.Config = &entity.Config{HTTP3: true}
	server.Manager = settingsManager{}
	t.Cleanup(func() { server.Config, server.Manager = previous, manager })
	r := SetupRouter()
	check := func(want bool) {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
		_, tail, ok := strings.Cut(w.Body.String(), `name="http3"`)
		input, _, _ := strings.Cut(tail, ">")
		if w.Code != 200 || !ok || strings.Contains(input, "checked") != want {
			t.Fatalf("status %d, HTTP/3 input %q, want checked=%t", w.Code, input, want)
		}
	}
	check(true)
	for _, form := range []string{"utls=true", "http3=true"} {
		req := httptest.NewRequest(http.MethodPost, "/update_config", strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusFound {
			t.Fatal(w.Code)
		}
		check(form == "http3=true")
		if server.ConfigSnapshot().UTLS != (form == "utls=true") {
			t.Fatal("protocol toggles not independent")
		}
	}
}

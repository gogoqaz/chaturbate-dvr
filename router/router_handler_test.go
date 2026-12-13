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

package internal

import (
	"log"
	"os/exec"
	"runtime"
	"runtime/debug"
	"strings"

	"github.com/teacat/chaturbate-dvr/entity"
)

// LogStartup emits a shareable summary before any channel workers start.
// Keep user-provided strings out of these lines, including paths and URLs.
func LogStartup(logger *log.Logger, cfg *entity.Config) {
	mode := "web"
	if cfg.Username != "" {
		mode = "cli"
	}
	_, err := exec.LookPath("ffmpeg")
	logger.Printf("[startup] chaturbate-dvr=%q revision=%s platform=%s/%s go=%s mode=%s ffmpeg_in_path=%t", cfg.Version, buildRevision(), runtime.GOOS, runtime.GOARCH, runtime.Version(), mode, err == nil)

	proxy := proxyEnvKey()
	if proxy == "" {
		proxy = "none"
	}
	status := func(enabled bool) string {
		if !enabled {
			return "off"
		}
		if proxy != "none" {
			return "disabled-by-proxy"
		}
		return "on"
	}
	fingerprint := strings.ToLower(strings.TrimSpace(cfg.UTLSFingerprint))
	if _, err := resolveUTLSFingerprint(fingerprint); err != nil || fingerprint == "" {
		fingerprint = defaultUTLSFingerprint
	}
	logger.Printf("[startup] network http3=%s utls=%s fingerprint=%s proxy_env=%s cookies_set=%t custom_user_agent=%t custom_domain=%t", status(cfg.HTTP3), status(cfg.UTLS), fingerprint, proxy, cfg.Cookies != "", cfg.UserAgent != "", cfg.Domain != "https://chaturbate.com/")
	logger.Printf("[startup] recording defaults resolution=%dp fps=%d interval_min=%d max_duration_min=%d max_filesize_mb=%d compress=%t auto_remux=%t output_dir_set=%t per_model_folder=%t", cfg.Resolution, cfg.Framerate, cfg.Interval, cfg.MaxDuration, cfg.MaxFilesize, cfg.Compress, cfg.AutoRemux, cfg.OutputDir != "", cfg.PerModelFolder)
}

func buildRevision() string {
	revision := "unknown"
	modified := false
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				revision = s.Value[:min(len(s.Value), 12)]
			case "vcs.modified":
				modified = s.Value == "true"
			}
		}
	}
	if modified {
		revision += "-dirty"
	}
	return revision
}

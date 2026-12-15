package server

import (
	"sync"

	"github.com/teacat/chaturbate-dvr/entity"
)

// Config is initialized before starting workers. Use ConfigSnapshot for
// fields editable through the web UI and when passing data to templates.
var Config *entity.Config
var configMu sync.RWMutex

func ConfigSnapshot() *entity.Config {
	configMu.RLock()
	defer configMu.RUnlock()
	if Config == nil {
		return nil
	}
	snapshot := *Config
	return &snapshot
}

// UpdateSettings changes only fields submitted by the settings form.
func UpdateSettings(cookies, userAgent string, utls, http3 bool) {
	configMu.Lock()
	defer configMu.Unlock()
	Config.Cookies = cookies
	Config.UserAgent = userAgent
	Config.UTLS = utls
	Config.HTTP3 = http3
}

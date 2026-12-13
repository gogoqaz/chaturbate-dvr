package channel

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/teacat/chaturbate-dvr/chaturbate"
	"github.com/teacat/chaturbate-dvr/entity"
	"github.com/teacat/chaturbate-dvr/internal"
	"github.com/teacat/chaturbate-dvr/server"
)

// Channel represents a channel instance.
type Channel struct {
	CancelFunc      context.CancelFunc
	PauseCancelFunc context.CancelFunc
	LogCh           chan string
	UpdateCh        chan bool

	// pauseMu guards the IsPaused state transition so concurrent resumes can't
	// both start a Monitor goroutine. See ResumeIfPaused.
	pauseMu    sync.Mutex
	stopped    bool
	stopCh     chan struct{}
	monitorCtx context.Context

	// remuxing keeps a second remux scan from starting while one is still
	// walking the recording directory.
	remuxing atomic.Bool

	// filenameMu guards CurrentFilename, which the recorder writes while the
	// SSE publisher and the remux scan read it.
	filenameMu sync.RWMutex

	IsOnline   bool
	RoomStatus string // public, private, group, away, offline
	StreamedAt int64
	Duration   float64 // Seconds
	Filesize   int     // Bytes
	Sequence   int

	Logs []string

	File             *os.File
	AudioFile        *os.File
	Config           *entity.ChannelConfig
	CurrentFilename  string
	InitSegment      []byte // fMP4 video init segment for LL-HLS streams
	AudioInitSegment []byte // fMP4 audio init segment for LL-HLS streams
	HasSeparateAudio bool
	switchRequested  bool // set by HandleSegment, consumed by OnPollComplete
	videoMediaBytes  int
	audioMediaBytes  int
}

// New creates a new channel instance with the given manager and configuration.
func New(conf *entity.ChannelConfig) *Channel {
	ch := &Channel{
		LogCh:           make(chan string),
		UpdateCh:        make(chan bool),
		Config:          conf,
		CancelFunc:      func() {},
		PauseCancelFunc: func() {},
	}
	go ch.Publisher()

	return ch
}

// Publisher listens for log messages and updates from the channel
// and publishes once received.
func (ch *Channel) Publisher() {
	for {
		select {
		case v := <-ch.LogCh:
			// Append the log message to ch.Logs and keep only the last 100 rows
			ch.Logs = append(ch.Logs, v)
			if len(ch.Logs) > 100 {
				ch.Logs = ch.Logs[len(ch.Logs)-100:]
			}
			server.Manager.Publish(entity.EventLog, ch.ExportInfo())

		case <-ch.UpdateCh:
			server.Manager.Publish(entity.EventUpdate, ch.ExportInfo())
		}
	}
}

// Info logs an informational message.
func (ch *Channel) Info(format string, a ...any) {
	ch.LogCh <- fmt.Sprintf("%s [INFO] %s", time.Now().Format("15:04"), fmt.Sprintf(format, a...))
	log.Printf(" INFO [%s] %s", ch.Config.Username, fmt.Sprintf(format, a...))
}

// Error logs an error message.
func (ch *Channel) Error(format string, a ...any) {
	ch.LogCh <- fmt.Sprintf("%s [ERROR] %s", time.Now().Format("15:04"), fmt.Sprintf(format, a...))
	log.Printf("ERROR [%s] %s", ch.Config.Username, fmt.Sprintf(format, a...))
}

// setCurrentFilename records the recording currently being written.
func (ch *Channel) setCurrentFilename(name string) {
	ch.filenameMu.Lock()
	defer ch.filenameMu.Unlock()
	ch.CurrentFilename = name
}

// currentFilename returns the recording currently being written, empty when idle.
func (ch *Channel) currentFilename() string {
	ch.filenameMu.RLock()
	defer ch.filenameMu.RUnlock()
	return ch.CurrentFilename
}

// ExportInfo exports the channel information as a ChannelInfo struct.
func (ch *Channel) ExportInfo() *entity.ChannelInfo {
	var filename string
	if current := ch.currentFilename(); current != "" && ch.HasSeparateAudio {
		filename = current + ".mp4"
	} else if ch.File != nil {
		filename = ch.File.Name()
	}
	var streamedAt string
	if ch.StreamedAt != 0 {
		streamedAt = time.Unix(ch.StreamedAt, 0).Format("2006-01-02 15:04 AM")
	}
	return &entity.ChannelInfo{
		IsOnline:     ch.IsOnline,
		IsPaused:     ch.Config.IsPaused,
		RoomStatus:   ch.RoomStatus,
		Username:     ch.Config.Username,
		MaxDuration:  internal.FormatDuration(float64(ch.Config.MaxDuration * 60)), // MaxDuration from config is in minutes
		MaxFilesize:  internal.FormatFilesize(ch.Config.MaxFilesize * 1024 * 1024), // MaxFilesize from config is in MB
		StreamedAt:   streamedAt,
		CreatedAt:    ch.Config.CreatedAt,
		Duration:     internal.FormatDuration(ch.Duration),
		Filesize:     internal.FormatFilesize(ch.Filesize),
		Filename:     filename,
		Logs:         ch.Logs,
		GlobalConfig: server.ConfigSnapshot(),
	}
}

// Pause pauses the channel and cancels the context.
func (ch *Channel) Pause() {
	// Stop the monitoring loop, this also updates `ch.IsOnline` to false
	// `context.Canceled` → `ch.Monitor()` → `onRetry` → `ch.UpdateOnlineStatus(false)`.
	ch.pauseMu.Lock()
	if ch.stopped {
		ch.pauseMu.Unlock()
		return
	}
	ch.CancelFunc()
	ch.PauseCancelFunc()
	ch.Config.IsPaused = true
	ctx, cancel := context.WithCancel(context.Background())
	ch.PauseCancelFunc = cancel
	ch.pauseMu.Unlock()

	ch.Update()
	ch.Info("channel paused")

	go ch.CheckOnlineWhilePaused(ctx, 0)
}

// Stop stops the channel and cancels the context.
func (ch *Channel) Stop() {
	ch.pauseMu.Lock()
	if !ch.stopped {
		ch.stopped = true
		if ch.stopCh != nil {
			close(ch.stopCh)
		}
	}
	ch.CancelFunc()
	ch.PauseCancelFunc()
	ch.pauseMu.Unlock()
	ch.Info("channel stopped")
}

// Done is closed when the channel is deleted. Pausing keeps background
// recovery available, so this signal is independent of the monitor context.
func (ch *Channel) Done() <-chan struct{} {
	ch.pauseMu.Lock()
	defer ch.pauseMu.Unlock()
	if ch.stopCh == nil {
		ch.stopCh = make(chan struct{})
		if ch.stopped {
			close(ch.stopCh)
		}
	}
	return ch.stopCh
}

// Resume starts a channel that is still intended to be active. Startup must
// preserve a pause or stop requested before its goroutine gets scheduled.
//
// `startSeq` is used to prevent all channels from starting at the same time, preventing TooManyRequests errors.
// It's only be used when program starting and trying to resume all channels at once.
func (ch *Channel) Resume(startSeq int) {
	ch.pauseMu.Lock()
	if ch.stopped || ch.Config.IsPaused || (ch.monitorCtx != nil && ch.monitorCtx.Err() == nil) {
		ch.pauseMu.Unlock()
		return
	}
	ctx := ch.prepareMonitor()
	ch.pauseMu.Unlock()

	ch.resume(ctx, startSeq)
}

// ResumeIfPaused resumes the channel only when it is currently paused, flipping
// the paused state atomically so that concurrent callers cannot both start a
// Monitor goroutine. It reports whether this call performed the resume.
func (ch *Channel) ResumeIfPaused(startSeq int) bool {
	ch.pauseMu.Lock()
	if ch.stopped || !ch.Config.IsPaused {
		ch.pauseMu.Unlock()
		return false
	}
	ch.Config.IsPaused = false
	ctx := ch.prepareMonitor()
	ch.pauseMu.Unlock()

	ch.resume(ctx, startSeq)
	return true
}

// prepareMonitor runs under pauseMu, so Pause/Stop can cancel even a monitor
// that has not started yet. Monitor must not replace this context later.
func (ch *Channel) prepareMonitor() context.Context {
	ch.PauseCancelFunc()
	ch.monitorCtx, ch.CancelFunc = context.WithCancel(context.Background())
	return ch.monitorCtx
}

func (ch *Channel) resume(ctx context.Context, startSeq int) {
	ch.Update()
	ch.Info("channel resumed")

	timer := time.NewTimer(time.Duration(startSeq) * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
	}
	if ctx.Err() == nil {
		go ch.Monitor(ctx)
	}
}

// UpdateOnlineStatus updates the online status of the channel.
func (ch *Channel) UpdateOnlineStatus(isOnline bool) {
	ch.IsOnline = isOnline
	ch.Update()
}

// CheckOnlineWhilePaused periodically refreshes room status for paused channels
// so the UI can still distinguish online/private/offline states.
func (ch *Channel) CheckOnlineWhilePaused(ctx context.Context, startSeq int) {
	client := chaturbate.NewClient()
	baseIntervalMinutes := max(server.Config.Interval, 15)
	cfBlockCount := 0

	initialDelay := time.Duration(startSeq*5) * time.Second
	if initialDelay > 0 {
		timer := time.NewTimer(initialDelay)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return
		case <-timer.C:
		}
	}

	for {
		if ctx.Err() != nil {
			return
		}
		waitInterval := time.Duration(baseIntervalMinutes) * time.Minute

		status, err := client.GetRoomStatus(ctx, ch.Config.Username)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			if isCFBlock(err) {
				cfBlockCount++
				delayMinutes := cfBackoffMinutes(cfBlockCount, baseIntervalMinutes)
				waitInterval = time.Duration(delayMinutes) * time.Minute
				ch.Info("paused status check blocked by Cloudflare (attempt %d); retry in %d min(s)", cfBlockCount, delayMinutes)
			} else {
				cfBlockCount = 0
			}
		} else if status != "" {
			cfBlockCount = 0
			isOnline := status != chaturbate.StatusAway && status != chaturbate.StatusOffline
			if ch.IsOnline != isOnline || ch.RoomStatus != status {
				ch.IsOnline = isOnline
				ch.RoomStatus = status
				ch.Info("channel status: %s (paused)", status)
				ch.Update()
			}
		}

		timer := time.NewTimer(waitInterval)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return
		case <-timer.C:
		}
	}
}

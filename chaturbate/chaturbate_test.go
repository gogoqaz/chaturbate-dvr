package chaturbate

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/grafov/m3u8"
	"github.com/teacat/chaturbate-dvr/entity"
	"github.com/teacat/chaturbate-dvr/internal"
	"github.com/teacat/chaturbate-dvr/server"
)

func TestPickPlaylistIncludesDefaultAudioRendition(t *testing.T) {
	t.Parallel()

	master := &m3u8.MasterPlaylist{
		Variants: []*m3u8.Variant{
			{
				URI: "video.m3u8",
				VariantParams: m3u8.VariantParams{
					Resolution: "1920x1080",
					FrameRate:  60,
					Audio:      "audio-main",
					Alternatives: []*m3u8.Alternative{
						{Type: "AUDIO", GroupId: "audio-main", URI: "audio-en.m3u8", Name: "English", Default: true},
					},
				},
			},
		},
	}

	playlist, err := PickPlaylist(master, "https://example.com/master.m3u8", 1080, 60)
	if err != nil {
		t.Fatalf("PickPlaylist() error = %v", err)
	}
	if got, want := playlist.PlaylistURL, "https://example.com/video.m3u8"; got != want {
		t.Fatalf("PlaylistURL = %q, want %q", got, want)
	}
	if got, want := playlist.AudioPlaylistURL, "https://example.com/audio-en.m3u8"; got != want {
		t.Fatalf("AudioPlaylistURL = %q, want %q", got, want)
	}
}

// TestProcessMediaPlaylistKeepsLastSeqOnFetchFailure guards against silent
// segment drop: if a segment fetch fails, lastSeq must not advance past the
// failed segment, so the next playlist poll can retry it (or at minimum not
// claim it was successfully processed).
func TestProcessMediaPlaylistKeepsLastSeqOnFetchFailure(t *testing.T) {
	if server.Config == nil {
		server.Config = &entity.Config{}
	}

	playlistBody := strings.Join([]string{
		"#EXTM3U",
		"#EXT-X-VERSION:3",
		"#EXT-X-TARGETDURATION:2",
		"#EXT-X-MEDIA-SEQUENCE:100",
		"#EXTINF:2.000,",
		"seg_1_100_video_abc.m4s",
		"#EXTINF:2.000,",
		"seg_2_101_video_abc.m4s",
		"#EXTINF:2.000,",
		"seg_3_102_video_abc.m4s",
		"",
	}, "\n")

	var handlerCalls int32

	mux := http.NewServeMux()
	mux.HandleFunc("/playlist.m3u8", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(playlistBody))
	})
	mux.HandleFunc("/seg_1_100_video_abc.m4s", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("seg-100-data"))
	})
	mux.HandleFunc("/seg_2_101_video_abc.m4s", func(w http.ResponseWriter, _ *http.Request) {
		// Close the connection mid-response so the client gets a real fetch error.
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("hijacker not supported")
			return
		}
		conn, _, err := hj.Hijack()
		if err != nil {
			return
		}
		_ = conn.Close()
	})
	mux.HandleFunc("/seg_3_102_video_abc.m4s", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("seg-102-data"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	pl := &Playlist{
		PlaylistURL: srv.URL + "/playlist.m3u8",
	}

	handler := func(_ []byte, _ float64) error {
		atomic.AddInt32(&handlerCalls, 1)
		return nil
	}

	track := mediaTrack{url: pl.PlaylistURL, handler: handler, lastSeq: -1}
	client := internal.NewReq()
	if err := track.fetch(context.Background(), client, "video"); err != nil {
		t.Fatal(err)
	}
	_, err := track.process(context.Background(), client)
	if err != nil {
		t.Fatalf("process() error = %v", err)
	}

	if got := atomic.LoadInt32(&handlerCalls); got != 1 {
		t.Fatalf("handler called %d times, want 1 (should stop at first failure)", got)
	}
	if track.lastSeq != 100 {
		t.Fatalf("lastSeq = %d, want 100 (must not advance past failed segment 101)", track.lastSeq)
	}
}

func TestProcessMediaPlaylistRetriesHTTPErrorWithoutRecordingItsBody(t *testing.T) {
	previous := server.Config
	server.Config = &entity.Config{}
	t.Cleanup(func() { server.Config = previous })

	playlistBody := "#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXT-X-MEDIA-SEQUENCE:100\n" +
		"#EXTINF:2,\nseg_1_100_video_abc.m4s\n" +
		"#EXTINF:2,\nseg_2_101_video_abc.m4s\n" +
		"#EXTINF:2,\nseg_3_102_video_abc.m4s\n"
	var failedRequests atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/playlist.m3u8", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(playlistBody))
	})
	mux.HandleFunc("/seg_1_100_video_abc.m4s", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("media-100"))
	})
	mux.HandleFunc("/seg_2_101_video_abc.m4s", func(w http.ResponseWriter, _ *http.Request) {
		if failedRequests.Add(1) <= 3 {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("<html>Bad Gateway</html>"))
			return
		}
		_, _ = w.Write([]byte("media-101"))
	})
	mux.HandleFunc("/seg_3_102_video_abc.m4s", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("media-102"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	pl := &Playlist{PlaylistURL: srv.URL + "/playlist.m3u8"}
	var recorded strings.Builder
	handler := func(data []byte, _ float64) error {
		recorded.Write(data)
		return nil
	}
	track := mediaTrack{url: pl.PlaylistURL, handler: handler, lastSeq: -1}
	client := internal.NewReq()
	poll := func() {
		t.Helper()
		if err := track.fetch(context.Background(), client, "video"); err != nil {
			t.Fatal(err)
		}
		if _, err := track.process(context.Background(), client); err != nil {
			t.Fatal(err)
		}
	}
	poll()
	if track.lastSeq != 100 || recorded.String() != "media-100" || failedRequests.Load() != 3 {
		t.Fatalf("failed poll: sequence=%d, recording=%q, requests=%d; want 100, media-100, 3", track.lastSeq, recorded.String(), failedRequests.Load())
	}
	poll()
	if track.lastSeq != 102 || recorded.String() != "media-100media-101media-102" {
		t.Fatalf("recovered poll: sequence=%d, recording=%q; want all three media segments exactly once", track.lastSeq, recorded.String())
	}
}

func TestWatchAVSegmentsCapturesBothPlaylistsBeforeDownloading(t *testing.T) {
	previous := server.Config
	server.Config = &entity.Config{}
	t.Cleanup(func() { server.Config = previous })
	var advanced atomic.Bool
	const header = "#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXT-X-MEDIA-SEQUENCE:100\n#EXTINF:2,\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/video.m3u8":
			io.WriteString(w, header+"video_100.ts\n")
		case "/audio.m3u8":
			if advanced.Load() {
				io.WriteString(w, header+"audio_101.ts\n")
				return
			}
			io.WriteString(w, header+"audio_100.ts\n")
		case "/video_100.ts":
			// The oldest audio segment rolls out of the live window during video download.
			advanced.Store(true)
			io.WriteString(w, "video")
		case "/audio_100.ts", "/audio_101.ts":
			io.WriteString(w, r.URL.Path)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	pl := Playlist{PlaylistURL: srv.URL + "/video.m3u8", AudioPlaylistURL: srv.URL + "/audio.m3u8"}
	var recorded strings.Builder
	write := func(data []byte, _ float64) error { recorded.Write(data); return nil }
	done := errors.New("poll complete")
	err := pl.WatchAVSegments(ctx, write, nil, write, nil, func() error { return done })
	if !errors.Is(err, done) {
		t.Fatal(err)
	}
	if got := recorded.String(); got != "video/audio_100.ts" {
		t.Fatalf("recorded %q, want video and the first audio segment", got)
	}
}

func TestWatchAVSegmentsCancelsPendingPlaylistOnFailure(t *testing.T) {
	previous := server.Config
	server.Config = &entity.Config{}
	t.Cleanup(func() { server.Config = previous })
	videoStarted := make(chan struct{})
	videoCanceled := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/video.m3u8":
			close(videoStarted)
			<-r.Context().Done()
			close(videoCanceled)
		case "/audio.m3u8":
			select {
			case <-videoStarted:
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
			case <-r.Context().Done():
			}
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	pl := Playlist{PlaylistURL: srv.URL + "/video.m3u8", AudioPlaylistURL: srv.URL + "/audio.m3u8"}
	err := pl.WatchAVSegments(ctx, nil, nil, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "audio: get playlist") || !strings.Contains(err.Error(), "503") {
		t.Fatalf("expected audio failure, got %v", err)
	}
	select {
	case <-videoCanceled:
	case <-ctx.Done():
		t.Fatal("video request was not canceled after audio failure")
	}
}

# Chaturbate DVR

A tool to record **multiple** Chaturbate streams. Supports macOS, Windows, Linux, and Docker. Favicon from [Twemoji](https://github.com/twitter/twemoji).

![Screenshot](assets/screenshot-main.png)

![Screenshot](assets/screenshot-settings.png)

&nbsp;

# Getting Started

Go to the [📦 Releases page](https://github.com/teacat/chaturbate-dvr/releases) and download the appropriate binary. (e.g., `x64_windows_chaturbate-dvr.exe`)

&nbsp;

## 🌐 Launching the Web UI

```bash
# Windows
$ x64_windows_chaturbate-dvr.exe

# macOS / Linux
$ ./x64_linux_chaturbate-dvr
```

Then visit [`http://localhost:8080`](http://localhost:8080) in your browser.

&nbsp;

## 💻 Using as a CLI Tool

```bash
# Windows
$ x64_windows_chaturbate-dvr.exe -u CHANNEL_USERNAME

# macOS / Linux
$ ./x64_linux_chaturbate-dvr -u CHANNEL_USERNAME
```

This starts recording immediately. The Web UI will be disabled.

&nbsp;

## 🐳 Running with Docker

Pre-built image `yamiodymel/chaturbate-dvr` from [Docker Hub](https://hub.docker.com/r/yamiodymel/chaturbate-dvr):

```bash
# Run the container and save videos to ./videos
$ docker run -d \
    --name my-dvr \
    -p 8080:8080 \
    -v "./videos:/usr/src/app/videos" \
    -v "./conf:/usr/src/app/conf" \
    yamiodymel/chaturbate-dvr
```

...Or build your own image using the Dockerfile in this repository.

```bash
# Build the image
$ docker build -t chaturbate-dvr .

# Run the container and save videos to ./videos
$ docker run -d \
    --name my-dvr \
    -p 8080:8080 \
    -v "./videos:/usr/src/app/videos" \
    -v "./conf:/usr/src/app/conf" \
    chaturbate-dvr
```

...Or use [`docker-compose.yml`](https://github.com/teacat/chaturbate-dvr/blob/master/docker-compose.yml):

```bash
$ docker-compose up
```

Then visit [`http://localhost:8080`](http://localhost:8080) in your browser.

&nbsp;

# 🧾 Command-Line Options

Available options:

```
--username value, -u value  The username of the channel to record
--admin-username value      Username for web authentication (optional)
--admin-password value      Password for web authentication (optional)
--framerate value           Desired framerate (FPS) (default: 30)
--resolution value          Desired resolution (e.g., 1080 for 1080p) (default: 1080)
--pattern value             Template for naming recorded videos (default: "videos/{{.Username}}_{{.Year}}-{{.Month}}-{{.Day}}_{{.Hour}}-{{.Minute}}-{{.Second}}{{if .Sequence}}_{{.Sequence}}{{end}}")
--max-duration value        Split video into segments every N minutes ('0' to disable) (default: 0)
--max-filesize value        Split video into segments every N MB ('0' to disable) (default: 0)
--port value, -p value      Port for the web interface and API (default: "8080")
--interval value            Check if the channel is online every N minutes (default: 1)
--cookies value             Cookies to use in the request (format: key=value; key2=value2)
--user-agent value          Custom User-Agent for the request
--domain value              Chaturbate domain to use (default: "https://chaturbate.global/")
--http3                     Try HTTP/3 from the first HTTPS media request (default: true)
--utls                      Use uTLS to mimic a browser TLS fingerprint instead of Go's crypto/tls (default: true)
--utls-fingerprint value    uTLS fingerprint to mimic: chrome, firefox, safari, ios, edge, android (used with --utls) (default: "chrome")
--compress                  Compress recorded .ts or .mp4 files to .mkv after recording
--auto-remux                Merge leftover .video/.audio files from a failed mux when a channel starts (default: true)
--help, -h                  show help
--version, -v               print the version
```

**Examples**:

```bash
# Record at 720p / 60fps
$ ./chaturbate-dvr -u yamiodymel -resolution 720 -framerate 60

# Split every 30 minutes
$ ./chaturbate-dvr -u yamiodymel -max-duration 30

# Split at 1024 MB
$ ./chaturbate-dvr -u yamiodymel -max-filesize 1024

# Custom filename format
$ ./chaturbate-dvr -u yamiodymel \
    -pattern "video/{{.Username}}/{{.Year}}-{{.Month}}-{{.Day}}_{{.Hour}}-{{.Minute}}-{{.Second}}_{{.Sequence}}"

# Enable compression to MKV after recording
$ ./chaturbate-dvr -u yamiodymel --compress

# Never merge leftovers automatically; use the Remux button instead
$ ./chaturbate-dvr -u yamiodymel --auto-remux=false

# uTLS (Chrome fingerprint) is on by default; use Go's TLS stack instead
$ ./chaturbate-dvr -u yamiodymel --utls=false

# Pick a different browser fingerprint
$ ./chaturbate-dvr -u yamiodymel --utls-fingerprint firefox
```

### HTTP/3 media transfers

When reporting a connection issue, include the three `[startup]` lines and the relevant error. The summary shows launch settings and recording defaults. Mention any later Web settings changes or channel overrides. Redact channel names and signed URLs from other logs.

HTTP/3 is enabled by default. In Web Settings, toggle **Use HTTP/3 (QUIC)** and click **Apply**. Changes take effect on the next media request and last until restart. To start with HTTP/3 disabled, pass `--http3=false` or set `HTTP3=false`.

The first HTTPS media GET tries QUIC directly on the original host and port. Playlists and segments share the connection. If the QUIC handshake fails or exceeds three seconds before the request is sent, the same request uses HTTPS over TCP. Room API requests keep their existing transport. HTTP/3 uses standard certificate verification and requires UDP connectivity.

If a proxy environment variable is set, HTTP/3 stays off. A QUIC transport failure puts that origin on HTTPS over TCP for one minute. Requests that may already have been sent are never replayed by the fallback. An HTTP 403 remains an error and never triggers a protocol switch. A successful upgrade logs the host and protocol without the signed URL.

> uTLS is enabled by default and connects over HTTP/1.1. Setting `HTTP_PROXY`, `HTTPS_PROXY`, or `ALL_PROXY` disables uTLS, even for hosts listed in `NO_PROXY`. Go uses `HTTP_PROXY`, `HTTPS_PROXY`, and `NO_PROXY` for routing. **Setting only `ALL_PROXY` leaves requests direct.** Lowercase names are also recognized.

_Note: In Web UI mode, these flags serve as default values for new channels._

&nbsp;

# 🍪 Cookies & User-Agent

You can set Cookies and User-Agent via the Web UI or command-line arguments.

![Settings](assets/screenshot-settings.png)

_Note: Use semicolons to separate multiple cookies, e.g., `key1=value1; key2=value2`._

&nbsp;

## ☁️ Bypass Cloudflare

1. Open [Chaturbate](https://chaturbate.com) in your browser and complete the Cloudflare check.

    (Keep refresh with F5 if the check doesn't appear)

2. **DevTools (F12)** → **Application** → **Cookies** → `https://chaturbate.com` → Copy the `cf_clearance` value

![sshot-2025-04-30-146](https://github.com/user-attachments/assets/69f4061b-29a2-48a7-ad57-0c86148805e2)

3. User-Agent can be found using [WhatIsMyBrowser](https://www.whatismybrowser.com/detect/what-is-my-user-agent/), now run with `-cookies` and `-user-agent`:

    ```bash
    $ ./chaturbate-dvr -u yamiodymel \
        -cookies "cf_clearance=PASTE_YOUR_CF_CLEARANCE_HERE" \
        -user-agent "PASTE_YOUR_USER_AGENT_HERE"
    ```

    Example:

    ```bash
    $ ./chaturbate-dvr -u yamiodymel \
        -cookies "cf_clearance=i975JyJSMZUuEj2kIqfaClPB2dLomx3.iYo6RO1IIRg-1746019135-1.2.1.1-2CX..." \
        -user-agent "Mozilla/5.0 (Windows NT 10.0; Win64; x64)..."
    ```

&nbsp;

## 🕵️ Record Private Shows

1. Login [Chaturbate](https://chaturbate.com) in your browser.

2. **DevTools (F12)** → **Application** → **Cookies** → `https://chaturbate.com` → Copy the `sessionid` value

3. Run with `-cookies`:

    ```bash
    $ ./chaturbate-dvr -u yamiodymel -cookies "sessionid=PASTE_YOUR_SESSIONID_HERE"
    ```

&nbsp;

# 📄 Filename Pattern

The format is based on [Go Template Syntax](https://pkg.go.dev/text/template), available variables are:

`{{.Username}}`, `{{.Year}}`, `{{.Month}}`, `{{.Day}}`, `{{.Hour}}`, `{{.Minute}}`, `{{.Second}}`, `{{.Sequence}}`

&nbsp;

Default it hides the sequence if it's zero.

```
Pattern: {{.Username}}_{{.Year}}-{{.Month}}-{{.Day}}_{{.Hour}}-{{.Minute}}-{{.Second}}{{if .Sequence}}_{{.Sequence}}{{end}}
 Output: yamiodymel_2024-01-02_13-45-00.ts    # Legacy HLS output
 Output: yamiodymel_2024-01-02_13-45-00_1.ts
```

**👀 or... The sequence can be shown even if it's zero.**

```
Pattern: {{.Username}}_{{.Year}}-{{.Month}}-{{.Day}}_{{.Hour}}-{{.Minute}}-{{.Second}}_{{.Sequence}}
 Output: yamiodymel_2024-01-02_13-45-00_0.ts
 Output: yamiodymel_2024-01-02_13-45-00_1.ts
```

**📁 or... Folder per each channel.**

```
Pattern: video/{{.Username}}/{{.Year}}-{{.Month}}-{{.Day}}_{{.Hour}}-{{.Minute}}-{{.Second}}_{{.Sequence}}
 Output: video/yamiodymel/2024-01-02_13-45-00_0.ts
```

_Note: output format follows the stream container: legacy HLS is saved as `.ts`, LL-HLS/fMP4 is saved as `.mp4`._

&nbsp;

# 🤔 Frequently Asked Questions

**Q: The program closes immediately on Windows.**

> Open it via **Command Prompt**, the error message should appear. If needed, [create an issue](https://github.com/teacat/chaturbate-dvr/issues).

&nbsp;

**Q: Error `listen tcp :8080: bind: An attempt was... by its access permissions`**

> The port `8080` is in use. Try another port with `-p 8123`, then visit [http://localhost:8123](http://localhost:8123).
>
> If that fails, run **Command Prompt** as Administrator and execute:
>
> ```bash
> $ net stop winnat
> $ net start winnat
> ```

&nbsp;

**Q: Error `A connection attempt failed... host has failed to respond`**

> Likely a network issue (e.g., VPN, firewall, or blocked by Chaturbate). This cannot be fixed by the program.

&nbsp;

**Q: Error `Channel was blocked by Cloudflare`**

> You've been temporarily blocked. See the [Cookies & User-Agent](#-cookies--user-agent) section to bypass.

&nbsp;

**Q: I have `.video.mp4` and `.audio.mp4` files that were never merged.**

> Chaturbate's LL-HLS streams deliver video and audio separately, so a recording is written as a `.video.mp4` / `.audio.mp4` pair and merged when it ends. If the merge fails -- or the program is killed mid-stream -- the pair is left on disk untouched, because it is the only copy of the recording.
>
> The DVR merges those leftovers for you: it scans for unmerged pairs whenever a channel starts (disable with `--auto-remux=false`), retrying fresh leftovers after their quiet period, and the channel panel has a **Remux Leftovers** button that scans on demand. Deleting a channel cancels its pending retry. Progress is reported in the channel log.
>
> A scan matches each leftover against the configured channels' `--pattern` values and skips files with more than one possible owner. Directory symlink aliases share the same ownership checks and merge lock. Peers in separate recording directories do not block one another. Remux supports direct date/time fields, username formatting, and `{{if .Sequence}}` conditions. Other template transformations are skipped with a log message; the source files are preserved.
>
> A pair is only merged once it has been untouched for a couple of minutes. New recordings use an unused filename, adding ` (1)`, ` (2)`, etc. when the pattern reuses a name, so recovery and compression cannot modify the new recording. Merges publish an MP4 only after checking its size and finding media samples in both tracks. Failed merges preserve the sidecars and any existing output. Recovery uses the same checks before treating an existing MP4 as complete.

&nbsp;

**Q: Is Proxy or SOCKS5 supported?**

> Yes. You can launch the program using the `HTTPS_PROXY` environment variable:
>
> ```bash
> $ HTTPS_PROXY="socks5://127.0.0.1:9050" ./chaturbate-dvr -u CHANNEL_USERNAME
> ```

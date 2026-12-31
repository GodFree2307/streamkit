# Repository Guidelines

## Project Structure

Open Stream Dashboard runs a loopback-only Go server (`127.0.0.1:8787`) with an embedded `web/` dashboard and OBS Browser Source overlays.

- `main.go` and `appinfo.go`: embed `web/`, serve `/favicon.ico`, `/app/info` (update check), and `GET /events` (SSE), enforce `Host`/`Origin`/`X-Frame-Options`, handle graceful shutdown, and run the optional Windows system tray loop (`-no-browser`, `-no-tray`).
- `internal/events`: thread-safe pub/sub event bus backing SSE.
- `internal/storage`: SQLite connection, sequential `PRAGMA user_version` migrations (v1–v6), KV settings, and Windows DPAPI `SealSecret`/`UnsealSecret` helpers (`secret_windows.go` / `secret_other.go`).
- `internal/settings`: overlay `fontSize` (`GET/PUT /settings`) and onboarding/UI mode (`GET/PUT /settings/onboarding`).
- `internal/twitch`: OAuth 2.0 + PKCE (optional built-in `DefaultClientID` + custom override + progressive scope upgrades `user:write:chat`, `channel:read:redemptions`), DPAPI token storage, and reusable EventSub WebSocket client.
- `internal/chat`: structured chat JSON, `POST /demo`, live EventSub chat adapter (`GET /chat/status`), 10,000-row SQLite history with soft deletes (`GET/DELETE /chat/history`), global bot filter (`GET/PUT /settings/bots`), and multi-screen configs (`/overlay/chat/<id>`, `/chat/screens`).
- `internal/themes`: built-in themes plus validated ZIP/folder custom theme packages served via `os.OpenRoot` with CSP.
- `internal/emotes`: Twitch/7TV/BTTV/FFZ catalog cache with HTTPS CDN allowlist and `EmoteCodes()` helper.
- `internal/bot`: command registry (`!commands`, `!ttsskip`), Unicode parser, single-pass templates, timers, 9 event auto-replies with 2-second burst spacing, and `/bot/*` routes.
- `internal/tts`: serial FIFO queue, moderation filters, pluggable Piper/Vosk/Yandex/Browser engines, Channel Point reward EventSub hook, `!ttsskip`, and `/overlay/tts` + `/tts/*` routes.
- `internal/tray`: cross-platform URL validation, `/app/tray`, Windows tray icon, browser launcher, and HKCU Run-key autostart (`tray_windows.go` / `tray_other.go`).
- `web/`: embedded HTML/CSS/JS dashboard (`index.html`, `twitch.js`, `screens.js`, `history.js`, `bot.js`, `tts.js`, `onboarding.js`, `theme-bridge.js`, `favicon.svg`) and overlays (`chat.html`, `tts.html`).

## Build, Test, and Local Development

Use Go 1.26 or later. Run these commands from the repository root.

- `go run . -no-browser -no-tray` starts the dashboard at `http://127.0.0.1:8787/`. Restart after editing embedded files.
- `go build -ldflags "-H=windowsgui" -o open-stream-dashboard.exe .` builds the Windows GUI executable.
- `go test -race -count=1 ./...` runs all tests with race detection.
- `go vet ./...` checks for common Go mistakes.

## Coding Style and Naming

Run `gofmt` on changed Go files. Use short, descriptive names and keep package-private identifiers lowercase. Use two spaces for JavaScript and CSS indentation. Render untrusted content strictly as text (`textContent` / `createTextNode`, never `innerHTML`). Keep the server bound to loopback and preserve host and origin checks.

## Testing

Use Go’s `testing` and `net/http/httptest` packages. Name tests after observable behavior, such as `TestDemoRejectsForeignOrigin`. For bug fixes, reproduce the failure in a test before applying the fix. For overlay changes, open the dashboard and `/chat.html` (or `/overlay/tts`) together and confirm behavior and zero console errors.

## Commits and Pull Requests

Use short imperative subjects such as `Add chat overlay preview`. Every AI-assisted commit must credit each participating AI with a separate `Co-authored-by` trailer. Leave a blank line before the trailers.

In pull requests, describe the change, link related issues, and list the checks you ran. Include screenshots for visible interface changes.

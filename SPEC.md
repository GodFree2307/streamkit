# Open Stream Dashboard Specification (`SPEC.md`)

Technical specification describing what Open Stream Dashboard guarantees at the completion of **Phase 1 (`1.1`–`1.8`)** and the contracts **Phase 2 (`2.1`–`2.5`)** and subsequent modules must follow. For the phase-by-phase breakdown see [ROADMAP.md](ROADMAP.md); for current execution status and sequencing decisions see [PLAN.md](PLAN.md).

## 1. Product Overview & Non-Goals

- **Purpose:** Free, local-first, open-source (`AGPL-3.0-only`) Windows 64-bit streamer dashboard and OBS Browser Source overlay suite for Twitch, shipped as a single self-contained GUI executable (`open-stream-dashboard.exe`, built with `-ldflags "-H=windowsgui"`) with embedded web assets and a native Windows system tray (`internal/tray`).
- **Core stack:** Go 1.26+, embedded `web/` static files, SQLite (`modernc.org/sqlite v1.64.0`), Twitch OAuth 2.0 + PKCE (`golang.org/x/oauth2 v0.38.0`), Windows DPAPI & Win32 tray/registry APIs (`golang.org/x/sys v0.49.0`, zero CGo), EventSub WebSocket (`github.com/coder/websocket v1.8.17`).
- **Twitch login UX:** Supports an optional built-in Public PKCE `DefaultClientID` (injectable via `-ldflags` or `OSD_TWITCH_CLIENT_ID`, no Client Secret required) for 1-click sign-in, while letting power users override it with their own Client ID under Advanced settings.
- **Non-goals:**
  - No paid subscriptions, license servers, or mandatory cloud backend.
  - No telemetry, analytics collection, or third-party data harvesting.
  - No binding to public or LAN network interfaces (`0.0.0.0`).
  - No server-side storage of Twitch Client Secrets (Public OAuth client with PKCE only).
  - No direct streaming support for non-Twitch platforms as primary chat/event sources (manual stream start/end markers in donation stats are planned for Phase 2.5).

## 2. System Architecture & Module Contract

```text
Browser Dashboard (web/index.html + web/{twitch,screens,history,bot,tts,onboarding}.js)
  │  HTTP (GET/POST/PUT/DELETE) + same-origin postMessage from preview <iframe>
  ▼
Loopback HTTP/SSE Server (main.go + appinfo.go, 127.0.0.1:8787)
  ├── internal/tray      Windows system tray, browser auto-launch, HKCU Run autostart (/app/tray)
  ├── internal/twitch    OAuth2 PKCE (DefaultClientID + upgrades), DPAPI session, EventSub WS
  ├── internal/settings  Overlay fontSize (/settings) & onboarding/UI mode (/settings/onboarding)
  ├── internal/chat      Structured chat, /demo, live EventSub adapter, history, bot filter, screens
  ├── internal/themes    4 built-in themes + validated ZIP/folder loader (os.OpenRoot + CSP)
  ├── internal/emotes    Twitch/7TV/BTTV/FFZ cache (6h TTL) + HTTPS allowlist + EmoteCodes()
  ├── internal/bot       Built-in command registry (!commands, !ttsskip), commands, timers, 9 replies
  ├── internal/tts       FIFO queue, filters, Piper/Vosk/Yandex/Browser engines, /overlay/tts
  ├── internal/storage   SQLite connection, v1–v6 migrations, SealSecret / UnsealSecret (DPAPI)
  └── internal/events    In-memory pub/sub Event Bus → GET /events (SSE)
  │
  ▼  SSE (text/event-stream)
OBS Browser Source Overlays (web/chat.html, /overlay/chat/<id>, web/tts.html, future /overlay/*)
```

### Package Layout & Dependencies

| Package | Responsibility | Depends on |
| --- | --- | --- |
| `main` (`main.go`, `appinfo.go`) | Embeds `web/`, mounts routes, serves `/favicon.ico` & `/app/info`, enforces `Host`/`Origin`/`X-Frame-Options`, runs `GET /events` SSE, parses `-no-browser`/`-no-tray`, runs tray lifecycle & graceful shutdown | `internal/{bot,chat,emotes,events,settings,storage,themes,tray,tts,twitch}` |
| `internal/events` | Thread-safe pub/sub `Bus` (`Subscribe`, `Publish`, buffer size 8 per subscriber) | stdlib only |
| `internal/storage` | SQLite open (`SetMaxOpenConns(1)`), `Migrate` (`PRAGMA user_version`, v1–v6), KV `Get`/`Set`, reusable DPAPI `SealSecret`/`UnsealSecret` (`secret_windows.go` / `secret_other.go`) | `modernc.org/sqlite`, `golang.org/x/sys` (Windows) |
| `internal/settings` | `GET/PUT /settings` (`fontSize`), `GET/PUT /settings/onboarding` (`completed`, `advancedMode`) | `internal/{events,storage}` |
| `internal/twitch` | `Auth` (OAuth2 PKCE, optional `DefaultClientID`, progressive scope upgrades `user:write:chat`, `channel:read:redemptions`, `HasScope`, `AccessToken`, `RefreshToken`, `OnChange`), DPAPI session storage, reusable `RunEventSub` WS client | `internal/storage`, `golang.org/x/oauth2`, `golang.org/x/sys`, `github.com/coder/websocket` |
| `internal/chat` | Structured chat JSON, `POST /demo`, `RegisterLive` (EventSub chat adapter + `GET /chat/status`), `10,000`-row history with soft deletes (`GET/DELETE /chat/history`), global `BotFilter` (`GET/PUT /settings/bots`), multi-screen configs (`/overlay/chat/<id>`, `/chat/screens`) | `internal/{events,storage,twitch}` |
| `internal/themes` | 4 built-in themes (`classic`, `compact`, `bubbles`, `ticker`) + validated ZIP/local-folder custom themes served via `os.OpenRoot` with CSP (`GET/POST/DELETE /themes`) | stdlib only |
| `internal/emotes` | 7TV/BTTV/FFZ global + channel catalog (`6h` mem/disk cache, `60s` offline retry), HTTPS CDN allowlist, `GET /emotes/catalog`, `POST /emotes/refresh`, `EmoteCodes()` | `internal/{events,twitch}` |
| `internal/bot` | Built-in command registry (`!commands`), Unicode parser/validator, single-pass template expansion, role hierarchy, cooldowns, timers (activity + live guard), 9 seeded event auto-replies, 2s burst pacing & self-loop guard (`/bot/*`) | `internal/{chat,events,storage,twitch}` |
| `internal/tts` | Serial FIFO queue, pause/skip/clear/watchdog, `!ttsskip`, chat & Channel Point filtering (rune-aligned emote stripping), Piper (1-click binary/voice installers + `CC BY-NC-SA 4.0` notice), lazy Vosk, BYOK Yandex (DPAPI), Browser Web Speech, `/overlay/tts` & `/tts/*` | `internal/{bot,chat,events,storage,twitch}` |
| `internal/tray` | Loopback/HTTPS URL validation, `GET/PUT /app/tray`, native Windows tray icon, `ShellExecuteW` browser launcher, HKCU Run-key autostart (`tray_windows.go` / `tray_other.go`) | `golang.org/x/sys` (Windows) |

### Architectural Rules

1. **Acyclic wiring.** Subsystems live under `internal/<module>` and expose `Register(...)` wired inside `handler`/`newHandler` in `main.go`.
2. **Write-before-publish.** Persistent mutations commit to SQLite under a mutex before publishing corresponding events to `events.Bus`.
3. **Lock-free callbacks.** Internal packages never hold mutexes while performing network I/O, disk synthesis, or invoking external listener callbacks (`Auth.OnChange`, `EventSubConfig.OnStatus`/`OnNotification`).
4. **Embedded assets.** All UI and overlay HTML/CSS/JS live under `web/` and are embedded via `//go:embed web`.
5. **Zero shell execution.** External TTS binaries (Piper, Vosk) are invoked exclusively via `exec.CommandContext` with direct argv slices.

## 3. Security & Privacy Invariants

- **Loopback binding:** Server binds exclusively to `127.0.0.1:8787`.
- **Host & Origin checks:**
  - Allowed `Host`: `127.0.0.1:8787`, plus narrow exception `localhost:8787` for `GET /twitch/callback` only.
  - Non-read-only methods (anything other than `GET`, `HEAD`, `OPTIONS`) require `Origin: http://127.0.0.1:8787`; otherwise return `403 Forbidden`.
- **Response headers:**
  - All responses: `X-Frame-Options: SAMEORIGIN`.
  - `GET /events`: `Content-Type: text/event-stream`, `Cache-Control: no-store`, `X-Accel-Buffering: no`.
  - Status/settings/auth/audio/TTS/bot/donation endpoints: `Cache-Control: no-store` (OAuth redirects also set `Referrer-Policy: no-referrer`).
- **Untrusted content rendering:**
  - All chat text, author names, reply bodies, bot templates, TTS strings, and future donation/quote/AI strings render strictly via DOM text nodes (`textContent` / `createTextNode`) — never `innerHTML`/`outerHTML`/`insertAdjacentHTML`/`document.write`.
  - Nickname colors must match `^#[0-9a-fA-F]{6}$` before styling.
  - Emote image URLs must pass strict HTTPS host allowlist (`static-cdn.jtvnw.net`, `cdn.7tv.app`, `cdn.betterttv.net`, `cdn.frankerfacez.com`).
  - Same-origin `postMessage` listeners verify `event.origin === location.origin`.
- **Safe archives, downloads & file serving:**
  - Custom theme ZIP/folder imports reject path traversal (`..`, absolute paths, symlinks), unsafe extensions, and archive bombs; served strictly via `os.OpenRoot` with CSP.
  - Piper binary/voice 1-click installers enforce HTTPS host allowlists (including redirect checks), size caps, atomic `.tmp` rename, and zip/tar traversal/symlink rejection.
  - `tray.ValidateBrowserURL` allows only loopback HTTP (`127.0.0.1`, `localhost`) or HTTPS URLs with no credentials or control characters.
  - `/app/info` accepts release links strictly starting with `https://github.com/`.
- **Secrets handling:**
  - Twitch sessions and BYOK API keys (Yandex SpeechKit, future donation/AI/social tokens) are protected with `storage.SealSecret` (Windows DPAPI `CryptProtectData` / `CryptUnprotectData`).
  - Outside Windows, `storage.SealSecret` returns `ErrSecretStorageUnavailable` and secrets remain strictly in-memory — never written to SQLite in plaintext.
  - Tokens and keys never appear in HTTP JSON responses, error messages, logs, or future portable backups.
- **Upcoming Phase 2 security rules:**
  - Donation provider API tokens/OAuth tokens sealed via `storage.SealSecret`.
  - Alert media uploads (`media/alerts/`) validated by safe filename, allowed media extension, and size cap; served via `os.OpenRoot`.
  - CSV exports (`2.5`) must neutralize spreadsheet formula-injection prefixes (`=`, `+`, `-`, `@`).

## 4. Data Persistence & SQLite Schema

- **Windows DB path:** `%APPDATA%\Open Stream Dashboard\open-stream-dashboard.db` (via `os.UserConfigDir()`).
- **Legacy path continuity:** Opens `%APPDATA%\StreamKit\streamkit.db` in place if present and the new DB file does not exist.
- **Connection settings:** `db.SetMaxOpenConns(1)` to avoid write-lock contention.
- **Migrations (`internal/storage.Migrate`):** Sequential `1..N`, atomic per version via `PRAGMA user_version`, rejects downgrades.

### Implemented Schema (v1–v6)

- **v1 (`settings`):** KV store holding `fontSize`, `twitch.client`, `twitch.session`, `bot_filter`, `bot.enabled`, and `ui.onboarding` (`{"completed":false,"advancedMode":false}`).
- **v2 (`chat_messages`):** `seq`, `id UNIQUE`, `source`, `author`, `login`, `color`, `badges_json`, `text`, `emotes_json`, `reply_json`, `timestamp`, `kind`, `deleted` + indexes `(timestamp DESC, seq DESC)` and `(login)`. `10,000`-row retention cap; `0` overlay backfill on reload.
- **v3–v4 (`chat_screens`):** Per-screen overlay config (`id`, `name`, `theme`, `font_size`, `line_height`, `max_messages`, `fade_seconds`, `highlight_roles`, `show_badges`, `show_timestamps`, `show_channel_events`, `hide_bots`, `show_twitch_emotes`, `show_7tv_emotes`, `show_bttv_emotes`, `show_ffz_emotes`, `emote_scale`, timestamps).
- **v5 (`bot_commands`, `bot_timers`, `bot_event_replies`):** Commands (+ `idx_bot_commands_group`), timers (`interval_seconds`, `min_chat_lines`, `only_when_live`, `enabled`), and 9 event auto-reply templates (disabled by default).
- **v6 (`tts_settings`, `tts_bans`):** Singleton TTS configuration (`yandex_key_sealed` DPAPI-only) and per-login mute list.

### Planned Schema — Phase 2 (`2.1`–`2.5`)

- **v7 (`2.1` Unified Ingestion):**
  - `donation_providers`: `provider PRIMARY KEY` (`donationalerts`, `donatepay_ru`, `donatepay_eu`, `donatex`, `fetta`), `enabled`, `config_json`, `secret_sealed`, `last_cursor`, `updated_at`.
  - `donations`: `id PRIMARY KEY`, `provider`, `external_id`, `UNIQUE(provider, external_id)`, `donor_name`, `amount REAL`, `currency`, `amount_base REAL`, `message`, `is_gift INTEGER`, `gift_name`, `gift_image_url`, `gift_price REAL`, `is_test INTEGER`, `excluded INTEGER`, `created_at`, `raw_json`.
  - `channel_events`: `id PRIMARY KEY`, `provider`, `external_id`, `UNIQUE(provider, external_id)`, `event_type` (`stream_online`, `stream_offline`, `follow`, `sub`, `resub`, `gift_sub`, `raid`, `bits`, `redemption`), `user_login`, `user_name`, `amount`, `currency`, `months`, `viewers`, `title`, `message`, `payload_json`, `is_test`, `created_at`.
- **v8+ (`2.2`–`2.5`):** `alert_rules`, `goal_settings`, `donate_stat_widgets`, `donor_aliases`, `donor_flags`, `manual_streams`.

## 5. HTTP & SSE API Specification

### Implemented Phase 1 Endpoints

| Group | Routes |
| --- | --- |
| App / Tray | `GET /favicon.ico`, `GET /favicon.svg`, `GET /app/info`, `GET/PUT /app/tray` |
| Settings | `GET/PUT /settings`, `GET/PUT /settings/onboarding`, `GET/PUT /settings/bots` |
| Twitch | `GET /twitch/status`, `POST /twitch/login`, `POST /twitch/upgrade`, `GET /twitch/callback`, `POST /twitch/logout` |
| Chat / Screens | `GET /`, `GET /chat.html`, `GET /overlay/chat/{id}`, `GET /events`, `POST /demo`, `GET /chat/status`, `GET/DELETE /chat/history`, `GET/POST/PUT/DELETE /chat/screens` |
| Themes / Emotes | `GET/POST/DELETE /themes`, `GET /emotes/catalog`, `POST /emotes/refresh` |
| Bot | `GET/POST/PUT/DELETE /bot/commands`, `GET/POST/PUT/DELETE /bot/timers`, `GET/PUT /bot/replies`, `GET/POST /bot/status` |
| TTS | `GET /overlay/tts`, `GET/PUT /tts/settings`, `GET /tts/status`, `POST /tts/{pause,skip,clear,test,complete}`, `GET /tts/audio/{id}`, `GET/POST/DELETE /tts/bans`, `GET /tts/voices`, `POST /tts/voices/install`, `POST /tts/piper/install` |

### Implemented SSE Topics (`GET /events`)

- `chat` (default unnamed message), `chat.delete`, `chat.clear`, `chat.status`
- `settings`, `screen.updated`, `emotes.updated`, `bot.status`
- `tts.play`, `tts.skip`, `tts.settings`, `tts.state`

Keep-alive `: ping\n\n` every `15s`; initial `: connected\n\n`; subscriber buffer capacity `8`.

### Phase 2.1 Canonical Event Contracts (To Implement)

To avoid duplicate EventSub sockets and keep `bot`, `tts`, `alerts`, `goal`, and `donatestats` decoupled, **`internal/donations` + unified Twitch channel EventSub** commit to SQLite first and publish:

- **`event: donation`** (consumed by `alerts`, `goal`, `donatestats`, and forwarded to `bot` as `ChannelEvent{Type: "donation"}`):
  ```json
  {
    "id": "don-...",
    "provider": "donationalerts | donatepay_ru | donatepay_eu | donatex | fetta | test | manual",
    "externalId": "provider-event-id",
    "donorName": "Alice",
    "amount": 500,
    "currency": "RUB",
    "amountBase": 500,
    "message": "За отличный стрим!",
    "isGift": false,
    "giftName": "",
    "giftImageUrl": "",
    "giftPrice": 0,
    "isTest": false,
    "createdAt": "2026-12-31T08:00:00Z"
  }
  ```
- **`event: channel.event`** (already consumed by `internal/bot.busLoop`!):
  `{"type":"stream_online|stream_offline|follow|sub|resub|gift_sub|raid|bits|donation","user":"...","amount":"...","currency":"...","months":0,"viewers":0,"title":"...","message":"..."}`
- **`event: channel.redemption`** (already consumed by `internal/tts.busLoop`!):
  `{"id":"...","rewardId":"...","rewardTitle":"...","userLogin":"...","userName":"...","userInput":"..."}`
- **`event: donations.status`**: per-provider connection state (`disconnected`, `connected`, `polling`, `error`), last event timestamp, and sanitized error (≤160 runes).

## 6. Twitch Integration & Progressive OAuth Scopes

- OAuth 2.0 + PKCE (`S256`), single-use `state`, 10-minute deadline, `force_verify=true`.
- Progressive upgrades via `POST /twitch/upgrade` preserve active sessions on cancel/failure.
- Reusable `internal/twitch.RunEventSub` supports seamless `session_reconnect`, `message_id` dedup (256-entry ring+map), and exponential backoff (`1s → 30s`, reset only after `session_keepalive`/`notification`).

| Phase / Sub-Stage | Scope | Status | Purpose |
| --- | --- | --- | --- |
| 0 / 1.2 | `user:read:chat` | Implemented | Live chat & moderation events |
| 1.6 | `user:write:chat` | Implemented | Chat bot replies, timers, auto-replies |
| 1.7 / 2.1 | `channel:read:redemptions` | Implemented | Channel Point reward triggers |
| 2.1 | `moderator:read:followers`, `channel:read:subscriptions`, `bits:read` | Queued for 2.1 | Follows, subs/resubs/gifts, bits/cheers |
| 3.5 | `channel:read:polls`, `channel:read:predictions` | Planned | Live polls & predictions overlay |
| 4.1 / 4.3 / 4.6 | `channel:manage:redemptions` | Planned | Create/bind/toggle rewards |
| 4.5 | `channel:manage:schedule`, `channel:manage:broadcast` | Planned | Schedule sync & auto-category |

## 7. Quality & Verification Gates

Every change must satisfy:

- `gofmt -l .` produces empty output.
- `go vet ./...` exits `0`.
- `GOOS=windows GOARCH=amd64 go build -ldflags "-H=windowsgui" -o /dev/null .` exits `0`.
- `go test -race -count=1 ./...` exits `0`.
- Zero unsafe DOM sinks (`innerHTML`, `outerHTML`, `insertAdjacentHTML`, `document.write`) in `web/`.
- Live browser check against `http://127.0.0.1:8787/` (and relevant overlay URL) confirming zero console errors.
- Commits use short imperative subjects with separate `Co-authored-by` trailers after a blank line.

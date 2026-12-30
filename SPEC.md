# Open Stream Dashboard Specification (`SPEC.md`)

Technical specification describing what Open Stream Dashboard guarantees today (as of `6fd70dc`) and the contracts future modules must follow. For the phase-by-phase breakdown see [ROADMAP.md](ROADMAP.md); for current execution status and sequencing decisions see [PLAN.md](PLAN.md).

## 1. Product Overview & Non-Goals

- **Purpose:** Free, local-first, open-source (`AGPL-3.0-only`) Windows 64-bit streamer dashboard and OBS Browser Source overlay suite for Twitch, shipped as a single self-contained binary (`open-stream-dashboard.exe`) with embedded web assets.
- **Core stack:** Go 1.26+, embedded `web/` static files, SQLite (`modernc.org/sqlite v1.64.0`), Twitch OAuth 2.0 + PKCE (`golang.org/x/oauth2 v0.38.0`), Windows DPAPI (`golang.org/x/sys v0.49.0`), EventSub WebSocket (`github.com/coder/websocket v1.8.17`).
- **Non-goals:**
  - No paid subscriptions, license servers, or mandatory cloud backend.
  - No telemetry, analytics collection, or third-party data harvesting.
  - No binding to public or LAN network interfaces (`0.0.0.0`).
  - No server-side storage of Twitch Client Secrets (Public OAuth client with PKCE only).
  - No direct streaming support for non-Twitch platforms as primary chat/event sources (manual stream start/end markers in donation stats are planned for Phase 2.5).

## 2. System Architecture & Module Contract

```text
Browser Dashboard (web/index.html + web/twitch.js)
  │  HTTP (GET/POST/PUT) + same-origin postMessage from preview <iframe>
  ▼
Loopback HTTP/SSE Server (main.go, 127.0.0.1:8787)
  ├── internal/twitch    OAuth2 PKCE, token refresh, DPAPI sealing, EventSub WS client
  ├── internal/chat      Demo endpoint, Twitch chat adapter, moderation & status events
  ├── internal/settings  Persistent overlay settings (fontSize)
  ├── internal/storage   SQLite connection & PRAGMA user_version migrations
  └── internal/events    In-memory pub/sub Event Bus → GET /events (SSE)
  │
  ▼  SSE (text/event-stream)
OBS Browser Source Overlays (web/chat.html, future /overlay/*)
```

### Package Layout & Dependencies

| Package | Responsibility | Depends on |
| --- | --- | --- |
| `main` | Embeds `web/`, mounts routes, enforces `Host`/`Origin`/`X-Frame-Options`, runs `GET /events` SSE, selects DB path | `internal/{chat,events,settings,storage,twitch}` |
| `internal/events` | Thread-safe pub/sub `Bus` (`Subscribe`, `Publish`, buffer size 8 per subscriber) | stdlib only |
| `internal/storage` | SQLite open (`SetMaxOpenConns(1)`), `Migrate` (`PRAGMA user_version`), KV `Get`/`Set` | `modernc.org/sqlite` |
| `internal/settings` | `GET /settings`, `PUT /settings`, serialized SQLite-then-bus updates | `internal/{events,storage}` |
| `internal/twitch` | `Auth` (OAuth2 PKCE, `Session`, `AccessToken`, `RefreshToken`, `OnChange`), DPAPI session seal/unseal, reusable `RunEventSub` WS client | `internal/storage`, `golang.org/x/oauth2`, `golang.org/x/sys`, `github.com/coder/websocket` |
| `internal/chat` | Structured chat schema, `POST /demo`, `RegisterLive` (EventSub chat adapter + `GET /chat/status`) | `internal/{events,twitch}` |

### Architectural Rules

1. **Acyclic wiring.** Subsystems live under `internal/<module>` and expose `Register(...)` wired inside `handler`/`newHandler` in `main.go`.
2. **Write-before-publish.** Persistent mutations commit to SQLite under a mutex before publishing corresponding events to `events.Bus` (so concurrent readers never observe uncommitted or reordered state).
3. **Lock-free callbacks.** Internal packages never hold mutexes while performing network I/O or invoking external listener callbacks (`Auth.OnChange`, `EventSubConfig.OnStatus`/`OnNotification`).
4. **Embedded assets.** All UI and overlay HTML/CSS/JS live under `web/` and are embedded via `//go:embed web`.

## 3. Security & Privacy Invariants

- **Loopback binding:** Server binds exclusively to `127.0.0.1:8787`.
- **Host & Origin checks:**
  - Allowed `Host`: `127.0.0.1:8787`, plus narrow exception `localhost:8787` for `GET /twitch/callback` only.
  - Non-read-only methods (anything other than `GET`, `HEAD`, `OPTIONS`) require `Origin: http://127.0.0.1:8787`; otherwise return `403 Forbidden`.
- **Response headers:**
  - All responses: `X-Frame-Options: SAMEORIGIN`.
  - `GET /events`: `Content-Type: text/event-stream`, `Cache-Control: no-store`, `X-Accel-Buffering: no`.
  - `/twitch/status`, `/chat/status`, OAuth redirects: `Cache-Control: no-store` (redirects also set `Referrer-Policy: no-referrer`).
- **Untrusted content rendering:**
  - All chat text, author names, reply bodies, and future donation/quote/AI strings render strictly via DOM text nodes (`textContent`) — never `innerHTML`.
  - Nickname colors must match `^#[0-9a-fA-F]{6}$` on both server and client before styling.
  - Emote IDs must match `^[a-zA-Z0-9_-]+$` before constructing `https://static-cdn.jtvnw.net/emoticons/v2/<id>/default/dark/2.0` URLs.
  - DOM deletions iterate `Array.from(chat.children)` comparing `dataset.id` / `dataset.login` directly — never CSS selector string interpolation.
  - Same-origin `postMessage` listeners verify `event.origin === location.origin`.
- **Future untrusted inputs:**
  - Custom theme ZIP uploads (Phase 1.4+) must reject path traversal (`zip slip`), symlinks, and excessive archive/file sizes.
  - CSV exports (Phase 2.5) must neutralize formula-injection prefixes (`=`, `+`, `-`, `@`).
- **Secrets handling:**
  - Twitch session tokens are sealed using Windows DPAPI (`CryptProtectData` / `CryptUnprotectData`) before saving to SQLite; outside Windows they remain in-memory only.
  - Tokens never appear in HTTP status responses, error strings, logs, or future portable backups.
  - BYOK API keys and provider tokens (future phases) follow the same DPAPI sealing rule.

## 4. Data Persistence & SQLite Schema

- **Windows DB path:** `%APPDATA%\Open Stream Dashboard\open-stream-dashboard.db` (via `os.UserConfigDir()`).
- **Legacy path continuity:** If the new DB file does not exist and `%APPDATA%\StreamKit\streamkit.db` exists, the server opens the legacy DB in place without copying credential files.
- **Connection settings:** `db.SetMaxOpenConns(1)` to avoid SQLite write-lock contention.
- **Migrations (`internal/storage.Migrate`):**
  - Sequential versions (`1, 2, ..., N`), non-empty SQL statements.
  - Current version read from `PRAGMA user_version`.
  - Refuses downgrades (`current > len(migrations)`).
  - Each pending migration executes `m.SQL` and `PRAGMA user_version = m.Version` atomically in a transaction; failures roll back completely.

### Implemented Schema (v1)

```sql
CREATE TABLE IF NOT EXISTS settings (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
```

| Key | Format | Owner |
| --- | --- | --- |
| `fontSize` | Integer string `"12"`..`"64"` (default `20`) | `internal/settings` |
| `twitch.client` | Twitch Public Client ID (`[a-zA-Z0-9]{10,64}`) | `internal/twitch` |
| `twitch.session` | Base64 DPAPI-sealed JSON token (empty string on logout; Windows only) | `internal/twitch` |

### Planned Schema Additions (Overview)

- **1.3:** `chat_messages` (indexed on `timestamp` and `login`, soft-delete `deleted` flag, `10,000`-row retention cap, no overlay backfill on reload), `bot_filter` setting (built-in default bot list + custom nicknames).
- **1.4–1.7:** `chat_screens`, `bot_commands`, `bot_timers`, `bot_event_replies`, `tts_settings`, `tts_bans`.
- **2.x:** `donations`, `channel_events` (unique `(provider, external_id)`), `alert_rules`, `goal_settings`, `donate_stat_widgets`, `donor_aliases`, `donor_flags`, `manual_streams`.
- **3.x:** `obs_profiles`, `counters`, `counter_bindings`, `counter_log`, `special_overlay_settings`, `credits_settings`.
- **4.x:** `quotes`, `media_items`, `media_queue`, `achievements`, `viewer_achievements`, `gacha_*`, `ai_*`, `schedule_*`, `announce_*`, `vtube_rules`.

## 5. HTTP & SSE API Specification

### Implemented HTTP Endpoints

| Method & Path | Host / Origin Rule | Request Body / Validation | Responses |
| --- | --- | --- | --- |
| `GET /` | `127.0.0.1:8787` | Embedded static files (`web/`) | `200`, `404`, `403` |
| `GET /chat.html` | `127.0.0.1:8787` | Transparent OBS chat overlay | `200`, `403` |
| `GET /events` | `127.0.0.1:8787` | Server-Sent Events stream | `200 text/event-stream`, `403` |
| `GET /settings` | `127.0.0.1:8787` | — | `200 {"fontSize":20}`, `500` |
| `PUT /settings` | `127.0.0.1:8787` + `Origin` | JSON `{"fontSize":12..64}`, max 1024 B, `DisallowUnknownFields`, no trailing JSON | `200` JSON, `400`, `403`, `500` |
| `POST /demo` | `127.0.0.1:8787` + `Origin` | Empty body OR JSON `{author,color,text,kind}`, max 4096 B, `DisallowUnknownFields`, no trailing JSON; `author` ≤40 runes (no ASCII control/DEL), `color` `#RRGGBB`, `kind` ∈ `{chat,action,system}`, `text` ≤500 runes (non-whitespace if provided, no `\x00`) | `204`, `400`, `403`, `500` |
| `GET /chat/status` | `127.0.0.1:8787` | — | `200` JSON `chat.Status` (`no-store`), `403` |
| `GET /twitch/status` | `127.0.0.1:8787` | — | `200 {"clientId","userId","login","problem","session"}` (`no-store`, no tokens), `403` |
| `POST /twitch/login` | `127.0.0.1:8787` + `Origin` | Form `clientId` (`[a-zA-Z0-9]{10,64}`), max 1024 B | `303` to Twitch authorize or `/#<problem>`, `403` |
| `GET /twitch/callback` | `localhost:8787` or `127.0.0.1:8787` | Query `state`, `code` / `error` (10-min single-use state) | `303` to `http://127.0.0.1:8787/#<result>`, `403` |
| `POST /twitch/logout` | `127.0.0.1:8787` + `Origin` | — | `303` to `/#logout`, `/#local`, or `/#storage`, `403` |

### SSE Framing & Keep-Alive Contract (`GET /events`)

- Initial comment frame: `: connected\n\n` (flushed immediately).
- Keep-alive comment frame: `: ping\n\n` every `15s`.
- Multiline payloads split `\r\n`, `\r`, and `\n` into separate `data: ` lines so embedded newlines cannot spoof `event:` headers.
- Topic `"chat"` emits as the default SSE message (no `event:` line); all other topics emit `event: <topic>\n`.
- Lagging subscribers (buffered channel capacity `8` full) are closed immediately so `EventSource` reconnects and resyncs state from HTTP (`GET /settings`, etc.).

### Implemented SSE Event Schemas

- **Default (`topic: "chat"`):**
  ```json
  {
    "id": "demo-... or Twitch message_id",
    "source": "demo | twitch",
    "author": "DisplayName",
    "login": "lowercase_login (optional)",
    "color": "#abf2d0 (optional, #RRGGBB)",
    "badges": ["moderator", "subscriber"],
    "text": "Message body (may contain \\n)",
    "emotes": [{"id": "25", "name": "Kappa", "url": "https://static-cdn.jtvnw.net/emoticons/v2/25/default/dark/2.0", "start": 7, "end": 12}],
    "replyTo": {"messageId": "...", "author": "Host", "text": "..."},
    "timestamp": "2026-12-30T18:00:00Z",
    "kind": "chat | action | system"
  }
  ```
- **`event: settings`:** `{"fontSize": 24}`
- **`event: chat.delete`:** `{"messageId": "..."}` or `{"login": "lowercase_login"}`
- **`event: chat.clear`:** `{}`
- **`event: chat.status`:** `{"state": "disconnected|connecting|connected|reconnecting", "channel": "login", "reconnectCount": 0, "lastError": "..."}`

### Dashboard ↔ Preview `<iframe>` Bridge

- `web/index.html` does **not** open a duplicate `EventSource('/events')`.
- `web/chat.html` forwards `chat.status` events to `window.parent` via `postMessage({ type: 'chat.status', data: event.data }, location.origin)`.
- `web/index.html` performs an initial `fetch('/chat/status', { cache: 'no-store' })` and accepts forwarded updates only when `event.origin === location.origin`.

## 6. Twitch Integration Specification

### OAuth 2.0 + PKCE (`internal/twitch/auth.go`)

- Public client (`Client Type: Public`, no Client Secret), redirect URL `http://localhost:8787/twitch/callback`.
- Authorization Code Grant with `S256` PKCE challenge, single-use random `state`, 10-minute deadline, and `force_verify=true`.
- Token validation hits `https://id.twitch.tv/oauth2/validate` on login, on startup/monitor tick (every minute, re-check at least every 59 minutes or before expiry), and on `AccessToken` / `RefreshToken`.
- On `401` validation, rotates refresh token once, persists updated token (DPAPI on Windows), and re-validates; on permanent rejection (`400`/`401`), clears local session and sets `problem: "expired"`.
- `logout` clears local storage and emits inactive `Session` **before** calling `/oauth2/revoke` outside `Auth.mu`.

### EventSub WebSocket (`internal/twitch/eventsub.go`)

- Endpoint: `wss://eventsub.wss.twitch.tv/ws?keepalive_timeout_seconds=30` (read limit `1 MiB`).
- Subscriptions API: `https://api.twitch.tv/helix/eventsub/subscriptions` with `Authorization: Bearer <token>` and `Client-Id: <clientID>`. On `401`, invokes `RefreshToken` once and retries.
- Active v1 subscriptions for Phase 1.2 (all with `broadcaster_user_id == user_id == session.UserID`):
  - `channel.chat.message`
  - `channel.chat.message_delete`
  - `channel.chat.clear`
  - `channel.chat.clear_user_messages`
- Handles `session_welcome`, `session_keepalive`, `notification` (256-entry ring+map dedup on `metadata.message_id`), `session_reconnect` (seamless handoff dialing `reconnect_url` verbatim **without** re-posting subscriptions; old socket closed only after new `session_welcome`), and `revocation`.
- Exponential reconnect backoff: `1s → 2s → ... → 30s`; resets to `1s` **only** after receiving at least one `session_keepalive` or `notification` on the session.
- Chat mapping (`internal/chat/twitch.go`): converts UTF-8 rune offsets for emote fragments, strips `\x01ACTION ...\x01` wrappers (`kind: "action"`) with adjusted rune offsets, normalizes timestamps to RFC3339 UTC, sanitizes `LastError` to ≤160 runes.

### Progressive OAuth Scope Plan

| Phase / Sub-Stage | Scope Added | Purpose |
| --- | --- | --- |
| 0 / 1.2 (active) | `user:read:chat` | Read live chat & moderation events |
| 1.6 | `user:write:chat` (opt. `user:bot`) | Send chat bot replies, timers, auto-replies |
| 1.7 / 2.1 | `channel:read:redemptions` | Channel Point reward triggers |
| 2.1 | `moderator:read:followers`, `channel:read:subscriptions`, `bits:read` | Twitch EventSub channel alerts |
| 3.5 | `channel:read:polls`, `channel:read:predictions` | Live polls & predictions overlay |
| 4.1 / 4.3 / 4.6 | `channel:manage:redemptions` | Create/bind/toggle Channel Point rewards |
| 4.5 | `channel:manage:schedule`, `channel:manage:broadcast` | Schedule sync & auto-category updates |

## 7. Planned Module Contracts Summary

Full per-sub-stage deliverables and acceptance criteria live in [ROADMAP.md](ROADMAP.md):

- **Phase 1 remainder (`1.3`–`1.7`):** chat history + shared bot filter (`internal/chat`), multi-screen chat & safe custom theme loader (`internal/themes`), emote fetcher/DOM builder for Twitch/7TV/BTTV/FFZ (`internal/emotes`), centralized command/timer/reply bot (`internal/bot`), audio-only TTS overlay with Piper/Vosk/BYOK Yandex SpeechKit (`internal/tts`).
- **Phase 2 (`2.1`–`2.5`):** deduplicated donation & Twitch event ledger (`DonationAlerts`, `DonatePay.ru/.eu`, `DonateX`, `Fetta`), tiered alerts overlay, fundraising goal bar, leaderboard/record widgets & stream summaries, history curation & formula-safe CSV export.
- **Phase 3 (`3.1`–`3.6`):** OBS WebSocket v5 multi-PC client & Browser Docks, counters/timers/persistent subathon, stream-end countdown & raid overlay, end-of-stream credits with social PNG export (4:5, 1:1, 9:16), live polls/predictions overlay, `VACUUM INTO` backups with selective restore excluding DPAPI secrets.
- **Phase 4 (`4.1`–`4.6`):** quote book & media queue, viewer achievements engine, collectible card gacha, BYOK/local AI tools (OpenRouter, OpenAI, Anthropic, Gemini, LM Studio/Ollama, Stable Diffusion), schedule/Windows auto-category/social announcements (Telegram, Discord, VK, JSON webhook), and VTube Studio local WS API (`:8001`).

## 8. Quality & Verification Gates

Every change must satisfy:

- `gofmt -l .` produces empty output.
- `go test -race -count=1 ./...` exits `0`.
- `go vet ./...` exits `0`.
- `GOOS=windows GOARCH=amd64 go build -o /dev/null .` exits `0`.
- Behavior-named Go tests using `testing` and `net/http/httptest` (reproduce bugs before fixing).
- For overlay/UI changes: open `http://127.0.0.1:8787/` and `http://127.0.0.1:8787/chat.html` together and confirm synchronized updates.
- Commits use short imperative subjects and include separate `Co-authored-by` trailers after a blank line for participating AI assistants.

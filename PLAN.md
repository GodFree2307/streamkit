# Open Stream Dashboard Execution Plan (`PLAN.md`)

Living snapshot of completed work, known polish items, next executable tasks, and sequencing decisions. Technical invariants live in [SPEC.md](SPEC.md); full feature scope lives in [ROADMAP.md](ROADMAP.md).

## 1. Current Project Snapshot (2026-12-31)

- **Fork (`GodFree2307/streamkit`):** `origin/main` at `3a6b33a` — merged PRs:
  - `docs/roadmap`: initial roadmap & link from `README.md`.
  - `docs/roadmap-sub-stages`: expanded English `ROADMAP.md` with Phase 0 + detailed sub-stages (`1.1`–`4.6`).
  - `1.1` (`feat/1.1-structured-chat-core`, `c0ab8a6`): SQLite migration runner, Twitch `Auth` session API, structured JSON chat schema, validated custom `POST /demo`, SSE `: ping`, safe text-only `web/chat.html`.
  - `1.2` (`feat/1.2-live-twitch-chat`, `51108ff`): `internal/twitch/eventsub.go` (`github.com/coder/websocket v1.8.17`), `RefreshToken`, `internal/chat/twitch.go` (live EventSub chat + moderation events + `GET /chat/status`), `X-Accel-Buffering: no`, `postMessage` status bridge.
  - `docs/spec-and-plan` (`fd824da`): `SPEC.md` and `PLAN.md` with locked Phase 1 sequencing and `1.3` decisions.
  - `1.3` (`feat/1.3-chat-history-and-bot-filter`, `ee4100f`): SQLite migration v2 (`chat_messages`), `10,000`-row retention cap, soft-delete flags, History tab with Unicode search, shared bot filter (`GET/PUT /settings/bots`).
  - `1.4` (`feat/1.4-multiscreen-chat-and-themes`, `1b6168f`): SQLite migration v3 (`chat_screens`), `/overlay/chat/<id>`, 4 built-in themes (`classic`, `compact`, `bubbles`, `ticker`), ZIP/folder custom theme loader with strict validation & `os.OpenRoot` CSP serving, `web/theme-bridge.js`, `web/screens.js`.
- **Open PRs on `GodFree2307/streamkit`:**
  - PR `#8` (`feat/1.5-emotes-and-gifs` → `main`, `126befb`): Twitch, 7TV, BTTV, and FFZ emote caching & safe `<img>` rendering (SQLite migration v4).
  - PR `#9` (`feat/1.6-chat-bot` → `feat/1.5-emotes-and-gifs`, `0172d51`): local chat bot with built-in command registry, custom commands, timers, 9 event auto-replies with 2s burst spacing, progressive `user:write:chat` upgrade, and Chat Bot dashboard tab (SQLite migration v5).
- **What works today (across `main` + open Phase 1 PRs):**
  - Single-binary Go server on `127.0.0.1:8787` with `Host`/`Origin`/`X-Frame-Options` protection.
  - Twitch OAuth 2.0 + PKCE login/refresh/logout (`user:read:chat` + progressive `user:write:chat` upgrade in PR `#9`), Windows DPAPI session storage.
  - Live Twitch chat & moderation ingestion over EventSub WebSocket with reconnect/backoff and status indicator.
  - Local chat history (`10,000`-message cap, soft-deletes, Unicode search) and shared configurable bot filter.
  - Multi-screen chat overlays (`/overlay/chat/<id>` + `/chat.html` alias) with 4 built-in themes and sandboxed ZIP/folder custom themes.
  - PR `#8`: Twitch, 7TV, BTTV, and FFZ emote catalog caching (`6h` TTL + manual refresh) and safe DOM rendering.
  - PR `#9`: Local chat bot (`!commands`, custom commands with roles/cooldowns/variables, timers with activity & live guards, 9 event auto-replies, pause/resume toggle).

## 2. Known Minor Polish / Tech Debt Items (Folded into `1.8`)

All remaining Phase 1 housekeeping items are folded into Sub-stage **`1.8` — Streamer Onboarding, UX Polish & Windows Packaging**:

- [ ] **`README.md` line 19 is outdated:** still says live Twitch messages are not displayed yet.
- [ ] **`AGENTS.md` `Project Structure` is outdated:** still describes the original single-file layout without `internal/*` packages and new `web/*.js` assets.
- [ ] **Preview `<iframe>` background:** `web/index.html` sets `color-scheme: dark`, while `web/chat.html` omits explicit dark/transparent background hints, causing Chromium to paint an opaque white backdrop over the checkerboard inside the dashboard preview.
- [ ] **Missing favicon:** serve `/favicon.ico` to eliminate intermittent `404` console logs.
- [ ] **Remote sandbox SSE verification note:** real-TCP tests and server logs confirm `/events` flushes frames cleanly; confirm visually once on a local Windows PC with live Twitch chat + OBS Browser Source.

## 3. Delivery Workflow

1. **One sub-stage = one branch = one PR.** Branch `feat/<id>-<slug>` off latest `main` in `GodFree2307/streamkit` (or stack explicitly when a dependency PR is still open).
2. **Keep specs current.** Mark checkboxes in `ROADMAP.md`, update `SPEC.md` when contracts/schemas/endpoints change, and refresh `PLAN.md` snapshot after merges.
3. **Verification gate per PR:** `gofmt -l .`, `go test -race -count=1 ./...`, `go vet ./...`, `GOOS=windows GOARCH=amd64 go build -o /dev/null .`, forbidden-terms scan, safe DOM scan, plus live browser UI check for visible changes.
4. **Commit rule:** Short imperative subject + blank line + `Co-authored-by` trailer(s).

## 4. Active Milestone — Remaining Phase 1 (`1.7`–`1.8`)

### Locked Decisions from Completed / In-Review Sub-Stages (`1.3`–`1.6`)

- **`1.3` History & Bot Filter:** `10,000`-message retention cap; `0` overlay backfill on reload; soft-delete `deleted = 1` flag in SQLite; built-in default bot list (`nightbot`, `streamelements`, `moobot`, `fossabot`, `wizebot`, `streamlabs`, `sery_bot`) with toggle support + custom nicknames.
- **`1.4` Multi-Screen & Themes:** 4 built-in themes + ZIP/local-folder custom theme loader shipped together; `isBot` carried on `chat.Message` for per-screen bot filtering.
- **`1.5` Emotes:** All 4 providers (Twitch, 7TV, BTTV, FFZ) enabled by default, `6h` mem+disk cache (`60s` offline retry), manual refresh button, strict HTTPS host allowlist.
- **`1.6` Chat Bot:** Same broadcaster identity first with progressive `POST /twitch/upgrade` (`user:write:chat`), preserving active session on cancel/failure; 2-second burst spacing; 9 event auto-replies disabled by default.

### Next Up: `1.7` — Chat Text-to-Speech (TTS)

- **Goal:** Read selected chat messages aloud via an independent audio-only OBS Browser Source (`/overlay/tts`).
- **Key UX priority:** Offer **1-click Piper voice model download & install** directly from the dashboard (no manual archive extraction or file copying), clear CC BY-NC-SA license notice for applicable voices, and simple role/ban/length presets; keep heavy **Vosk TTS** optional and **Yandex SpeechKit** BYOK (DPAPI-protected key).
- **Planned scope:** `internal/tts` playback queue with pause/resume, skip button, `!ttsskip` bot command, triggers (all messages, command prefix, optional Channel Point reward), moderation filters, and `/overlay/tts` audio-only source.

### New Sub-Stage: `1.8` — Streamer Onboarding, UX Polish & Windows Packaging

- **Goal:** Remove every technical barrier for non-technical Windows streamers so setup takes under 2 minutes with zero terminal or Twitch Developer Console steps.
- **Scope:**
  1. **One-click Twitch login:** optional built-in default Public PKCE Twitch `Client ID` (no Client Secret required), with manual Client ID override tucked under **Advanced settings**.
  2. **Windows tray & no console window:** `internal/tray` system tray icon (`Open Dashboard`, `Autostart with Windows`, `Quit`), `-H=windowsgui` release build flag, and automatic launch of `http://127.0.0.1:8787/` in the default browser (headless no-op off Windows).
  3. **3-step first-run setup wizard:** `1. Connect Twitch → 2. Copy link into OBS Browser Source → 3. Send test message`, persisted in SQLite (`onboarding.completed`) and reopenable from Settings.
  4. **Sidebar UI & Simple vs. Advanced disclosure:** left sidebar navigation replacing top tabs; hide `slug`, local folder paths, raw OAuth scopes, and manual Client ID under **Advanced**; display minutes & quick presets instead of raw seconds; add clickable variable chips (`{user}`, `{uptime}`, etc.) and 1-click starter command/timer templates (`!discord`, `!tg`, `!uptime`).
  5. **Polish & Windows Releases:** serve `/favicon.ico`, fix preview `<iframe>` dark-mode transparent backdrop, refresh `README.md` & `AGENTS.md`, publish signed/tagged Windows 64-bit `open-stream-dashboard.exe` builds via GitHub Actions Releases, and show a non-intrusive "new version available" banner.

### Streamer-First UX Rules (Applies to `1.7`+ and Phases 2–4)

- Ship working defaults and 1-click presets in every new module — never open onto an empty technical form.
- Put rare/technical controls (raw scopes, custom paths, slugs, webhooks, manual ports) inside **Расширенные настройки** (Advanced).
- Use plain Russian labels and human-friendly units (minutes, percentages, pixel presets) instead of developer jargon.
- Provide clickable template variable chips wherever templates are edited.
- Auto-detect local tools (OBS WebSocket, VTube Studio) and offer 1-click downloads for optional local models (e.g. Piper voices).

## 5. Delivery Sequence (Locked)

- **Selected / Locked — Option A — Strict Phase Order (extended with `1.8`):**
  `1.3` (done) → `1.4` (done) → `1.5` (PR `#8`) → `1.6` (PR `#9`) → **`1.7` (TTS)** → **`1.8` (Streamer Onboarding, UX & Packaging)** → Phase 2 (Donations/Alerts) → Phase 3 (OBS/Counters/Credits/Polls/Backups) → Phase 4 (Media/Achievements/Gacha/AI/Schedule/VTS).

## 6. Progress Tracker

| Phase | Done | Total | Current / Next |
| --- | --- | --- | --- |
| Phase 0 — Baseline Prototype | 7 items | 7 items | Done (`b3fab95`) |
| Phase 1 — Live Chat, Emotes, Bot, TTS & UX | 4 | 8 | `1.1`–`1.4` ✅, `1.5` PR `#8`, `1.6` PR `#9` → **Next: `1.7`, `1.8`** |
| Phase 2 — Donations, Alerts, Goals & Stats | 0 | 5 | `2.1`–`2.5` Planned |
| Phase 3 — OBS, Counters, Credits, Polls & Backups | 0 | 6 | `3.1`–`3.6` Planned |
| Phase 4 — Interactivity, AI, Automation & VTuber | 0 | 6 | `4.1`–`4.6` Planned |

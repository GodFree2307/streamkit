# Open Stream Dashboard Execution Plan (`PLAN.md`)

Living snapshot of completed work, known polish items, next executable tasks, and sequencing decisions. Technical invariants live in [SPEC.md](SPEC.md); full feature scope lives in [ROADMAP.md](ROADMAP.md).

## 1. Current Project Snapshot (2026-12-30)

- **Fork (`GodFree2307/streamkit`):** `main` at `6fd70dc` — PRs `#1`–`#4` all merged:
  - PR `#1` (`docs/roadmap`): initial roadmap & link from `README.md`.
  - PR `#2` (`docs/roadmap-sub-stages`): expanded English `ROADMAP.md` with 24 sub-stages (`1.1`–`4.6`).
  - PR `#3` (`feat/1.1-structured-chat-core`, `c0ab8a6`): SQLite migration runner, Twitch `Auth` session API, structured JSON chat schema, validated custom `POST /demo`, SSE `: ping`, safe text-only `web/chat.html`.
  - PR `#4` (`feat/1.2-live-twitch-chat`, `51108ff`): `internal/twitch/eventsub.go` (`github.com/coder/websocket v1.8.17`), `RefreshToken`, `internal/chat/twitch.go` (live EventSub chat + moderation events + `GET /chat/status`), `X-Accel-Buffering: no`, `postMessage` status bridge (no duplicate `EventSource`).
- **Upstream (`kawaii-shakal/open-stream-dashboard`):** `main` at `ee5bddc` (PRs `#1` and `#2` merged); PR `#3` (`feat/1.2-live-twitch-chat`) is **OPEN**.
- **What works today:**
  - Single-binary Go server on `127.0.0.1:8787` with `Host`/`Origin`/`X-Frame-Options` protection.
  - Persistent `fontSize` (12–64 px) in SQLite with live SSE updates to OBS overlays.
  - Twitch OAuth 2.0 + PKCE login/refresh/logout (`user:read:chat`), Windows DPAPI session storage.
  - Live Twitch chat & moderation ingestion over EventSub WebSocket (`channel.chat.message`, `message_delete`, `clear`, `clear_user_messages`) with reconnect/backoff and status indicator.
  - Safe text-only chat overlay (`web/chat.html`) with default & custom multiline demo messages and live reply/delete/clear support.

## 2. Known Minor Polish / Tech Debt Items

Small items spotted during review (can be bundled into a quick housekeeping PR or handled alongside `1.3`):

- [ ] **`README.md` line 19 is outdated:** still says live Twitch messages are not displayed yet (implemented in `1.2`).
- [ ] **`AGENTS.md` `Project Structure` is outdated:** still describes the original single-file layout without `internal/*` packages, `GET/PUT /settings`, `GET /chat/status`, or `web/twitch.js`.
- [ ] **Preview `<iframe>` background:** `web/index.html` sets `color-scheme: dark`, while `web/chat.html` omits `color-scheme` / explicit transparent background, causing Chromium to paint an opaque white backdrop over the checkerboard inside the dashboard preview.
- [ ] **Missing favicon:** browsers request `/favicon.ico` and log a `404` on first load.
- [ ] **Remote sandbox SSE verification note:** real-TCP tests and server logs confirm `/events` flushes frames cleanly; confirm visually once on a local Windows PC with live Twitch chat + OBS Browser Source (`http://127.0.0.1:8787/` + `/chat.html`).

## 3. Delivery Workflow

1. **One sub-stage = one branch = one PR.** Branch `feat/<id>-<slug>` off latest `main` in `GodFree2307/streamkit`.
2. **Keep specs current.** Mark checkboxes in `ROADMAP.md`, update `SPEC.md` when contracts/schemas/endpoints change, and refresh `PLAN.md` snapshot after merges.
3. **Verification gate per PR:** `gofmt -l .`, `go test -race -count=1 ./...`, `go vet ./...`, `GOOS=windows GOARCH=amd64 go build -o /dev/null .`, plus dual-window UI check for visible changes.
4. **Commit rule:** Short imperative subject + blank line + `Co-authored-by` trailer(s).

## 4. Active Milestone — Remaining Phase 1 (`1.3`–`1.7`)

### Next Up: `1.3` — Chat History, Search & Bot Filtering

**Planned implementation scope:**
- **Migration v2 (`internal/storage` / `internal/chat`):** add `chat_messages` table (`id TEXT PRIMARY KEY`, `source`, `author`, `login`, `color`, `badges_json`, `text`, `emotes_json`, `reply_json`, `timestamp`, `kind`, `deleted INTEGER DEFAULT 0`) with indexes on `(timestamp)` and `(login)`.
- **Persistence & deletion tracking:** persist incoming live/demo chat messages before broadcasting on `events.Bus`; soft-mark deleted/cleared messages with `deleted = 1` on `chat.delete` / `chat.clear` (retaining the audit trail in SQLite and History UI while excluding them from overlays).
- **Retention:** enforce a `10,000`-message row cap (automatically pruning oldest rows above `10,000`) plus manual `DELETE /chat/history`.
- **Overlay reload behavior:** disabled (`0` backfill) — `/chat.html` starts clean on load/reconnect, matching current behavior.
- **Bot filter:** `GET /settings/bots` and `PUT /settings/bots` backed by a curated built-in default bot list (`nightbot`, `streamelements`, `moobot`, `fossabot`, `wizebot`, `streamlabs`, `sery_bot`) with toggle support plus user-added custom lowercase nicknames, exposed as a reusable Go helper (`chat.BotFilter`) for future modules (leaderboards, credits, achievements).
- **API & UI:** `GET /chat/history` (search `q`, `author`, `kind`, `includeBots`, deleted flag indicator, cursor/offset pagination), `DELETE /chat/history`, History tab + Bot Filter settings section in `web/index.html`.

**Locked decisions for `1.3`:**
1. **Retention limit:** `10,000` messages (row-count cap; oldest rows pruned automatically, manual `DELETE /chat/history` clears all stored rows).
2. **Overlay backfill on reload:** disabled (`0` messages — `/chat.html` starts clean on load/reconnect).
3. **Deleted messages in history:** soft-marked with `deleted = 1` flag in SQLite (audit trail retained and flagged in History UI; hidden from overlays).
4. **Bot filter list:** curated built-in default list (`nightbot`, `streamelements`, `moobot`, `fossabot`, `wizebot`, `streamlabs`, `sery_bot`) with toggle support plus ability to add custom bot nicknames.

### Upcoming in Phase 1 (for planning & tuning)

| ID | Focus | Key Tunable Decisions Before Starting |
| --- | --- | --- |
| `1.4` | Multi-screen chat overlays (`/overlay/chat/<id>`) & themes | Start with 4 built-in themes (Classic, Compact, Bubbles, Ticker) first and add ZIP/folder upload in a follow-up PR, or ship both together? |
| `1.5` | Emotes & animated GIFs (Twitch, 7TV, BTTV, FFZ) | Enable all 4 providers by default? Cache TTL (e.g., 6h) + manual refresh button? |
| `1.6` | Chat bot (commands, timers, event auto-replies) | Same broadcaster account (`+user:write:chat`) only first, or separate bot account option from day one? |
| `1.7` | Chat TTS (`/overlay/tts`) | Start with BYOK Yandex SpeechKit + Piper download helper first, deferring heavy Vosk TTS (>700 MB / 1–2 GB RAM) to optional add-on? |

## 5. Delivery Sequence (Locked)

- **Selected / Locked — Option A — Strict Phase Order:**
  `1.3` → `1.4` → `1.5` → `1.6` (Bot) → `1.7` (TTS) → Phase 2 (Donations/Alerts) → Phase 3 (OBS/Counters/Credits/Polls/Backups) → Phase 4 (Media/Achievements/Gacha/AI/Schedule/VTS).
- Options B (Streamer MVP Fast-Track) and C (Quick Housekeeping First) were not selected. Section 2 minor polish items remain optional housekeeping.

## 6. Progress Tracker

| Phase | Done | Total | Current / Next |
| --- | --- | --- | --- |
| Phase 0 — Baseline Prototype | 7 items | 7 items | Done (`b3fab95`) |
| Phase 1 — Live Chat, Emotes, Bot & TTS | 2 | 7 | `1.1` ✅, `1.2` ✅ → **Next: `1.3`** |
| Phase 2 — Donations, Alerts, Goals & Stats | 0 | 5 | `2.1`–`2.5` Planned |
| Phase 3 — OBS, Counters, Credits, Polls & Backups | 0 | 6 | `3.1`–`3.6` Planned |
| Phase 4 — Interactivity, AI, Automation & VTuber | 0 | 6 | `4.1`–`4.6` Planned |

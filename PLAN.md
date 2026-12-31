# Open Stream Dashboard Execution Plan (`PLAN.md`)

Living snapshot of completed work, known polish items, next executable tasks, and sequencing decisions. Technical invariants live in [SPEC.md](SPEC.md); full feature scope lives in [ROADMAP.md](ROADMAP.md).

## 1. Current Project Snapshot (2026-12-31)

- **Fork (`GodFree2307/streamkit`):** `origin/main` at `67ebe38` — merged through `1.6` (`1.1`–`1.6`, `docs/spec-and-plan`, `docs/ux-roadmap-and-plan`).
- **Active Phase 1 Completion PRs:**
  - PR `#11` (`feat/1.7-chat-tts` → `main`, `1b275f3`): Chat Text-to-Speech (SQLite v6, DPAPI `SealSecret`/`UnsealSecret`, `internal/tts`, `/overlay/tts`, `!ttsskip`, TTS dashboard tab).
  - PR for `1.8` (`feat/1.8-streamer-ux-and-packaging` → `feat/1.7-chat-tts`): Streamer Onboarding, Windows tray/autostart/GUI build, sidebar UI, 3-step wizard, Simple/Advanced mode, `/favicon.ico`, transparent preview fix, release workflow, and Phase 2 `SPEC.md`/`PLAN.md` prep.
- **What works at the end of Phase 1 (`1.1`–`1.8`):**
  - Loopback-only Go server on `127.0.0.1:8787` with native Windows tray (`internal/tray`), HKCU Run autostart, browser auto-launch, `-H=windowsgui` release builds, and cached GitHub Releases update banner (`/app/info`).
  - Optional built-in Public PKCE Twitch `Client ID` (`internal/twitch.DefaultClientID` / `OSD_TWITCH_CLIENT_ID`) for 1-click sign-in + progressive scope upgrades (`user:write:chat`, `channel:read:redemptions`).
  - Live Twitch chat & moderation ingestion, `10,000`-row SQLite history with soft deletes & Unicode search, shared bot filter, multi-screen chat overlays (`/overlay/chat/<id>`), 4 built-in + ZIP/folder custom themes, and Twitch/7TV/BTTV/FFZ emotes.
  - Local chat bot (`!commands`, `!ttsskip`), starter presets (`!discord`, `!tg`, `!uptime`), clickable variable chips, minute-based timers with quick presets, and 9 event auto-replies (already subscribed to `channel.event` on `events.Bus`).
  - Chat TTS with Piper 1-click binary/voice installer (`CC BY-NC-SA 4.0` notice on `ru_RU-ruslan-medium`), lazy Vosk TTS, BYOK Yandex SpeechKit (DPAPI), Browser Web Speech fallback, Channel Point hook (already subscribed to `channel.redemption`), and audio-only `/overlay/tts`.
  - Sidebar dashboard UI with 3-step first-run onboarding wizard, Simple vs. Advanced disclosure, `/favicon.ico`, and transparent preview `<iframe>`.

## 2. Phase 1 Polish / Tech Debt Items (Completed in `1.8`)

- [x] **`README.md` refreshed** for full Phase 1 capabilities, Windows GUI build, tray/autostart, and 1-click Twitch sign-in.
- [x] **`AGENTS.md` `Project Structure` refreshed** for the modular `internal/*` packages and `web/*.js` dashboard assets.
- [x] **Preview `<iframe>` transparent dark-mode backdrop fixed** (`:root { color-scheme: dark; background: transparent; }` and `html, body { background: transparent; }` in `web/chat.html`).
- [x] **Favicon added** (`web/favicon.svg` and generated 16×16 `GET /favicon.ico`).
- [ ] **Manual Windows PC smoke check:** confirm live Twitch chat, Piper download, tray icon, autostart, and OBS Browser Sources visually on a Windows machine (`http://127.0.0.1:8787/`, `/chat.html`, `/overlay/tts`).

## 3. Delivery Workflow

1. **One sub-stage = one branch = one PR.** Branch `feat/<id>-<slug>` off latest `main` in `GodFree2307/streamkit` (or stack explicitly while a dependency PR is in review).
2. **Keep specs current.** Mark checkboxes in `ROADMAP.md`, update `SPEC.md` when contracts/schemas/endpoints change, and refresh `PLAN.md` snapshot after merges.
3. **Verification gate per PR:** `gofmt -l .`, `go vet ./...`, `GOOS=windows GOARCH=amd64 go build -ldflags "-H=windowsgui" -o /dev/null .`, `go test -race -count=1 ./...`, forbidden-terms scan, safe DOM scan, plus live browser UI check for visible changes.
4. **Commit rule:** Short imperative subject + blank line + `Co-authored-by` trailer(s).

## 4. Next Phase — Phase 2 (`2.1`–`2.5`): Donations, Alerts, Goals, Leaderboards & Analytics

### Next Up: `2.1` — Unified Event & Donation Ingestion Layer

**Concrete implementation blueprint:**
1. **SQLite Migration v7 (`internal/storage`):**
   - `donation_providers`: `provider PRIMARY KEY`, `enabled`, `config_json`, `secret_sealed` (via `storage.SealSecret`), `last_cursor`, `updated_at`.
   - `donations`: `id`, `provider`, `external_id`, `UNIQUE(provider, external_id)`, `donor_name`, `amount`, `currency`, `amount_base`, `message`, `is_gift`, `gift_name`, `gift_image_url`, `gift_price`, `is_test`, `excluded`, `created_at`, `raw_json`.
   - `channel_events`: `id`, `provider`, `external_id`, `UNIQUE(provider, external_id)`, `event_type`, `user_login`, `user_name`, `amount`, `currency`, `months`, `viewers`, `title`, `message`, `payload_json`, `is_test`, `created_at`.
2. **Progressive Twitch Scopes & Unified Channel EventSub (`internal/twitch` + `internal/donations`):**
   - Add `ScopeReadFollowers = "moderator:read:followers"`, `ScopeReadSubs = "channel:read:subscriptions"`, `ScopeReadBits = "bits:read"` to `upgradeScopes` (joining already-implemented `channel:read:redemptions`).
   - Run one EventSub session subscribing to `stream.online`, `stream.offline`, `channel.follow` v2, `channel.subscribe`, `channel.subscription.message`, `channel.subscription.gift`, `channel.raid`, `channel.cheer`, and `channel.channel_points_custom_reward_redemption.add` (only requesting topics for granted scopes).
   - Commit to `channel_events`, then publish canonical `channel.event` (already wired into `internal/bot` auto-replies!) and `channel.redemption` (already wired into `internal/tts`!).
3. **Pluggable Donation Connectors (`internal/donations`):**
   - Common `Connector` interface covering **DonationAlerts**, **DonatePay.ru**, **DonatePay.eu**, **DonateX**, and **Fetta** (including gift items with photo/price metadata).
   - Real-time stream + `5s` fallback polling on drop, startup missed-donation backfill, one-shot historical import (`POST /donations/import`), and test simulator (`POST /donations/test`).
   - Deduplicate every delivery by `UNIQUE(provider, external_id)` before publishing `donation` and `channel.event{type:"donation"}` to `events.Bus`.
4. **API & Streamer-First UI:**
   - Endpoints: `GET/PUT /donations/providers`, `GET /donations/status`, `POST /donations/import`, `POST /donations/test`.
   - New sidebar tab **«Донаты и события»**: simple provider cards with status badges, DPAPI token inputs, 1-click Twitch scope upgrade buttons, and 1-click test event simulator (`Тестовый донат`, `Тестовый фоллоу`, `Тестовый рейд`, `Тестовая подписка`).

### Phase 2 Tunable Decisions (`2.1`–`2.5`) — Confirm Before Coding `2.1`

| Decision | Recommended Default | Alternative |
| --- | --- | --- |
| Donation providers in `2.1` | Build shared connector framework + all 5 mocked/tested connectors (`DonationAlerts`, `DonatePay.ru`, `DonatePay.eu`, `DonateX`, `Fetta`) in `2.1` | Ship `DonationAlerts` + `DonatePay.ru` first, add remaining 3 in `2.1b` |
| Currency normalization | Store original `amount` + `currency` and normalize `amount_base` into `RUB` (configurable base currency in settings) | Keep per-currency totals without conversion |
| Test event isolation | Mark simulated events `is_test = 1` so alerts play and bot replies can be tested without polluting real goals, leaderboards, or CSV exports | Include test events everywhere until manually deleted |

### Upcoming in Phase 2 (`2.2`–`2.5`)

- **`2.2` Alerts Overlay & Rule Engine:** `/overlay/donate/alerts` (`1920×1080`), serial queue (pause/skip/replay), amount tiers, gift-item options, multi-variant Twitch event rules, media upload/serve via `os.OpenRoot`, rule import, optional TTS voice selector.
- **`2.3` Fundraising Goal Overlay:** `/overlay/goal`, live SQLite ledger source + optional external sync, custom themes reusing `internal/themes`, non-polluting test delta buttons (`+500`, `+2000`, reset).
- **`2.4` Donation Leaderboards, Records & Stream Summaries:** `/overlay/donate/stats/<id>`, multi-window widgets, 6 visual presets, milestone/record/leader announcements, end-of-stream summary template.
- **`2.5` Donation History, Donor Curation & CSV Export:** Period summaries, nickname alias merging, hide/exclude flags, manual entries, manual stream start/end markers, formula-safe UTF-8 CSV export.

### Streamer-First UX Rules (Applies to Phases 2–4)

- Ship working defaults and 1-click presets in every new module — never open onto an empty technical form.
- Put rare/technical controls (raw scopes, custom paths, slugs, webhooks, manual ports) inside **Расширенный режим** (`.advanced-only`).
- Use plain Russian labels and human-friendly units (minutes, percentages, pixel presets) instead of developer jargon.
- Provide clickable template variable chips wherever templates are edited.
- Auto-detect local tools (OBS WebSocket, VTube Studio) and offer 1-click downloads for optional local models.

## 5. Delivery Sequence (Locked)

- **Phase 1 complete once PR `#11` (`1.7`) and the `1.8` PR merge:**
  `1.1`–`1.6` (merged) → `1.7` (PR `#11`) → `1.8` (PR ready) → **`2.1` (Unified Ingestion)** → `2.2` → `2.3` → `2.4` → `2.5` → Phase 3 (`3.1`–`3.6`) → Phase 4 (`4.1`–`4.6`).

## 6. Progress Tracker

| Phase | Done | Total | Current / Next |
| --- | --- | --- | --- |
| Phase 0 — Baseline Prototype | 7 items | 7 items | Done (`b3fab95`) |
| Phase 1 — Live Chat, Emotes, Bot, TTS & UX | 6 merged + 2 PRs | 8 | `1.1`–`1.6` ✅, `1.7` PR `#11`, `1.8` PR ready |
| Phase 2 — Donations, Alerts, Goals & Stats | 0 | 5 | **Next: `2.1`** (`SPEC.md` & blueprint ready) |
| Phase 3 — OBS, Counters, Credits, Polls & Backups | 0 | 6 | `3.1`–`3.6` Planned |
| Phase 4 — Interactivity, AI, Automation & VTuber | 0 | 6 | `4.1`–`4.6` Planned |

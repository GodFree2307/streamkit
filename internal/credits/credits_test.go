package credits

import (
	"bytes"
	"context"
	"encoding/json"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/chat"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

type fakeBots struct {
	set map[string]bool
}

func (b fakeBots) IsBot(login string) bool {
	return b.set[strings.ToLower(strings.TrimSpace(login))]
}

type fakeExtra struct{}

func (fakeExtra) CreditsSection(_ context.Context, sectionID string, _ time.Time, _ int) []CreditItem {
	if sectionID == SecAchievements {
		return []CreditItem{{Name: "Alice", Detail: "3 ачивки", Metric: 3}}
	}
	if sectionID == SecGachaLeaders {
		return []CreditItem{{Name: "Bob", Detail: "12 карт", Metric: 12}}
	}
	return nil
}

func openTestCredits(t *testing.T) (*Service, *events.Bus, *http.ServeMux) {
	t.Helper()
	dir := t.TempDir()
	db, err := storage.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	now := time.Date(2026, 12, 31, 18, 0, 0, 0, time.UTC)
	streamStart := now.Add(-2 * time.Hour).Format(time.RFC3339)
	during := now.Add(-30 * time.Minute).Format(time.RFC3339)
	firstMsg := now.Add(-90 * time.Minute).Format(time.RFC3339)
	before := now.Add(-5 * time.Hour).Format(time.RFC3339)

	// Seed stream online marker, donations (alias + hidden + old), channel events, chat messages.
	stmts := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO channel_events (id, provider, external_id, event_type, user_login, user_name, created_at, is_test) VALUES ('ev-on', 'twitch', 'on1', 'stream_online', 'streamer', 'Streamer', ?, 0)`, []any{streamStart}},
		{`INSERT INTO donor_aliases (alias_name, canonical_name, created_at) VALUES ('alicepay', 'Alice', ?)`, []any{streamStart}},
		{`INSERT INTO donor_flags (donor_name, hidden, note, updated_at) VALUES ('GhostDonor', 1, 'hide', ?)`, []any{streamStart}},
		{`INSERT INTO donations (id, provider, external_id, donor_name, amount, currency, amount_base, is_test, excluded, created_at) VALUES ('d1', 'da', 'e1', 'AlicePay', 500, 'RUB', 500, 0, 0, ?)`, []any{during}},
		{`INSERT INTO donations (id, provider, external_id, donor_name, amount, currency, amount_base, is_test, excluded, created_at) VALUES ('d2', 'da', 'e2', 'Alice', 300, 'RUB', 300, 0, 0, ?)`, []any{during}},
		{`INSERT INTO donations (id, provider, external_id, donor_name, amount, currency, amount_base, is_test, excluded, created_at) VALUES ('d3', 'da', 'e3', 'GhostDonor', 999, 'RUB', 999, 0, 0, ?)`, []any{during}},
		{`INSERT INTO donations (id, provider, external_id, donor_name, amount, currency, amount_base, is_test, excluded, created_at) VALUES ('d4', 'da', 'e4', 'OldDonor', 1000, 'RUB', 1000, 0, 0, ?)`, []any{before}},
		{`INSERT INTO channel_events (id, provider, external_id, event_type, user_login, user_name, amount, months, viewers, created_at, is_test) VALUES ('ev-sub', 'twitch', 's1', 'resub', 'alice', 'Alice', '', 6, 0, ?, 0)`, []any{during}},
		{`INSERT INTO channel_events (id, provider, external_id, event_type, user_login, user_name, amount, months, viewers, created_at, is_test) VALUES ('ev-gift', 'twitch', 'g1', 'gift_sub', 'bob', 'Bob', '5', 0, 0, ?, 0)`, []any{during}},
		{`INSERT INTO channel_events (id, provider, external_id, event_type, user_login, user_name, amount, months, viewers, created_at, is_test) VALUES ('ev-bits', 'twitch', 'b1', 'bits', 'carol', 'Carol', '250', 0, 0, ?, 0)`, []any{during}},
		{`INSERT INTO channel_events (id, provider, external_id, event_type, user_login, user_name, amount, months, viewers, created_at, is_test) VALUES ('ev-raid', 'twitch', 'r1', 'raid', 'raider1', 'RaiderOne', '', 0, 55, ?, 0)`, []any{during}},
		{`INSERT INTO channel_events (id, provider, external_id, event_type, user_login, user_name, amount, months, viewers, created_at, is_test) VALUES ('ev-fol', 'twitch', 'f1', 'follow', 'newbie', 'Newbie', '', 0, 0, ?, 0)`, []any{during}},
		{`INSERT INTO chat_messages (id, source, author, login, badges_json, text, timestamp, kind, deleted) VALUES ('m-bot', 'twitch', 'Nightbot', 'nightbot', '["moderator"]', 'hi', ?, 'chat', 0)`, []any{firstMsg}},
		{`INSERT INTO chat_messages (id, source, author, login, badges_json, text, timestamp, kind, deleted) VALUES ('m1', 'twitch', 'FirstFan', 'firstfan', '[]', 'hello', ?, 'chat', 0)`, []any{firstMsg}},
		{`INSERT INTO chat_messages (id, source, author, login, badges_json, text, timestamp, kind, deleted) VALUES ('m2', 'twitch', 'ModHero', 'modhero', '["moderator"]', 'yo', ?, 'chat', 0)`, []any{during}},
		{`INSERT INTO chat_messages (id, source, author, login, badges_json, text, timestamp, kind, deleted) VALUES ('m3', 'twitch', 'MutedGuy', 'mutedguy', '[]', 'ignore', ?, 'chat', 0)`, []any{during}},
	}
	for _, st := range stmts {
		if _, err := db.Exec(st.q, st.args...); err != nil {
			t.Fatalf("seed %s: %v", st.q, err)
		}
	}

	bus := new(events.Bus)
	mux := http.NewServeMux()
	svc := Register(t.Context(), mux, db, bus, Options{
		DataDir:          dir,
		OverlayHTML:      []byte("<html>credits</html>"),
		Bots:             fakeBots{set: map[string]bool{"nightbot": true}},
		BroadcasterLogin: func() string { return "streamer" },
		Extras:           []ExtraSectionProvider{fakeExtra{}},
		Now:              func() time.Time { return now },
	})
	return svc, bus, mux
}

func findSection(data CreditsData, id string) (CompiledSection, bool) {
	for _, s := range data.Sections {
		if s.ID == id {
			return s, true
		}
	}
	return CompiledSection{}, false
}

func TestCompileMergesSessionRecordsExcludesBotsAndUsesHooks(t *testing.T) {
	svc, _, _ := openTestCredits(t)

	cfg := DefaultSettings()
	cfg.ExcludedUsers = []string{"mutedguy"}
	cfg.CustomSections = []CustomSection{{
		ID:      "thanks",
		Title:   "Особая благодарность",
		Items:   []string{"Друг Канала"},
		Enabled: true,
		Order:   99,
	}}
	if _, err := svc.store.SaveSettings(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	svc.cfg = cfg
	svc.mu.Unlock()

	data := svc.CompileData(t.Context(), WindowStream)

	// Donors: AlicePay + Alice merged to 800; GhostDonor hidden; OldDonor outside stream window.
	donors, ok := findSection(data, SecDonors)
	if !ok || len(donors.Items) != 1 || donors.Items[0].Name != "Alice" || donors.Items[0].Metric != 800 {
		t.Fatalf("donors = %+v", donors)
	}

	// First chatter & moderators must exclude Nightbot and MutedGuy.
	first, ok := findSection(data, SecFirstChatter)
	if !ok || len(first.Items) != 1 || first.Items[0].Name != "FirstFan" {
		t.Fatalf("first_chatter = %+v", first)
	}
	mods, ok := findSection(data, SecModerators)
	if !ok || len(mods.Items) != 1 || mods.Items[0].Name != "ModHero" {
		t.Fatalf("moderators = %+v", mods)
	}
	chatters, ok := findSection(data, SecTopChatters)
	if !ok || len(chatters.Items) != 2 {
		t.Fatalf("top_chatters = %+v, want 2 (excluding nightbot and mutedguy)", chatters)
	}

	// Channel events, Phase 4 hooks, and custom manual sections present.
	for _, wantID := range []string{SecSubscribers, SecGiftGivers, SecCheerers, SecRaiders, SecFollowers, SecAchievements, SecGachaLeaders, "thanks"} {
		if _, found := findSection(data, wantID); !found {
			t.Errorf("missing expected section %q", wantID)
		}
	}
}

func TestCreditsTriggersByChatAndOBSScene(t *testing.T) {
	svc, bus, _ := openTestCredits(t)
	ch, unsub := bus.Subscribe()
	defer unsub()

	cfg := DefaultSettings()
	cfg.TriggerOBSScene = "CreditsScene"
	svc.mu.Lock()
	svc.cfg = cfg
	svc.mu.Unlock()

	// Viewer cannot trigger !credits.
	svc.HandleChatMessage(t.Context(), chat.Message{Author: "Viewer", Login: "viewer", Text: "!credits"})
	select {
	case ev := <-ch:
		if ev.Topic == "credits.play" {
			t.Fatal("viewer must not trigger !credits")
		}
	case <-time.After(50 * time.Millisecond):
	}

	// Moderator triggers !credits.
	svc.HandleChatMessage(t.Context(), chat.Message{Author: "Mod", Login: "mod", Text: "!credits", Badges: []string{"moderator"}})
	select {
	case ev := <-ch:
		if ev.Topic != "credits.play" {
			t.Fatalf("got topic %q, want credits.play", ev.Topic)
		}
	case <-time.After(time.Second):
		t.Fatal("expected credits.play from mod !credits")
	}

	// OBS scene switch triggers credits.play once.
	svc.HandleOBSStatus(t.Context(), true, "CreditsScene")
	select {
	case ev := <-ch:
		if ev.Topic != "credits.play" {
			t.Fatalf("got topic %q, want credits.play", ev.Topic)
		}
	case <-time.After(time.Second):
		t.Fatal("expected credits.play from OBS scene switch")
	}
}

func TestExportRecapPNGAllRatios(t *testing.T) {
	_, _, mux := openTestCredits(t)

	for _, tc := range []struct {
		ratio string
		w, h  int
	}{
		{Ratio4x5, 1080, 1350},
		{Ratio1x1, 1080, 1080},
		{Ratio9x16, 1080, 1920},
	} {
		body, _ := json.Marshal(ExportRequest{Ratio: tc.ratio, Window: WindowStream})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/credits/export", bytes.NewReader(body)))
		if w.Code != http.StatusOK {
			t.Fatalf("ratio %s status = %d: %s", tc.ratio, w.Code, w.Body.String())
		}
		if ct := w.Header().Get("Content-Type"); ct != "image/png" {
			t.Fatalf("ratio %s Content-Type = %q", tc.ratio, ct)
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(w.Body.Bytes()))
		if err != nil {
			t.Fatalf("ratio %s decode PNG: %v", tc.ratio, err)
		}
		if cfg.Width != tc.w || cfg.Height != tc.h {
			t.Fatalf("ratio %s dimensions = %dx%d, want %dx%d", tc.ratio, cfg.Width, cfg.Height, tc.w, tc.h)
		}
	}

	badW := httptest.NewRecorder()
	mux.ServeHTTP(badW, httptest.NewRequest(http.MethodPost, "/credits/export", strings.NewReader(`{"ratio":"16:9"}`)))
	if badW.Code != http.StatusBadRequest {
		t.Fatalf("invalid ratio status = %d, want 400", badW.Code)
	}
}

func TestCreditsMediaUploadServeDeleteAndValidation(t *testing.T) {
	_, _, mux := openTestCredits(t)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "Outro Theme.mp3")
	_, _ = fw.Write([]byte("ID3mockmp3"))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/credits/media", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("upload status = %d: %s", w.Code, w.Body.String())
	}
	var mf MediaFile
	if err := json.Unmarshal(w.Body.Bytes(), &mf); err != nil {
		t.Fatal(err)
	}
	getW := httptest.NewRecorder()
	mux.ServeHTTP(getW, httptest.NewRequest(http.MethodGet, mf.URL, nil))
	if getW.Code != http.StatusOK || getW.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("serve status=%d cache=%q", getW.Code, getW.Header().Get("Cache-Control"))
	}
	got, _ := io.ReadAll(getW.Body)
	if string(got) != "ID3mockmp3" {
		t.Fatalf("body = %q", string(got))
	}

	var badBuf bytes.Buffer
	bmw := multipart.NewWriter(&badBuf)
	bfw, _ := bmw.CreateFormFile("file", "bad.js")
	_, _ = bfw.Write([]byte("alert(1)"))
	_ = bmw.Close()
	badReq := httptest.NewRequest(http.MethodPost, "/credits/media", &badBuf)
	badReq.Header.Set("Content-Type", bmw.FormDataContentType())
	badW := httptest.NewRecorder()
	mux.ServeHTTP(badW, badReq)
	if badW.Code != http.StatusBadRequest {
		t.Fatalf("js upload status = %d, want 400", badW.Code)
	}

	travW := httptest.NewRecorder()
	mux.ServeHTTP(travW, httptest.NewRequest(http.MethodGet, "/credits/media/..%2Fsecret.mp3", nil))
	if travW.Code != http.StatusBadRequest && travW.Code != http.StatusNotFound {
		t.Fatalf("traversal status = %d", travW.Code)
	}

	delW := httptest.NewRecorder()
	mux.ServeHTTP(delW, httptest.NewRequest(http.MethodDelete, mf.URL, nil))
	if delW.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d", delW.Code)
	}
}

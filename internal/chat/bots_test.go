package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

func TestBotFilterDefaultsAndPersistenceAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bots.db")
	db, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	f, err := NewBotFilter(ctx, db)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	if !f.IsBot("Nightbot") || !f.IsBot("@streamelements") || f.IsBot("viewer") {
		t.Fatalf("unexpected default bot matching: effective=%v", f.Effective())
	}
	if !f.IsBotMessage(Message{Author: "StreamLabs"}) || f.IsBotMessage(Message{Login: "alice", Author: "Nightbot"}) {
		t.Fatal("IsBotMessage should prefer login when present and fall back to author")
	}

	wantDefaults := []string{"nightbot", "streamelements", "moobot", "fossabot", "wizebot", "streamlabs", "sery_bot"}
	if !slices.Equal(f.State().Defaults, wantDefaults) {
		t.Fatalf("defaults = %v, want %v", f.State().Defaults, wantDefaults)
	}

	state, err := f.Save(ctx, BotFilterConfig{
		UseDefaults:      true,
		DisabledDefaults: []string{"@Moobot", "moobot"},
		Custom:           []string{"@MyBot_1", "mybot_1", "alpha_bot"},
	})
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	if !slices.Equal(state.DisabledDefaults, []string{"moobot"}) || !slices.Equal(state.Custom, []string{"alpha_bot", "mybot_1"}) {
		t.Fatalf("unexpected saved state: %+v", state)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	f2, err := NewBotFilter(ctx, reopened)
	if err != nil {
		t.Fatal(err)
	}
	if f2.IsBot("moobot") {
		t.Fatal("moobot should stay disabled after reopen")
	}
	if !f2.IsBot("mybot_1") || !f2.IsBot("alpha_bot") || !f2.IsBot("nightbot") {
		t.Fatalf("unexpected effective list after reopen: %v", f2.Effective())
	}
}

func TestBotFilterEndpointsSaveNormalizeAndValidate(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "bots.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	filter, err := NewBotFilter(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	registerBotRoutes(mux, filter)

	req := func(method, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/settings/bots", strings.NewReader(body)))
		return w
	}

	// Default GET returns non-nil slices and no-store header.
	w := req(http.MethodGet, "")
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("GET status=%d cache=%q", w.Code, w.Header().Get("Cache-Control"))
	}
	var initial BotFilterState
	if err := json.Unmarshal(w.Body.Bytes(), &initial); err != nil {
		t.Fatal(err)
	}
	if !initial.UseDefaults || len(initial.Defaults) != 7 || initial.DisabledDefaults == nil || initial.Custom == nil || len(initial.Effective) != 7 {
		t.Fatalf("unexpected initial state: %+v", initial)
	}

	// Save with normalization, deduplication, and disabling a default.
	putBody := `{"useDefaults":true,"disabledDefaults":["@WizeBot","wizebot"],"custom":[" @Helper_Bot ","helper_bot","custom2"]}`
	w = req(http.MethodPut, putBody)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT status=%d body=%s", w.Code, w.Body.String())
	}
	var saved BotFilterState
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(saved.DisabledDefaults, []string{"wizebot"}) || !slices.Equal(saved.Custom, []string{"custom2", "helper_bot"}) {
		t.Fatalf("unexpected saved state: %+v", saved)
	}
	if filter.IsBot("wizebot") || !filter.IsBot("helper_bot") || !filter.IsBot("nightbot") {
		t.Fatalf("filter mismatch after PUT: %v", filter.Effective())
	}

	// Turning useDefaults off leaves only custom bots active.
	w = req(http.MethodPut, `{"useDefaults":false,"disabledDefaults":[],"custom":["onlybot"]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT useDefaults=false status=%d body=%s", w.Code, w.Body.String())
	}
	if !slices.Equal(filter.Effective(), []string{"onlybot"}) {
		t.Fatalf("effective = %v, want [onlybot]", filter.Effective())
	}

	// Reject malformed and out-of-bounds payloads.
	tooMany := make([]string, maxCustomBots+1)
	for i := range tooMany {
		tooMany[i] = "bot"
	}
	tooManyJSON, _ := json.Marshal(map[string]any{"useDefaults": true, "custom": tooMany})
	cases := []struct {
		name string
		body string
	}{
		{"missing useDefaults", `{}`},
		{"unknown field", `{"useDefaults":true,"extra":1}`},
		{"trailing json", `{"useDefaults":true} {}`},
		{"bad custom login", `{"useDefaults":true,"custom":["bad name!"]}`},
		{"unknown disabled default", `{"useDefaults":true,"disabledDefaults":["notadefault"]}`},
		{"too many custom", string(tooManyJSON)},
		{"oversized body", strings.Repeat(" ", maxBotBodyBytes) + `{"useDefaults":true}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := req(http.MethodPut, tc.body)
			if resp.Code != http.StatusBadRequest {
				t.Fatalf("status=%d, want 400 (body=%s)", resp.Code, resp.Body.String())
			}
		})
	}
}

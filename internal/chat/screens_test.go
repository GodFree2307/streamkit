package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

func TestChatScreensDefaultSeedCRUDValidationAndOverlay(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(filepath.Join(t.TempDir(), "screens.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := storage.Set(ctx, db, "fontSize", "26"); err != nil {
		t.Fatal(err)
	}

	var bus events.Bus
	evCh, stop := bus.Subscribe()
	defer stop()
	mux := http.NewServeMux()
	knownThemes := map[string]bool{"classic": true, "compact": true, "bubbles": true, "ticker": true, "neon": true}
	overlay := []byte("<!doctype html><title>overlay</title>")
	svc := Register(ctx, mux, db, &bus, Options{
		OverlayHTML: overlay,
		ThemeExists: func(id string) bool { return knownThemes[id] },
	})

	req := func(method, target, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, target, strings.NewReader(body)))
		return w
	}

	// Default screen auto-seeds from settings.fontSize.
	w := req(http.MethodGet, "/chat/screens", "")
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("GET /chat/screens status=%d cache=%q", w.Code, w.Header().Get("Cache-Control"))
	}
	var list struct {
		Screens []Screen `json:"screens"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Screens) != 1 || list.Screens[0].ID != "default" || list.Screens[0].FontSize != 26 || list.Screens[0].Theme != "classic" ||
		!list.Screens[0].ShowTwitchEmotes || !list.Screens[0].Show7TVEmotes || !list.Screens[0].ShowBTTVEmotes || !list.Screens[0].ShowFFZEmotes || list.Screens[0].EmoteScale != 1.0 {
		t.Fatalf("unexpected default screen: %+v", list.Screens)
	}

	// Create custom screen with custom theme and emote settings.
	createBody := `{"id":"scene-ticker","name":"Тикер","theme":"neon","fontSize":30,"lineHeight":1.2,"maxMessages":10,"fadeSeconds":15,"highlightRoles":false,"showBadges":false,"showTimestamps":true,"showChannelEvents":false,"hideBots":false,"showTwitchEmotes":true,"show7tvEmotes":false,"showBttvEmotes":true,"showFfzEmotes":false,"emoteScale":1.5}`
	w = req(http.MethodPost, "/chat/screens", createBody)
	if w.Code != http.StatusCreated {
		t.Fatalf("POST screen status=%d body=%s", w.Code, w.Body.String())
	}
	var createdSc Screen
	if err := json.Unmarshal(w.Body.Bytes(), &createdSc); err != nil {
		t.Fatal(err)
	}
	if !createdSc.ShowTwitchEmotes || createdSc.Show7TVEmotes || !createdSc.ShowBTTVEmotes || createdSc.ShowFFZEmotes || createdSc.EmoteScale != 1.5 {
		t.Fatalf("unexpected created emote fields: %+v", createdSc)
	}
	ev := <-evCh
	if ev.Topic != "chat.screen" || !strings.Contains(ev.Data, `"action":"upsert"`) || !strings.Contains(ev.Data, `"scene-ticker"`) {
		t.Fatalf("unexpected create event: %+v", ev)
	}

	// Duplicate ID rejected with 409.
	if w := req(http.MethodPost, "/chat/screens", createBody); w.Code != http.StatusConflict {
		t.Fatalf("duplicate status=%d, want 409", w.Code)
	}

	// Overlay serves HTML for valid screens and 404 for unknown IDs.
	ow := req(http.MethodGet, "/overlay/chat/scene-ticker", "")
	if ow.Code != http.StatusOK || ow.Body.String() != string(overlay) || ow.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("overlay valid status=%d body=%q", ow.Code, ow.Body.String())
	}
	if ow := req(http.MethodGet, "/overlay/chat/missing", ""); ow.Code != http.StatusNotFound {
		t.Fatalf("overlay missing status=%d, want 404", ow.Code)
	}

	// Update default screen syncs settings.fontSize and publishes both chat.screen and settings events.
	updDefault := `{"name":"Main","theme":"bubbles","fontSize":32,"lineHeight":1.5,"maxMessages":25,"fadeSeconds":0,"highlightRoles":true,"showBadges":true,"showTimestamps":true,"showChannelEvents":true,"hideBots":true}`
	if w := req(http.MethodPut, "/chat/screens/default", updDefault); w.Code != http.StatusOK {
		t.Fatalf("PUT default status=%d body=%s", w.Code, w.Body.String())
	}
	if got, _ := storage.Get(ctx, db, "fontSize"); got != "32" {
		t.Fatalf("settings.fontSize = %q, want 32", got)
	}
	ev1, ev2 := <-evCh, <-evCh
	if ev1.Topic != "chat.screen" || ev2.Topic != "settings" {
		t.Fatalf("expected chat.screen then settings, got %s, %s", ev1.Topic, ev2.Topic)
	}

	// Omitting emote fields on PUT preserves existing custom emote settings.
	updKeepEmotes := `{"name":"Тикер 2","theme":"neon","fontSize":30,"lineHeight":1.2,"maxMessages":10,"fadeSeconds":15,"highlightRoles":false,"showBadges":false,"showTimestamps":true,"showChannelEvents":false,"hideBots":false}`
	uw := req(http.MethodPut, "/chat/screens/scene-ticker", updKeepEmotes)
	if uw.Code != http.StatusOK {
		t.Fatalf("PUT preserve emotes status=%d body=%s", uw.Code, uw.Body.String())
	}
	var updatedSc Screen
	if err := json.Unmarshal(uw.Body.Bytes(), &updatedSc); err != nil {
		t.Fatal(err)
	}
	if updatedSc.Show7TVEmotes || updatedSc.ShowFFZEmotes || updatedSc.EmoteScale != 1.5 {
		t.Fatalf("PUT without emote fields overwrote existing values: %+v", updatedSc)
	}
	<-evCh // drain upsert event from update

	// Deleting custom theme resets screens using it back to classic.
	if err := svc.Screens().ResetTheme(ctx, "neon"); err != nil {
		t.Fatal(err)
	}
	resetEv := <-evCh
	if resetEv.Topic != "chat.screen" || !strings.Contains(resetEv.Data, `"theme":"classic"`) {
		t.Fatalf("unexpected reset event: %+v", resetEv)
	}
	sc, err := svc.Screens().Get(ctx, "scene-ticker")
	if err != nil || sc.Theme != "classic" {
		t.Fatalf("screen after ResetTheme = %+v, err=%v", sc, err)
	}

	// Validation errors and default delete protection.
	for _, tc := range []struct {
		method, target, body string
		want                 int
	}{
		{http.MethodDelete, "/chat/screens/default", "", http.StatusBadRequest},
		{http.MethodDelete, "/chat/screens/unknown", "", http.StatusNotFound},
		{http.MethodPost, "/chat/screens", `{"name":"Bad","theme":"missing"}`, http.StatusBadRequest},
		{http.MethodPost, "/chat/screens", `{"name":"Bad","fontSize":10}`, http.StatusBadRequest},
		{http.MethodPost, "/chat/screens", `{"name":"Bad","lineHeight":3.0}`, http.StatusBadRequest},
		{http.MethodPost, "/chat/screens", `{"name":"Bad","maxMessages":101}`, http.StatusBadRequest},
		{http.MethodPost, "/chat/screens", `{"name":"Bad","fadeSeconds":-1}`, http.StatusBadRequest},
		{http.MethodPost, "/chat/screens", `{"name":"Bad","emoteScale":0.4}`, http.StatusBadRequest},
		{http.MethodPost, "/chat/screens", `{"name":"Bad","emoteScale":3.1}`, http.StatusBadRequest},
		{http.MethodPost, "/chat/screens", `{"id":"BAD ID","name":"Bad"}`, http.StatusBadRequest},
		{http.MethodPost, "/chat/screens", `{"name":"Bad","extra":true}`, http.StatusBadRequest},
		{http.MethodPut, "/chat/screens/scene-ticker", `{"name":"Partial"}`, http.StatusBadRequest},
	} {
		if resp := req(tc.method, tc.target, tc.body); resp.Code != tc.want {
			t.Errorf("%s %s (%s) = %d, want %d (body=%s)", tc.method, tc.target, tc.body, resp.Code, tc.want, resp.Body.String())
		}
	}

	// Delete custom screen publishes delete event.
	if w := req(http.MethodDelete, "/chat/screens/scene-ticker", ""); w.Code != http.StatusNoContent {
		t.Fatalf("DELETE screen status=%d body=%s", w.Code, w.Body.String())
	}
	delEv := <-evCh
	if delEv.Topic != "chat.screen" || !strings.Contains(delEv.Data, `"action":"delete"`) || !strings.Contains(delEv.Data, `"scene-ticker"`) {
		t.Fatalf("unexpected delete event: %+v", delEv)
	}
}

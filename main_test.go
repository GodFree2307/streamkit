package main

import (
	"context"
	"database/sql"
	"encoding/json"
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

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := storage.Open(filepath.Join(t.TempDir(), "open-stream-dashboard.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

type streamRecorder struct {
	*httptest.ResponseRecorder
	frames chan string
}

func (w *streamRecorder) Flush() {
	w.frames <- w.Body.String()
	w.Body.Reset()
}

func decodeChatFrame(t *testing.T, frame string) chat.Message {
	t.Helper()
	if !strings.HasPrefix(frame, "data: ") || !strings.HasSuffix(frame, "\n\n") {
		t.Fatalf("unexpected SSE chat frame = %q", frame)
	}
	payload := strings.TrimSuffix(strings.TrimPrefix(frame, "data: "), "\n\n")
	var msg chat.Message
	if err := json.Unmarshal([]byte(payload), &msg); err != nil {
		t.Fatalf("invalid chat JSON %q: %v", payload, err)
	}
	return msg
}

func TestDemoReachesConnectedOverlay(t *testing.T) {
	server := handler(t.Context(), testDB(t))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	done := make(chan struct{})

	events := httptest.NewRequest(http.MethodGet, "http://"+address+"/events", nil).WithContext(ctx)
	stream := &streamRecorder{httptest.NewRecorder(), make(chan string, 2)}
	go func() {
		defer close(done)
		server.ServeHTTP(stream, events)
	}()
	defer func() {
		cancel()
		<-done
	}()

	select {
	case frame := <-stream.frames:
		if frame != ": connected\n\n" {
			t.Fatalf("initial frame = %q", frame)
		}
	case <-ctx.Done():
		t.Fatal("overlay did not connect")
	}

	demo := httptest.NewRequest(http.MethodPost, "http://"+address+"/demo", nil)
	demo.Header.Set("Origin", "http://"+address)
	response := httptest.NewRecorder()
	server.ServeHTTP(response, demo)
	if response.Code != http.StatusNoContent {
		t.Fatalf("demo status = %d", response.Code)
	}

	select {
	case frame := <-stream.frames:
		msg := decodeChatFrame(t, frame)
		if msg.Source != "demo" || msg.Author != "Demo" || msg.Color != "#abf2d0" || msg.Text != "Привет, чат! Оверлей работает 👋" || msg.Kind != "chat" || msg.ID == "" || msg.Timestamp == "" {
			t.Fatalf("demo message = %+v", msg)
		}
	case <-ctx.Done():
		t.Fatal("overlay did not receive demo")
	}
}

func TestCustomDemoReachesConnectedOverlay(t *testing.T) {
	server := handler(t.Context(), testDB(t))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	done := make(chan struct{})

	eventsReq := httptest.NewRequest(http.MethodGet, "http://"+address+"/events", nil).WithContext(ctx)
	stream := &streamRecorder{httptest.NewRecorder(), make(chan string, 2)}
	go func() {
		defer close(done)
		server.ServeHTTP(stream, eventsReq)
	}()
	defer func() {
		cancel()
		<-done
	}()

	select {
	case <-stream.frames:
	case <-ctx.Done():
		t.Fatal("overlay did not connect")
	}

	body := `{"author":"Tester","color":"#123456","kind":"system","text":"first\n<script>alert(1)</script>"}`
	demo := httptest.NewRequest(http.MethodPost, "http://"+address+"/demo", strings.NewReader(body))
	demo.Header.Set("Origin", "http://"+address)
	response := httptest.NewRecorder()
	server.ServeHTTP(response, demo)
	if response.Code != http.StatusNoContent {
		t.Fatalf("demo status = %d: %s", response.Code, response.Body.String())
	}

	select {
	case frame := <-stream.frames:
		msg := decodeChatFrame(t, frame)
		wantText := "first\n<script>alert(1)</script>"
		if msg.Author != "Tester" || msg.Color != "#123456" || msg.Kind != "system" || msg.Text != wantText {
			t.Fatalf("custom demo message = %+v", msg)
		}
	case <-ctx.Done():
		t.Fatal("overlay did not receive custom demo")
	}
}

func TestEventsSendsKeepAlivePing(t *testing.T) {
	server := newHandler(t.Context(), testDB(t), 20*time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	done := make(chan struct{})

	eventsReq := httptest.NewRequest(http.MethodGet, "http://"+address+"/events", nil).WithContext(ctx)
	stream := &streamRecorder{httptest.NewRecorder(), make(chan string, 4)}
	go func() {
		defer close(done)
		server.ServeHTTP(stream, eventsReq)
	}()
	defer func() {
		cancel()
		<-done
	}()

	for i, want := range []string{": connected\n\n", ": ping\n\n"} {
		select {
		case frame := <-stream.frames:
			if frame != want {
				t.Fatalf("frame %d = %q, want %q", i, frame, want)
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for frame %d (%q)", i, want)
		}
	}
}

func TestDemoRejectsForeignOrigin(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "http://"+address+"/demo", nil)
	request.Header.Set("Origin", "https://example.org")
	response := httptest.NewRecorder()
	handler(t.Context(), testDB(t)).ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("demo status = %d", response.Code)
	}
}

func TestSettingsRejectsForeignOrigin(t *testing.T) {
	request := httptest.NewRequest(http.MethodPut, "http://"+address+"/settings", strings.NewReader(`{"fontSize":24}`))
	request.Header.Set("Origin", "https://example.org")
	response := httptest.NewRecorder()
	handler(t.Context(), testDB(t)).ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("settings status = %d", response.Code)
	}
}

func TestSettingsEventReachesConnectedOverlay(t *testing.T) {
	server := handler(t.Context(), testDB(t))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	request := httptest.NewRequest(http.MethodGet, "http://"+address+"/events", nil).WithContext(ctx)
	stream := &streamRecorder{httptest.NewRecorder(), make(chan string, 2)}
	go server.ServeHTTP(stream, request)
	select {
	case <-stream.frames:
	case <-ctx.Done():
		t.Fatal("overlay did not connect")
	}
	put := httptest.NewRequest(http.MethodPut, "http://"+address+"/settings", strings.NewReader(`{"fontSize":24}`))
	put.Header.Set("Origin", "http://"+address)
	response := httptest.NewRecorder()
	server.ServeHTTP(response, put)
	if response.Code != http.StatusOK {
		t.Fatalf("settings status = %d: %s", response.Code, response.Body.String())
	}
	select {
	case frame := <-stream.frames:
		if frame != "event: settings\ndata: {\"fontSize\":24}\n\n" {
			t.Fatalf("settings frame = %q", frame)
		}
	case <-ctx.Done():
		t.Fatal("overlay did not receive settings")
	}
}

func TestEventFrameKeepsMultilineDataInsideNamedEvent(t *testing.T) {
	got := eventFrame(events.Event{Topic: "alert", Data: "first\r\nevent: settings\r\rlast"})
	if got != "event: alert\ndata: first\ndata: event: settings\ndata: \ndata: last\n\n" {
		t.Fatalf("frame = %q", got)
	}
}

func TestTwitchHostAndOrigin(t *testing.T) {
	server := handler(t.Context(), testDB(t))
	for _, tc := range []struct {
		method, url string
		want        int
	}{
		{"GET", "http://localhost:8787/twitch/callback", 303},
		{"GET", "http://localhost:8787/twitch/status", 403},
		{"GET", "http://example.org/twitch/callback", 403},
		{"POST", "http://" + address + "/twitch/login", 403},
		{"POST", "http://" + address + "/twitch/logout", 403},
	} {
		req := httptest.NewRequest(tc.method, tc.url, nil)
		req.Header.Set("Origin", "https://example.org")
		w := httptest.NewRecorder()
		server.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Errorf("%s got %d, want %d", tc.url, w.Code, tc.want)
		}
	}
}

func TestDatabasePathKeepsExistingProfile(t *testing.T) {
	dir := t.TempDir()
	current := filepath.Join(dir, "Open Stream Dashboard", "open-stream-dashboard.db")
	legacy := filepath.Join(dir, "StreamKit", "streamkit.db")
	if databasePath(dir) != current {
		t.Fatal("unexpected location for a new profile")
	}
	for _, path := range []string{legacy, current} {
		db, err := storage.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		if got := databasePath(dir); got != path {
			t.Fatalf("got %s, want %s", got, path)
		}
	}
}

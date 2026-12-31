package emotes

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/twitch"
)

type fakeSessionSource struct {
	mu        sync.Mutex
	session   twitch.Session
	listeners map[int]func(twitch.Session)
	nextID    int
}

func (f *fakeSessionSource) Session() twitch.Session {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.session
}

func (f *fakeSessionSource) OnChange(fn func(twitch.Session)) func() {
	f.mu.Lock()
	if f.listeners == nil {
		f.listeners = map[int]func(twitch.Session){}
	}
	f.nextID++
	id := f.nextID
	f.listeners[id] = fn
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		delete(f.listeners, id)
		f.mu.Unlock()
	}
}

func TestValidateEmoteURLAllowlist(t *testing.T) {
	allowed := []struct {
		raw, want string
	}{
		{"https://static-cdn.jtvnw.net/emoticons/v2/25/default/dark/2.0", "https://static-cdn.jtvnw.net/emoticons/v2/25/default/dark/2.0"},
		{"//cdn.7tv.app/emote/abc/2x.webp", "https://cdn.7tv.app/emote/abc/2x.webp"},
		{"https://cdn.betterttv.net/emote/123/2x.gif", "https://cdn.betterttv.net/emote/123/2x.gif"},
		{"//cdn.frankerfacez.com/emoticon/42/2", "https://cdn.frankerfacez.com/emoticon/42/2"},
	}
	for _, tc := range allowed {
		got, ok := ValidateEmoteURL(tc.raw)
		if !ok || got != tc.want {
			t.Errorf("ValidateEmoteURL(%q) = (%q, %v), want (%q, true)", tc.raw, got, ok, tc.want)
		}
	}

	rejected := []string{
		"",
		"http://cdn.7tv.app/emote/abc/2x.webp",
		"javascript:alert(1)",
		"data:image/png;base64,AAAA",
		"https://evil.example/emote.png",
		"https://cdn.7tv.app:8443/emote/abc/2x.webp",
		"https://user@cdn.7tv.app/emote/abc/2x.webp",
		"https://cdn.7tv.app/emote/../secret.png",
		"https://cdn.7tv.app/emote/bad\\path.png",
	}
	for _, raw := range rejected {
		if got, ok := ValidateEmoteURL(raw); ok {
			t.Errorf("ValidateEmoteURL(%q) unexpectedly accepted as %q", raw, got)
		}
	}
}

func TestEmotesFetchCacheDiskReloadAndRefresh(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/7tv/emote-sets/global":
			_, _ = w.Write([]byte(`{"emotes":[{"id":"g1","name":"SharedEmote","data":{"animated":false,"host":{"url":"//cdn.7tv.app/emote/g1","files":[{"name":"2x.webp"}]}}}]}`))
		case "/7tv/users/twitch/99":
			_, _ = w.Write([]byte(`{"emote_set":{"emotes":[{"id":"c1","name":"SharedEmote","data":{"animated":true,"host":{"url":"//cdn.7tv.app/emote/c1","files":[{"name":"2x.gif"}]}}}]}}`))
		case "/bttv/cached/emotes/global":
			_, _ = w.Write([]byte(`[{"id":"b1","code":"CatJAM","imageType":"gif","animated":true}]`))
		case "/bttv/cached/users/twitch/99":
			w.WriteHeader(http.StatusNotFound)
		case "/ffz/set/global":
			_, _ = w.Write([]byte(`{"default_sets":[1],"sets":{"1":{"emoticons":[{"id":10,"name":"LULW","urls":{"2":"//cdn.frankerfacez.com/emoticon/10/2"}}]}}}`))
		case "/ffz/room/id/99":
			_, _ = w.Write([]byte(`{"room":{"set":5},"sets":{"5":{"emoticons":[{"id":11,"name":"KEKW","animated":{"2":"https://cdn.frankerfacez.com/emoticon/11/animated/2.webp"}}]}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 30, 18, 0, 0, 0, time.UTC)
	cachePath := filepath.Join(t.TempDir(), "cache", "emotes.json")
	opts := Options{
		CachePath:      cachePath,
		TTL:            time.Hour,
		SevenTVBaseURL: srv.URL + "/7tv",
		BTTVBaseURL:    srv.URL + "/bttv",
		FFZBaseURL:     srv.URL + "/ffz",
		Now:            func() time.Time { return now },
	}
	src := &fakeSessionSource{session: twitch.Session{UserID: "99", Login: "streamer", Active: true}}
	var bus events.Bus
	evCh, stop := bus.Subscribe()
	defer stop()

	mux := http.NewServeMux()
	register(t.Context(), mux, &bus, src, opts)

	// First GET fetches all 6 endpoints (global + channel across 3 providers).
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/emotes/catalog", nil))
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("GET status=%d cache=%q", w.Code, w.Header().Get("Cache-Control"))
	}
	var cat Catalog
	if err := json.Unmarshal(w.Body.Bytes(), &cat); err != nil {
		t.Fatal(err)
	}
	if len(cat.Emotes) != 4 || hits.Load() != 6 {
		t.Fatalf("emotes=%d hits=%d, want 4 emotes and 6 hits (%+v)", len(cat.Emotes), hits.Load(), cat.Emotes)
	}
	// Channel emote overrides global emote for same code inside 7TV.
	var found7TV bool
	for _, em := range cat.Emotes {
		if em.Provider == Provider7TV && em.Code == "SharedEmote" {
			found7TV = true
			if em.Scope != "channel" || !em.Animated || em.URL != "https://cdn.7tv.app/emote/c1/2x.gif" {
				t.Fatalf("7TV override mismatch: %+v", em)
			}
		}
	}
	if !found7TV {
		t.Fatal("missing overridden 7TV emote")
	}
	<-evCh // initial fetch event

	// Second GET uses in-memory cache (0 new HTTP hits).
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/emotes/catalog", nil))
	if hits.Load() != 6 {
		t.Fatalf("expected memory cache hit, hits=%d", hits.Load())
	}

	// Brand-new Manager loads disk cache without hitting upstream.
	mgr2 := newManager(nil, src, opts)
	diskCat, err := mgr2.Catalog(t.Context())
	if err != nil || len(diskCat.Emotes) != 4 || hits.Load() != 6 {
		t.Fatalf("expected disk cache hit: len=%d hits=%d err=%v", len(diskCat.Emotes), hits.Load(), err)
	}
	codes := mgr2.EmoteCodes()
	for _, want := range []string{"SharedEmote", "CatJAM", "LULW", "KEKW"} {
		if _, ok := codes[want]; !ok {
			t.Fatalf("EmoteCodes missing %q: %+v", want, codes)
		}
	}
	delete(codes, "CatJAM")
	if _, ok := mgr2.EmoteCodes()["CatJAM"]; !ok {
		t.Fatal("mutating returned EmoteCodes affected Manager state")
	}

	// TTL expiry triggers refetch.
	now = now.Add(2 * time.Hour)
	if _, err := mgr2.Catalog(t.Context()); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 12 {
		t.Fatalf("expected refetch after TTL expiry, hits=%d", hits.Load())
	}

	// POST /emotes/refresh forces refetch and publishes emotes.updated.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/emotes/refresh", nil))
	if w.Code != http.StatusOK || hits.Load() != 18 {
		t.Fatalf("POST refresh status=%d hits=%d", w.Code, hits.Load())
	}
	ev := <-evCh
	if ev.Topic != "emotes.updated" {
		t.Fatalf("event topic = %q, want emotes.updated", ev.Topic)
	}
}

func TestEmotesGracefulFallbackAndHostileURLFiltering(t *testing.T) {
	var bttvFail atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/7tv/emote-sets/global":
			_, _ = w.Write([]byte(`{"emotes":[
				{"id":"ok","name":"Good7TV","data":{"host":{"url":"//cdn.7tv.app/emote/ok","files":[{"name":"2x.webp"}]}}},
				{"id":"evil","name":"EvilHost","data":{"host":{"url":"https://evil.example/emote","files":[{"name":"2x.webp"}]}}},
				{"id":"http","name":"InsecureHTTP","data":{"host":{"url":"http://cdn.7tv.app/emote/http","files":[{"name":"2x.webp"}]}}}
			]}`))
		case "/bttv/cached/emotes/global":
			if bttvFail.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`[{"id":"b1","code":"KeepMe","imageType":"png"},{"id":"../bad","code":"BadID","imageType":"png"}]`))
		case "/ffz/set/global":
			_, _ = w.Write([]byte(`{"default_sets":[1],"sets":{"1":{"emoticons":[{"id":1,"name":"BadJS","urls":{"2":"javascript:alert(1)"}}]}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	mgr := newManager(nil, nil, Options{
		CachePath:      filepath.Join(t.TempDir(), "emotes.json"),
		TTL:            time.Hour,
		SevenTVBaseURL: srv.URL + "/7tv",
		BTTVBaseURL:    srv.URL + "/bttv",
		FFZBaseURL:     srv.URL + "/ffz",
	})

	cat, err := mgr.Catalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Emotes) != 2 {
		t.Fatalf("expected only Good7TV and KeepMe after filtering hostile URLs/IDs, got %+v", cat.Emotes)
	}

	// Simulate BTTV outage on refresh: previously cached KeepMe must survive with error reported.
	bttvFail.Store(true)
	cat2, err := mgr.Refresh(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if cat2.Providers[ProviderBTTV].Error == "" {
		t.Fatalf("expected BTTV error status, got %+v", cat2.Providers)
	}
	if len(cat2.Emotes) != 2 || cat2.Providers[ProviderBTTV].Count != 1 {
		t.Fatalf("expected fallback to keep cached BTTV emote, got %+v", cat2)
	}
}

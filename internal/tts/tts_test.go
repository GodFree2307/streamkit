package tts

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/bot"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/chat"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

type mockEngine struct {
	id     string
	mu     sync.Mutex
	calls  []string
	result SynthesizeResult
	err    error
	gate   chan struct{}
}

func (m *mockEngine) ID() string   { return m.id }
func (m *mockEngine) Name() string { return "Mock" }
func (m *mockEngine) Synthesize(ctx context.Context, req SynthesizeRequest) (SynthesizeResult, error) {
	m.mu.Lock()
	m.calls = append(m.calls, req.Text)
	gate := m.gate
	res := m.result
	err := m.err
	m.mu.Unlock()
	if gate != nil {
		select {
		case <-ctx.Done():
			return SynthesizeResult{}, ctx.Err()
		case <-gate:
		}
	}
	return res, err
}

func buildTestWAV(byteRate, dataLen uint32) []byte {
	buf := make([]byte, 44+dataLen)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], 36+dataLen)
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1)
	binary.LittleEndian.PutUint16(buf[22:24], 1)
	binary.LittleEndian.PutUint32(buf[24:28], byteRate/2)
	binary.LittleEndian.PutUint32(buf[28:32], byteRate)
	binary.LittleEndian.PutUint16(buf[32:34], 2)
	binary.LittleEndian.PutUint16(buf[34:36], 16)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], dataLen)
	return buf
}

func TestFilterChatMessageAndRedemption(t *testing.T) {
	cfg := DefaultSettings()
	now := time.Date(2026, 12, 31, 8, 0, 0, 0, time.UTC)
	cd := bot.NewCooldownTracker()
	codes := map[string]struct{}{"CatJAM": {}, "KEKW": {}}

	// Strips prefix, Twitch rune-indexed emote, 7TV emote code, and replaces URL.
	msg := chat.Message{
		ID:     "m1",
		Source: "twitch",
		Author: "Alice",
		Login:  "alice",
		Text:   "!tts Привет Kappa CatJAM https://example.com/test мир",
		Emotes: []chat.Emote{{ID: "25", Name: "Kappa", Start: 12, End: 16}},
		Kind:   "chat",
	}
	res := FilterChatMessage(msg, cfg, bot.RoleEveryone, false, codes, now, cd)
	if !res.Accepted || res.Text != "Привет ссылка мир" {
		t.Fatalf("FilterChatMessage = %+v, want accepted 'Привет ссылка мир'", res)
	}

	// Cooldown blocks immediate second message from same user.
	msg2 := msg
	msg2.Text = "!tts снова привет"
	if r := FilterChatMessage(msg2, cfg, bot.RoleEveryone, false, codes, now.Add(time.Second), cd); r.Accepted || r.Reason != "cooldown" {
		t.Fatalf("expected cooldown block, got %+v", r)
	}

	// Banned user, bot message, and !ttsskip are always ignored.
	if r := FilterChatMessage(msg2, cfg, bot.RoleModerator, true, codes, now.Add(time.Minute), cd); r.Accepted || r.Reason != "banned" {
		t.Fatalf("expected ban block, got %+v", r)
	}
	botMsg := msg
	botMsg.IsBot = true
	if r := FilterChatMessage(botMsg, cfg, bot.RoleModerator, false, codes, now.Add(time.Minute), cd); r.Accepted || r.Reason != "bot" {
		t.Fatalf("expected bot block, got %+v", r)
	}
	skipMsg := msg
	skipMsg.Text = "!ttsskip"
	if r := FilterChatMessage(skipMsg, cfg, bot.RoleModerator, false, codes, now.Add(time.Minute), cd); r.Accepted || r.Reason != "skip_command" {
		t.Fatalf("expected !ttsskip block, got %+v", r)
	}

	// Role restriction + URL removal + all-message mode ignores bot commands.
	cfgAll := cfg
	cfgAll.TriggerMode = TriggerAll
	cfgAll.AllowedRoles = []string{string(bot.RoleVIP), string(bot.RoleBroadcaster)}
	cfgAll.URLMode = URLRemove
	cfgAll.ReadAuthor = true
	if r := FilterChatMessage(chat.Message{Source: "twitch", Login: "bob", Text: "привет", Kind: "chat"}, cfgAll, bot.RoleEveryone, false, nil, now.Add(2*time.Minute), cd); r.Accepted || r.Reason != "role" {
		t.Fatalf("expected role block, got %+v", r)
	}
	if r := FilterChatMessage(chat.Message{Source: "twitch", Login: "vip", Text: "!discord", Kind: "chat"}, cfgAll, bot.RoleVIP, false, nil, now.Add(2*time.Minute), cd); r.Accepted || r.Reason != "command" {
		t.Fatalf("expected command ignore in all mode, got %+v", r)
	}
	if r := FilterChatMessage(chat.Message{Source: "twitch", Author: "Вип", Login: "vip", Text: "глянь https://t.me/test ок", Kind: "chat"}, cfgAll, bot.RoleVIP, false, nil, now.Add(2*time.Minute), cd); !r.Accepted || r.Text != "Вип говорит: глянь ок" {
		t.Fatalf("unexpected VIP all-mode result: %+v", r)
	}

	// Channel Point reward mode accepts matching title and rejects mismatch.
	cfgReward := DefaultSettings()
	cfgReward.TriggerMode = TriggerReward
	cfgReward.RewardTitle = "Озвучка"
	cfgReward.CooldownGlobal = 0
	cfgReward.CooldownUser = 0
	if r := FilterRedemption(RedemptionEvent{RewardTitle: "Другая", UserLogin: "u1", UserInput: "Привет"}, cfgReward, false, nil, now, cd); r.Accepted {
		t.Fatalf("expected mismatched reward rejection, got %+v", r)
	}
	if r := FilterRedemption(RedemptionEvent{RewardTitle: "озвучка", UserLogin: "u1", UserName: "User1", UserInput: "Спасибо KEKW"}, cfgReward, false, codes, now, cd); !r.Accepted || r.Text != "Спасибо" {
		t.Fatalf("expected matching reward acceptance, got %+v", r)
	}
}

func TestQueueOrderingPauseSkipAndAudioServing(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "tts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	wav := buildTestWAV(44100, 4410) // 0.1s
	if d := parseWAVDuration(wav); d != 100*time.Millisecond {
		t.Fatalf("parseWAVDuration = %v, want 100ms", d)
	}

	eng := &mockEngine{
		id:     EnginePiper,
		result: SynthesizeResult{Audio: wav, ContentType: "audio/wav", Duration: 100 * time.Millisecond},
	}
	var bus events.Bus
	evCh, unsub := bus.Subscribe()
	defer unsub()

	mux := http.NewServeMux()
	svc := register(t.Context(), mux, db, &bus, nil, nil, nil, Options{
		DataDir:         t.TempDir(),
		OverlayHTML:     []byte("<html>tts</html>"),
		Engines:         map[string]Engine{EnginePiper: eng},
		WatchdogPadding: 30 * time.Millisecond,
	})

	// Pause queue, enqueue two items, ensure nothing plays while paused.
	paused := true
	if _, err := svc.store.SetPaused(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	svc.settings.Paused = paused
	svc.mu.Unlock()

	svc.Enqueue(QueueItem{ID: "first", Author: "A", Text: "Первое сообщение"})
	svc.Enqueue(QueueItem{ID: "second", Author: "B", Text: "Второе сообщение"})
	time.Sleep(40 * time.Millisecond)
	eng.mu.Lock()
	gotPaused := len(eng.calls)
	eng.mu.Unlock()
	if gotPaused != 0 {
		t.Fatalf("engine called while paused: %d times", gotPaused)
	}

	// Resume queue via HTTP POST /tts/pause and verify serial play events + audio serving.
	pw := httptest.NewRecorder()
	mux.ServeHTTP(pw, httptest.NewRequest(http.MethodPost, "/tts/pause", strings.NewReader(`{"paused":false}`)))
	if pw.Code != http.StatusOK {
		t.Fatalf("POST /tts/pause = %d %s", pw.Code, pw.Body.String())
	}

	var played []PlayEvent
	deadline := time.After(3 * time.Second)
	for len(played) < 2 {
		select {
		case ev := <-evCh:
			if ev.Topic == "tts.play" {
				var pe PlayEvent
				if err := json.Unmarshal([]byte(ev.Data), &pe); err != nil {
					t.Fatal(err)
				}
				played = append(played, pe)
				// Mark complete right after audio check on first item.
				aw := httptest.NewRecorder()
				mux.ServeHTTP(aw, httptest.NewRequest(http.MethodGet, pe.AudioURL, nil))
				if aw.Code != http.StatusOK || aw.Header().Get("Content-Type") != "audio/wav" {
					t.Fatalf("GET %s = %d %q", pe.AudioURL, aw.Code, aw.Header().Get("Content-Type"))
				}
				cw := httptest.NewRecorder()
				mux.ServeHTTP(cw, httptest.NewRequest(http.MethodPost, "/tts/complete", strings.NewReader(`{"id":"`+pe.ID+`"}`)))
				if cw.Code != http.StatusOK {
					t.Fatalf("POST /tts/complete = %d", cw.Code)
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for 2 tts.play events, got %d", len(played))
		}
	}
	if played[0].ID != "first" || played[1].ID != "second" {
		t.Fatalf("unexpected play order: %+v", played)
	}

	// Skip cancels blocked synthesis immediately.
	eng.mu.Lock()
	eng.gate = make(chan struct{})
	eng.mu.Unlock()
	svc.Enqueue(QueueItem{ID: "slow", Author: "C", Text: "Долгое"})
	time.Sleep(40 * time.Millisecond)
	if !svc.SkipCurrent() {
		t.Fatal("expected SkipCurrent to return true while item is synthesizing")
	}
	eng.mu.Lock()
	eng.gate = nil
	eng.mu.Unlock()
}

func TestSettingsBansAndYandexSpeechKitNeverLeakKey(t *testing.T) {
	var gotAuth, gotText string
	yandexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_ = r.ParseForm()
		gotText = r.FormValue("text")
		w.Header().Set("Content-Type", "audio/ogg")
		_, _ = w.Write([]byte("OggS-fake-audio"))
	}))
	defer yandexSrv.Close()

	db, err := storage.Open(filepath.Join(t.TempDir(), "tts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mux := http.NewServeMux()
	svc := register(t.Context(), mux, db, nil, nil, nil, nil, Options{
		DataDir:   t.TempDir(),
		YandexURL: yandexSrv.URL,
	})

	// Saving settings with Yandex API key sets yandexKeyConfigured=true and never echoes raw key.
	uw := httptest.NewRecorder()
	mux.ServeHTTP(uw, httptest.NewRequest(http.MethodPut, "/tts/settings", strings.NewReader(`{"engine":"yandex","yandexApiKey":"super-secret-key","yandexVoice":"filipp"}`)))
	if uw.Code != http.StatusOK {
		t.Fatalf("PUT /tts/settings = %d %s", uw.Code, uw.Body.String())
	}
	if strings.Contains(uw.Body.String(), "super-secret-key") || !strings.Contains(uw.Body.String(), `"yandexKeyConfigured":true`) {
		t.Fatalf("unsafe or unexpected settings response: %s", uw.Body.String())
	}

	// Off Windows, raw key must NOT be written into SQLite.
	if !storage.SecretStorageAvailable() {
		var raw string
		if err := db.QueryRow(`SELECT yandex_key_sealed FROM tts_settings WHERE id = 1`).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		if raw != "" {
			t.Fatalf("expected empty yandex_key_sealed off Windows, got %q", raw)
		}
	}

	// YandexEngine sends Api-Key header and returns audio/ogg.
	key, err := svc.store.YandexAPIKey(t.Context())
	if err != nil || key != "super-secret-key" {
		t.Fatalf("YandexAPIKey = %q, %v", key, err)
	}
	res, err := svc.engines[EngineYandex].Synthesize(t.Context(), SynthesizeRequest{
		Text:      "Проверка Яндекса",
		Settings:  svc.currentSettings(),
		YandexKey: key,
	})
	if err != nil || res.ContentType != "audio/ogg" || gotAuth != "Api-Key super-secret-key" || gotText != "Проверка Яндекса" {
		t.Fatalf("Yandex Synthesize = %+v, %v (auth=%q text=%q)", res, err, gotAuth, gotText)
	}

	// Ban CRUD normalizes login and blocks chat messages.
	bw := httptest.NewRecorder()
	mux.ServeHTTP(bw, httptest.NewRequest(http.MethodPost, "/tts/bans", strings.NewReader(`{"login":"@Spammer_1","reason":"флуд"}`)))
	if bw.Code != http.StatusCreated || !svc.store.IsBanned(t.Context(), "spammer_1") {
		t.Fatalf("POST /tts/bans = %d %s", bw.Code, bw.Body.String())
	}
	dw := httptest.NewRecorder()
	mux.ServeHTTP(dw, httptest.NewRequest(http.MethodDelete, "/tts/bans/spammer_1", nil))
	if dw.Code != http.StatusNoContent || svc.store.IsBanned(t.Context(), "spammer_1") {
		t.Fatalf("DELETE /tts/bans = %d", dw.Code)
	}
}

func TestPiperVoiceAndArchiveInstallersValidatePathsAndLicenses(t *testing.T) {
	// Build a clean tar.gz archive with a fake piper binary.
	var tarBuf bytes.Buffer
	gzw := gzip.NewWriter(&tarBuf)
	tw := tar.NewWriter(gzw)
	content := []byte("#!/bin/sh\necho ok\n")
	if err := tw.WriteHeader(&tar.Header{Name: "piper/piper", Mode: 0o755, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	_, _ = tw.Write(content)
	_ = tw.Close()
	_ = gzw.Close()

	dlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, ".onnx"):
			_, _ = w.Write([]byte("FAKE-ONNX-MODEL"))
		case strings.HasSuffix(r.URL.Path, ".onnx.json"):
			_, _ = w.Write([]byte(`{"sample_rate":22050}`))
		case strings.HasSuffix(r.URL.Path, ".tar.gz"):
			_, _ = w.Write(tarBuf.Bytes())
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer dlSrv.Close()

	dataDir := t.TempDir()
	piper := newPiperEngine(Options{
		DataDir:                   dataDir,
		VoicesBaseURL:             dlSrv.URL,
		PiperArchiveURL:           dlSrv.URL + "/piper_linux_x86_64.tar.gz",
		AllowInsecureDownloadURLs: true,
	})

	// CC BY-NC-SA license notice must be present on ru_RU-ruslan-medium.
	var sawRuslanNotice bool
	for _, v := range piper.ListVoices() {
		if v.ID == "ru_RU-ruslan-medium" && strings.Contains(v.LicenseNotice, "CC BY-NC-SA") {
			sawRuslanNotice = true
		}
	}
	if !sawRuslanNotice {
		t.Fatal("expected CC BY-NC-SA license notice on ru_RU-ruslan-medium")
	}

	if _, err := piper.InstallVoice(t.Context(), "../evil"); err == nil {
		t.Fatal("expected path traversal voice id rejection")
	}
	if v, err := piper.InstallVoice(t.Context(), "ru_RU-irina-medium"); err != nil || !v.Installed {
		t.Fatalf("InstallVoice failed: %+v, %v", v, err)
	}
	if bin, err := piper.InstallBinary(t.Context()); err != nil || bin == "" {
		t.Fatalf("InstallBinary failed: %q, %v", bin, err)
	}

	// Hostile zip archive with path traversal entry must be rejected.
	badZip := filepath.Join(t.TempDir(), "bad.zip")
	zf, err := os.Create(badZip)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	entry, _ := zw.Create("../escape.exe")
	_, _ = entry.Write([]byte("evil"))
	_ = zw.Close()
	_ = zf.Close()
	if err := extractZipSafe(badZip, t.TempDir()); err == nil {
		t.Fatal("expected extractZipSafe to reject path traversal entry")
	}
}

func TestSynthesizeForAlertWorksWhenChatTTSDisabled(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "tts-alert.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mux := http.NewServeMux()
	bus := new(events.Bus)
	mock := &mockEngine{
		id: EnginePiper,
		result: SynthesizeResult{
			Audio:       []byte("RIFFmockwav"),
			ContentType: "audio/wav",
			Duration:    1200 * time.Millisecond,
		},
	}
	svc := register(t.Context(), mux, db, bus, nil, nil, nil, Options{
		DataDir: t.TempDir(),
		Engines: map[string]Engine{EnginePiper: mock},
	})
	cfg := DefaultSettings()
	cfg.Enabled = false
	if _, err := svc.store.SaveSettings(t.Context(), SettingsUpdate{Enabled: &cfg.Enabled}); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	svc.settings = cfg
	svc.mu.Unlock()

	ev, err := svc.SynthesizeForAlert(t.Context(), EnginePiper, "Привет из алерта!")
	if err != nil {
		t.Fatalf("SynthesizeForAlert(piper) err = %v", err)
	}
	if ev.Mode != "audio" || !strings.HasPrefix(ev.AudioURL, "/tts/audio/alert-tts-") {
		t.Fatalf("unexpected audio PlayEvent: %+v", ev)
	}
	rw := httptest.NewRecorder()
	mux.ServeHTTP(rw, httptest.NewRequest(http.MethodGet, ev.AudioURL, nil))
	if rw.Code != http.StatusOK || rw.Body.String() != "RIFFmockwav" {
		t.Fatalf("GET %s = %d %q", ev.AudioURL, rw.Code, rw.Body.String())
	}

	// Unknown engine falls back to browser speech mode.
	bev, err := svc.SynthesizeForAlert(t.Context(), "unknown-engine", "Тест фоллбэка")
	if err != nil {
		t.Fatalf("SynthesizeForAlert(fallback) err = %v", err)
	}
	if bev.Mode != "browser" || bev.Engine != EngineBrowser {
		t.Fatalf("unexpected fallback PlayEvent: %+v", bev)
	}
}

package counters

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/chat"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/donations"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

type fakeChat struct {
	mu   sync.Mutex
	msgs []string
}

func (f *fakeChat) SendMessage(text string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgs = append(f.msgs, text)
	return true
}

func (f *fakeChat) messages() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.msgs...)
}

type fakeOBS struct {
	mu     sync.Mutex
	scenes []string
	ch     chan string
}

func newFakeOBS() *fakeOBS {
	return &fakeOBS{ch: make(chan string, 8)}
}

func (f *fakeOBS) SwitchScene(_ context.Context, sceneName string) error {
	f.mu.Lock()
	f.scenes = append(f.scenes, sceneName)
	f.mu.Unlock()
	f.ch <- sceneName
	return nil
}

type fakeStream struct {
	mu        sync.Mutex
	live      bool
	startedAt time.Time
}

func (f *fakeStream) StreamStatus(_ context.Context) (bool, time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.live, f.startedAt
}

func (f *fakeStream) Set(live bool, startedAt time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.live = live
	f.startedAt = startedAt
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(t time.Time) *fakeClock {
	return &fakeClock{now: t}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func openTestDB(t *testing.T) (string, *Service, *events.Bus, *fakeClock, *fakeChat, *fakeOBS, *fakeStream, *http.ServeMux) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	db, err := storage.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	bus := new(events.Bus)
	clock := newFakeClock(time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC))
	fc := &fakeChat{}
	fo := newFakeOBS()
	fs := &fakeStream{}
	mux := http.NewServeMux()
	svc := Register(t.Context(), mux, db, bus, Options{
		DataDir:          dir,
		OverlayHTML:      []byte("<html>overlay</html>"),
		DockHTML:         []byte("<html>dock</html>"),
		Chat:             fc,
		OBS:              fo,
		Stream:           fs,
		BroadcasterLogin: func() string { return "streamer" },
		DisableAutoTick:  true,
		Now:              clock.Now,
	})
	return dbPath, svc, bus, clock, fc, fo, fs, mux
}

func TestNumericCounterBoundsResetAndAuditLog(t *testing.T) {
	_, svc, _, _, _, _, _, mux := openTestDB(t)

	deaths, err := svc.Store().GetCounter(t.Context(), "deaths")
	if err != nil {
		t.Fatal(err)
	}
	if got := svc.buildSnapshot(deaths, nil).DisplayValue; got != "Смерти: 0" {
		t.Fatalf("seeded deaths DisplayValue = %q, want %q", got, "Смерти: 0")
	}

	// Create numeric counter bounded [0, 5].
	body := `{"id":"boss","name":"Босс","kind":"number","command":"!boss","initialValue":1,"step":2,"minValue":0,"maxValue":5}`
	req := httptest.NewRequest(http.MethodPost, "/counters", strings.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create status = %d: %s", w.Code, w.Body.String())
	}

	// Increment clamps at max 5.
	for i := 0; i < 3; i++ {
		if _, err := svc.Adjust(t.Context(), "boss", AdjustRequest{Action: "increment", Actor: "mod1", Source: "dashboard"}); err != nil {
			t.Fatal(err)
		}
	}
	c, err := svc.Store().GetCounter(t.Context(), "boss")
	if err != nil || c.CurrentValue != 5 {
		t.Fatalf("currentValue = %v, err = %v; want 5", c.CurrentValue, err)
	}

	// Reset restores initialValue = 1.
	snap, err := svc.Adjust(t.Context(), "boss", AdjustRequest{Action: "reset", Actor: "mod1", Source: "dashboard"})
	if err != nil || snap.EffectiveValue != 1 {
		t.Fatalf("after reset = %v, err = %v; want 1", snap.EffectiveValue, err)
	}

	// Audit log contains all 4 entries in descending order.
	logReq := httptest.NewRequest(http.MethodGet, "/counters/boss/log", nil)
	logW := httptest.NewRecorder()
	mux.ServeHTTP(logW, logReq)
	if logW.Code != http.StatusOK {
		t.Fatalf("log status = %d", logW.Code)
	}
	var parsed struct {
		Entries []LogEntry `json:"entries"`
	}
	if err := json.Unmarshal(logW.Body.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Entries) != 4 || parsed.Entries[0].Action != "reset" {
		t.Fatalf("log entries = %+v", parsed.Entries)
	}
}

func TestChatCommandsAndRoles(t *testing.T) {
	_, svc, _, _, fc, _, _, _ := openTestDB(t)

	// Regular viewer can query !deaths but cannot mutate.
	svc.HandleChatMessage(t.Context(), chat.Message{Author: "Viewer", Login: "viewer", Text: "!deaths", Badges: []string{}})
	svc.HandleChatMessage(t.Context(), chat.Message{Author: "Viewer", Login: "viewer", Text: "!deaths+", Badges: []string{}})
	c, _ := svc.Store().GetCounter(t.Context(), "deaths")
	if c.CurrentValue != 0 {
		t.Fatalf("viewer mutated deaths to %v", c.CurrentValue)
	}

	// Moderator mutates numeric counter with +, -, =, reset.
	svc.HandleChatMessage(t.Context(), chat.Message{Author: "Mod", Login: "mod", Text: "!deaths+", Badges: []string{"moderator"}})
	svc.HandleChatMessage(t.Context(), chat.Message{Author: "Mod", Login: "mod", Text: "!deaths +4", Badges: []string{"moderator"}})
	svc.HandleChatMessage(t.Context(), chat.Message{Author: "Mod", Login: "mod", Text: "!deaths-", Badges: []string{"moderator"}})
	c, _ = svc.Store().GetCounter(t.Context(), "deaths")
	if c.CurrentValue != 4 {
		t.Fatalf("deaths after +1 +4 -1 = %v, want 4", c.CurrentValue)
	}
	svc.HandleChatMessage(t.Context(), chat.Message{Author: "Mod", Login: "mod", Text: "!deaths =10", Badges: []string{"moderator"}})
	c, _ = svc.Store().GetCounter(t.Context(), "deaths")
	if c.CurrentValue != 10 {
		t.Fatalf("deaths after =10 = %v, want 10", c.CurrentValue)
	}
	svc.HandleChatMessage(t.Context(), chat.Message{Author: "Streamer", Login: "streamer", Text: "!deaths reset", Badges: []string{}})
	c, _ = svc.Store().GetCounter(t.Context(), "deaths")
	if c.CurrentValue != 0 {
		t.Fatalf("deaths after reset = %v, want 0", c.CurrentValue)
	}

	// Subathon timer chat commands: =10m, +5m, -30s, start, pause.
	svc.HandleChatMessage(t.Context(), chat.Message{Author: "Mod", Login: "mod", Text: "!subathon =10m", Badges: []string{"moderator"}})
	svc.HandleChatMessage(t.Context(), chat.Message{Author: "Mod", Login: "mod", Text: "!subathon +5м", Badges: []string{"moderator"}})
	svc.HandleChatMessage(t.Context(), chat.Message{Author: "Mod", Login: "mod", Text: "!subathon -30s", Badges: []string{"moderator"}})
	svc.HandleChatMessage(t.Context(), chat.Message{Author: "Mod", Login: "mod", Text: "!subathon start", Badges: []string{"moderator"}})
	sub, _ := svc.Store().GetCounter(t.Context(), "subathon")
	if sub.RemainingSeconds != 870 || sub.TimerState != StateRunning {
		t.Fatalf("subathon = %+v, want rem=870 running", sub)
	}
	if len(fc.messages()) == 0 {
		t.Fatal("expected chat replies from bot sender")
	}
}

func TestPerUnitRemainderCarryOverAndFilters(t *testing.T) {
	// Pure math check.
	d, rem, steps := ApplyPerUnit(0, 70, 100, 60)
	if steps != 0 || d != 0 || rem != 70 {
		t.Fatalf("step 1 got (%v, %v, %d), want (0, 70, 0)", d, rem, steps)
	}
	d, rem, steps = ApplyPerUnit(rem, 80, 100, 60)
	if steps != 1 || d != 60 || rem != 50 {
		t.Fatalf("step 2 got (%v, %v, %d), want (60, 50, 1)", d, rem, steps)
	}
	d, rem, steps = ApplyPerUnit(rem, 50, 100, 60)
	if steps != 1 || d != 60 || rem != 0 {
		t.Fatalf("step 3 got (%v, %v, %d), want (60, 0, 1)", d, rem, steps)
	}

	// End-to-end persistence across service restart (70 + 80 + 50 RUB -> +120s total).
	dbPath, svc, bus, clock, _, _, _, _ := openTestDB(t)
	_ = bus
	sub, _ := svc.Store().GetCounter(t.Context(), "subathon")
	startRem := sub.RemainingSeconds

	// Donation 1: 70 RUB (remainder saved = 70, delta = 0).
	svc.ProcessIncomingEvent(t.Context(), IncomingEvent{EventType: EventDonation, Units: 70, Amount: 70, Actor: "Alice", Source: "donation"})

	// Reopen DB & restart service.
	db2, err := storage.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	svc2 := NewService(t.Context(), db2, nil, Options{DisableAutoTick: true, Now: clock.Now})

	b, err := svc2.Store().GetBinding(t.Context(), "subathon", "bind-subathon-don")
	if err != nil || b.Remainder != 70 {
		t.Fatalf("persisted remainder = %v, err = %v; want 70", b.Remainder, err)
	}

	// Donation 2: 80 RUB (+60s, remainder = 50). Donation 3: 50 RUB (+60s, remainder = 0).
	svc2.ProcessIncomingEvent(t.Context(), IncomingEvent{EventType: EventDonation, Units: 80, Amount: 80, Actor: "Bob", Source: "donation"})
	svc2.ProcessIncomingEvent(t.Context(), IncomingEvent{EventType: EventDonation, Units: 50, Amount: 50, Actor: "Carol", Source: "donation"})

	sub2, _ := svc2.Store().GetCounter(t.Context(), "subathon")
	if sub2.RemainingSeconds != startRem+120 {
		t.Fatalf("subathon rem = %v, want %v", sub2.RemainingSeconds, startRem+120)
	}

	// Min/max amount, keyword, and reward_match filters.
	minA := 50.0
	maxA := 200.0
	bind, _ := NormalizeBinding("bind-filter", "deaths", BindingInput{
		EventType: EventDonation,
		Delta:     ptrFloat(2),
		MinAmount: &minA,
		MaxAmount: &maxA,
		Keyword:   "rip",
	}, nil)
	if _, err := svc2.Store().CreateBinding(t.Context(), bind); err != nil {
		t.Fatal(err)
	}
	redBind, _ := NormalizeBinding("bind-red", "deaths", BindingInput{
		EventType:   EventRedemption,
		Delta:       ptrFloat(1),
		RewardMatch: "смерть",
	}, nil)
	if _, err := svc2.Store().CreateBinding(t.Context(), redBind); err != nil {
		t.Fatal(err)
	}
	svc2.ProcessIncomingEvent(t.Context(), IncomingEvent{EventType: EventDonation, Amount: 30, Text: "RIP", Actor: "A"})
	svc2.ProcessIncomingEvent(t.Context(), IncomingEvent{EventType: EventDonation, Amount: 100, Text: "gg", Actor: "B"})
	svc2.ProcessIncomingEvent(t.Context(), IncomingEvent{EventType: EventDonation, Amount: 100, Text: "big rip!", Actor: "C"})
	svc2.ProcessIncomingEvent(t.Context(), IncomingEvent{EventType: EventRedemption, RewardTitle: "Добавить смерть в список", Actor: "D"})
	svc2.ProcessIncomingEvent(t.Context(), IncomingEvent{EventType: EventRedemption, RewardTitle: "Попить воды", Actor: "E"})

	dCnt, _ := svc2.Store().GetCounter(t.Context(), "deaths")
	if dCnt.CurrentValue != 3 {
		t.Fatalf("deaths after filtered bindings = %v, want 3", dCnt.CurrentValue)
	}

	// Ensure test donations published on bus are ignored.
	bus2 := new(events.Bus)
	svc3 := NewService(t.Context(), db2, bus2, Options{DisableAutoTick: true, Now: clock.Now})
	svc3.Start()
	data, _ := json.Marshal(donations.Donation{Amount: 500, AmountBase: 500, DonorName: "Tester", IsTest: true})
	bus2.Publish(events.Event{Topic: "donation", Data: string(data)})
	time.Sleep(50 * time.Millisecond)
	sub3, _ := svc3.Store().GetCounter(t.Context(), "subathon")
	if sub3.RemainingSeconds != startRem+120 {
		t.Fatalf("test donation polluted subathon: got %v, want %v", sub3.RemainingSeconds, startRem+120)
	}
}

func TestSubathonCrashSafeRestartOnlyWhenLiveAndZeroActions(t *testing.T) {
	dbPath, svc, bus, clock, fc, fo, fs, _ := openTestDB(t)

	// Subscribe to capture counter.zero.
	ch, unsub := bus.Subscribe()
	defer unsub()

	// Configure subathon with zero actions and 120s remaining.
	zeroChat := "Финиш: {name}!"
	zeroScene := "Ending"
	zeroText := "Время вышло!"
	existing, _ := svc.Store().GetCounter(t.Context(), "subathon")
	updated, err := NormalizeCounter("subathon", CounterInput{
		Name:             existing.Name,
		RemainingSeconds: ptrFloat(120),
		OnlyWhenLive:     ptrBool(false),
		ZeroChatMessage:  &zeroChat,
		ZeroOBSScene:     &zeroScene,
		ZeroText:         &zeroText,
	}, &existing, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Store().SaveCounter(t.Context(), updated); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Adjust(t.Context(), "subathon", AdjustRequest{Action: "start", Source: "test"}); err != nil {
		t.Fatal(err)
	}

	// Simulate crash + 45s offline.
	clock.Advance(45 * time.Second)
	db2, err := storage.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	svc2 := NewService(t.Context(), db2, bus, Options{
		Chat:            fc,
		OBS:             fo,
		Stream:          fs,
		DisableAutoTick: true,
		Now:             clock.Now,
	})
	c2, _ := svc2.Store().GetCounter(t.Context(), "subathon")
	snap2 := svc2.buildSnapshot(c2, nil)
	if snap2.EffectiveValue < 74 || snap2.EffectiveValue > 76 {
		t.Fatalf("after 45s restart rem = %v, want ~75", snap2.EffectiveValue)
	}

	// Enable only_when_live while offline -> timer freezes.
	fs.Set(false, time.Time{})
	c2.OnlyWhenLive = true
	_, _ = svc2.Store().SaveCounter(t.Context(), c2)
	svc2.reconcileTimers(t.Context(), false)
	clock.Advance(200 * time.Second)
	cFreeze, _ := svc2.Store().GetCounter(t.Context(), "subathon")
	if cFreeze.RemainingSeconds < 74 || cFreeze.RemainingSeconds > 76 {
		t.Fatalf("only_when_live offline should freeze near 75s, got %v", cFreeze.RemainingSeconds)
	}

	// Come online -> resumes and advances 80s to cross zero.
	fs.Set(true, clock.Now())
	svc2.setLiveState(t.Context(), true, clock.Now())
	clock.Advance(80 * time.Second)
	svc2.TickNow(t.Context())

	cDone, _ := svc2.Store().GetCounter(t.Context(), "subathon")
	if cDone.TimerState != StateFinished || !cDone.ZeroFired || cDone.RemainingSeconds != 0 {
		t.Fatalf("expected finished zero_fired state, got %+v", cDone)
	}
	// Second tick must NOT double-fire.
	svc2.TickNow(t.Context())

	select {
	case scene := <-fo.ch:
		if scene != "Ending" {
			t.Fatalf("OBS scene = %q, want Ending", scene)
		}
	case <-time.After(time.Second):
		t.Fatal("expected OBS SwitchScene call on zero")
	}
	msgs := fc.messages()
	if len(msgs) != 1 || msgs[0] != "Финиш: Сабатон!" {
		t.Fatalf("chat msgs = %v, want single 'Финиш: Сабатон!'", msgs)
	}

	sawZero := false
	deadline := time.After(500 * time.Millisecond)
loop:
	for {
		select {
		case ev := <-ch:
			if ev.Topic == "counter.zero" {
				sawZero = true
				break loop
			}
		case <-deadline:
			break loop
		}
	}
	if !sawZero {
		t.Fatal("expected counter.zero SSE event")
	}

	// Adding time re-arms zero_fired.
	d := 30.0
	rearmed, err := svc2.Adjust(t.Context(), "subathon", AdjustRequest{Action: "add", Delta: &d})
	if err != nil || rearmed.ZeroFired || rearmed.RemainingSeconds != 30 {
		t.Fatalf("rearmed = %+v, err = %v", rearmed, err)
	}
}

func TestCustomAudioUploadServeDeleteAndValidation(t *testing.T) {
	_, _, _, _, _, _, _, mux := openTestDB(t)

	// Upload valid .wav file.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "My Bell!.wav")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte("RIFFmockwav"))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/counters/audio", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("upload status = %d: %s", w.Code, w.Body.String())
	}
	var uploaded AudioFile
	if err := json.Unmarshal(w.Body.Bytes(), &uploaded); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(uploaded.Name, ".wav") {
		t.Fatalf("uploaded = %+v", uploaded)
	}

	// Serve via os.OpenRoot.
	getW := httptest.NewRecorder()
	mux.ServeHTTP(getW, httptest.NewRequest(http.MethodGet, uploaded.URL, nil))
	if getW.Code != http.StatusOK || getW.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("serve status = %d, cache = %q", getW.Code, getW.Header().Get("Cache-Control"))
	}
	data, _ := io.ReadAll(getW.Body)
	if string(data) != "RIFFmockwav" {
		t.Fatalf("audio body = %q", string(data))
	}

	// Reject disallowed extension and path traversal.
	var badBuf bytes.Buffer
	bmw := multipart.NewWriter(&badBuf)
	bfw, _ := bmw.CreateFormFile("file", "evil.exe")
	_, _ = bfw.Write([]byte("MZ"))
	_ = bmw.Close()
	badReq := httptest.NewRequest(http.MethodPost, "/counters/audio", &badBuf)
	badReq.Header.Set("Content-Type", bmw.FormDataContentType())
	badW := httptest.NewRecorder()
	mux.ServeHTTP(badW, badReq)
	if badW.Code != http.StatusBadRequest {
		t.Fatalf("exe upload status = %d, want 400", badW.Code)
	}

	travW := httptest.NewRecorder()
	mux.ServeHTTP(travW, httptest.NewRequest(http.MethodGet, "/counters/audio/..%2Fsecret.wav", nil))
	if travW.Code != http.StatusBadRequest && travW.Code != http.StatusNotFound {
		t.Fatalf("traversal status = %d", travW.Code)
	}

	// Delete succeeds.
	delW := httptest.NewRecorder()
	mux.ServeHTTP(delW, httptest.NewRequest(http.MethodDelete, uploaded.URL, nil))
	if delW.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d", delW.Code)
	}
}

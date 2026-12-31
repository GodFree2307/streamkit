package overlays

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

type fakeOBS struct {
	mu      sync.Mutex
	stopped int
	scenes  []string
	done    chan string
}

func newFakeOBS() *fakeOBS {
	return &fakeOBS{done: make(chan string, 4)}
}

func (f *fakeOBS) StopStream(_ context.Context) error {
	f.mu.Lock()
	f.stopped++
	f.mu.Unlock()
	f.done <- "stop_stream"
	return nil
}

func (f *fakeOBS) SwitchScene(_ context.Context, sceneName string) error {
	f.mu.Lock()
	f.scenes = append(f.scenes, sceneName)
	f.mu.Unlock()
	f.done <- "scene:" + sceneName
	return nil
}

func (f *fakeOBS) counts() (stopped int, scenes []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stopped, append([]string{}, f.scenes...)
}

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

func newTestOverlays(t *testing.T) (*Service, *events.Bus, *fakeOBS, *fakeChat, *http.ServeMux) {
	t.Helper()
	dir := t.TempDir()
	db, err := storage.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	bus := new(events.Bus)
	fo := newFakeOBS()
	fc := &fakeChat{}
	mux := http.NewServeMux()
	svc := Register(t.Context(), mux, db, bus, Options{
		DataDir:          dir,
		EndStreamHTML:    []byte("<html>end</html>"),
		RaidHTML:         []byte("<html>raid</html>"),
		OBS:              fo,
		Chat:             fc,
		BroadcasterLogin: func() string { return "streamer" },
		TimeUnit:         20 * time.Millisecond,
	})
	return svc, bus, fo, fc, mux
}

func TestSingleAndCumulativeTriggersAndOBSExecution(t *testing.T) {
	svc, _, fo, fc, mux := newTestOverlays(t)

	// Configure single trigger >= 1000 with stop_stream action.
	cfg := DefaultEndStreamSettings()
	cfg.Enabled = true
	cfg.TriggerMode = TriggerSingle
	cfg.SingleThreshold = 1000
	cfg.CountdownSeconds = 2
	cfg.FinalScreenSeconds = 1
	cfg.OBSAction = OBSActionStopStream
	if _, err := svc.store.SaveEndStream(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	svc.endCfg = cfg
	svc.mu.Unlock()

	// Below threshold & test donations do NOT trigger.
	svc.HandleDonation(t.Context(), donations.Donation{ID: "d1", Amount: 500, DonorName: "A"})
	svc.HandleDonation(t.Context(), donations.Donation{ID: "d2", Amount: 5000, DonorName: "Test", IsTest: true})
	if svc.EndStreamState().Active {
		t.Fatal("expected inactive state for below-threshold and test donations")
	}

	// Single >= 1000 triggers and executes StopStream.
	svc.HandleDonation(t.Context(), donations.Donation{ID: "d3", Amount: 1200, DonorName: "Rich"})
	select {
	case act := <-fo.done:
		if act != "stop_stream" {
			t.Fatalf("OBS action = %q, want stop_stream", act)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for OBS StopStream")
	}
	if st := svc.EndStreamState(); st.State != StateExecuted || st.ExecutedAction != OBSActionStopStream {
		t.Fatalf("final state = %+v", st)
	}
	if len(fc.messages()) != 1 {
		t.Fatalf("expected chat trigger message, got %v", fc.messages())
	}

	// Switch to cumulative trigger (threshold 1000, switch_scene).
	resetW := httptest.NewRecorder()
	mux.ServeHTTP(resetW, httptest.NewRequest(http.MethodPost, "/overlays/end-stream/reset-cumulative", nil))
	if resetW.Code != http.StatusOK {
		t.Fatalf("reset status = %d", resetW.Code)
	}
	cfg.TriggerMode = TriggerCumulative
	cfg.CumulativeThreshold = 1000
	cfg.OBSAction = OBSActionSwitchScene
	cfg.OBSScene = "Credits"
	cfg.CumulativeSince = svc.EndStreamState().StartedAt
	svc.mu.Lock()
	svc.endCfg = cfg
	svc.cumulativeFired = false
	svc.memCumulative = 0
	svc.seenDonations = make(map[string]struct{})
	svc.mu.Unlock()

	svc.HandleDonation(t.Context(), donations.Donation{ID: "c1", Amount: 600, DonorName: "Alice"})
	if svc.EndStreamState().Active {
		t.Fatal("600 < 1000 should not trigger cumulative")
	}
	svc.HandleDonation(t.Context(), donations.Donation{ID: "c2", Amount: 500, DonorName: "Bob"})
	select {
	case act := <-fo.done:
		if act != "scene:Credits" {
			t.Fatalf("OBS action = %q, want scene:Credits", act)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for OBS SwitchScene")
	}
	// Additional donation after cumulativeFired must NOT re-trigger.
	svc.HandleDonation(t.Context(), donations.Donation{ID: "c3", Amount: 1000, DonorName: "Carol"})
	if svc.EndStreamState().Active {
		t.Fatal("cumulative should not re-trigger without reset")
	}
}

func TestCancelByAPIAndChatPreventsOBSExecution(t *testing.T) {
	svc, _, fo, fc, mux := newTestOverlays(t)

	cfg := DefaultEndStreamSettings()
	cfg.Enabled = true
	cfg.SingleThreshold = 500
	cfg.CountdownSeconds = 5
	cfg.FinalScreenSeconds = 2
	cfg.OBSAction = OBSActionStopStream
	cfg.CancelCommand = "!cancelend"
	cfg.CancelRole = "moderator"
	svc.mu.Lock()
	svc.endCfg = cfg
	svc.mu.Unlock()

	// API cancel.
	svc.HandleDonation(t.Context(), donations.Donation{ID: "k1", Amount: 600, DonorName: "Donor"})
	if !svc.EndStreamState().Active {
		t.Fatal("expected active countdown")
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/overlays/end-stream/cancel", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("cancel status = %d", w.Code)
	}
	time.Sleep(180 * time.Millisecond)
	stopped, scenes := fo.counts()
	if stopped != 0 || len(scenes) != 0 {
		t.Fatalf("cancelled countdown must not call OBS, got stopped=%d scenes=%v", stopped, scenes)
	}

	// Chat cancel: viewer rejected, moderator allowed.
	svc.HandleDonation(t.Context(), donations.Donation{ID: "k2", Amount: 600, DonorName: "Donor2"})
	svc.HandleChatMessage(t.Context(), chat.Message{Author: "Viewer", Login: "viewer", Text: "!cancelend"})
	if !svc.EndStreamState().Active {
		t.Fatal("viewer must not cancel countdown")
	}
	svc.HandleChatMessage(t.Context(), chat.Message{Author: "Mod", Login: "mod", Text: "!cancelend", Badges: []string{"moderator"}})
	st := svc.EndStreamState()
	if st.Active || st.State != StateCancelled || st.CancelledBy != "Mod" {
		t.Fatalf("state after mod cancel = %+v", st)
	}
	time.Sleep(180 * time.Millisecond)
	stopped, _ = fo.counts()
	if stopped != 0 {
		t.Fatalf("chat-cancelled countdown called StopStream %d times", stopped)
	}
	if len(fc.messages()) == 0 {
		t.Fatal("expected chat cancel confirmation")
	}
}

func TestRaidFilteringTemplateAndTestTrigger(t *testing.T) {
	svc, bus, _, _, mux := newTestOverlays(t)
	ch, unsub := bus.Subscribe()
	defer unsub()

	cfg := DefaultRaidSettings()
	cfg.MinViewers = 10
	cfg.TitleTemplate = "Raid from {user}!"
	cfg.SubtitleTemplate = "{viewers} viewers"
	svc.mu.Lock()
	svc.raidCfg = cfg
	svc.mu.Unlock()

	// Below threshold ignored.
	if p := svc.HandleRaid("Tiny", 5, false); p != nil {
		t.Fatalf("expected nil raid below minViewers, got %+v", p)
	}

	// Valid raid published via event bus.
	data, _ := json.Marshal(donations.ChannelEvent{Type: donations.EventRaid, User: "BigFriend", Viewers: 77})
	bus.Publish(events.Event{Topic: "channel.event", Data: string(data)})

	var got RaidPayload
	deadline := time.After(time.Second)
waitRaid:
	for {
		select {
		case ev := <-ch:
			if ev.Topic == "overlay.raid" {
				if err := json.Unmarshal([]byte(ev.Data), &got); err != nil {
					t.Fatal(err)
				}
				break waitRaid
			}
		case <-deadline:
			t.Fatal("timed out waiting for overlay.raid")
		}
	}
	if got.Title != "Raid from BigFriend!" || got.Subtitle != "77 viewers" || got.Viewers != 77 {
		t.Fatalf("raid payload = %+v", got)
	}

	// Test trigger endpoint bypasses minViewers.
	tw := httptest.NewRecorder()
	mux.ServeHTTP(tw, httptest.NewRequest(http.MethodPost, "/overlays/raid/test", strings.NewReader(`{"user":"QA","viewers":3}`)))
	if tw.Code != http.StatusOK {
		t.Fatalf("raid test status = %d: %s", tw.Code, tw.Body.String())
	}
}

func TestOverlayMediaUploadServeDeleteAndValidation(t *testing.T) {
	_, _, _, _, mux := newTestOverlays(t)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "Raid Hype.gif")
	_, _ = fw.Write([]byte("GIF89a-mock"))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/overlays/media", &buf)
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
	if mf.Kind != "image" || !strings.HasSuffix(mf.Name, ".gif") {
		t.Fatalf("uploaded media = %+v", mf)
	}

	getW := httptest.NewRecorder()
	mux.ServeHTTP(getW, httptest.NewRequest(http.MethodGet, mf.URL, nil))
	if getW.Code != http.StatusOK || getW.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("serve status=%d cache=%q", getW.Code, getW.Header().Get("Cache-Control"))
	}
	body, _ := io.ReadAll(getW.Body)
	if string(body) != "GIF89a-mock" {
		t.Fatalf("body = %q", string(body))
	}

	var badBuf bytes.Buffer
	bmw := multipart.NewWriter(&badBuf)
	bfw, _ := bmw.CreateFormFile("file", "script.html")
	_, _ = bfw.Write([]byte("<script>alert(1)</script>"))
	_ = bmw.Close()
	badReq := httptest.NewRequest(http.MethodPost, "/overlays/media", &badBuf)
	badReq.Header.Set("Content-Type", bmw.FormDataContentType())
	badW := httptest.NewRecorder()
	mux.ServeHTTP(badW, badReq)
	if badW.Code != http.StatusBadRequest {
		t.Fatalf("html upload status = %d, want 400", badW.Code)
	}

	travW := httptest.NewRecorder()
	mux.ServeHTTP(travW, httptest.NewRequest(http.MethodGet, "/overlays/media/..%2Fsecret.gif", nil))
	if travW.Code != http.StatusBadRequest && travW.Code != http.StatusNotFound {
		t.Fatalf("traversal status = %d", travW.Code)
	}

	delW := httptest.NewRecorder()
	mux.ServeHTTP(delW, httptest.NewRequest(http.MethodDelete, mf.URL, nil))
	if delW.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d", delW.Code)
	}
}

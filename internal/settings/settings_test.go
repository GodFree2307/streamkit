package settings

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

func TestSettingsDefaultSaveAndValidation(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "settings.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var bus events.Bus
	updates, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	mux := http.NewServeMux()
	Register(mux, db, &bus)

	request := func(method, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/settings", strings.NewReader(body)))
		return w
	}
	if w := request(http.MethodGet, ""); w.Code != http.StatusOK || w.Body.String() != "{\"fontSize\":20}\n" {
		t.Fatalf("default: %d %q", w.Code, w.Body.String())
	}
	for _, body := range []string{"{}", "{\"fontSize\":11}", "{\"fontSize\":65}", "{\"fontSize\":20.5}", "{\"fontSize\":20,\"extra\":1}", "{\"fontSize\":20} {}", strings.Repeat(" ", 1025) + "{\"fontSize\":20}"} {
		if w := request(http.MethodPut, body); w.Code != http.StatusBadRequest {
			t.Errorf("accepted %q: %d", body[:min(len(body), 40)], w.Code)
		}
	}
	if w := request(http.MethodPut, "{\"fontSize\":32}"); w.Code != http.StatusOK {
		t.Fatalf("save: %d %q", w.Code, w.Body.String())
	}
	if event := <-updates; event.Topic != "settings" || !json.Valid([]byte(event.Data)) || event.Data != "{\"fontSize\":32}" {
		t.Fatalf("event: %+v", event)
	}
	if w := request(http.MethodGet, ""); w.Code != http.StatusOK || w.Body.String() != "{\"fontSize\":32}\n" {
		t.Fatalf("saved: %d %q", w.Code, w.Body.String())
	}
}

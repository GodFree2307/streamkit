package tray

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestValidateBrowserURL(t *testing.T) {
	allowed := []string{
		"http://127.0.0.1:8787/",
		"http://localhost:8787/",
		"https://github.com/GodFree2307/streamkit",
	}
	for _, raw := range allowed {
		if err := ValidateBrowserURL(raw); err != nil {
			t.Errorf("ValidateBrowserURL(%q) unexpected error: %v", raw, err)
		}
	}

	rejected := []string{
		"",
		"javascript:alert(1)",
		"file:///etc/passwd",
		"http://evil.example/",
		"https://user@github.com/",
		"http://127.0.0.1:8787/\r\ninjected",
	}
	for _, raw := range rejected {
		if err := ValidateBrowserURL(raw); err == nil {
			t.Errorf("ValidateBrowserURL(%q) expected error, got nil", raw)
		}
	}
}

func TestTrayEndpointsContract(t *testing.T) {
	mux := http.NewServeMux()
	RegisterRoutes(mux)

	gw := httptest.NewRecorder()
	mux.ServeHTTP(gw, httptest.NewRequest(http.MethodGet, "/app/tray", nil))
	if gw.Code != http.StatusOK || gw.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("GET /app/tray = %d cache=%q", gw.Code, gw.Header().Get("Cache-Control"))
	}
	var st Status
	if err := json.Unmarshal(gw.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Supported != Supported() {
		t.Fatalf("status.Supported = %v, want %v", st.Supported, Supported())
	}

	bw := httptest.NewRecorder()
	mux.ServeHTTP(bw, httptest.NewRequest(http.MethodPut, "/app/tray", strings.NewReader(`{"bad":true}`)))
	if bw.Code != http.StatusBadRequest {
		t.Fatalf("PUT bad payload = %d, want 400", bw.Code)
	}

	pw := httptest.NewRecorder()
	mux.ServeHTTP(pw, httptest.NewRequest(http.MethodPut, "/app/tray", strings.NewReader(`{"autostartEnabled":true}`)))
	if !Supported() && pw.Code != http.StatusNotImplemented {
		t.Fatalf("PUT /app/tray off Windows = %d, want 501", pw.Code)
	}
}

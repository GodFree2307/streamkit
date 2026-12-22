package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type streamRecorder struct {
	*httptest.ResponseRecorder
	frames chan string
}

func (w *streamRecorder) Flush() {
	w.frames <- w.Body.String()
	w.Body.Reset()
}

func TestDemoReachesConnectedOverlay(t *testing.T) {
	server := handler()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	events := httptest.NewRequest(http.MethodGet, "http://"+address+"/events", nil).WithContext(ctx)
	stream := &streamRecorder{httptest.NewRecorder(), make(chan string, 2)}
	go server.ServeHTTP(stream, events)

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
		if frame != "data: Привет, чат! Оверлей работает 👋\n\n" {
			t.Fatalf("demo frame = %q", frame)
		}
	case <-ctx.Done():
		t.Fatal("overlay did not receive demo")
	}
}

func TestDemoRejectsForeignOrigin(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "http://"+address+"/demo", nil)
	request.Header.Set("Origin", "https://example.org")
	response := httptest.NewRecorder()
	handler().ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("demo status = %d", response.Code)
	}
}

package chat

import (
	"net/http"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
)

func Register(mux *http.ServeMux, bus *events.Bus) {
	mux.HandleFunc("POST /demo", func(w http.ResponseWriter, r *http.Request) {
		bus.Publish(events.Event{Topic: "chat", Data: "Привет, чат! Оверлей работает 👋"})
		w.WriteHeader(http.StatusNoContent)
	})
}

package settings

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

const key = "fontSize"

type value struct {
	FontSize int `json:"fontSize"`
}

func Register(mux *http.ServeMux, db *sql.DB, bus *events.Bus) {
	mux.HandleFunc("GET /settings", func(w http.ResponseWriter, r *http.Request) {
		stored, err := storage.Get(r.Context(), db, key)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "Could not read settings", http.StatusInternalServerError)
			return
		}
		size := 20
		if err == nil {
			size, err = strconv.Atoi(stored)
			if err != nil || size < 12 || size > 64 {
				http.Error(w, "Invalid stored settings", http.StatusInternalServerError)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(value{size})
	})
	var writes sync.Mutex
	mux.HandleFunc("PUT /settings", func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		decoder.DisallowUnknownFields()
		var setting value
		if err := decoder.Decode(&setting); err != nil {
			http.Error(w, "Invalid settings", http.StatusBadRequest)
			return
		}
		var extra any
		if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) || setting.FontSize < 12 || setting.FontSize > 64 {
			http.Error(w, "Invalid settings", http.StatusBadRequest)
			return
		}
		// Publish in the same order as SQLite commits.
		writes.Lock()
		defer writes.Unlock()
		if err := storage.Set(r.Context(), db, key, strconv.Itoa(setting.FontSize)); err != nil {
			http.Error(w, "Could not save settings", http.StatusInternalServerError)
			return
		}
		data, _ := json.Marshal(setting)
		bus.Publish(events.Event{Topic: "settings", Data: string(data)})
		w.Header().Set("Content-Type", "application/json")
		w.Write(data)
	})
	registerOnboarding(mux, db)
}

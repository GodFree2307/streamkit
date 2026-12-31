package settings

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

const onboardingKey = "ui.onboarding"

type Onboarding struct {
	Completed    bool `json:"completed"`
	AdvancedMode bool `json:"advancedMode"`
}

func registerOnboarding(mux *http.ServeMux, db *sql.DB) {
	var writes sync.Mutex

	read := func(r *http.Request) (Onboarding, error) {
		raw, err := storage.Get(r.Context(), db, onboardingKey)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && raw == "") {
			return Onboarding{}, nil
		}
		if err != nil {
			return Onboarding{}, err
		}
		var state Onboarding
		if err := json.Unmarshal([]byte(raw), &state); err != nil {
			return Onboarding{}, err
		}
		return state, nil
	}

	mux.HandleFunc("GET /settings/onboarding", func(w http.ResponseWriter, r *http.Request) {
		state, err := read(r)
		if err != nil {
			http.Error(w, "Could not read onboarding settings", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(state)
	})

	mux.HandleFunc("PUT /settings/onboarding", func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		var req struct {
			Completed    *bool `json:"completed"`
			AdvancedMode *bool `json:"advancedMode"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			http.Error(w, "Invalid onboarding payload", http.StatusBadRequest)
			return
		}
		var extra any
		if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
			http.Error(w, "Invalid onboarding payload", http.StatusBadRequest)
			return
		}

		writes.Lock()
		defer writes.Unlock()
		state, err := read(r)
		if err != nil {
			http.Error(w, "Could not read onboarding settings", http.StatusInternalServerError)
			return
		}
		if req.Completed != nil {
			state.Completed = *req.Completed
		}
		if req.AdvancedMode != nil {
			state.AdvancedMode = *req.AdvancedMode
		}
		data, err := json.Marshal(state)
		if err != nil {
			http.Error(w, "Could not encode onboarding settings", http.StatusInternalServerError)
			return
		}
		if err := storage.Set(r.Context(), db, onboardingKey, string(data)); err != nil {
			http.Error(w, "Could not save onboarding settings", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	})
}

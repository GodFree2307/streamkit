package donatestats

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/donations"
)

func parseBoolQuery(raw string, def bool) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return def
	}
	return s == "1" || s == "true" || s == "yes"
}

func (s *Service) parseHistoryQuery(r *http.Request, defaultLimit int, defaultIncludeExcluded bool) HistoryQuery {
	qs := r.URL.Query()
	window := strings.ToLower(strings.TrimSpace(qs.Get("window")))
	if !validWindows[window] {
		window = WindowAll
	}
	currency := strings.ToUpper(strings.TrimSpace(qs.Get("currency")))
	if !donations.IsSupportedCurrency(currency) {
		currency = s.store.GetBaseCurrency(r.Context())
	}
	format := strings.ToLower(strings.TrimSpace(qs.Get("format")))
	if format != FormatCode && format != FormatShort {
		format = FormatSymbol
	}
	limit := defaultLimit
	if raw := strings.TrimSpace(qs.Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	offset := 0
	if raw := strings.TrimSpace(qs.Get("offset")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			offset = n
		}
	}
	return HistoryQuery{
		Window:          window,
		Query:           qs.Get("q"),
		Provider:        qs.Get("provider"),
		Currency:        currency,
		CurrencyFormat:  format,
		Timezone:        qs.Get("tz"),
		IncludeExcluded: parseBoolQuery(qs.Get("includeExcluded"), defaultIncludeExcluded),
		IncludeGifts:    parseBoolQuery(qs.Get("includeGifts"), true),
		Limit:           limit,
		Offset:          offset,
	}
}

func (s *Service) handleGetHistory(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rows, err := s.store.LoadAllHistoryRows(ctx)
	if err != nil {
		writeError(w, err)
		return
	}
	cur := s.store.LoadCuration(ctx)
	streamStart, streamEnd := s.store.StreamBounds(ctx)
	q := s.parseHistoryQuery(r, 50, true)
	summary, items, total, hasMore := BuildHistory(rows, q, cur, s.opts.Now().UTC(), streamStart, streamEnd)

	aliases, err := s.store.ListAliases(ctx)
	if err != nil {
		writeError(w, err)
		return
	}
	flags, err := s.store.ListFlags(ctx)
	if err != nil {
		writeError(w, err)
		return
	}
	streams, err := s.store.StreamsSnapshot(ctx)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, HistoryResponse{
		Window:  q.Window,
		Total:   total,
		HasMore: hasMore,
		Summary: summary,
		Items:   items,
		Aliases: aliases,
		Flags:   flags,
		Streams: streams,
	})
}

func (s *Service) handleManualDonation(w http.ResponseWriter, r *http.Request) {
	var req ManualDonationRequest
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	item, err := s.store.InsertManualDonation(r.Context(), req)
	if err != nil {
		writeError(w, err)
		return
	}
	s.publishUpdated("manual_donation")
	writeJSON(w, http.StatusCreated, item)
}

func (s *Service) handlePatchDonation(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req PatchDonationRequest
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	item, err := s.store.PatchDonation(r.Context(), id, req)
	if err != nil {
		writeError(w, err)
		return
	}
	s.publishUpdated("donation_patched")
	writeJSON(w, http.StatusOK, item)
}

func (s *Service) handleListAliases(w http.ResponseWriter, r *http.Request) {
	aliases, err := s.store.ListAliases(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"aliases": aliases})
}

func (s *Service) handleUpsertAliases(w http.ResponseWriter, r *http.Request) {
	var req AliasRequest
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	list := append([]string{}, req.Aliases...)
	if strings.TrimSpace(req.Alias) != "" {
		list = append(list, req.Alias)
	}
	aliases, err := s.store.UpsertAliases(r.Context(), list, req.Canonical)
	if err != nil {
		writeError(w, err)
		return
	}
	s.publishUpdated("aliases_updated")
	writeJSON(w, http.StatusOK, map[string]any{"aliases": aliases})
}

func (s *Service) handleDeleteAlias(w http.ResponseWriter, r *http.Request) {
	alias := r.PathValue("alias")
	if err := s.store.DeleteAlias(r.Context(), alias); err != nil {
		writeError(w, err)
		return
	}
	s.publishUpdated("aliases_updated")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleListFlags(w http.ResponseWriter, r *http.Request) {
	flags, err := s.store.ListFlags(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"flags": flags})
}

func (s *Service) handleSetFlag(w http.ResponseWriter, r *http.Request) {
	var req DonorFlagRequest
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	flag, err := s.store.SetDonorFlag(r.Context(), req.DonorName, req.Hidden, req.Note)
	if err != nil {
		writeError(w, err)
		return
	}
	s.publishUpdated("flags_updated")
	writeJSON(w, http.StatusOK, flag)
}

func (s *Service) handleListStreams(w http.ResponseWriter, r *http.Request) {
	snap, err := s.store.StreamsSnapshot(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Service) handleStartStream(w http.ResponseWriter, r *http.Request) {
	var req StreamMarkerRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeJSON(w, r, &req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
	}
	st, err := s.store.StartManualStream(r.Context(), req.Title)
	if err != nil {
		writeError(w, err)
		return
	}
	s.publishUpdated("manual_stream_started")
	writeJSON(w, http.StatusCreated, st)
}

func (s *Service) handleEndStream(w http.ResponseWriter, r *http.Request) {
	st, ended, err := s.store.EndManualStream(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	if !ended {
		http.Error(w, "no active manual stream", http.StatusNotFound)
		return
	}
	s.publishUpdated("manual_stream_ended")
	writeJSON(w, http.StatusOK, st)
}

func (s *Service) handleExportCSV(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rows, err := s.store.LoadAllHistoryRows(ctx)
	if err != nil {
		writeError(w, err)
		return
	}
	cur := s.store.LoadCuration(ctx)
	streamStart, streamEnd := s.store.StreamBounds(ctx)
	q := s.parseHistoryQuery(r, 0, false)
	q.Limit = 0
	q.Offset = 0
	_, items, _, _ := BuildHistory(rows, q, cur, s.opts.Now().UTC(), streamStart, streamEnd)

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="donations-export.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_ = WriteDonationsCSV(w, items, q.Currency)
}

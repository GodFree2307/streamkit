package donatestats

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/donations"
)

type HistoryRow struct {
	ID         string
	Provider   string
	ExternalID string
	DonorName  string
	Amount     float64
	Currency   string
	AmountBase float64
	Message    string
	IsGift     bool
	GiftName   string
	Excluded   bool
	CreatedAt  time.Time
}

type HistoryQuery struct {
	Window          string
	Query           string
	Provider        string
	Currency        string
	CurrencyFormat  string
	Timezone        string
	IncludeExcluded bool
	IncludeGifts    bool
	Limit           int
	Offset          int
}

type HistoryItem struct {
	ID              string  `json:"id"`
	Provider        string  `json:"provider"`
	ExternalID      string  `json:"externalId"`
	DonorName       string  `json:"donorName"`
	CanonicalDonor  string  `json:"canonicalDonor"`
	IsHidden        bool    `json:"isHidden,omitempty"`
	Amount          float64 `json:"amount"`
	Currency        string  `json:"currency"`
	AmountConverted float64 `json:"amountConverted"`
	FormattedAmount string  `json:"formattedAmount"`
	Message         string  `json:"message"`
	IsGift          bool    `json:"isGift,omitempty"`
	GiftName        string  `json:"giftName,omitempty"`
	Excluded        bool    `json:"excluded"`
	CreatedAt       string  `json:"createdAt"`
}

type DayBreakdown struct {
	Date           string  `json:"date"`
	Total          float64 `json:"total"`
	FormattedTotal string  `json:"formattedTotal"`
	Count          int     `json:"count"`
}

type ProviderBreakdown struct {
	Provider       string  `json:"provider"`
	Label          string  `json:"label"`
	Total          float64 `json:"total"`
	FormattedTotal string  `json:"formattedTotal"`
	Count          int     `json:"count"`
}

type HistorySummary struct {
	Currency         string              `json:"currency"`
	TotalAmount      float64             `json:"totalAmount"`
	FormattedTotal   string              `json:"formattedTotal"`
	Count            int                 `json:"count"`
	ExcludedCount    int                 `json:"excludedCount"`
	UniqueDonors     int                 `json:"uniqueDonors"`
	AverageAmount    float64             `json:"averageAmount"`
	FormattedAverage string              `json:"formattedAverage"`
	LargestAmount    float64             `json:"largestAmount"`
	FormattedLargest string              `json:"formattedLargest"`
	LargestDonor     string              `json:"largestDonor"`
	ByDay            []DayBreakdown      `json:"byDay"`
	ByProvider       []ProviderBreakdown `json:"byProvider"`
}

type HistoryResponse struct {
	Window  string          `json:"window"`
	Total   int             `json:"total"`
	HasMore bool            `json:"hasMore"`
	Summary HistorySummary  `json:"summary"`
	Items   []HistoryItem   `json:"items"`
	Aliases []DonorAlias    `json:"aliases"`
	Flags   []DonorFlag     `json:"flags"`
	Streams StreamsResponse `json:"streams"`
}

func providerDisplayLabel(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case donations.ProviderDonationAlerts:
		return "DonationAlerts"
	case donations.ProviderDonatePayRU:
		return "DonatePay.ru"
	case donations.ProviderDonatePayEU:
		return "DonatePay.eu"
	case donations.ProviderDonateX:
		return "DonateX"
	case donations.ProviderFetta:
		return "Fetta"
	case donations.ProviderManual:
		return "Вручную"
	case donations.ProviderTest:
		return "Тест"
	default:
		if provider == "" {
			return "Неизвестно"
		}
		return provider
	}
}

func (s *Store) LoadAllHistoryRows(ctx context.Context) ([]HistoryRow, error) {
	if s.db == nil {
		return []HistoryRow{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, provider, external_id, donor_name, amount, currency, amount_base,
		       message, is_gift, gift_name, excluded, created_at
		FROM donations
		WHERE is_test = 0
		ORDER BY created_at DESC, rowid DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]HistoryRow, 0)
	for rows.Next() {
		var (
			r        HistoryRow
			isGift   int
			excluded int
			tsRaw    string
		)
		if err := rows.Scan(
			&r.ID, &r.Provider, &r.ExternalID, &r.DonorName, &r.Amount, &r.Currency, &r.AmountBase,
			&r.Message, &isGift, &r.GiftName, &excluded, &tsRaw,
		); err != nil {
			return nil, err
		}
		r.IsGift = isGift != 0
		r.Excluded = excluded != 0
		r.Currency = donations.NormalizeCurrency(r.Currency)
		r.CreatedAt = parseTimestamp(tsRaw)
		out = append(out, r)
	}
	return out, rows.Err()
}

func BuildHistory(rows []HistoryRow, q HistoryQuery, cur Curation, now, streamStart, streamEnd time.Time) (HistorySummary, []HistoryItem, int, bool) {
	window := strings.ToLower(strings.TrimSpace(q.Window))
	if !validWindows[window] {
		window = WindowAll
	}
	targetCur := donations.NormalizeCurrency(q.Currency)
	if !donations.IsSupportedCurrency(targetCur) {
		targetCur = donations.DefaultBaseCurrency
	}
	format := strings.ToLower(strings.TrimSpace(q.CurrencyFormat))
	if format != FormatCode && format != FormatShort {
		format = FormatSymbol
	}
	loc := ResolveLocation(q.Timezone)
	start, end := WindowBounds(window, now, loc, streamStart, streamEnd)

	needle := strings.ToLower(strings.TrimSpace(q.Query))
	provFilter := strings.ToLower(strings.TrimSpace(q.Provider))

	byDayMap := make(map[string]*DayBreakdown)
	byProvMap := make(map[string]*ProviderBreakdown)
	uniqueDonors := make(map[string]struct{})

	var (
		totalAmt      float64
		activeCount   int
		excludedCount int
		largestAmt    float64
		largestDonor  string
		matchedItems  []HistoryItem
	)

	for _, r := range rows {
		if !q.IncludeGifts && r.IsGift {
			continue
		}
		if provFilter != "" && !strings.EqualFold(r.Provider, provFilter) {
			continue
		}
		ts := r.CreatedAt.UTC()
		if !start.IsZero() && ts.Before(start) {
			continue
		}
		if !end.IsZero() && ts.After(end) {
			continue
		}
		canon, key, isAnon, isHidden := ResolveDonor(r.DonorName, cur, "Аноним")
		if needle != "" {
			haystack := strings.ToLower(r.DonorName + "\n" + canon + "\n" + r.Message + "\n" + r.GiftName)
			if !strings.Contains(haystack, needle) {
				continue
			}
		}

		converted := donations.ConvertToBase(r.Amount, r.Currency, targetCur)
		if r.Excluded {
			excludedCount++
		} else {
			totalAmt = round2(totalAmt + converted)
			activeCount++
			if isAnon {
				uniqueDonors["__anon__"] = struct{}{}
			} else if key != "" {
				uniqueDonors[key] = struct{}{}
			}
			if converted > largestAmt {
				largestAmt = converted
				largestDonor = canon
			}
			dayKey := r.CreatedAt.UTC().In(loc).Format("2006-01-02")
			db, ok := byDayMap[dayKey]
			if !ok {
				db = &DayBreakdown{Date: dayKey}
				byDayMap[dayKey] = db
			}
			db.Total = round2(db.Total + converted)
			db.Count++

			pKey := strings.ToLower(strings.TrimSpace(r.Provider))
			pb, ok := byProvMap[pKey]
			if !ok {
				pb = &ProviderBreakdown{Provider: pKey, Label: providerDisplayLabel(pKey)}
				byProvMap[pKey] = pb
			}
			pb.Total = round2(pb.Total + converted)
			pb.Count++
		}

		if r.Excluded && !q.IncludeExcluded {
			continue
		}
		matchedItems = append(matchedItems, HistoryItem{
			ID:              r.ID,
			Provider:        r.Provider,
			ExternalID:      r.ExternalID,
			DonorName:       r.DonorName,
			CanonicalDonor:  canon,
			IsHidden:        isHidden,
			Amount:          r.Amount,
			Currency:        r.Currency,
			AmountConverted: converted,
			FormattedAmount: FormatCurrency(r.Amount, r.Currency, format),
			Message:         r.Message,
			IsGift:          r.IsGift,
			GiftName:        r.GiftName,
			Excluded:        r.Excluded,
			CreatedAt:       r.CreatedAt.UTC().Format(time.RFC3339),
		})
	}

	avg := 0.0
	if activeCount > 0 {
		avg = round2(totalAmt / float64(activeCount))
	}

	byDay := make([]DayBreakdown, 0, len(byDayMap))
	for _, d := range byDayMap {
		d.FormattedTotal = FormatCurrency(d.Total, targetCur, format)
		byDay = append(byDay, *d)
	}
	sort.Slice(byDay, func(i, j int) bool { return byDay[i].Date > byDay[j].Date })

	byProvider := make([]ProviderBreakdown, 0, len(byProvMap))
	for _, p := range byProvMap {
		p.FormattedTotal = FormatCurrency(p.Total, targetCur, format)
		byProvider = append(byProvider, *p)
	}
	sort.Slice(byProvider, func(i, j int) bool {
		if byProvider[i].Total != byProvider[j].Total {
			return byProvider[i].Total > byProvider[j].Total
		}
		return byProvider[i].Provider < byProvider[j].Provider
	})

	summary := HistorySummary{
		Currency:         targetCur,
		TotalAmount:      totalAmt,
		FormattedTotal:   FormatCurrency(totalAmt, targetCur, format),
		Count:            activeCount,
		ExcludedCount:    excludedCount,
		UniqueDonors:     len(uniqueDonors),
		AverageAmount:    avg,
		FormattedAverage: FormatCurrency(avg, targetCur, format),
		LargestAmount:    largestAmt,
		FormattedLargest: FormatCurrency(largestAmt, targetCur, format),
		LargestDonor:     largestDonor,
		ByDay:            byDay,
		ByProvider:       byProvider,
	}

	totalMatched := len(matchedItems)
	if matchedItems == nil {
		matchedItems = []HistoryItem{}
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}
	if offset >= totalMatched {
		return summary, []HistoryItem{}, totalMatched, false
	}
	paged := matchedItems[offset:]
	hasMore := false
	if q.Limit > 0 && len(paged) > q.Limit {
		paged = paged[:q.Limit]
		hasMore = true
	}
	return summary, paged, totalMatched, hasMore
}

package donatestats

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/donations"
)

type DonationRow struct {
	ID         string
	DonorName  string
	Amount     float64
	Currency   string
	AmountBase float64
	Message    string
	IsGift     bool
	GiftName   string
	CreatedAt  time.Time
}

type Curation struct {
	Aliases      map[string]string // lower(alias) -> canonical display name
	HiddenDonors map[string]bool   // lower(name) -> true
}

func ResolveLocation(tz string) *time.Location {
	tz = strings.TrimSpace(tz)
	if tz == "" {
		return time.Local
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.Local
	}
	return loc
}

func WindowBounds(window string, now time.Time, loc *time.Location, streamStart, streamEnd time.Time) (start, end time.Time) {
	if loc == nil {
		loc = time.Local
	}
	nowUTC := now.UTC()
	localNow := nowUTC.In(loc)

	switch window {
	case WindowAll:
		return time.Time{}, time.Time{}
	case WindowToday:
		midnight := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)
		return midnight.UTC(), time.Time{}
	case WindowWeek:
		offset := (int(localNow.Weekday()) + 6) % 7 // Monday = 0, Sunday = 6
		monday := time.Date(localNow.Year(), localNow.Month(), localNow.Day()-offset, 0, 0, 0, 0, loc)
		return monday.UTC(), time.Time{}
	case WindowMonth:
		first := time.Date(localNow.Year(), localNow.Month(), 1, 0, 0, 0, 0, loc)
		return first.UTC(), time.Time{}
	case WindowLast7d:
		return nowUTC.Add(-7 * 24 * time.Hour), time.Time{}
	case WindowLast30d:
		return nowUTC.Add(-30 * 24 * time.Hour), time.Time{}
	case WindowStream:
		if !streamStart.IsZero() {
			var endUTC time.Time
			if !streamEnd.IsZero() {
				endUTC = streamEnd.UTC()
			}
			return streamStart.UTC(), endUTC
		}
		midnight := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)
		return midnight.UTC(), time.Time{}
	default:
		return time.Time{}, time.Time{}
	}
}

func isAnonymousName(lower string) bool {
	return lower == "" || lower == "аноним" || lower == "anonymous" || lower == "anon"
}

func ResolveDonor(rawName string, cur Curation, anonLabel string) (canonical, key string, isAnon, isHidden bool) {
	trimmed := strings.TrimSpace(rawName)
	lower := strings.ToLower(trimmed)
	if anonLabel == "" {
		anonLabel = "Аноним"
	}

	resolved := trimmed
	aliased := false
	curKey := lower
	for i := 0; i < 4 && cur.Aliases != nil; i++ {
		next, ok := cur.Aliases[curKey]
		if !ok || strings.TrimSpace(next) == "" {
			break
		}
		nextTrimmed := strings.TrimSpace(next)
		nextKey := strings.ToLower(nextTrimmed)
		aliased = true
		resolved = nextTrimmed
		if nextKey == curKey {
			break
		}
		curKey = nextKey
	}

	canonicalKey := strings.ToLower(resolved)
	if !aliased && isAnonymousName(lower) {
		hidden := cur.HiddenDonors != nil && (cur.HiddenDonors[lower] || cur.HiddenDonors[strings.ToLower(anonLabel)])
		return anonLabel, "", true, hidden
	}
	if cur.HiddenDonors != nil && (cur.HiddenDonors[lower] || cur.HiddenDonors[canonicalKey]) {
		isHidden = true
	}
	return resolved, canonicalKey, false, isHidden
}

func FilterRows(rows []DonationRow, includeGifts bool, start, end time.Time) []DonationRow {
	out := make([]DonationRow, 0, len(rows))
	for _, r := range rows {
		if !includeGifts && r.IsGift {
			continue
		}
		ts := r.CreatedAt.UTC()
		if !start.IsZero() && ts.Before(start) {
			continue
		}
		if !end.IsZero() && ts.After(end) {
			continue
		}
		out = append(out, r)
	}
	return out
}

func rowAmountInCurrency(r DonationRow, targetCurrency string) float64 {
	return donations.ConvertToBase(r.Amount, r.Currency, targetCurrency)
}

func totalsForRows(rows []DonationRow, currency string, cur Curation, anonLabel string) (total float64, count int, donors int) {
	seen := make(map[string]struct{})
	for _, r := range rows {
		total += rowAmountInCurrency(r, currency)
		count++
		_, key, isAnon, _ := ResolveDonor(r.DonorName, cur, anonLabel)
		if isAnon {
			seen["__anon__"] = struct{}{}
		} else if key != "" {
			seen[key] = struct{}{}
		}
	}
	return round2(total), count, len(seen)
}

func BuildBlock(rows []DonationRow, mode string, w Widget, cur Curation) StatBlock {
	total, count, donorCount := totalsForRows(rows, w.Currency, cur, w.AnonymousLabel)
	title := w.Title
	if title == "" || w.Mode == ModeCarousel {
		title = DefaultTitleForMode(mode)
	}
	block := StatBlock{
		Mode:           mode,
		Title:          title,
		TotalAmount:    total,
		FormattedTotal: FormatCurrency(total, w.Currency, w.CurrencyFormat),
		DonationCount:  count,
		DonorCount:     donorCount,
		Entries:        []Entry{},
	}

	limit := w.Limit
	if limit < 1 {
		limit = 5
	}

	switch mode {
	case ModeTopDonors:
		type agg struct {
			name   string
			amount float64
			count  int
			isAnon bool
		}
		byKey := make(map[string]*agg)
		for _, r := range rows {
			canon, key, isAnon, isHidden := ResolveDonor(r.DonorName, cur, w.AnonymousLabel)
			if isHidden || (isAnon && !w.ShowAnonymous) {
				continue
			}
			mapKey := key
			if isAnon {
				mapKey = "__anon__"
			}
			item, ok := byKey[mapKey]
			if !ok {
				item = &agg{name: canon, isAnon: isAnon}
				byKey[mapKey] = item
			}
			item.amount = round2(item.amount + rowAmountInCurrency(r, w.Currency))
			item.count++
		}
		items := make([]*agg, 0, len(byKey))
		for _, it := range byKey {
			items = append(items, it)
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].amount != items[j].amount {
				return items[i].amount > items[j].amount
			}
			if items[i].count != items[j].count {
				return items[i].count > items[j].count
			}
			return strings.ToLower(items[i].name) < strings.ToLower(items[j].name)
		})
		if len(items) > limit {
			items = items[:limit]
		}
		for i, it := range items {
			block.Entries = append(block.Entries, Entry{
				Rank:            i + 1,
				DonorName:       TruncateName(it.name, w.MaxNameLength),
				Amount:          it.amount,
				FormattedAmount: FormatCurrency(it.amount, w.Currency, w.CurrencyFormat),
				Count:           it.count,
				IsAnonymous:     it.isAnon,
			})
		}

	case ModeBiggest:
		var (
			best    DonationRow
			bestAmt float64
			bestNom string
			bestAn  bool
			found   bool
		)
		for _, r := range rows {
			canon, _, isAnon, isHidden := ResolveDonor(r.DonorName, cur, w.AnonymousLabel)
			if isHidden || (isAnon && !w.ShowAnonymous) {
				continue
			}
			amt := rowAmountInCurrency(r, w.Currency)
			if !found || amt > bestAmt || (amt == bestAmt && r.CreatedAt.After(best.CreatedAt)) {
				best = r
				bestAmt = amt
				bestNom = canon
				bestAn = isAnon
				found = true
			}
		}
		if found {
			msg := ""
			if w.ShowMessages {
				msg = best.Message
			}
			block.Entries = append(block.Entries, Entry{
				Rank:            1,
				DonorName:       TruncateName(bestNom, w.MaxNameLength),
				Amount:          bestAmt,
				FormattedAmount: FormatCurrency(bestAmt, w.Currency, w.CurrencyFormat),
				Count:           1,
				Message:         msg,
				IsAnonymous:     bestAn,
				IsGift:          best.IsGift,
				GiftName:        best.GiftName,
				CreatedAt:       best.CreatedAt.UTC().Format(time.RFC3339),
			})
		}

	case ModeLatest, ModeRecent:
		type candidate struct {
			row    DonationRow
			amount float64
			name   string
			isAnon bool
		}
		list := make([]candidate, 0, len(rows))
		for _, r := range rows {
			canon, _, isAnon, isHidden := ResolveDonor(r.DonorName, cur, w.AnonymousLabel)
			if isHidden || (isAnon && !w.ShowAnonymous) {
				continue
			}
			list = append(list, candidate{
				row:    r,
				amount: rowAmountInCurrency(r, w.Currency),
				name:   canon,
				isAnon: isAnon,
			})
		}
		sort.SliceStable(list, func(i, j int) bool {
			return list[i].row.CreatedAt.After(list[j].row.CreatedAt)
		})
		capLen := limit
		if mode == ModeLatest {
			capLen = 1
		}
		if len(list) > capLen {
			list = list[:capLen]
		}
		for i, item := range list {
			msg := ""
			if w.ShowMessages {
				msg = item.row.Message
			}
			block.Entries = append(block.Entries, Entry{
				Rank:            i + 1,
				DonorName:       TruncateName(item.name, w.MaxNameLength),
				Amount:          item.amount,
				FormattedAmount: FormatCurrency(item.amount, w.Currency, w.CurrencyFormat),
				Count:           1,
				Message:         msg,
				IsAnonymous:     item.isAnon,
				IsGift:          item.row.IsGift,
				GiftName:        item.row.GiftName,
				CreatedAt:       item.row.CreatedAt.UTC().Format(time.RFC3339),
			})
		}

	case ModePeriodTotal:
		// Summary totals already populated above.
	}

	return block
}

func Aggregate(rows []DonationRow, w Widget, cur Curation, now, streamStart, streamEnd time.Time) WidgetData {
	loc := ResolveLocation(w.Timezone)
	start, end := WindowBounds(w.Window, now, loc, streamStart, streamEnd)
	filtered := FilterRows(rows, w.IncludeGifts, start, end)

	var modes []string
	if w.Mode == ModeCarousel {
		modes = w.CarouselBlocks
		if len(modes) == 0 {
			modes = defaultCarouselBlocks
		}
	} else {
		modes = []string{w.Mode}
	}

	blocks := make([]StatBlock, 0, len(modes))
	for _, m := range modes {
		blocks = append(blocks, BuildBlock(filtered, m, w, cur))
	}

	var startStr, endStr string
	if !start.IsZero() {
		startStr = start.UTC().Format(time.RFC3339)
	}
	if !end.IsZero() {
		endStr = end.UTC().Format(time.RFC3339)
	}
	return WidgetData{
		Widget:      w,
		WindowStart: startStr,
		WindowEnd:   endStr,
		Blocks:      blocks,
		UpdatedAt:   now.UTC().Format(time.RFC3339),
	}
}

func BuildSummary(rows []DonationRow, cfg AnnouncementSettings, window string, cur Curation, now, streamStart, streamEnd time.Time) SummaryResponse {
	if !validWindows[window] {
		window = cfg.SummaryWindow
	}
	if !validWindows[window] {
		window = WindowStream
	}
	loc := ResolveLocation(cfg.Timezone)
	start, end := WindowBounds(window, now, loc, streamStart, streamEnd)
	filtered := FilterRows(rows, cfg.IncludeGifts, start, end)

	helper := Widget{
		Mode:           ModeTopDonors,
		Limit:          1,
		Currency:       cfg.Currency,
		CurrencyFormat: cfg.CurrencyFormat,
		ShowAnonymous:  true,
		AnonymousLabel: "Аноним",
		MaxNameLength:  64,
	}
	topBlock := BuildBlock(filtered, ModeTopDonors, helper, cur)
	bigBlock := BuildBlock(filtered, ModeBiggest, helper, cur)

	topLabel := "—"
	topDonor := ""
	topAmt := 0.0
	if len(topBlock.Entries) > 0 {
		e := topBlock.Entries[0]
		topDonor = e.DonorName
		topAmt = e.Amount
		topLabel = fmt.Sprintf("%s (%s)", e.DonorName, e.FormattedAmount)
	}

	bigLabel := "—"
	bigDonor := ""
	bigAmt := 0.0
	if len(bigBlock.Entries) > 0 {
		e := bigBlock.Entries[0]
		bigDonor = e.DonorName
		bigAmt = e.Amount
		bigLabel = fmt.Sprintf("%s (%s)", e.DonorName, e.FormattedAmount)
	}

	dateStr := now.UTC().In(loc).Format("02.01.2006")
	stats := SummaryStats{
		Window:         window,
		TotalAmount:    topBlock.TotalAmount,
		FormattedTotal: topBlock.FormattedTotal,
		DonationCount:  topBlock.DonationCount,
		DonorCount:     topBlock.DonorCount,
		TopDonor:       topDonor,
		TopAmount:      topAmt,
		BiggestDonor:   bigDonor,
		BiggestAmount:  bigAmt,
		Date:           dateStr,
	}
	vars := map[string]string{
		"donors":  strconv.Itoa(stats.DonorCount),
		"total":   stats.FormattedTotal,
		"count":   strconv.Itoa(stats.DonationCount),
		"top":     topLabel,
		"biggest": bigLabel,
		"date":    stats.Date,
	}
	return SummaryResponse{
		Stats:   stats,
		Message: ExpandTemplate(cfg.SummaryTemplate, vars),
	}
}

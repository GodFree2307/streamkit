package credits

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

func tableExists(ctx context.Context, db *sql.DB, name string) bool {
	if db == nil {
		return false
	}
	var count int
	err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&count)
	return err == nil && count == 1
}

func parseTimeFlex(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), true
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), true
	}
	return time.Time{}, false
}

func resolveWindowStart(ctx context.Context, db *sql.DB, window string, now time.Time) time.Time {
	nowUTC := now.UTC()
	switch window {
	case WindowAll:
		return time.Time{}
	case WindowToday:
		return time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
	default:
		var latest time.Time
		if tableExists(ctx, db, "manual_streams") {
			var started string
			if err := db.QueryRowContext(ctx, `SELECT started_at FROM manual_streams ORDER BY started_at DESC LIMIT 1`).Scan(&started); err == nil {
				if t, ok := parseTimeFlex(started); ok && t.After(latest) {
					latest = t
				}
			}
		}
		if tableExists(ctx, db, "channel_events") {
			var created string
			if err := db.QueryRowContext(ctx, `SELECT created_at FROM channel_events WHERE event_type = 'stream_online' AND is_test = 0 ORDER BY created_at DESC LIMIT 1`).Scan(&created); err == nil {
				if t, ok := parseTimeFlex(created); ok && t.After(latest) {
					latest = t
				}
			}
		}
		if !latest.IsZero() {
			return latest
		}
		return time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
	}
}

func formatNum(v float64) string {
	if math.Abs(v-math.Round(v)) < 1e-6 {
		return strconv.FormatInt(int64(math.Round(v)), 10)
	}
	return strings.TrimRight(strings.TrimRight(strconv.FormatFloat(v, 'f', 2, 64), "0"), ".")
}

func sortItems(items []CreditItem, sortBy string) {
	switch sortBy {
	case "name":
		sort.SliceStable(items, func(i, j int) bool {
			return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
		})
	case "recent":
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].At != items[j].At {
				return items[i].At > items[j].At
			}
			return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
		})
	default:
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].Metric != items[j].Metric {
				return items[i].Metric > items[j].Metric
			}
			return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
		})
	}
}

// Compile gathers contributors across local SQLite tables, applies bot and manual exclusions,
// resolves donor aliases/flags, invokes optional Phase 4 providers, and returns ordered sections.
func Compile(ctx context.Context, db *sql.DB, cfg Settings, bots BotChecker, extras []ExtraSectionProvider, windowOverride string, now time.Time) CreditsData {
	win := cfg.Window
	if strings.TrimSpace(windowOverride) != "" {
		win = NormalizeWindow(windowOverride)
	}
	since := resolveWindowStart(ctx, db, win, now)

	excludedSet := make(map[string]struct{}, len(cfg.ExcludedUsers))
	for _, u := range cfg.ExcludedUsers {
		excludedSet[strings.ToLower(strings.TrimSpace(u))] = struct{}{}
	}
	isExcluded := func(login, display string) bool {
		l := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(login), "@"))
		d := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(display), "@"))
		if l != "" {
			if _, ok := excludedSet[l]; ok {
				return true
			}
			if cfg.ExcludeBots && bots != nil && bots.IsBot(l) {
				return true
			}
		}
		if d != "" {
			if _, ok := excludedSet[d]; ok {
				return true
			}
			if cfg.ExcludeBots && bots != nil && bots.IsBot(d) {
				return true
			}
		}
		return false
	}

	raw := make(map[string][]CreditItem, len(builtInSectionOrder))
	stats := CreditsStats{}

	if db != nil {
		aliases := make(map[string]string)
		hidden := make(map[string]bool)
		if tableExists(ctx, db, "donor_aliases") {
			if rows, err := db.QueryContext(ctx, `SELECT alias_name, canonical_name FROM donor_aliases`); err == nil {
				for rows.Next() {
					var a, c string
					if rows.Scan(&a, &c) == nil {
						aliases[strings.ToLower(strings.TrimSpace(a))] = strings.TrimSpace(c)
					}
				}
				rows.Close()
			}
		}
		if tableExists(ctx, db, "donor_flags") {
			if rows, err := db.QueryContext(ctx, `SELECT donor_name, hidden FROM donor_flags`); err == nil {
				for rows.Next() {
					var name string
					var h int
					if rows.Scan(&name, &h) == nil && h != 0 {
						hidden[strings.ToLower(strings.TrimSpace(name))] = true
					}
				}
				rows.Close()
			}
		}
		resolveDonor := func(name string) (canonical string, skip bool) {
			cur := strings.TrimSpace(name)
			if cur == "" {
				cur = "Аноним"
			}
			if hidden[strings.ToLower(cur)] {
				return "", true
			}
			for i := 0; i < 4; i++ {
				if next, ok := aliases[strings.ToLower(cur)]; ok && next != "" {
					if strings.EqualFold(next, cur) {
						break
					}
					cur = next
					if hidden[strings.ToLower(cur)] {
						return "", true
					}
				} else {
					break
				}
			}
			return cur, isExcluded("", cur)
		}

		// 1. Donors
		if tableExists(ctx, db, "donations") {
			type dRow struct {
				name    string
				amt     float64
				amtBase float64
				at      string
			}
			dRows := make([]dRow, 0)
			if rows, err := db.QueryContext(ctx, `SELECT donor_name, amount, amount_base, created_at FROM donations WHERE is_test = 0 AND excluded = 0`); err == nil {
				for rows.Next() {
					var r dRow
					if rows.Scan(&r.name, &r.amt, &r.amtBase, &r.at) == nil {
						dRows = append(dRows, r)
					}
				}
				rows.Close()
			}
			type agg struct {
				name  string
				total float64
				at    string
			}
			byDonor := make(map[string]*agg)
			for _, r := range dRows {
				t, ok := parseTimeFlex(r.at)
				if !since.IsZero() && (!ok || t.Before(since)) {
					continue
				}
				name, skip := resolveDonor(r.name)
				if skip {
					continue
				}
				val := r.amtBase
				if val <= 0 {
					val = r.amt
				}
				if val <= 0 {
					continue
				}
				key := strings.ToLower(name)
				a := byDonor[key]
				if a == nil {
					a = &agg{name: name}
					byDonor[key] = a
				}
				a.total += val
				if r.at > a.at {
					a.at = r.at
				}
				stats.TotalDonated += val
			}
			stats.TotalDonated = math.Round(stats.TotalDonated*100) / 100
			stats.DonorCount = len(byDonor)
			for _, a := range byDonor {
				raw[SecDonors] = append(raw[SecDonors], CreditItem{
					Name:   a.name,
					Detail: formatNum(a.total) + " ₽",
					Metric: a.total,
					At:     a.at,
				})
			}
		}

		// 2. Channel events (subs, gift givers, cheerers, raiders, followers)
		if tableExists(ctx, db, "channel_events") {
			type evRow struct {
				evType  string
				login   string
				name    string
				amount  string
				months  int
				viewers int
				at      string
			}
			evRows := make([]evRow, 0)
			if rows, err := db.QueryContext(ctx, `SELECT event_type, user_login, user_name, amount, months, viewers, created_at FROM channel_events WHERE is_test = 0`); err == nil {
				for rows.Next() {
					var r evRow
					if rows.Scan(&r.evType, &r.login, &r.name, &r.amount, &r.months, &r.viewers, &r.at) == nil {
						evRows = append(evRows, r)
					}
				}
				rows.Close()
			}
			type agg struct {
				name   string
				metric float64
				at     string
			}
			subs := make(map[string]*agg)
			gifts := make(map[string]*agg)
			bits := make(map[string]*agg)
			raids := make(map[string]*agg)
			follows := make(map[string]*agg)
			addAgg := func(m map[string]*agg, key, name string, val float64, at string) {
				a := m[key]
				if a == nil {
					a = &agg{name: name}
					m[key] = a
				}
				a.metric += val
				if at > a.at {
					a.at = at
				}
			}
			for _, r := range evRows {
				t, ok := parseTimeFlex(r.at)
				if !since.IsZero() && (!ok || t.Before(since)) {
					continue
				}
				disp := strings.TrimSpace(r.name)
				if disp == "" {
					disp = strings.TrimSpace(r.login)
				}
				if disp == "" || isExcluded(r.login, disp) {
					continue
				}
				key := strings.ToLower(disp)
				switch r.evType {
				case "sub", "resub":
					m := float64(r.months)
					if m <= 0 {
						m = 1
					}
					addAgg(subs, key, disp, m, r.at)
					stats.SubCount++
				case "gift_sub":
					cnt, err := strconv.ParseFloat(strings.TrimSpace(r.amount), 64)
					if err != nil || cnt <= 0 {
						cnt = 1
					}
					addAgg(gifts, key, disp, cnt, r.at)
					stats.SubCount += int(cnt)
				case "bits":
					amt, err := strconv.ParseFloat(strings.TrimSpace(r.amount), 64)
					if err != nil || amt <= 0 {
						amt = 0
					}
					if amt > 0 {
						addAgg(bits, key, disp, amt, r.at)
					}
				case "raid":
					v := float64(r.viewers)
					if v < 0 {
						v = 0
					}
					if cur := raids[key]; cur == nil || v > cur.metric {
						raids[key] = &agg{name: disp, metric: v, at: r.at}
					}
					stats.RaidCount++
				case "follow":
					if follows[key] == nil {
						follows[key] = &agg{name: disp, metric: 1, at: r.at}
						stats.FollowerCount++
					}
				}
			}
			for _, a := range subs {
				det := ""
				if a.metric > 1 {
					det = fmt.Sprintf("%d мес.", int(a.metric))
				}
				raw[SecSubscribers] = append(raw[SecSubscribers], CreditItem{Name: a.name, Detail: det, Metric: a.metric, At: a.at})
			}
			for _, a := range gifts {
				raw[SecGiftGivers] = append(raw[SecGiftGivers], CreditItem{Name: a.name, Detail: fmt.Sprintf("%d подп.", int(a.metric)), Metric: a.metric, At: a.at})
			}
			for _, a := range bits {
				raw[SecCheerers] = append(raw[SecCheerers], CreditItem{Name: a.name, Detail: formatNum(a.metric) + " bits", Metric: a.metric, At: a.at})
			}
			for _, a := range raids {
				raw[SecRaiders] = append(raw[SecRaiders], CreditItem{Name: a.name, Detail: fmt.Sprintf("%d зрит.", int(a.metric)), Metric: a.metric, At: a.at})
			}
			for _, a := range follows {
				raw[SecFollowers] = append(raw[SecFollowers], CreditItem{Name: a.name, Metric: a.metric, At: a.at})
			}
		}

		// 3. Chat messages (top chatters, first chatter, moderators)
		if tableExists(ctx, db, "chat_messages") {
			type mRow struct {
				source string
				author string
				login  string
				badges string
				kind   string
				ts     string
			}
			mRows := make([]mRow, 0)
			if rows, err := db.QueryContext(ctx, `SELECT source, author, login, badges_json, kind, timestamp FROM chat_messages WHERE deleted = 0 ORDER BY timestamp ASC, seq ASC`); err == nil {
				for rows.Next() {
					var r mRow
					if rows.Scan(&r.source, &r.author, &r.login, &r.badges, &r.kind, &r.ts) == nil {
						mRows = append(mRows, r)
					}
				}
				rows.Close()
			}
			type chatter struct {
				name  string
				count int
				at    string
				isMod bool
			}
			byUser := make(map[string]*chatter)
			var first *CreditItem
			for _, r := range mRows {
				if r.source == "demo" || r.kind == "system" {
					continue
				}
				t, ok := parseTimeFlex(r.ts)
				if !since.IsZero() && (!ok || t.Before(since)) {
					continue
				}
				disp := strings.TrimSpace(r.author)
				if disp == "" {
					disp = strings.TrimSpace(r.login)
				}
				if disp == "" || isExcluded(r.login, disp) {
					continue
				}
				key := strings.ToLower(strings.TrimSpace(r.login))
				if key == "" {
					key = strings.ToLower(disp)
				}
				ch := byUser[key]
				if ch == nil {
					ch = &chatter{name: disp}
					byUser[key] = ch
				}
				ch.count++
				if r.ts > ch.at {
					ch.at = r.ts
				}
				var badges []string
				if json.Unmarshal([]byte(r.badges), &badges) == nil {
					for _, b := range badges {
						if strings.EqualFold(b, "moderator") {
							ch.isMod = true
							break
						}
					}
				}
				if first == nil {
					first = &CreditItem{Name: disp, Detail: "первым написал в чат", Metric: 1, At: r.ts}
				}
				stats.MessageCount++
			}
			if first != nil {
				raw[SecFirstChatter] = []CreditItem{*first}
			}
			for _, ch := range byUser {
				raw[SecTopChatters] = append(raw[SecTopChatters], CreditItem{
					Name:   ch.name,
					Detail: fmt.Sprintf("%d сообщ.", ch.count),
					Metric: float64(ch.count),
					At:     ch.at,
				})
				if ch.isMod {
					raw[SecModerators] = append(raw[SecModerators], CreditItem{
						Name:   ch.name,
						Metric: float64(ch.count),
						At:     ch.at,
					})
				}
			}
		}
	}

	// Phase 4 provider hooks (achievements, gacha_leaders).
	for _, p := range extras {
		if p == nil {
			continue
		}
		for _, id := range []string{SecAchievements, SecGachaLeaders} {
			for _, item := range p.CreditsSection(ctx, id, since, 200) {
				if isExcluded("", item.Name) {
					continue
				}
				raw[id] = append(raw[id], item)
			}
		}
	}

	type orderedSection struct {
		order int
		sec   CompiledSection
	}
	collected := make([]orderedSection, 0, len(cfg.Sections)+len(cfg.CustomSections))
	for _, sc := range cfg.Sections {
		if !sc.Enabled {
			continue
		}
		items := append([]CreditItem{}, raw[sc.ID]...)
		if len(items) == 0 {
			continue
		}
		sortItems(items, sc.SortBy)
		if sc.Limit > 0 && len(items) > sc.Limit {
			items = items[:sc.Limit]
		}
		collected = append(collected, orderedSection{
			order: sc.Order,
			sec: CompiledSection{
				ID:    sc.ID,
				Title: sc.Title,
				Items: items,
			},
		})
	}
	for _, cs := range cfg.CustomSections {
		if !cs.Enabled || len(cs.Items) == 0 {
			continue
		}
		items := make([]CreditItem, 0, len(cs.Items))
		for _, name := range cs.Items {
			items = append(items, CreditItem{Name: name})
		}
		collected = append(collected, orderedSection{
			order: cs.Order,
			sec: CompiledSection{
				ID:    cs.ID,
				Title: cs.Title,
				Items: items,
			},
		})
	}
	sort.SliceStable(collected, func(i, j int) bool {
		return collected[i].order < collected[j].order
	})
	sections := make([]CompiledSection, 0, len(collected))
	for _, c := range collected {
		sections = append(sections, c.sec)
	}

	sinceStr := ""
	if !since.IsZero() {
		sinceStr = since.UTC().Format(time.RFC3339)
	}
	bgURL, bgKind := MediaURLFor(cfg.BgMedia)
	musicURL, _ := MediaURLFor(cfg.MusicMedia)

	return CreditsData{
		Window:      win,
		Since:       sinceStr,
		CompiledAt:  now.UTC().Format(time.RFC3339),
		HeaderTitle: cfg.HeaderTitle,
		Subtitle:    cfg.Subtitle,
		FooterText:  cfg.FooterText,
		Sections:    sections,
		Stats:       stats,
		BgMediaURL:  bgURL,
		BgMediaKind: bgKind,
		MusicURL:    musicURL,
	}
}

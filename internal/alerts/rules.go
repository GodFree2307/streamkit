package alerts

import (
	"math"
	"strconv"
	"strings"
)

func metricAmount(ev IncomingEvent) float64 {
	if ev.AmountBase > 0 {
		return ev.AmountBase
	}
	return ev.Amount
}

func normalizeTierToken(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, " ", "")
	switch s {
	case "1000", "tier1", "t1":
		return "tier1"
	case "2000", "tier2", "t2":
		return "tier2"
	case "3000", "tier3", "t3":
		return "tier3"
	case "prime", "twitchprime", "primegaming":
		return "prime"
	default:
		return s
	}
}

func tierMatches(ruleTier, eventTitle string) bool {
	rt := normalizeTierToken(ruleTier)
	if rt == "" {
		return true
	}
	et := strings.ToLower(strings.TrimSpace(eventTitle))
	etNorm := normalizeTierToken(eventTitle)
	if etNorm == rt {
		return true
	}
	return strings.Contains(et, strings.ToLower(strings.TrimSpace(ruleTier)))
}

func userMatches(ruleUser, eventUser, eventLogin string) bool {
	ru := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ruleUser), "@"))
	if ru == "" {
		return true
	}
	if strings.ToLower(strings.TrimSpace(eventUser)) == ru {
		return true
	}
	if strings.ToLower(strings.TrimSpace(eventLogin)) == ru {
		return true
	}
	return false
}

func ruleBetter(a, b Rule) bool {
	aUser := strings.TrimSpace(a.MatchUser) != ""
	bUser := strings.TrimSpace(b.MatchUser) != ""
	if aUser != bUser {
		return aUser
	}
	aExact := a.ExactAmount > 0
	bExact := b.ExactAmount > 0
	if aExact != bExact {
		return aExact
	}
	aTier := strings.TrimSpace(a.MatchTier) != ""
	bTier := strings.TrimSpace(b.MatchTier) != ""
	if aTier != bTier {
		return aTier
	}
	if a.MinAmount != b.MinAmount {
		return a.MinAmount > b.MinAmount
	}
	if a.Priority != b.Priority {
		return a.Priority > b.Priority
	}
	return a.ID < b.ID
}

func matchForType(rules []Rule, eventType string, ev IncomingEvent) (Rule, bool) {
	metric := metricAmount(ev)
	var (
		best  Rule
		found bool
	)
	for _, r := range rules {
		if !r.Enabled || r.EventType != eventType {
			continue
		}
		if !userMatches(r.MatchUser, ev.User, ev.UserLogin) {
			continue
		}
		if !tierMatches(r.MatchTier, ev.Title) {
			continue
		}
		if r.ExactAmount > 0 && math.Abs(metric-r.ExactAmount) >= 0.005 {
			continue
		}
		if metric < r.MinAmount {
			continue
		}
		if !found || ruleBetter(r, best) {
			best = r
			found = true
		}
	}
	return best, found
}

// MatchRule picks the highest-ranking qualifying rule for ev.
// Gift events fall back to donation rules when no gift-specific rule qualifies.
func MatchRule(rules []Rule, ev IncomingEvent) (Rule, bool) {
	eventType := strings.ToLower(strings.TrimSpace(ev.EventType))
	if ev.IsGift && (eventType == "" || eventType == EventDonation) {
		eventType = EventGift
	}
	if r, ok := matchForType(rules, eventType, ev); ok {
		return r, true
	}
	if eventType == EventGift {
		return matchForType(rules, EventDonation, ev)
	}
	return Rule{}, false
}

// ExpandTemplate performs single-pass token replacement so user-supplied values
// containing "{amount}" or other tokens are never re-expanded.
func ExpandTemplate(tmpl string, ev IncomingEvent) string {
	user := strings.TrimSpace(ev.User)
	if user == "" {
		user = strings.TrimSpace(ev.UserLogin)
	}
	if user == "" {
		user = "Аноним"
	}
	giftPrice := ev.GiftPrice
	if giftPrice <= 0 && ev.IsGift {
		giftPrice = ev.Amount
	}
	replacer := strings.NewReplacer(
		"{user}", user,
		"{amount}", formatNumber(ev.Amount),
		"{currency}", strings.TrimSpace(ev.Currency),
		"{message}", ev.Message,
		"{months}", strconv.Itoa(ev.Months),
		"{viewers}", strconv.Itoa(ev.Viewers),
		"{title}", ev.Title,
		"{gift}", ev.GiftName,
		"{giftPrice}", formatNumber(giftPrice),
	)
	return replacer.Replace(tmpl)
}

// BuildTTSText builds the spoken readout string for an alert, honoring GiftReadItemName.
func BuildTTSText(rule Rule, ev IncomingEvent, headline string) string {
	msg := strings.TrimSpace(ev.Message)
	if ev.IsGift {
		item := strings.TrimSpace(ev.GiftName)
		if rule.GiftReadItemName && item != "" {
			if msg != "" {
				return "Подарок " + item + ". " + msg
			}
			return "Подарок " + item
		}
		if msg != "" {
			return msg
		}
		return ""
	}
	if msg != "" {
		return msg
	}
	if strings.TrimSpace(headline) != "" {
		return strings.TrimSpace(headline)
	}
	return ""
}

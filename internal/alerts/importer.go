package alerts

import (
	"encoding/json"
	"fmt"
	"strings"
)

func detectImportSource(raw []byte) string {
	var probe map[string]any
	if json.Unmarshal(raw, &probe) == nil {
		if _, ok := probe["variations"]; ok {
			return "donationalerts"
		}
		if _, ok := probe["alerts"]; ok {
			return "donatepay"
		}
		if _, ok := probe["rules"]; ok {
			return "native"
		}
	}
	var arr []map[string]any
	if json.Unmarshal(raw, &arr) == nil && len(arr) > 0 {
		first := arr[0]
		if _, ok := first["min_amount"]; ok {
			return "donationalerts"
		}
		if _, ok := first["sum"]; ok {
			return "donatepay"
		}
		if _, ok := first["minAmount"]; ok {
			if _, hasKind := first["eventType"]; hasKind {
				return "native"
			}
			return "donatex"
		}
	}
	return "native"
}

func asFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case string:
		var f float64
		_, _ = fmt.Sscanf(strings.ReplaceAll(strings.TrimSpace(x), ",", "."), "%f", &f)
		return f
	default:
		return 0
	}
}

func asString(v any) string {
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func asBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case string:
		s := strings.ToLower(strings.TrimSpace(x))
		return s == "true" || s == "1" || s == "yes"
	default:
		return false
	}
}

func durationToMs(v any) int {
	n := asFloat(v)
	if n <= 0 {
		return DefaultDurationMs
	}
	// Values <= 120 are treated as seconds from external provider exports.
	if n <= 120 {
		return int(n * 1000)
	}
	return int(n)
}

func volumeToUnit(v any) float64 {
	n := asFloat(v)
	if v == nil {
		return 0.8
	}
	if n > 1 {
		n = n / 100
	}
	if n < 0 {
		return 0
	}
	if n > 1 {
		return 1
	}
	return n
}

func normalizeImportedEventType(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "donation", "donate", "donations":
		return EventDonation
	case "gift", "gifts":
		return EventGift
	case "follow", "follower":
		return EventFollow
	case "sub", "subscribe", "subscription":
		return EventSub
	case "resub", "resubscribe":
		return EventResub
	case "gift_sub", "giftsub", "subgift":
		return EventGiftSub
	case "raid":
		return EventRaid
	case "bits", "cheer":
		return EventBits
	case "redemption", "reward":
		return EventRedemption
	default:
		return EventDonation
	}
}

// ImportRules converts DonationAlerts, DonatePay, DonateX, or native JSON exports
// into normalized local Rule records while stripping external media/sound URLs.
func ImportRules(source string, raw json.RawMessage) (string, []Rule, error) {
	if len(raw) == 0 {
		return "", nil, ErrInvalidImport
	}
	src := strings.ToLower(strings.TrimSpace(source))
	if src == "" || src == "auto" {
		src = detectImportSource(raw)
	}
	switch src {
	case "donationalerts", "donatepay", "donatex", "native":
	default:
		return "", nil, fmt.Errorf("%w: unsupported source %q", ErrInvalidImport, src)
	}

	if src == "native" {
		var wrap struct {
			Rules []Rule `json:"rules"`
		}
		if json.Unmarshal(raw, &wrap) == nil && len(wrap.Rules) > 0 {
			return src, normalizeImportedRules(wrap.Rules), nil
		}
		var list []Rule
		if json.Unmarshal(raw, &list) == nil && len(list) > 0 {
			return src, normalizeImportedRules(list), nil
		}
	}

	var items []map[string]any
	var obj map[string]any
	if json.Unmarshal(raw, &obj) == nil {
		for _, key := range []string{"variations", "alerts", "rules", "data", "items"} {
			if rawArr, ok := obj[key].([]any); ok {
				for _, el := range rawArr {
					if m, ok := el.(map[string]any); ok {
						items = append(items, m)
					}
				}
				break
			}
		}
	}
	if len(items) == 0 {
		if err := json.Unmarshal(raw, &items); err != nil {
			return "", nil, ErrInvalidImport
		}
	}
	if len(items) == 0 {
		return "", nil, ErrInvalidImport
	}

	out := make([]Rule, 0, len(items))
	for i, m := range items {
		r := Rule{
			ID:               randomID(src[:2]),
			Enabled:          true,
			Priority:         0,
			MediaSize:        DefaultMediaSize,
			TextSize:         DefaultTextSize,
			FontFamily:       "Segoe UI",
			TextColor:        "#f2eff8",
			AccentColor:      "#abf2d0",
			BgColor:          "#14131a",
			EnterAnim:        AnimFadeUp,
			ExitAnim:         AnimFadeDown,
			Volume:           0.8,
			DurationMs:       DefaultDurationMs,
			GiftReadItemName: true,
		}
		if en, exists := m["enabled"]; exists {
			r.Enabled = asBool(en)
		} else if active, exists := m["is_active"]; exists {
			r.Enabled = asBool(active)
		}

		switch src {
		case "donationalerts":
			r.Name = asString(m["name"])
			if r.Name == "" {
				r.Name = fmt.Sprintf("Импорт DA #%d", i+1)
			}
			r.EventType = normalizeImportedEventType(asString(m["event_type"]))
			r.MinAmount = asFloat(m["min_amount"])
			r.ExactAmount = asFloat(m["exact_amount"])
			r.DurationMs = durationToMs(m["duration"])
			r.Volume = volumeToUnit(m["sound_volume"])
			r.TextTemplate = asString(m["title_template"])
			if r.TextTemplate == "" {
				r.TextTemplate = asString(m["header"])
			}
			if asBool(m["is_tts"]) || asBool(m["tts_enabled"]) {
				r.TTSEngine = TTSProvider
				r.TTSMinAmount = asFloat(m["tts_min_amount"])
			}
		case "donatepay":
			r.Name = asString(m["name"])
			if r.Name == "" {
				r.Name = asString(m["title"])
			}
			if r.Name == "" {
				r.Name = fmt.Sprintf("Импорт DonatePay #%d", i+1)
			}
			r.EventType = normalizeImportedEventType(asString(m["type"]))
			r.MinAmount = asFloat(m["sum"])
			if r.MinAmount == 0 {
				r.MinAmount = asFloat(m["min_sum"])
			}
			r.ExactAmount = asFloat(m["exact_sum"])
			r.DurationMs = durationToMs(m["duration"])
			if m["volume"] != nil {
				r.Volume = volumeToUnit(m["volume"])
			}
			r.TextTemplate = asString(m["header"])
			if asBool(m["tts"]) {
				r.TTSEngine = TTSProvider
				r.TTSMinAmount = asFloat(m["tts_min_sum"])
			}
		case "donatex":
			r.Name = asString(m["name"])
			if r.Name == "" {
				r.Name = fmt.Sprintf("Импорт DonateX #%d", i+1)
			}
			r.EventType = normalizeImportedEventType(asString(m["eventType"]))
			r.MinAmount = asFloat(m["minAmount"])
			r.ExactAmount = asFloat(m["exactAmount"])
			r.DurationMs = durationToMs(m["durationMs"])
			if m["duration"] != nil && m["durationMs"] == nil {
				r.DurationMs = durationToMs(m["duration"])
			}
			if m["volume"] != nil {
				r.Volume = volumeToUnit(m["volume"])
			}
			r.TextTemplate = asString(m["template"])
			r.GiftHidePhoto = asBool(m["giftHidePhoto"])
			r.GiftHidePrice = asBool(m["giftHidePrice"])
			if eng := asString(m["ttsEngine"]); eng != "" {
				r.TTSEngine = eng
			} else if asBool(m["ttsEnabled"]) {
				r.TTSEngine = TTSProvider
			}
			r.TTSMinAmount = asFloat(m["ttsMinAmount"])
		}

		// Always drop external/unvalidated media & sound URLs on import.
		r.MediaURL = ""
		r.MediaKind = ""
		r.SoundURL = ""
		norm, err := NormalizeRule(r)
		if err != nil {
			continue
		}
		out = append(out, norm)
	}
	if len(out) == 0 {
		return "", nil, ErrInvalidImport
	}
	return src, out, nil
}

func normalizeImportedRules(in []Rule) []Rule {
	out := make([]Rule, 0, len(in))
	for _, r := range in {
		if r.ID == "" {
			r.ID = randomID("imp")
		}
		// Keep only validated local media URLs; external links are stripped.
		r.MediaURL = ValidateLocalMediaURL(r.MediaURL)
		r.SoundURL = ValidateLocalMediaURL(r.SoundURL)
		norm, err := NormalizeRule(r)
		if err != nil {
			continue
		}
		out = append(out, norm)
	}
	return out
}

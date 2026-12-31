package tts

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/bot"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/chat"
)

var urlPattern = regexp.MustCompile(`(?i)\b(?:https?://\S+|www\.\S+|(?:twitch\.tv|youtube\.com|youtu\.be|t\.me|discord\.gg|vk\.com)/\S*)`)

type EmoteLookup interface {
	EmoteCodes() map[string]struct{}
}

type RedemptionEvent struct {
	ID          string `json:"id"`
	RewardID    string `json:"rewardId,omitempty"`
	RewardTitle string `json:"rewardTitle,omitempty"`
	UserLogin   string `json:"userLogin"`
	UserName    string `json:"userName"`
	UserInput   string `json:"userInput"`
}

type FilterResult struct {
	Accepted bool
	Text     string
	Reason   string
}

func roleAllowed(sender bot.Role, allowed []string) bool {
	if len(allowed) == 0 {
		return false
	}
	if slices.Contains(allowed, string(bot.RoleEveryone)) {
		return true
	}
	return slices.Contains(allowed, string(sender))
}

func stripTwitchEmotes(text string, emotes []chat.Emote) string {
	if len(emotes) == 0 {
		return text
	}
	runes := []rune(text)
	spans := make([]chat.Emote, 0, len(emotes))
	for _, em := range emotes {
		if em.Start >= 0 && em.End >= em.Start && em.End < len(runes) {
			spans = append(spans, em)
		}
	}
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].Start != spans[j].Start {
			return spans[i].Start > spans[j].Start
		}
		return spans[i].End > spans[j].End
	})
	for _, em := range spans {
		if em.End >= len(runes) {
			continue
		}
		head := runes[:em.Start]
		tail := runes[em.End+1:]
		out := make([]rune, 0, len(head)+1+len(tail))
		out = append(out, head...)
		out = append(out, ' ')
		out = append(out, tail...)
		runes = out
	}
	return string(runes)
}

func stripTokenEmotes(text string, codes map[string]struct{}) string {
	if len(codes) == 0 {
		return text
	}
	fields := strings.Fields(text)
	kept := make([]string, 0, len(fields))
	for _, f := range fields {
		trimmed := strings.Trim(f, ".,!?;:\"'()[]{}")
		if _, isEmote := codes[f]; isEmote {
			continue
		}
		if trimmed != "" {
			if _, isEmote := codes[trimmed]; isEmote {
				continue
			}
		}
		kept = append(kept, f)
	}
	return strings.Join(kept, " ")
}

func handleURLs(text, mode, replacement string) string {
	switch mode {
	case URLKeep:
		return text
	case URLRemove:
		return urlPattern.ReplaceAllString(text, " ")
	default:
		rep := strings.TrimSpace(replacement)
		if rep == "" {
			rep = "ссылка"
		}
		return urlPattern.ReplaceAllString(text, " "+rep+" ")
	}
}

func normalizeSpeechText(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	lastSpace := true
	for _, r := range text {
		if r < 0x20 || r == 0x7f {
			r = ' '
		}
		if unicode.IsSpace(r) {
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		b.WriteRune(r)
		lastSpace = false
	}
	return strings.TrimSpace(b.String())
}

func matchPrefix(text, prefix string) (rest string, runeOffset int, ok bool) {
	trimmedLeft := strings.TrimLeftFunc(text, unicode.IsSpace)
	if prefix == "" || trimmedLeft == "" {
		return "", 0, false
	}
	leadRunes := utf8.RuneCountInString(text) - utf8.RuneCountInString(trimmedLeft)
	lowerText := strings.ToLower(trimmedLeft)
	lowerPrefix := strings.ToLower(prefix)
	if !strings.HasPrefix(lowerText, lowerPrefix) {
		return "", 0, false
	}
	afterPrefix := trimmedLeft[len(lowerPrefix):]
	if strings.HasPrefix(lowerPrefix, "!") {
		if strings.TrimSpace(afterPrefix) == "" {
			return "", 0, true
		}
		first, _ := utf8.DecodeRuneInString(afterPrefix)
		if !unicode.IsSpace(first) {
			return "", 0, false
		}
	}
	afterSpaces := strings.TrimLeftFunc(afterPrefix, unicode.IsSpace)
	offset := leadRunes + utf8.RuneCountInString(trimmedLeft[:len(lowerPrefix)]) + (utf8.RuneCountInString(afterPrefix) - utf8.RuneCountInString(afterSpaces))
	return strings.TrimRightFunc(afterSpaces, unicode.IsSpace), offset, true
}

func shiftEmotes(emotes []chat.Emote, runeOffset int) []chat.Emote {
	if len(emotes) == 0 || runeOffset == 0 {
		return emotes
	}
	out := make([]chat.Emote, 0, len(emotes))
	for _, em := range emotes {
		start := em.Start - runeOffset
		end := em.End - runeOffset
		if start >= 0 && end >= start {
			cp := em
			cp.Start = start
			cp.End = end
			out = append(out, cp)
		}
	}
	return out
}

func cleanAndFinalize(text, author string, cfg Settings, emotes []chat.Emote, emoteCodes map[string]struct{}) FilterResult {
	if cfg.StripEmotes {
		text = stripTwitchEmotes(text, emotes)
		text = stripTokenEmotes(text, emoteCodes)
	}
	text = handleURLs(text, cfg.URLMode, cfg.URLReplacement)
	text = normalizeSpeechText(text)
	n := utf8.RuneCountInString(text)
	if n < cfg.MinLength {
		return FilterResult{Reason: "too_short"}
	}
	if n > cfg.MaxLength {
		return FilterResult{Reason: "too_long"}
	}
	if cfg.ReadAuthor && strings.TrimSpace(author) != "" {
		text = strings.TrimSpace(author) + " говорит: " + text
	}
	return FilterResult{Accepted: true, Text: text}
}

func FilterChatMessage(
	msg chat.Message,
	cfg Settings,
	role bot.Role,
	banned bool,
	emoteCodes map[string]struct{},
	now time.Time,
	cooldowns *bot.CooldownTracker,
) FilterResult {
	if !cfg.Enabled {
		return FilterResult{Reason: "disabled"}
	}
	if msg.IsBot {
		return FilterResult{Reason: "bot"}
	}
	if msg.Kind == "system" {
		return FilterResult{Reason: "system"}
	}
	if msg.Source == "demo" && !cfg.AllowDemo {
		return FilterResult{Reason: "demo_disabled"}
	}
	if banned {
		return FilterResult{Reason: "banned"}
	}
	// Never read moderation skip command aloud.
	if trig, _, _, ok := bot.ParseCommand(msg.Text); ok && trig == "!ttsskip" {
		return FilterResult{Reason: "skip_command"}
	}
	if !roleAllowed(role, cfg.AllowedRoles) {
		return FilterResult{Reason: "role"}
	}

	raw := msg.Text
	emoteOffset := 0
	switch cfg.TriggerMode {
	case TriggerReward:
		return FilterResult{Reason: "reward_mode"}
	case TriggerPrefix:
		rest, offset, ok := matchPrefix(raw, cfg.TriggerPrefix)
		if !ok {
			return FilterResult{Reason: "prefix"}
		}
		raw = rest
		emoteOffset = offset
	case TriggerAll:
		if strings.HasPrefix(strings.TrimSpace(raw), "!") {
			return FilterResult{Reason: "command"}
		}
	default:
		return FilterResult{Reason: "trigger_mode"}
	}

	author := msg.Author
	if author == "" {
		author = msg.Login
	}
	res := cleanAndFinalize(raw, author, cfg, shiftEmotes(msg.Emotes, emoteOffset), emoteCodes)
	if !res.Accepted {
		return res
	}
	if cooldowns != nil && !cooldowns.Allow("tts", msg.Login, cfg.CooldownGlobal, cfg.CooldownUser, now) {
		return FilterResult{Reason: "cooldown"}
	}
	return res
}

func FilterRedemption(
	ev RedemptionEvent,
	cfg Settings,
	banned bool,
	emoteCodes map[string]struct{},
	now time.Time,
	cooldowns *bot.CooldownTracker,
) FilterResult {
	if !cfg.Enabled {
		return FilterResult{Reason: "disabled"}
	}
	if cfg.TriggerMode != TriggerReward {
		return FilterResult{Reason: "not_reward_mode"}
	}
	if banned {
		return FilterResult{Reason: "banned"}
	}
	if cfg.RewardID != "" && ev.RewardID != cfg.RewardID {
		return FilterResult{Reason: "reward_mismatch"}
	}
	if cfg.RewardID == "" && cfg.RewardTitle != "" && !strings.EqualFold(strings.TrimSpace(ev.RewardTitle), strings.TrimSpace(cfg.RewardTitle)) {
		return FilterResult{Reason: "reward_mismatch"}
	}
	author := ev.UserName
	if author == "" {
		author = ev.UserLogin
	}
	res := cleanAndFinalize(ev.UserInput, author, cfg, nil, emoteCodes)
	if !res.Accepted {
		return res
	}
	if cooldowns != nil && !cooldowns.Allow("tts", ev.UserLogin, cfg.CooldownGlobal, cfg.CooldownUser, now) {
		return FilterResult{Reason: "cooldown"}
	}
	return res
}

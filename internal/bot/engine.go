package bot

import (
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

type Role string

const (
	RoleEveryone    Role = "everyone"
	RoleSubscriber  Role = "subscriber"
	RoleVIP         Role = "vip"
	RoleModerator   Role = "moderator"
	RoleBroadcaster Role = "broadcaster"
)

const (
	maxTriggerRunes = 32
	maxOutgoingLen  = 500
	maxCooldownKeys = 2000
)

var roleRank = map[Role]int{
	RoleEveryone:    0,
	RoleSubscriber:  1,
	RoleVIP:         2,
	RoleModerator:   3,
	RoleBroadcaster: 4,
}

type StreamInfo struct {
	Live        bool
	StartedAt   time.Time
	ViewerCount int
	Title       string
	GameName    string
}

func ValidRole(r Role) bool {
	_, ok := roleRank[r]
	return ok
}

func RoleFromBadges(badges []string) Role {
	best := RoleEveryone
	for _, b := range badges {
		key := Role(strings.ToLower(strings.TrimSpace(b)))
		if rank, ok := roleRank[key]; ok && rank > roleRank[best] {
			best = key
		}
	}
	return best
}

func RoleAllows(sender, required Role) bool {
	sRank, sOK := roleRank[sender]
	rRank, rOK := roleRank[required]
	if !sOK || !rOK {
		return false
	}
	return sRank >= rRank
}

// ValidTrigger trims, lowercases, and validates a command trigger (supports Unicode letters).
func ValidTrigger(raw string) (string, bool) {
	t := strings.ToLower(strings.TrimSpace(raw))
	if !strings.HasPrefix(t, "!") {
		return "", false
	}
	n := utf8.RuneCountInString(t)
	if n < 2 || n > maxTriggerRunes {
		return "", false
	}
	for i, r := range t {
		if i == 0 {
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' {
			continue
		}
		return "", false
	}
	return t, true
}

func ParseCommand(text string) (trigger string, args []string, rawArgs string, ok bool) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "!") {
		return "", nil, "", false
	}
	idx := strings.IndexFunc(trimmed, unicode.IsSpace)
	var first, rest string
	if idx < 0 {
		first = trimmed
	} else {
		first = trimmed[:idx]
		rest = strings.TrimSpace(trimmed[idx:])
	}
	trigger, valid := ValidTrigger(first)
	if !valid {
		return "", nil, "", false
	}
	if rest != "" {
		args = strings.Fields(rest)
	}
	return trigger, args, rest, true
}

// ExpandTemplate replaces {key} placeholders in a single pass so substituted values are never re-expanded.
func ExpandTemplate(tpl string, vars map[string]string) string {
	var b strings.Builder
	b.Grow(len(tpl))
	for i := 0; i < len(tpl); {
		if tpl[i] != '{' {
			b.WriteByte(tpl[i])
			i++
			continue
		}
		end := strings.IndexByte(tpl[i+1:], '}')
		if end <= 0 {
			b.WriteByte(tpl[i])
			i++
			continue
		}
		key := tpl[i+1 : i+1+end]
		if val, ok := vars[key]; ok {
			b.WriteString(val)
			i += end + 2
			continue
		}
		b.WriteByte(tpl[i])
		i++
	}
	return b.String()
}

func FormatUptime(info StreamInfo, now time.Time) string {
	if !info.Live {
		return "офлайн"
	}
	if info.StartedAt.IsZero() {
		return "в эфире"
	}
	d := now.Sub(info.StartedAt)
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return "<1м"
	}
	totalMins := int(d / time.Minute)
	hours := totalMins / 60
	mins := totalMins % 60
	if hours > 0 {
		return fmt.Sprintf("%dч %dм", hours, mins)
	}
	return fmt.Sprintf("%dм", mins)
}

func SanitizeOutgoing(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range text {
		switch {
		case r == '\r' || r == '\n' || r == '\t':
			b.WriteByte(' ')
		case r < 0x20 || r == 0x7f:
			continue
		default:
			b.WriteRune(r)
		}
	}
	clean := strings.TrimSpace(b.String())
	if utf8.RuneCountInString(clean) > maxOutgoingLen {
		runes := []rune(clean)
		return strings.TrimSpace(string(runes[:maxOutgoingLen]))
	}
	return clean
}

type CooldownTracker struct {
	mu         sync.Mutex
	lastGlobal map[string]time.Time
	lastUser   map[string]time.Time
}

func NewCooldownTracker() *CooldownTracker {
	return &CooldownTracker{
		lastGlobal: make(map[string]time.Time),
		lastUser:   make(map[string]time.Time),
	}
}

func (c *CooldownTracker) Allow(trigger, login string, globalSec, userSec int, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if globalSec > 0 {
		if last, ok := c.lastGlobal[trigger]; ok && now.Sub(last) < time.Duration(globalSec)*time.Second {
			return false
		}
	}
	userKey := trigger + "\x00" + strings.ToLower(strings.TrimSpace(login))
	if userSec > 0 && login != "" {
		if last, ok := c.lastUser[userKey]; ok && now.Sub(last) < time.Duration(userSec)*time.Second {
			return false
		}
	}
	if len(c.lastUser) > maxCooldownKeys {
		cutoff := now.Add(-24 * time.Hour)
		for k, ts := range c.lastUser {
			if ts.Before(cutoff) {
				delete(c.lastUser, k)
			}
		}
		if len(c.lastUser) > maxCooldownKeys {
			clear(c.lastUser)
		}
	}
	c.lastGlobal[trigger] = now
	if login != "" {
		c.lastUser[userKey] = now
	}
	return true
}

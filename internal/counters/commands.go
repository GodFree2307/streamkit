package counters

import (
	"strconv"
	"strings"
	"unicode"
)

type parsedCommand struct {
	Action string // query, add, set, reset, start, pause, resume
	Value  float64
}

func parseSignedNumber(raw string) (float64, bool) {
	s := strings.TrimSpace(strings.ReplaceAll(raw, ",", "."))
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || !isFinite(v) {
		return 0, false
	}
	return v, true
}

// ParseCounterCommand parses chat invocations for numeric counters and timers:
//   - Numeric: !deaths, !deaths+, !deaths-, !deaths+5, !deaths-2, !deaths=10, !deaths +5, !deaths =10, !deaths reset
//   - Timers:  !subathon, !subathon start|pause|resume|reset, !subathon +5m, !subathon -30s, !subathon =10m, !subathon+5m
//   - Uptime:  !uptime (query only)
func ParseCounterCommand(text, trigger, kind string) (parsedCommand, bool) {
	trig := strings.ToLower(strings.TrimSpace(trigger))
	if trig == "" || !strings.HasPrefix(trig, "!") {
		return parsedCommand{}, false
	}
	trimmed := strings.TrimSpace(text)
	lowTrimmed := strings.ToLower(trimmed)
	if lowTrimmed == "" || !strings.HasPrefix(lowTrimmed, trig) {
		return parsedCommand{}, false
	}
	rest := lowTrimmed[len(trig):]
	// Ensure exact trigger boundary (space, +, -, =, or end of string).
	if rest != "" {
		first, _ := firstRune(rest)
		if !unicode.IsSpace(first) && first != '+' && first != '-' && first != '=' {
			return parsedCommand{}, false
		}
	}
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return parsedCommand{Action: "query"}, true
	}
	if kind == KindUptime {
		return parsedCommand{}, false
	}

	if IsTimerKind(kind) {
		switch rest {
		case "start", "старт", "go":
			return parsedCommand{Action: "start"}, true
		case "pause", "stop", "пауза", "стоп":
			return parsedCommand{Action: "pause"}, true
		case "resume", "продолжить":
			return parsedCommand{Action: "resume"}, true
		case "reset", "сброс":
			return parsedCommand{Action: "reset"}, true
		}
		if strings.HasPrefix(rest, "=") {
			secs, ok := ParseDurationSeconds(strings.TrimSpace(rest[1:]))
			if !ok || secs < 0 {
				return parsedCommand{}, false
			}
			return parsedCommand{Action: "set", Value: secs}, true
		}
		if strings.HasPrefix(rest, "+") || strings.HasPrefix(rest, "-") {
			secs, ok := ParseDurationSeconds(rest)
			if !ok || secs == 0 {
				return parsedCommand{}, false
			}
			return parsedCommand{Action: "add", Value: secs}, true
		}
		return parsedCommand{}, false
	}

	// Numeric counter commands.
	if rest == "reset" || rest == "сброс" {
		return parsedCommand{Action: "reset"}, true
	}
	if rest == "+" {
		return parsedCommand{Action: "increment"}, true
	}
	if rest == "-" {
		return parsedCommand{Action: "decrement"}, true
	}
	if strings.HasPrefix(rest, "=") {
		v, ok := parseSignedNumber(rest[1:])
		if !ok {
			return parsedCommand{}, false
		}
		return parsedCommand{Action: "set", Value: v}, true
	}
	if strings.HasPrefix(rest, "+") || strings.HasPrefix(rest, "-") {
		v, ok := parseSignedNumber(rest)
		if !ok {
			return parsedCommand{}, false
		}
		return parsedCommand{Action: "add", Value: v}, true
	}
	return parsedCommand{}, false
}

func firstRune(s string) (rune, int) {
	for _, r := range s {
		return r, len(string(r))
	}
	return 0, 0
}

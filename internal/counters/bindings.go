package counters

import (
	"math"
	"strings"
)

// ApplyPerUnit accumulates fractional units against unitSize with a tiny epsilon
// to avoid floating-point drift, returning applied delta, new remainder, and step count.
func ApplyPerUnit(remainder, units, unitSize, delta float64) (appliedDelta float64, newRemainder float64, steps int64) {
	if !isFinite(remainder) || remainder < 0 {
		remainder = 0
	}
	if !isFinite(units) || units <= 0 || !isFinite(unitSize) || unitSize <= 0 || !isFinite(delta) {
		return 0, round6(remainder), 0
	}
	total := remainder + units
	steps = int64(math.Floor((total / unitSize) + 1e-9))
	if steps < 0 {
		steps = 0
	}
	rem := total - float64(steps)*unitSize
	if rem < 1e-9 {
		rem = 0
	}
	return round6(float64(steps) * delta), round6(rem), steps
}

// MatchAndCompute evaluates whether an incoming event matches a binding and computes
// the resulting delta and persisted fractional remainder.
func MatchAndCompute(b Binding, ev IncomingEvent) (matched bool, appliedDelta float64, newRemainder float64, steps int64) {
	if !b.Enabled || !strings.EqualFold(b.EventType, ev.EventType) {
		return false, 0, b.Remainder, 0
	}
	if b.MinAmount != nil && ev.Amount < *b.MinAmount {
		return false, 0, b.Remainder, 0
	}
	if b.MaxAmount != nil && ev.Amount > *b.MaxAmount {
		return false, 0, b.Remainder, 0
	}
	if kw := strings.TrimSpace(b.Keyword); kw != "" {
		if !strings.Contains(strings.ToLower(ev.Text), strings.ToLower(kw)) {
			return false, 0, b.Remainder, 0
		}
	}
	if rm := strings.TrimSpace(b.RewardMatch); rm != "" {
		if !strings.Contains(strings.ToLower(ev.RewardTitle), strings.ToLower(rm)) {
			return false, 0, b.Remainder, 0
		}
	}
	if b.Mode == ModePerUnit {
		applied, rem, st := ApplyPerUnit(b.Remainder, ev.Units, b.UnitSize, b.Delta)
		return true, applied, rem, st
	}
	return true, round6(b.Delta), b.Remainder, 1
}

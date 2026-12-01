package session

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	// minPersonaValue and maxPersonaValue keep every numeric field away from the
	// extremes: 0.0 humor or 1.0 patience cannot be walked back by a 0.1 step and
	// would contradict a playful style outright.
	minPersonaValue = 0.1
	maxPersonaValue = 0.9
	// maxPersonaDelta is the most a numeric field may move per reflection.
	maxPersonaDelta = 0.1
	// maxPersonaBecauseRunes bounds the one-line evidence note.
	maxPersonaBecauseRunes = 120
)

// personaNumericFields are the drifting fields, with the value used to start
// from when there is no previous state.
var personaNumericFields = []struct {
	name string
	init float64
}{
	{"familiarity", 0.5},
	{"humor", 0.3},
	{"patience", 0.6},
}

// parseUnitFloat reads a drifting value, bounded to [minPersonaValue,
// maxPersonaValue]; ok is false when the text is not a number.
func parseUnitFloat(s string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return clampPersona(v), true
}

func clampPersona(v float64) float64 {
	return math.Min(maxPersonaValue, math.Max(minPersonaValue, v))
}

// canonicalTone returns the allowed tone matching s, ignoring case.
func canonicalTone(s string) (string, bool) {
	for _, tone := range personaToneSet {
		if strings.EqualFold(strings.TrimSpace(s), tone) {
			return tone, true
		}
	}
	return "", false
}

// normalizePersonaState turns the model's reply into the state.md that is
// written. The model proposes values; the code owns the invariants the prompt
// only asks for: numbers move by at most maxPersonaDelta from the previous
// value, the tone is one of the allowed set, the evidence note is one short
// line, the mood is always calm and set_at is the reflection time. Anything
// else in the reply (extra fields, free text) is dropped, so the file cannot
// grow beyond a handful of short lines.
func normalizePersonaState(out, existing string, now time.Time) (string, error) {
	var b strings.Builder
	b.WriteString("## Personality Drift (slow, long-term)\n")
	for _, f := range personaNumericFields {
		prev, hasPrev := parseUnitFloat(personaFieldValue(existing, f.name))
		val, ok := parseUnitFloat(personaFieldValue(out, f.name))
		switch {
		case !ok && !hasPrev:
			return "", fmt.Errorf("missing or invalid %q", f.name)
		case !ok:
			val = prev
		case hasPrev:
			val = math.Min(prev+maxPersonaDelta, math.Max(prev-maxPersonaDelta, val))
		}
		val = clampPersona(math.Round(val*10) / 10)
		fmt.Fprintf(&b, "- %s: %.1f\n", f.name, val)
	}

	tone, ok := canonicalTone(personaFieldValue(out, "tone"))
	if !ok {
		tone, ok = canonicalTone(personaFieldValue(existing, "tone"))
	}
	if !ok {
		tone = personaToneSet[0]
	}
	fmt.Fprintf(&b, "- tone: %s\n", tone)

	if because := clipPersonaRunes(oneLinePersona(personaFieldValue(out, "because")), maxPersonaBecauseRunes); because != "" {
		fmt.Fprintf(&b, "- because: %s\n", because)
	}
	b.WriteString("## Emotional State (transient)\n- mood: calm\n")
	fmt.Fprintf(&b, "- set_at: %s\n", now.Format(time.RFC3339))
	return b.String(), nil
}

func oneLinePersona(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func clipPersonaRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n]))
	}
	return s
}

// PersonaStateForContext renders the part of state.md that shapes behaviour:
// the three numbers and the tone. The evidence note, mood and timestamp are
// bookkeeping and are not sent to the model, and each value is re-validated, so
// a hand-edited or legacy file can neither bloat the context nor smuggle text
// into it. It returns "" when nothing usable is left.
func PersonaStateForContext(content string) string {
	var lines []string
	for _, f := range personaNumericFields {
		if v, ok := parseUnitFloat(personaFieldValue(content, f.name)); ok {
			lines = append(lines, fmt.Sprintf("- %s: %.1f", f.name, v))
		}
	}
	if tone, ok := canonicalTone(personaFieldValue(content, "tone")); ok {
		lines = append(lines, "- tone: "+tone)
	}
	if len(lines) == 0 {
		return ""
	}
	return "## Personality Drift (slow, long-term)\n" + personaContextNote + "\n" + strings.Join(lines, "\n")
}

// personaContextNote tells the model what the bare numbers mean and how much
// weight they carry. Without it "humor: 0.2" is just a number.
const personaContextNote = "Slow adjustments to how you talk with this user, on a 0.1-0.9 scale: " +
	"familiarity = closeness, humor = wit, patience = willingness to explain at length. " +
	"They only nudge delivery; the communication style wins on any conflict."

// readPersonaStateForContext is the context-window source for the persona
// state: a missing or unreadable file injects nothing.
func readPersonaStateForContext(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return PersonaStateForContext(string(data))
}

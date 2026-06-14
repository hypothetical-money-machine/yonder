package protocol

import "strings"

// Sentinel is the namespaced prefix a terminal record renders to on a
// line-oriented monitor (spec 00 §4.4), so a zero-logic tail can detect
// completion without parsing JSON.
const Sentinel = "YONDER-DONE "

// LegacySentinel is the original claude-dispatch prefix; monitors accept both.
const LegacySentinel = "DONE "

// RenderSentinel produces the monitor line for a terminal record: the sentinel
// prefix followed by the status as the first token (then job id for context).
func RenderSentinel(t Terminal) string {
	return Sentinel + t.Status + " " + t.JobID
}

// MatchSentinel reports whether a monitor line is a completion sentinel and, if
// so, the status that follows it. It accepts the namespaced and legacy prefixes.
func MatchSentinel(line string) (status string, ok bool) {
	for _, p := range []string{Sentinel, LegacySentinel} {
		if strings.HasPrefix(line, p) {
			rest := strings.TrimSpace(line[len(p):])
			if rest == "" {
				return "", true
			}
			return strings.Fields(rest)[0], true
		}
	}
	return "", false
}

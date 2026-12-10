package loop

import (
	"regexp"
	"strconv"
)

// attemptSuffix matches the deterministic round and attempt suffix of a run or check name (`…-r<round>[-a<attempt>]`).
var attemptSuffix = regexp.MustCompile(`^(.*)-r(\d+)(?:-a(\d+))?$`)

// NewestAttempts reports, per name, whether it is the newest round/attempt among the names sharing its base (ADR-0156).
// A name without the suffix is its own base, so it is always newest.
func NewestAttempts(names []string) map[string]bool {
	type pos struct{ round, attempt int }
	parse := func(n string) (string, pos) {
		m := attemptSuffix.FindStringSubmatch(n)
		if m == nil {
			return n, pos{}
		}
		r, _ := strconv.Atoi(m[2])
		a := 1
		if m[3] != "" {
			a, _ = strconv.Atoi(m[3])
		}
		return m[1], pos{r, a}
	}
	best := map[string]pos{}
	for _, n := range names {
		b, p := parse(n)
		if cur, ok := best[b]; !ok || p.round > cur.round || (p.round == cur.round && p.attempt > cur.attempt) {
			best[b] = p
		}
	}
	out := make(map[string]bool, len(names))
	for _, n := range names {
		b, p := parse(n)
		out[n] = best[b] == p
	}
	return out
}

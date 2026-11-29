package ghbudget

import (
	"sort"
	"time"
)

// Spend is what one session/program is known to have consumed in one window.
type Spend struct {
	Session, Program string // Session empty = not a session
	Calls            int    // recorded calls that carried a reading
	Units            int    // budget units attributed to them
}

// Attribution is one (token, resource, window) of the ledger: what the counter
// says was consumed, what the ledger can name, and the rest.
type Attribution struct {
	Token    string // Fingerprint
	Resource string
	Reset    time.Time // identifies the window
	// Consumed is the counter at the newest reading (GitHub's `used`, cumulative
	// since the window began).
	Consumed int
	// Attributed is the sum of By's units.
	Attributed int
	// Unattributed = Consumed - Attributed, NEVER folded into zero: spend before
	// the first recorded call, and spend between two recorded readings by anyone
	// the ledger did not hear from (Renovate on its own runner, a program not yet
	// wrapped in Recorder).
	Unattributed int
	By           []Spend // most units first
}

// Attribute computes who consumed the budget, from the calls of a ledger read
// at or after since (zero = all) and strictly before until (zero = no bound).
//
// Calls are grouped by token, resource and window (the reset instant), then
// ordered by the counter itself, not by time: `used` only grows inside a
// window, so ordering by it is right even when two processes' responses arrive
// out of order. The step from one reading to the next is shared like this: the
// call that produced the later reading is charged its own cost (one unit, except
// on graphql where the whole step is its, a query's cost being the counter's
// business), and anything above that is the gap, left to Unattributed. A call
// that moved the counter by 0 (a conditional request answered 304, /rate_limit)
// is charged 0. The first reading of a window is charged one unit (none on
// graphql): what stood on the counter before it is not its.
//
// Calls without a complete reading (no x-ratelimit headers, or no resource)
// are skipped: they say nothing about the counter.
func Attribute(calls []Call, since, until time.Time) []Attribution {
	type key struct {
		token, resource string
		reset           int64
	}
	groups := map[key][]Call{}
	for _, c := range calls {
		if c.Resource == "" || c.Reset.IsZero() || c.Source == "" {
			continue
		}
		if (!since.IsZero() && c.At.Before(since)) || (!until.IsZero() && !c.At.Before(until)) {
			continue
		}
		k := key{c.Token, c.Resource, c.Reset.Unix()}
		groups[k] = append(groups[k], c)
	}
	var out []Attribution
	for k, cs := range groups {
		sort.SliceStable(cs, func(i, j int) bool { return cs[i].Used < cs[j].Used })
		type who struct{ session, program string }
		by := map[who]*Spend{}
		attributed := 0
		for i, c := range cs {
			step := c.Used
			if i > 0 {
				step = c.Used - cs[i-1].Used
			}
			units := 0
			switch {
			case k.resource == "graphql" && i > 0:
				units = step
			case k.resource == "graphql":
				units = 0
			default:
				units = min(step, 1)
			}
			w := who{c.Session, c.Program}
			s := by[w]
			if s == nil {
				s = &Spend{Session: c.Session, Program: c.Program}
				by[w] = s
			}
			s.Calls++
			s.Units += units
			attributed += units
		}
		consumed := cs[len(cs)-1].Used
		a := Attribution{Token: k.token, Resource: k.resource, Reset: time.Unix(k.reset, 0).UTC(), Consumed: consumed, Attributed: attributed, Unattributed: consumed - attributed}
		for _, s := range by {
			a.By = append(a.By, *s)
		}
		sort.Slice(a.By, func(i, j int) bool {
			x, y := a.By[i], a.By[j]
			if x.Units != y.Units {
				return x.Units > y.Units
			}
			if x.Session != y.Session {
				return x.Session < y.Session
			}
			return x.Program < y.Program
		})
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool {
		x, y := out[i], out[j]
		if !x.Reset.Equal(y.Reset) {
			return x.Reset.Before(y.Reset)
		}
		if x.Token != y.Token {
			return x.Token < y.Token
		}
		return x.Resource < y.Resource
	})
	return out
}

// Newest returns the newest complete reading of one token's resource in calls
// (by observation time), so a caller can decide whether a fresh /rate_limit
// read is needed at all: only when this is older than its budget allows.
func Newest(calls []Call, token, resource string) (Reading, bool) {
	var best Reading
	found := false
	for _, c := range calls {
		if c.Token != token || c.Resource != resource || c.Source == "" || c.Reset.IsZero() {
			continue
		}
		if !found || c.ObservedAt.After(best.ObservedAt) {
			best, found = c.Reading, true
		}
	}
	return best, found
}

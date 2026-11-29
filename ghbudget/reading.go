// Package ghbudget is the one place the fleet reads GitHub's REST budget: how
// much is left, until when, and who spent it.
//
// Three sources, in the order of how much each can be trusted:
//
//  1. GET /rate_limit, which "will not count against your primary rate limit"
//     (docs.github.com/en/rest/rate-limit/rate-limit). One reading per resource
//     (core, graphql, search...). It cannot see the SECONDARY limit: it read
//     5000/5000 while every other call answered 403.
//  2. The x-ratelimit-* headers of every response a fleet program already
//     received (docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api):
//     limit, remaining, used, reset, resource. Free, and the only witness of a
//     secondary limit (403 or 429 with retry-after).
//  3. A call ledger (Recorder, ReadLedger): one JSON line per response, the
//     only way to answer "who is consuming".
//
// ⛔ A reading that could not be taken is an error or a false, never a zero: a
// caller that renders "0 used" for a token it could not read has said that
// nothing was spent. Every function here returns the unknown as unknown.
//
// ⛔ The token is sent in the Authorization header and nowhere else; nothing
// that leaves this package (an error, a ledger line) contains it. Fingerprint
// is what stands for it.
package ghbudget

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-gitsafe/gitsafe/ghauth"
)

// Source names where a Reading came from.
const (
	SourceRateLimit = "rate_limit"
	SourceHeaders   = "headers"
)

// maxCount bounds a number that comes off the network: far above any real
// limit (GitHub's are in the thousands), under 2^31 so it also fits an int on a
// 32-bit platform and a sum of a few cannot overflow.
const maxCount = 1 << 24

// Reading is one observation of one resource's primary budget.
type Reading struct {
	Resource  string `json:"resource,omitempty"` // "core", "graphql", ...; empty when the headers did not name it
	Limit     int    `json:"limit,omitempty"`
	Used      int    `json:"used,omitempty"`
	Remaining int    `json:"remaining,omitempty"`
	// Reset is when the window ends (an absolute instant: x-ratelimit-reset is
	// UTC epoch seconds, so it is right whatever this host's clock says).
	Reset time.Time `json:"reset,omitzero"`
	// ObservedAt is GitHub's own clock at the answer (the Date header, via
	// ghauth.Now), falling back to local.
	ObservedAt time.Time `json:"observed_at,omitzero"`
	Source     string    `json:"source,omitempty"`
}

// FromHeaders reads the primary budget off the headers of a response already
// received. ok is false when the headers do not carry a trustworthy one:
// limit, remaining and reset are required, used is derived (limit-remaining)
// when absent, and every number is bounded. A missing header is never read as 0.
func FromHeaders(h http.Header, local time.Time) (Reading, bool) {
	limit, okL := count(h.Get("X-RateLimit-Limit"))
	remaining, okR := count(h.Get("X-RateLimit-Remaining"))
	reset, okS := epoch(h.Get("X-RateLimit-Reset"))
	if !okL || !okR || !okS || remaining > limit {
		return Reading{}, false
	}
	used := limit - remaining
	if s := h.Get("X-RateLimit-Used"); s != "" {
		u, ok := count(s)
		if !ok {
			return Reading{}, false
		}
		used = u
	}
	return Reading{
		Resource:   cleanResource(h.Get("X-RateLimit-Resource")),
		Limit:      limit,
		Used:       used,
		Remaining:  remaining,
		Reset:      reset,
		ObservedAt: ghauth.Now(h, local),
		Source:     SourceHeaders,
	}, true
}

// count parses a non-negative bounded decimal.
func count(s string) (int, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n < 0 || n > maxCount {
		return 0, false
	}
	return int(n), true
}

// epoch parses a positive UTC epoch second into an instant.
func epoch(s string) (time.Time, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	// 1<<40 seconds is year 36812: far past any reset, and inside time.Unix's range.
	if err != nil || n <= 0 || n > 1<<40 {
		return time.Time{}, false
	}
	return time.Unix(n, 0).UTC(), true
}

// cleanResource keeps a resource name only if it looks like one: it ends up in
// a file and on a screen, and comes off the network.
func cleanResource(s string) string {
	s = strings.TrimSpace(s)
	if len(s) == 0 || len(s) > 40 {
		return ""
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return ""
		}
	}
	return s
}

// ReadRateLimit asks GET {base}/rate_limit with the token and returns one
// Reading per resource GitHub reports completely, sorted by resource name. It
// is free (not counted against the primary limit), but it is a call: callers
// that poll must bound themselves (agentscope: once per 60 s per token, and
// only when the newest ledger reading is older).
//
// A resource lacking used, remaining or reset (limit is derived when absent), or reporting a negative
// or absurd number, is left out rather than read as 0; a body that is not the
// expected JSON, or a status other than 200, is an error. The token appears in
// the Authorization header only, never in an error.
func ReadRateLimit(ctx context.Context, c *http.Client, base, token string) ([]Reading, error) {
	if c == nil {
		c = &http.Client{Timeout: 30 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/rate_limit", nil)
	if err != nil {
		return nil, fmt.Errorf("GET /rate_limit: %w", cleanErr(err, token))
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET /rate_limit: %w", cleanErr(err, token))
	}
	defer resp.Body.Close()
	local := time.Now()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
			return nil, fmt.Errorf("GET /rate_limit answered %d: %w", resp.StatusCode, ghauth.Refused(resp.StatusCode, resp.Header, body, ghauth.Now(resp.Header, local)))
		}
		return nil, fmt.Errorf("GET /rate_limit answered %d", resp.StatusCode)
	}
	// Pointers: a field that is absent must read as "not reported", never as a
	// real 0 (a refusal with "remaining 0" and a reset in 1970 would be false).
	var out struct {
		Resources map[string]*struct{ Limit, Used, Remaining, Reset *int64 } `json:"resources"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("reading /rate_limit: %w", err)
	}
	at := ghauth.Now(resp.Header, local)
	var rs []Reading
	for name, v := range out.Resources {
		name = cleanResource(name)
		if name == "" || v == nil || v.Used == nil || v.Remaining == nil || v.Reset == nil {
			continue
		}
		if *v.Used < 0 || *v.Used > maxCount || *v.Remaining < 0 || *v.Remaining > maxCount {
			continue
		}
		// limit is used+remaining by definition; GitHub always sends it, and one
		// that is absent is derived rather than read as 0.
		limit := *v.Used + *v.Remaining
		if v.Limit != nil {
			if *v.Limit < 0 || *v.Limit > maxCount {
				continue
			}
			limit = *v.Limit
		}
		reset, ok := epoch(strconv.FormatInt(*v.Reset, 10))
		if !ok {
			continue
		}
		rs = append(rs, Reading{Resource: name, Limit: int(limit), Used: int(*v.Used), Remaining: int(*v.Remaining), Reset: reset, ObservedAt: at, Source: SourceRateLimit})
	}
	sort.Slice(rs, func(i, j int) bool { return rs[i].Resource < rs[j].Resource })
	return rs, nil
}

// cleanErr removes the token from an error text: a transport error can quote a
// request, and the request carries the credential.
func cleanErr(err error, token string) error {
	if token == "" || !strings.Contains(err.Error(), token) {
		return err
	}
	return fmt.Errorf("%s", strings.ReplaceAll(err.Error(), token, "<token>"))
}

// Fingerprint is the first 8 hex digits of the SHA-256 of the token: enough to
// tell two tokens apart on a screen, useless to anyone trying to recover one.
// An empty token has an empty fingerprint (an unauthenticated call).
func Fingerprint(token string) string {
	if token == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:4])
}

// FleetSpend estimates what the rest of the fleet spends from the shared quota
// during a job of length job: the window's rate so far (used, over the part of
// the one-hour window already elapsed, at least ten minutes so that early in a
// window a burst is not a rate), over the part of the job before reset. 0 when
// the reset is already past (the quota refills first). It is the estimate
// ghrelease's pre-merge preflight (#194) used privately.
func FleetSpend(used int64, reset, now time.Time, job time.Duration) int64 {
	const (
		window     = time.Hour
		minElapsed = 10 * time.Minute
		maxUsed    = 1 << 20 // bound on an untrusted "used", far above any real limit
	)
	// No guards: a reset already past, an empty job or nothing used clamp to 0
	// and the formula below returns 0 for them (ceil(0*x / elapsed) = 0).
	until := max(reset.Sub(now), 0)
	job = max(job, 0)
	used = min(max(used, 0), maxUsed)
	horizon := min(job, until)
	elapsed := max(window-until, minElapsed)
	// used <= 2^20 and horizon <= 1h (3.6e12 ns): the product stays under 2^63.
	return (used*int64(horizon) + int64(elapsed) - 1) / int64(elapsed)
}

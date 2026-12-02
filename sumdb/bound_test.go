package sumdb

import (
	"bytes"
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/mod/module"
)

var modV = module.Version{Path: mod, Version: "v1.0.0"}

// A call whose context has ended must not start go at all: the answer is
// "interrupted" (unread) and the fake go is never run.
func TestCheckWithAnEndedContextDoesNotRunGo(t *testing.T) {
	_, calls := rig(t, cfgOK(), verifiedOut(mod+"@v1.0.0"))
	r, err := newRunner(cfgOK(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer r.close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a, d, fatal := r.check(ctx, modV)
	if a != unread || d != "interrupted" || fatal != "" {
		t.Fatalf("answer %v detail %q fatal %q", a, d, fatal)
	}
	if n := len(calls()); n != 0 {
		t.Fatalf("go ran %d time(s) under an ended context", n)
	}
}

// A run whose caller's context ends stops at once, naming the module: it must
// not go on to sleep and ask again. The select that follows would pick the
// ready sleep half the time, so the run is repeated.
func TestEndedParentStopsTheRunNamingTheModule(t *testing.T) {
	for i := 0; i < 30; i++ {
		_, calls := rig(t, cfgOK(), errOut(mod+"@v1.0.0", sumdb404))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var out bytes.Buffer
		r := wait(ctx, &out, []module.Version{modV}, time.Hour, time.Minute, "")
		if r.Status != StatusUnread || !strings.Contains(r.Message, "interrupted while waiting for "+mod+"@v1.0.0") {
			t.Fatalf("round %d: %v %q out %q", i, r.Status, r.Message, out.String())
		}
		if n := len(calls()); n != 0 {
			t.Fatalf("go ran %d time(s) after the caller gave up", n)
		}
	}
}

// A go environment that cannot be re-read between rounds ends the run as
// unread with that cause, not as a "changed environment".
func TestEnvironmentUnreadableBetweenRoundsIsNamed(t *testing.T) {
	rig(t, cfgOK(), errOut(mod+"@v1.0.0", sumdb404))
	var n atomic.Int32
	goEnv = func() (config, error) {
		if n.Add(1) > 1 {
			return config{}, errFake
		}
		return cfgOK(), nil
	}
	var out bytes.Buffer
	r := wait(context.Background(), &out, []module.Version{modV}, time.Hour, time.Minute, "")
	if r.Status != StatusUnread || !strings.Contains(r.Message, "cannot re-read the go environment") || strings.Contains(r.Message, "changed between rounds") {
		t.Fatalf("%v %q", r.Status, r.Message)
	}
	if got := drifted(cfgOK()); got != "cannot re-read the go environment: fake" {
		t.Fatalf("drifted: %q", got)
	}
}

var errFake = &fakeErr{}

type fakeErr struct{}

func (*fakeErr) Error() string { return "fake" }

// The loop ends at the deadline whatever the delays are: with a clock the sleep
// advances and a sleep that records instead of failing (a Fatalf in the sleep
// goroutine would only end that goroutine and hang the wait), a module that is
// never indexed gives up after a bounded number of rounds, none of them with a
// negative delay.
func TestAbsentForeverEndsAtTheDeadline(t *testing.T) {
	for _, tc := range []struct{ timeout, interval time.Duration }{
		{2 * time.Minute, time.Minute},
		{50 * time.Second, time.Minute},
		{3 * time.Second, time.Second},
		{0, time.Second},
		{3 * finalMargin, time.Second},
	} {
		rig(t, cfgOK(), errOut(mod+"@v1.0.0", sumdb404))
		clock := t0
		ctx, cancel := context.WithCancel(context.Background())
		var sleeps, negative atomic.Int32
		now = func() time.Time { return clock }
		sleep = func(d time.Duration) {
			if d < 0 {
				negative.Add(1)
			}
			if sleeps.Add(1) > 200 {
				cancel() // the loop outlived every bound: end it, and the status assertion fails
				return
			}
			clock = clock.Add(d)
		}
		var out bytes.Buffer
		r := wait(ctx, &out, []module.Version{modV}, tc.timeout, tc.interval, "")
		cancel()
		if r.Status != StatusAbsent {
			t.Fatalf("%+v: %v %q (%d sleeps)", tc, r.Status, r.Message, sleeps.Load())
		}
		if negative.Load() != 0 || sleeps.Load() > int32(tc.timeout/tc.interval)+3 {
			t.Fatalf("%+v: %d sleeps, %d negative", tc, sleeps.Load(), negative.Load())
		}
	}
}

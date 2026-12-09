package sandbox

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"testing"
)

// Outcome is what a recorded test turns into.
type Outcome int

// Outcomes of a recorded test.
const (
	OutcomePass Outcome = iota
	OutcomeFail
	OutcomeSkip
)

// Verdict applies the known-findings rule. Only a Findingf failure of a listed
// test becomes a skip; any other failure, also after a skip, fails the test.
func Verdict(id string, listed bool, failures, findings []string, skip string) (Outcome, string) {
	switch {
	case len(failures) > 0:
		return OutcomeFail, fmt.Sprintf("%s: %d check(s) failed, first: %s", id, len(failures), failures[0])
	case len(findings) > 0 && !listed:
		return OutcomeFail, fmt.Sprintf("%s: %d check(s) failed, first: %s", id, len(findings), findings[0])
	case len(findings) > 0:
		return OutcomeSkip, fmt.Sprintf("known finding %s: %s", id, findings[0])
	case skip != "":
		return OutcomeSkip, skip
	case listed:
		return OutcomeFail, fmt.Sprintf("%s passed: remove %s from the known findings", id, id)
	default:
		return OutcomePass, ""
	}
}

// Recorder collects a test's failures instead of failing at once, so a known
// finding can turn into a skip. Errorf, Findingf and Logf are goroutine-safe.
type Recorder struct {
	t        *testing.T
	id       string
	mu       sync.Mutex
	failures []string
	findings []string
	skip     string
}

// ID returns the test ID, for example T-05.
func (r *Recorder) ID() string { return r.id }

// Helper marks the caller as a helper.
func (r *Recorder) Helper() { r.t.Helper() }

// Context is cancelled when the test ends.
func (r *Recorder) Context() context.Context { return r.t.Context() }

// Cleanup registers f to run after the test, also on failure.
func (r *Recorder) Cleanup(f func()) { r.t.Cleanup(f) }

// Restore registers f to run after the test; its error fails the test outside
// the known-findings rule, because a cluster left disrupted is never a known gap.
func (r *Recorder) Restore(what string, f func() error) {
	r.t.Cleanup(func() {
		if err := f(); err != nil {
			r.t.Errorf("%s: %v", what, err)
		}
	})
}

// Logf logs to the test output.
func (r *Recorder) Logf(format string, args ...any) {
	r.t.Helper()
	r.t.Logf(format, args...)
}

// Errorf records a failure and continues. It never becomes a known finding.
func (r *Recorder) Errorf(format string, args ...any) {
	r.t.Helper()
	msg := fmt.Sprintf(format, args...)
	r.mu.Lock()
	r.failures = append(r.failures, msg)
	r.mu.Unlock()
	r.t.Logf("check failed: %s", msg)
}

// Findingf records the insecure outcome documented as this test's known
// finding and continues; in a test that may not have one it is an Errorf.
func (r *Recorder) Findingf(format string, args ...any) {
	r.t.Helper()
	if !slices.Contains(AllowedKnownFindings, r.id) {
		r.Errorf("%s may not have a known finding: "+format, append([]any{r.id}, args...)...)
		return
	}
	msg := fmt.Sprintf(format, args...)
	r.mu.Lock()
	r.findings = append(r.findings, msg)
	r.mu.Unlock()
	r.t.Logf("known-finding check failed: %s", msg)
}

// Fatalf records a failure and stops the test body.
func (r *Recorder) Fatalf(format string, args ...any) {
	r.t.Helper()
	r.Errorf(format, args...)
	runtime.Goexit()
}

// Skipf stops the test body and skips the test; only for a missing optional input.
func (r *Recorder) Skipf(format string, args ...any) {
	r.mu.Lock()
	r.skip = fmt.Sprintf(format, args...)
	r.mu.Unlock()
	runtime.Goexit()
}

// Failed reports whether a check failed so far.
func (r *Recorder) Failed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.failures)+len(r.findings) > 0
}

// Check runs body with a Recorder and returns its Verdict without applying it.
// A panic in body is a failure, never a known finding.
func Check(t *testing.T, id string, listed bool, body func(r *Recorder)) (Outcome, string) {
	t.Helper()
	r := &Recorder{t: t, id: id}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			if p := recover(); p != nil {
				r.mu.Lock()
				r.failures = append(r.failures, fmt.Sprintf("panic: %v", p))
				r.mu.Unlock()
			}
		}()
		body(r)
	}()
	<-done
	r.mu.Lock()
	defer r.mu.Unlock()
	return Verdict(id, listed, r.failures, r.findings, r.skip)
}

// Record is Check that passes, fails or skips t. listed says whether
// SUITE_KNOWN_FINDINGS names id.
func Record(t *testing.T, id string, listed bool, body func(r *Recorder)) {
	t.Helper()
	switch outcome, msg := Check(t, id, listed, body); outcome {
	case OutcomeSkip:
		t.Skip(msg)
	case OutcomeFail:
		t.Fatal(msg)
	case OutcomePass:
	}
}

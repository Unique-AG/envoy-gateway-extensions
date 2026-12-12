package sandbox

import (
	"strings"
	"testing"
	"time"
)

func TestRawBytesKeepsTargetAndHeaderNamesAsGiven(t *testing.T) {
	t.Parallel()
	got := rawBytes(RawRequest{
		Method: "GET", Host: "api.example.test", Target: "//a/./b/../c;p=1#frag",
		Headers: [][2]string{{"X-USER-ID", "one"}, {"x_user_id", "two"}, {"X-User-Id", "three"}},
	})
	want := "GET //a/./b/../c;p=1#frag HTTP/1.1\r\nHost: api.example.test\r\nX-USER-ID: one\r\nx_user_id: two\r\nX-User-Id: three\r\nConnection: close\r\n\r\n"
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestLatenciesPercentile(t *testing.T) {
	t.Parallel()
	var l Latencies
	for i := 100; i >= 1; i-- {
		l = append(l, time.Duration(i)*time.Millisecond)
	}
	for name, c := range map[string]struct {
		p    float64
		want time.Duration
	}{
		"median": {50, 50 * time.Millisecond}, "p99": {99, 99 * time.Millisecond}, "max": {100, 100 * time.Millisecond}, "tiny p": {0.1, time.Millisecond},
	} {
		if got := l.Percentile(c.p); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
	if got := (Latencies{}).Percentile(50); got != 0 {
		t.Errorf("no samples: %s", got)
	}
	if got := l.Summary(); !strings.Contains(got, "n=100 p50=50.00ms") || !strings.Contains(got, "p99=99.00ms") {
		t.Errorf("summary %q", got)
	}
}

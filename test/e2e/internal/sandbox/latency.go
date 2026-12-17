package sandbox

import (
	"fmt"
	"math"
	"slices"
	"time"
)

// Latencies are the durations of one series of requests.
type Latencies []time.Duration

// Percentile is the nearest-rank percentile (0 < p <= 100) of the sorted samples; zero without samples.
func (l Latencies) Percentile(p float64) time.Duration {
	if len(l) == 0 {
		return 0
	}
	sorted := slices.Clone(l)
	slices.Sort(sorted)
	rank := int(math.Ceil(p / 100 * float64(len(sorted))))
	return sorted[min(max(rank, 1), len(sorted))-1]
}

// Summary is "n=… p50=… p90=… p99=… max=…" in milliseconds with two decimals, for the test log.
func (l Latencies) Summary() string {
	ms := func(d time.Duration) string { return fmt.Sprintf("%.2f", float64(d)/float64(time.Millisecond)) }
	return fmt.Sprintf("n=%d p50=%sms p90=%sms p99=%sms max=%sms", len(l), ms(l.Percentile(50)), ms(l.Percentile(90)), ms(l.Percentile(99)), ms(l.Percentile(100)))
}

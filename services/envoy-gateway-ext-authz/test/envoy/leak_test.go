package envoy

import (
	"testing"

	"go.uber.org/goleak"
)

// TestMain fails the package when a server goroutine of the gateway outlives the tests.
func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

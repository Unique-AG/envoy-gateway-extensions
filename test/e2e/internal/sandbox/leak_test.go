package sandbox

import (
	"testing"

	"go.uber.org/goleak"
)

// TestMain fails the package when a check, stream or SSE reader goroutine outlives the tests.
func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

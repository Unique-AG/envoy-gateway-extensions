package testutil

import (
	"testing"

	"go.uber.org/goleak"
)

// TestMain fails the package when an in-memory gRPC server goroutine outlives the tests.
func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

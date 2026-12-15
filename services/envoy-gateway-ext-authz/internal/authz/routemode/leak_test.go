package routemode

import (
	"testing"

	"go.uber.org/goleak"
)

// TestMain fails the package when an in-memory gRPC server outlives the tests.
func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

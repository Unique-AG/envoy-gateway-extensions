package authz

import (
	"testing"

	"go.uber.org/goleak"
)

// TestMain fails the package when a gRPC server or dependency call goroutine outlives the tests.
func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

package fakes

import (
	"testing"

	"go.uber.org/goleak"
)

// TestMain fails the package when a fake server goroutine outlives the tests.
func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

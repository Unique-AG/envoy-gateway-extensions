package idpsetup

import (
	"testing"

	"go.uber.org/goleak"
)

// TestMain fails the package when a client or test server goroutine outlives the tests.
func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

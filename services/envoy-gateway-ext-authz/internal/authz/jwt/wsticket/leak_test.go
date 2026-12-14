package wsticket

import (
	"testing"

	"go.uber.org/goleak"
)

// TestMain fails the package when a ticket store connection goroutine outlives the tests.
func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

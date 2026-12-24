package api

import (
	"context"
	"os"
	"testing"
)

// The sweep of old recordings and call texts on the development server, for tests/phones.py keep and tests/calltext.py old.
func TestSweepRecordings(t *testing.T) {
	if os.Getenv("SWEEP_LIVE") == "" {
		t.Skip("runs from tests/phones.py and tests/calltext.py")
	}
	e := setup(t)
	e.s.sweepRecordings(context.Background())
	e.s.textSweep(context.Background())
}

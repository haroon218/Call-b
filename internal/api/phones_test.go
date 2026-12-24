package api

import (
	"context"
	"os"
	"testing"
)

// The sweep of old recordings on the files of the development server, for tests/phones.py keep.
func TestSweepRecordings(t *testing.T) {
	if os.Getenv("SWEEP_LIVE") == "" {
		t.Skip("runs from tests/phones.py")
	}
	e := setup(t)
	e.s.sweepRecordings(context.Background())
}

package api

import "testing"

// Journeys are saved with the keys of their points. Two points with one key would count the wrong thing.
func TestWayPointKeys(t *testing.T) {
	seen := map[string]string{}
	for _, p := range wayPoints {
		if was := seen[p.Key]; was != "" {
			t.Errorf("%q is the key of %q and of %q", p.Key, was, p.Label)
		}
		seen[p.Key] = p.Label
	}
}

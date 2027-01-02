package api

import (
	"encoding/json"
	"testing"
)

// A field of the step with the same name must not hide the one of its action.
func TestStepKeepsAction(t *testing.T) {
	var s step
	if err := json.Unmarshal([]byte(`{"type":"send_push","subject":"Hello","url":"https://shop.example.com/a"}`), &s); err != nil || s.action.URL != "https://shop.example.com/a" || s.URL != s.action.URL {
		t.Fatal(s.action.URL, err)
	}
}

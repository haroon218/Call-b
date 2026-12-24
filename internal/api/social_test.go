package api

import "testing"

func TestUnwanted(t *testing.T) {
	w := []string{"scam", "very bad", "جعلی"}
	for text, want := range map[string]string{
		"This is a SCAM!": "word", "scampi tonight": "", "Very bad.": "word", "یہ جعلی ہے": "word",
		"see www.x.example": "link", "go to cheap.shop now": "link", "I like it.Really": "", "call 0300 123 4567": "number", "45.000 PKR": "", "120 cm by 90 cm": "",
	} {
		if got := unwanted(text, w, true, true); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
	if unwanted("www.x.example 0300 1234567", nil, false, false) != "" {
		t.Error("hidden without a rule")
	}
}

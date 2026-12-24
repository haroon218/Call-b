package api

import (
	"slices"
	"strings"
	"testing"
)

func TestSentences(t *testing.T) {
	for in, want := range map[string][]string{
		"Hello. How are you today? It costs Rs. 4,500.50 with delivery. Fine.":    {"Hello.", "How are you today? It costs Rs. 4,500.50 with delivery.", "Fine."},
		"Yes, we have it.[[kb:12]] It is *blue*. See https://x.test/a now please": {"Yes, we have it.", "It is blue. See now please"},
		"<think>I must. Look. It up.</think>Good morning! What can I do for you?": {"Good morning!", "What can I do for you?"},
		"جی ہاں، یہ دستیاب ہے۔ کیا آپ آرڈر کرنا چاہتے ہیں؟":                       {"جی ہاں، یہ دستیاب ہے۔", "کیا آپ آرڈر کرنا چاہتے ہیں؟"},
		"- One\n- Two 🙂": {"One Two"},
		"...":            {},
	} {
		for _, step := range []int{1, 3, 7, 500} { // however the pieces arrive
			s := &sentences{}
			got := []string{}
			r := []rune(in)
			for i := 0; i < len(r); i += step {
				got = append(got, s.add(string(r[i:min(len(r), i+step)]))...)
			}
			got = append(got, s.rest()...)
			if strings.Join(got, " ") != strings.Join(want, " ") || step == 1 && !slices.Equal(got, want) {
				t.Errorf("%q in steps of %d\n got %q\nwant %q", in, step, got, want)
			}
		}
	}
	s := &sentences{}
	long := s.add(strings.Repeat("one two three four five, ", 20))
	if len(long) < 2 || len([]rune(long[0])) > 200 {
		t.Errorf("a long sentence is not cut: %q", long)
	}
}

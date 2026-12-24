package api

import "testing"

func TestQuestionLast(t *testing.T) {
	in, auto, person := said{Dir: "in"}, said{Dir: "out", Auto: true}, said{Dir: "out", Person: true}
	name := func(l []said) (s string) {
		for _, m := range l {
			switch {
			case m.Auto:
				s += "a"
			case m.Person:
				s += "p"
			default:
				s += "q"
			}
		}
		return
	}
	for want, l := range map[string][]said{"aaq": {in, auto, auto}, "paqq": {person, in, in, auto}, "qp": {in, person}, "a": {auto}, "": {}, "qpa": {in, person, auto}} {
		if got := name(questionLast(l)); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

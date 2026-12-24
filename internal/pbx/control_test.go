package pbx

import (
	"testing"
	"time"
)

func TestRankAndRenumber(t *testing.T) {
	t0 := time.Now()
	mk := func(p ...int) (w []*entry) {
		for i, x := range p {
			w = append(w, &entry{priority: x, since: t0.Add(time.Duration(i) * time.Second), c: &Call{ID: int64(i + 1)}})
		}
		return
	}
	ids := func(w []*entry) (o []int64) {
		for _, n := range rank(w) {
			o = append(o, n.c.ID)
		}
		return
	}
	eq := func(a, b []int64) bool {
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return len(a) == len(b)
	}
	if got := ids(mk(0, 0, 5, 5)); !eq(got, []int64{3, 4, 1, 2}) {
		t.Fatal(got)
	}
	// Swapping any two neighbours gives exactly that order, whatever the priorities were.
	for _, p := range [][]int{{0, 0, 0, 0}, {0, 5, 5, 1}, {-3, 0, 9, 9}, {4, 3, 2, 1}} {
		for at := 0; at < 3; at++ {
			w := mk(p...)
			row := rank(w)
			row[at], row[at+1] = row[at+1], row[at]
			want := []int64{}
			for _, n := range row {
				want = append(want, n.c.ID)
			}
			renumber(row)
			if got := ids(w); !eq(got, want) {
				t.Errorf("%v at %d: got %v want %v", p, at, got, want)
			}
		}
	}
}

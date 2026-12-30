package pricing

import "testing"

func book() *Book {
	cost := 600.0
	return &Book{Products: map[int64]Product{1: {1000, &cost, "PKR"}, 2: {50, nil, "USD"}}, Cents: func(c string) float64 {
		if c == "JPY" {
			return 1
		}
		return 100
	}, Rate: func(a, b string) float64 {
		in := map[string]float64{"PKR": 280, "USD": 1, "JPY": 150}
		if in[a] == 0 || in[b] == 0 {
			return 0
		}
		return in[b] / in[a]
	}, Lists: map[int64]*List{
		1: {ID: 1, Currency: "PKR", Base: "price", Change: -10, Items: map[int64][]Item{1: {{10, "off", 5}, {50, "price", 700}}}},
		2: {ID: 2, Currency: "PKR", Base: "cost", Change: 40, Round: 100, Less: 1},
		3: {ID: 3, Currency: "USD", Base: "list", Of: 1, Change: 0},
		4: {ID: 4, Currency: "PKR", Base: "none", Items: map[int64][]Item{1: {{5, "price", 950}}}},
		5: {ID: 5, Currency: "PKR", Base: "list", Of: 6}, 6: {ID: 6, Currency: "PKR", Base: "list", Of: 5},
	}}
}

func TestPrice(t *testing.T) {
	b := book()
	for _, c := range []struct {
		list, product int64
		qty, want     float64
		ok            bool
	}{{1, 1, 1, 900, true}, {1, 1, 10, 855, true}, {1, 1, 49.5, 855, true}, {1, 1, 50, 700, true}, {1, 2, 1, 12600, true}, {2, 1, 1, 799, true}, {2, 2, 1, 0, false}, {3, 1, 50, 2.5, true}, {3, 1, 1, 3.21, true}, {4, 1, 1, 0, false}, {4, 1, 5, 950, true}, {4, 2, 9, 0, false}, {5, 1, 1, 0, false}, {9, 1, 1, 0, false}} {
		if v, ok := b.Price(c.list, c.product, c.qty); v != c.want || ok != c.ok {
			t.Errorf("list %d product %d qty %v: %v %v, want %v %v", c.list, c.product, c.qty, v, ok, c.want, c.ok)
		}
	}
}

func TestSteps(t *testing.T) {
	b := book()
	if s := b.Steps(3, 1); len(s) != 3 || s[2] != (Step{50, 2.5}) {
		t.Error("the steps of the other list", s)
	}
	if s := b.Steps(2, 1); s != nil {
		t.Error("one price has no steps", s)
	}
	if v, ok := At(b.Steps(1, 1), 12); v != 855 || !ok {
		t.Error("at", v, ok)
	}
	if _, ok := At(b.Steps(4, 1), 12); ok {
		t.Error("a single step is no step")
	}
}

func TestBest(t *testing.T) {
	b := book()
	mine := func(id int64) bool { return id == 1 }
	if a := b.Best([]int64{4, 1}, mine, 1, 1, "PKR"); a.List != 1 || a.Price != 900 {
		t.Error("the next list has it", a)
	}
	if a := b.Best([]int64{1}, mine, 1, 1, "USD"); a.List != 1 || a.Price != 3.21 || a.Steps[2].Price != 2.5 {
		t.Error("the own list in another currency", a)
	}
	if a := b.Best([]int64{2}, mine, 1, 1, "USD"); a.List != 0 || a.Price != 3.57 {
		t.Error("a general list in another currency does not count", a)
	}
	if a := b.Best([]int64{4}, mine, 1, 1, "PKR"); a.List != 0 || a.Price != 1000 || len(a.Steps) != 2 || a.Steps[1] != (Step{5, 950}) {
		t.Error("the list has only a price for more", a)
	}
	if a := b.Best(nil, mine, 1, 1, "TRY"); a.Known {
		t.Error("no rate", a)
	}
	if a := b.Best(nil, mine, 2, 1, "JPY"); a.Price != 7500 {
		t.Error("yen", a)
	}
}

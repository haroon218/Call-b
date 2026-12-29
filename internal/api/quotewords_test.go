package api

import (
	"math"
	"net/url"
	"testing"
)

// Every language has every word of the page.
func TestQuoteWords(t *testing.T) {
	for l, w := range quoteWords {
		for k, v := range quoteWords["en"] {
			if w[k] == "" {
				t.Errorf("%s: %s is missing", l, k)
			}
			for _, x := range []string{"{{sum}}", "{{number}}", "{{total}}"} {
				if contains(v, x) && !contains(w[k], x) {
					t.Errorf("%s: %s does not say %s", l, k, x)
				}
			}
		}
		for k := range w {
			if quoteWords["en"][k] == "" {
				t.Errorf("%s: %s is not in English", l, k)
			}
		}
	}
}

func contains(s, x string) bool {
	for i := 0; i+len(x) <= len(s); i++ {
		if s[i:i+len(x)] == x {
			return true
		}
	}
	return false
}

func TestQuoteSums(t *testing.T) {
	five := 5.0
	d := &quoteDoc{Currency: "PKR", Tax: 16, Discount: 10, Items: []quoteItem{{ID: "a", Name: "A", Qty: 3, Price: 33.33}, {ID: "b", Name: "B", Qty: 1, Price: 100, Tax: &five}, {ID: "c", Name: "C", Qty: 2, Price: 50, Option: true, Change: true, Min: 1, Max: 4}}}
	x := d.sums()
	if math.Abs(x.Total-(99.99*.9*1.16+100*.9*1.05)) > .02 {
		t.Fatal(x.Total)
	}
	d.choose(url.Values{"on_c": {"1"}, "qty_c": {"99"}, "qty_a": {"50"}})
	if d.Items[2].Qty != 4 || !d.Items[2].On || d.Items[0].Qty != 3 {
		t.Fatal(d.Items)
	}
	if y := d.sums(); y.Total <= x.Total {
		t.Fatal(y.Total)
	}
}

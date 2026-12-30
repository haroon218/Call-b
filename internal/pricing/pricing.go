// Package pricing works out what one customer pays for a product: price lists, prices from a quantity on, and other currencies.
package pricing

import (
	"math"
	"slices"
)

type Item struct {
	From  float64 `json:"from"`
	Way   string  `json:"way"` // price: this price. off: percent below what the list would say without it.
	Value float64 `json:"value"`
}

type List struct {
	ID       int64
	Name     string
	Currency string
	Base     string // price, cost, list, or none: only what is written into the list
	Of       int64  // the other list, for base list
	Change   float64
	Round    float64 // 0: not rounded. 100: to full hundreds.
	Less     float64 // taken off after rounding: 1 makes 1,000 into 999
	Items    map[int64][]Item
}

type Product struct {
	Price    float64
	Cost     *float64
	Currency string
}

type Step struct {
	From  float64 `json:"from"`
	Price float64 `json:"price"`
}

// Book has everything that is needed for the prices of some products.
type Book struct {
	Lists    map[int64]*List
	Products map[int64]Product
	Rate     func(from, to string) float64 // 0: not known
	Cents    func(cur string) float64      // 100 for two digits
}

func (b *Book) money(v float64, cur string) float64 {
	u := b.Cents(cur)
	return math.Round(v*u+math.Copysign(1e-7, v)) / u
}

// Own is the price of the product itself in a currency.
func (b *Book) Own(product int64, cur string) (float64, bool) {
	p, ok := b.Products[product]
	if !ok {
		return 0, false
	}
	return b.to(p.Price, p.Currency, cur)
}

func (b *Book) Cost(product int64, cur string) (float64, bool) {
	p := b.Products[product]
	if p.Cost == nil {
		return 0, false
	}
	return b.to(*p.Cost, p.Currency, cur)
}

func (b *Book) to(v float64, from, cur string) (float64, bool) {
	if from == cur {
		return v, true
	}
	r := b.Rate(from, cur)
	return b.money(v*r, cur), r > 0
}

func (l *List) at(product int64, qty float64) *Item {
	var best *Item
	for k := range l.Items[product] {
		if i := &l.Items[product][k]; i.From <= qty+1e-9 && (best == nil || i.From >= best.From) {
			best = i
		}
	}
	return best
}

// general is the price that the list makes from its base.
func (b *Book) general(l *List, product int64, qty float64, deep int) (v float64, ok bool) {
	switch l.Base {
	case "price":
		v, ok = b.Own(product, l.Currency)
	case "cost":
		v, ok = b.Cost(product, l.Currency)
	case "list":
		o := b.Lists[l.Of]
		if o == nil || deep > 5 {
			return 0, false
		}
		if v, ok = b.price(o, product, qty, deep+1); ok {
			v, ok = b.to(v, o.Currency, l.Currency)
		}
	}
	if !ok {
		return 0, false
	}
	v *= 1 + l.Change/100
	if l.Round > 0 {
		v = math.Round(v/l.Round+1e-9)*l.Round - l.Less
	}
	return math.Max(0, b.money(v, l.Currency)), true
}

func (b *Book) price(l *List, product int64, qty float64, deep int) (float64, bool) {
	i := l.at(product, qty)
	if i != nil && i.Way == "price" {
		return i.Value, true
	}
	v, ok := b.general(l, product, qty, deep)
	if ok && i != nil {
		v = b.money(v*(1-i.Value/100), l.Currency)
	}
	return v, ok
}

// Price is what a list says for a quantity, in the currency of the list. false: the list does not have this product.
func (b *Book) Price(list, product int64, qty float64) (float64, bool) {
	l := b.Lists[list]
	if l == nil {
		return 0, false
	}
	return b.price(l, product, qty, 0)
}

// froms are the quantities where a price of the list, or of the lists below it, begins.
func (b *Book) froms(list, product int64) (out []float64) {
	for l, n := b.Lists[list], 0; l != nil && n < 6; n++ {
		for _, i := range l.Items[product] {
			out = append(out, i.From)
		}
		if l.Base != "list" {
			break
		}
		l = b.Lists[l.Of]
	}
	return
}

// Steps are the prices from every quantity on where the price changes. One price only: nothing.
func (b *Book) Steps(list, product int64) []Step {
	froms := append(b.froms(list, product), 0)
	slices.Sort(froms)
	out := []Step{}
	for _, f := range slices.Compact(froms) {
		if v, ok := b.Price(list, product, f); ok && (len(out) == 0 || out[len(out)-1].Price != v) {
			out = append(out, Step{f, v})
		}
	}
	if len(out) < 2 {
		return nil
	}
	return out
}

// At is the price of the steps for a quantity. false: there are no steps for it.
func At(steps []Step, qty float64) (v float64, ok bool) {
	for _, s := range steps {
		if s.From <= qty+1e-9 {
			v, ok = s.Price, true
		}
	}
	return
}

type Answer struct {
	Price float64 `json:"price"`
	List  int64   `json:"list_id"`
	Steps []Step  `json:"steps"`
	Known bool    `json:"known"` // false: there is no exchange rate
}

// Best looks through the lists of a customer in their order. A list in another currency counts only if it belongs to the customer (far).
// The steps are over all of these lists.
func (b *Book) Best(lists []int64, far func(int64) bool, product int64, qty float64, cur string) Answer {
	a := b.best(lists, far, product, qty, cur)
	froms := []float64{0}
	for _, id := range lists {
		froms = append(froms, b.froms(id, product)...)
	}
	slices.Sort(froms)
	for _, f := range slices.Compact(froms) {
		if x := b.best(lists, far, product, f, cur); x.Known && (len(a.Steps) == 0 || a.Steps[len(a.Steps)-1].Price != x.Price) {
			a.Steps = append(a.Steps, Step{f, x.Price})
		}
	}
	if len(a.Steps) < 2 {
		a.Steps = nil
	}
	return a
}

func (b *Book) best(lists []int64, far func(int64) bool, product int64, qty float64, cur string) Answer {
	for _, id := range lists {
		l := b.Lists[id]
		if l == nil || l.Currency != cur && !far(id) {
			continue
		}
		v, ok := b.Price(id, product, qty)
		if !ok {
			continue
		}
		if v, ok = b.to(v, l.Currency, cur); ok {
			return Answer{Price: v, List: id, Known: true}
		}
	}
	v, ok := b.Own(product, cur)
	return Answer{Price: v, Known: ok}
}

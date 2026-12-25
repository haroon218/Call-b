// Package zones tells the time zone of a phone number from its first digits.
package zones

import (
	_ "embed"
	"slices"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // the server may have no zones of its own
)

//go:embed zones.txt
var text string

var load = sync.OnceValues(func() (map[string]string, []string) {
	by, all := map[string]string{}, []string{""}
	for _, l := range strings.Split(text, "\n") {
		p := strings.Fields(l)
		if len(p) < 2 || p[0] == "#" {
			continue
		}
		z := strings.TrimPrefix(p[0], "-")
		if !slices.Contains(all, z) {
			all = append(all, z)
		}
		for _, x := range p[1:] {
			by[x] = z
		}
	}
	return by, all
})

// Of returns the zones where a number may be, joined with "|". It is empty when nobody can tell.
func Of(phone string) string {
	by, _ := load()
	phone = strings.TrimPrefix(phone, "+")
	for i := min(len(phone), 9); i > 0; i-- {
		if z, ok := by[phone[:i]]; ok {
			return z
		}
	}
	return ""
}

// All returns everything that Of can return.
func All() []string {
	_, all := load()
	return all
}

var places sync.Map

// Place is time.LoadLocation that reads each zone only once.
func Place(name string) (*time.Location, error) {
	if l, ok := places.Load(name); ok {
		return l.(*time.Location), nil
	}
	l, err := time.LoadLocation(name)
	if err == nil {
		places.Store(name, l)
	}
	return l, err
}

// Main is the zone to show for a number that may be in several: the one with the most prefixes of its own.
func Main(z, other string) string {
	l := Split(z, other)
	if len(l) == 1 {
		return l[0]
	}
	n, best := own(), l[0]
	for _, x := range l {
		if n[x] > n[best] {
			best = x
		}
	}
	return best
}

var own = sync.OnceValue(func() map[string]int {
	by, _ := load()
	n := map[string]int{}
	for _, z := range by {
		n[z]++
	}
	return n
})

// Split returns the single zones, or other when there is none.
func Split(z, other string) []string {
	if z == "" {
		return []string{other}
	}
	return strings.Split(z, "|")
}

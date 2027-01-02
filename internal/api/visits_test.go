package api

import (
	"strings"
	"testing"
)

func TestBestWay(t *testing.T) {
	at := func(lng float64) *place { return &place{31.5, lng} }
	nine := 9*60 + 10
	l := []stop{{ID: 1, Place: at(74.30), Minutes: 30}, {ID: 2, Place: at(74.36), Minutes: 30}, {ID: 3, Place: at(74.32), Minutes: 30}, {ID: 4, Minutes: 30}, {ID: 5, Place: at(74.34), Minutes: 30}}
	order := func(l []stop) (s string) {
		for _, x := range l {
			s += string(rune('0' + x.ID))
		}
		return
	}
	if o := order(bestWay(l, at(74.29), 540, 30)); o != "13524" {
		t.Errorf("one after the other, unknown places last: %s", o)
	}
	l[1].At = &nine
	if o := order(bestWay(l, at(74.29), 540, 30)); o[0] != '2' {
		t.Errorf("the agreed time comes first: %s", o)
	}
	if o := bestWay(nil, nil, 540, 30); len(o) != 0 {
		t.Error("an empty day")
	}
}

func TestPlaceIn(t *testing.T) {
	for in, want := range map[string]*place{
		"31.5204, 74.3587": {31.5204, 74.3587}, "31.5204 74.3": {31.5204, 74.3}, "-33.9,18.4": {-33.9, 18.4},
		"https://www.google.com/maps/place/X/@31.52,74.35,17z": {31.52, 74.35},
		"": nil, "near the big tree": nil, "99.5, 74.3": nil, "House 12, Street 4": nil} {
		got := placeIn(in)
		if (got == nil) != (want == nil) || got != nil && *got != *want {
			t.Errorf("%q: %v, want %v", in, got, want)
		}
	}
}

func TestVisitSteps(t *testing.T) {
	s, err := checkVisitSteps(`[{"kind":"choice","label":" Shelf ","of":"Good, Bad ,Good"},{"kind":"check","label":"Tidy","need":true}]`)
	if err != nil || !strings.Contains(s, `["Good","Bad"]`) {
		t.Error(s, err)
	}
	for _, bad := range []string{`[{"kind":"choice","label":"x","of":["one"]}]`, `[{"kind":"dance","label":"x"}]`, `[{"kind":"check","label":" "}]`, `{}`} {
		if _, err := checkVisitSteps(bad); err == nil {
			t.Error("accepted", bad)
		}
	}
}

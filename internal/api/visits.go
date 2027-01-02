package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/safe"
	"github.com/jackc/pgx/v5"
)

// Visits on the road. A person has a route for each day: customers in the best order, what to do at each of them, photos, an order on the
// spot and what came out. Areas say who looks after which streets, and rhythms plan the next visits by themselves.

const (
	roadSee   = "visits.view"
	roadEdit  = "visits.edit"
	dayStops  = 60  // visits of one person on one day
	stepsMost = 30  // of one kind
	goodFix   = 200 // metres: a position that is less exact is not kept for the customer
)

type roadSetup struct {
	NeedPlace bool    `json:"need_place"`
	Far       int     `json:"far_metres"`
	BlockFar  bool    `json:"block_far"`
	Starts    string  `json:"starts"`
	Speed     int     `json:"speed"`
	KmPrice   float64 `json:"km_price"`
	Tell      string  `json:"tell"`
	TellAt    string  `json:"tell_at"`
	TellText  string  `json:"tell_text"`
	AgainDays int     `json:"again_days"`
	OrderAs   string  `json:"order_as"`
}

const tellVisit = "Hello {{name}}, {{person}} from {{company}} visits you on {{day}} at about {{time}}."

func (s *Server) roadSetup(ctx context.Context, company int64) (*roadSetup, error) {
	u := &roadSetup{Far: 300, Starts: "09:00", Speed: 30, TellAt: "17:00", OrderAs: "quote"}
	err := s.DB.Sys.QueryRow(ctx, "SELECT need_place,far_metres,block_far,to_char(starts,'HH24:MI'),speed,km_price::float8,tell,to_char(tell_at,'HH24:MI'),tell_text,again_days,order_as FROM visit_setup WHERE company_id=$1", company).
		Scan(&u.NeedPlace, &u.Far, &u.BlockFar, &u.Starts, &u.Speed, &u.KmPrice, &u.Tell, &u.TellAt, &u.TellText, &u.AgainDays, &u.OrderAs)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return u, err
}

// visitStep is one thing to do at the customer.
type visitStep struct {
	ID    string  `json:"id"`
	Kind  string  `json:"kind"` // check, text, number, choice, photo, signature
	Label string  `json:"label"`
	Need  bool    `json:"need"`
	Of    choices `json:"of,omitempty"` // the answers of a choice
}

// choices come as a list, or as one line with commas between them.
type choices []string

func (c *choices) UnmarshalJSON(b []byte) error {
	var l []string
	var s string
	if json.Unmarshal(b, &s) == nil {
		l = strings.Split(s, ",")
	} else if err := json.Unmarshal(b, &l); err != nil {
		return err
	}
	*c = l
	return nil
}

var stepKinds = []string{"check", "text", "number", "choice", "photo", "signature"}

func checkVisitSteps(raw string) (string, error) {
	var l []visitStep
	if json.Unmarshal([]byte(raw), &l) != nil {
		return "", badField("steps", "The steps are not in the right format.")
	}
	if len(l) > stepsMost {
		return "", badField("steps", fmt.Sprintf("At most %d steps.", stepsMost))
	}
	seen := map[string]bool{}
	for i := range l {
		p := &l[i]
		p.Label = cutRunes(line(p.Label), 200)
		if !slices.Contains(stepKinds, p.Kind) || p.Label == "" {
			return "", badField("steps", fmt.Sprintf("Step %d is not complete.", i+1))
		}
		of := []string{}
		for _, o := range p.Of {
			if o = cutRunes(line(o), 80); o != "" && !slices.Contains(of, o) {
				of = append(of, o)
			}
		}
		if p.Of = nil; p.Kind == "choice" {
			if len(of) < 2 || len(of) > 20 {
				return "", badField("steps", "“"+p.Label+"” needs 2 to 20 answers to choose from.")
			}
			p.Of = of
		}
		if p.ID == "" || len(p.ID) > 20 || seen[p.ID] {
			p.ID = "s" + shortCode()
		}
		seen[p.ID] = true
	}
	return (mustJSON(l)), nil
}

func textList(v string, most int) []string {
	var l []string
	json.Unmarshal([]byte(v), &l)
	out := []string{}
	for _, x := range l {
		if x = cutRunes(line(x), 80); x != "" && !slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, x) }) && len(out) < most {
			out = append(out, x)
		}
	}
	return out
}

func init() {
	define(&Resource{Name: "areas", Module: "crm", Label: "Areas", One: "area", Table: "areas", View: roadSee, Edit: roadEdit, Search: []string{"name", "about"}, Order: "t.position,t.id", Empty: "An area is a part of your market, for example a town or some quarters. Each new customer finds the right one by the address.",
		Extra: "(SELECT count(*) FROM contacts k WHERE k.area_id=t.id) AS customers,(SELECT count(*) FROM contacts k WHERE k.area_id=t.id AND NOT EXISTS (SELECT 1 FROM field_visits v WHERE v.contact_id=k.id AND v.status='done' AND v.day>current_date-30)) AS unseen",
		Fields: []Field{f("name", "Name", "text").R().L(), f("about", "About", "long"), f("user_id", "Looked after by", "ref").To("users").L(), f("assign", "New customers without an owner go to this person", "bool").D(false).L(),
			f("cities", "Towns", "tags").D([]string{}).L(), f("words", "Parts of the address", "tags").D([]string{}).H("Quarters, streets or postcodes, for example Gulberg or 54660."),
			f("lat", "Middle, latitude", "num").B(-90, 90), f("lng", "Middle, longitude", "num").B(-180, 180), f("km", "Radius in km", "num").B(0.1, 2000), f("position", "Position", "int").D(0), f("active", "In use", "bool").D(true).L()},
		Before: func(h *hook) error {
			for _, k := range []string{"cities", "words"} {
				if v, ok := h.Vals[k]; ok && v != nil {
					h.Vals[k] = (mustJSON(textList(h.str(k), 200)))
				}
			}
			h.together("areas", "lat", "lng", "km", "user_id", "assign")
			if n := len(strings.Fields(h.str("lat") + " " + h.str("lng") + " " + h.str("km"))); n != 0 && n != 3 {
				return badField("km", "A circle needs the middle and the radius.")
			}
			if h.str("assign") == "true" && h.str("user_id") == "" {
				return badField("user_id", "Choose who gets the new customers.")
			}
			return nil
		},
		After: func(h *hook) error {
			var some bool
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT cardinality(cities)+cardinality(words)>0 OR km IS NOT NULL FROM areas WHERE id=$1", h.Row).Scan(&some); err != nil {
				return err
			}
			if !some {
				return badField("cities", "Add a town, a part of the address, or a circle. Without one of them nobody belongs to the area.")
			}
			return nil
		},
		Done: func(h *hook) error { h.S.areasAgain(h.ID.Company); return nil }})
	define(&Resource{Name: "visit_kinds", Module: "crm", Label: "Kinds of visits", One: "kind", Table: "visit_kinds", View: roadSee, Edit: roadEdit, Search: []string{"name"}, Order: "t.position,t.id", Empty: "A kind of visit says how long it takes and what to do there, for example checking the shelf and taking a photo.",
		Extra:  "jsonb_array_length(t.steps) AS todo,(SELECT count(*) FROM field_visits v WHERE v.kind_id=t.id AND v.status='done' AND v.day>current_date-30) AS used",
		Fields: []Field{f("name", "Name", "text").R().L(), f("about", "What it is for", "long").L(), f("minutes", "Takes about (minutes)", "int").D(30).B(1, 1440).L(), f("steps", "What to do there", "json").D([]any{}), f("position", "Position", "int").D(0), f("active", "In use", "bool").D(true).L()},
		Before: func(h *hook) (err error) {
			if v, ok := h.Vals["steps"]; ok && v != nil {
				h.Vals["steps"], err = checkVisitSteps(h.str("steps"))
			}
			return
		}})
	define(&Resource{Name: "visit_rhythms", Module: "crm", Label: "Regular visits", One: "regular visit", Table: "visit_rhythms", View: roadSee, Edit: roadEdit, Search: []string{"name"}, Order: "t.name,t.id", Empty: "Plan visits that repeat, for example every shop of an area once in two weeks.",
		Extra: "t.ran_at,t.problem,(SELECT array_agg(a.name ORDER BY a.position) FROM areas a WHERE a.id=ANY(t.area_ids)) AS areas,(SELECT count(*) FROM field_visits v WHERE v.rhythm_id=t.id AND v.status='planned' AND v.day>=current_date) AS planned",
		Fields: []Field{f("name", "Name", "text").R().L(), f("segment_id", "Customer group", "ref").To("segments").L(), f("area_ids", "Areas", "ints").D([]int{}).To("areas"), f("every_days", "Every (days)", "int").D(14).B(1, 730).L(), f("weekdays", "On these days", "ints").D([]int{1, 2, 3, 4, 5}),
			f("kind_id", "Kind of visit", "ref").To("visit_kinds").L(), f("who", "Who goes", "enum").E("owner", "area", "user").D("owner").L(), f("user_id", "Person", "ref").To("users").When("who=user"), f("per_day", "Most visits a day for each person", "int").D(10).B(1, 60), f("ahead", "Plan ahead (days)", "int").D(14).B(1, 90),
			f("aim", "What for", "text"), f("active", "On", "bool").D(true).L()},
		Before: func(h *hook) error {
			h.together("visit_rhythms", "segment_id", "area_ids", "who", "user_id")
			var areas, days []int64
			json.Unmarshal([]byte(strings.NewReplacer("{", "[", "}", "]").Replace(h.str("area_ids"))), &areas)
			_, asked := h.Vals["who"]
			if asked && h.str("segment_id") == "" && len(areas) == 0 {
				return badField("segment_id", "Choose a customer group or an area.")
			}
			if h.str("who") == "user" && h.str("user_id") == "" {
				return badField("user_id", "Choose a person.")
			}
			if v, ok := h.Vals["weekdays"]; ok && v != nil {
				if json.Unmarshal([]byte(h.str("weekdays")), &days); len(days) == 0 || slices.ContainsFunc(days, func(d int64) bool { return d < 1 || d > 7 }) {
					return badField("weekdays", "Choose at least one day.")
				}
			}
			var n int
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT count(*) FROM areas WHERE id=ANY($1)", areas).Scan(&n); err != nil {
				return err
			} else if n != len(areas) {
				return badField("area_ids", "One of these areas does not exist anymore.")
			}
			return nil
		},
		Done: func(h *hook) error { wake(h.S.visitWake); return nil }})
	define(&Resource{Name: "field_visits", Module: "crm", Label: "Visits", One: "visit", Table: "field_visits", View: roadSee, Edit: roadSee, Search: []string{"aim", "notes"}, Find: []string{"(SELECT k.name FROM contacts k WHERE k.id=t.contact_id)", "(SELECT k.city FROM contacts k WHERE k.id=t.contact_id)"}, Order: "t.day DESC,t.at NULLS LAST,t.id DESC", NoCreate: true, NoDelete: true, Empty: "Visits appear here when you plan them.",
		Extra: "(SELECT k.city FROM contacts k WHERE k.id=t.contact_id) AS city,(SELECT a.name FROM areas a JOIN contacts k ON k.area_id=a.id WHERE k.id=t.contact_id) AS area,t.away,extract(epoch FROM t.out_at-t.in_at)::int AS seconds,(SELECT count(*) FROM record_files x WHERE x.visit_id=t.id) AS photos,t.quote_id,t.bill_id",
		Fields: []Field{f("day", "Day", "date").RO().L(), f("at", "Time", "text").RO(), f("contact_id", "Customer", "ref").To("contacts").RO().L(), f("user_id", "Who goes", "ref").To("users").RO().L(), f("kind_id", "Kind of visit", "ref").To("visit_kinds").RO().L(), f("status", "State", "enum").E("planned", "there", "done", "nobody", "missed", "cancelled").RO().L(),
			f("result", "Result", "enum").E("good", "later", "no").RO().L(), f("in_at", "Arrived", "ts").RO().L(), f("aim", "What for", "text").RO(), f("notes", "Notes", "long").RO(), f("rhythm_id", "Regular visit", "ref").To("visit_rhythms").RO(), f("deal_id", "Deal", "ref").To("deals").RO(), f("created_at", "Added", "ts").RO()}})
}

// areasAgain sorts all customers into the areas, after one of them changed.
func (s *Server) areasAgain(company int64) {
	go func() {
		defer safe.Catch()
		ctx, stop := context.WithTimeout(context.Background(), 5*time.Minute)
		defer stop()
		if _, err := s.DB.Sys.Exec(ctx, "UPDATE contacts k SET area_id=x.area FROM (SELECT id,area_for(company_id,city,address,lat,lng) AS area FROM contacts WHERE company_id=$1 AND NOT area_by_hand) x WHERE k.id=x.id AND k.area_id IS DISTINCT FROM x.area", company); err != nil {
			slog.Error("areas", "err", err)
			return
		}
		s.changed("areas", company)
		s.changed("contacts", company)
	}()
}

// ── the way ──

type place struct{ Lat, Lng float64 }

// kmTo is the distance as the crow flies. Streets are about a third longer.
func (a place) kmTo(b place) float64 {
	r := func(v float64) float64 { return v * math.Pi / 180 }
	x := math.Pow(math.Sin(r(b.Lat-a.Lat)/2), 2) + math.Cos(r(a.Lat))*math.Cos(r(b.Lat))*math.Pow(math.Sin(r(b.Lng-a.Lng)/2), 2)
	return 12742 * math.Asin(math.Min(1, math.Sqrt(x)))
}

const streets = 1.3

type stop struct {
	ID      int64
	Place   *place
	At      *int // minutes after midnight, when a time was agreed on
	Minutes int
}

// bestWay puts the stops in the order with the shortest way, and comes to agreed times in time. Stops without a known place go to the end,
// unless they have a time.
func bestWay(l []stop, from *place, start, speed int) []stop {
	var known, rest []stop
	for _, x := range l {
		if x.Place == nil && x.At == nil {
			rest = append(rest, x)
		} else {
			known = append(known, x)
		}
	}
	cost := func(o []stop) float64 {
		sum, now, at := 0.0, float64(start), from
		for _, x := range o {
			km := 0.0
			if at != nil && x.Place != nil {
				km = at.kmTo(*x.Place) * streets
			}
			now += km * 60 / float64(speed)
			sum += km
			if x.At != nil {
				if late := now - float64(*x.At); late > 0 {
					sum += 1000 + late*10
				} else {
					sum -= late * 0.05 // waiting is a little bad
					now = float64(*x.At)
				}
			}
			now += float64(x.Minutes)
			if x.Place != nil {
				at = x.Place
			}
		}
		return sum
	}
	// one after the other at the place where it costs least, then turn and move pieces as long as it gets better
	var way []stop
	for _, x := range known {
		best, at := math.Inf(1), 0
		for i := 0; i <= len(way); i++ {
			if c := cost(slices.Insert(slices.Clone(way), i, x)); c < best {
				best, at = c, i
			}
		}
		way = slices.Insert(way, at, x)
	}
	for now, turns := cost(way), 0; turns < 40; turns++ {
		better := false
		for i := range way {
			for j := i + 1; j < len(way); j++ {
				o := slices.Clone(way)
				slices.Reverse(o[i : j+1])
				if c := cost(o); c < now-1e-6 {
					way, now, better = o, c, true
				}
			}
			for j := range way {
				if i == j {
					continue
				}
				x := way[i]
				o := slices.Insert(slices.Delete(slices.Clone(way), i, i+1), j, x)
				if c := cost(o); c < now-1e-6 {
					way, now, better = o, c, true
				}
			}
		}
		if !better {
			break
		}
	}
	return append(way, rest...)
}

func clock(m int) string { return fmt.Sprintf("%02d:%02d", m/60%24, m%60) }

func minutesOf(v string) (int, bool) {
	t, err := time.Parse("15:04", v)
	return t.Hour()*60 + t.Minute(), err == nil
}

var coords = regexp.MustCompile(`(-?\d{1,2}\.\d{2,})[,\s;/]+(?:lo?ng=)?(-?\d{1,3}\.\d{2,})`)
var coordsOnly = regexp.MustCompile(`^\s*(-?\d{1,2}(?:\.\d+)?)[,\s;/]+(-?\d{1,3}(?:\.\d+)?)\s*$`)
var coordsIn = regexp.MustCompile(`!3d(-?\d{1,2}\.\d+)!4d(-?\d{1,3}\.\d+)|mlat=(-?\d{1,2}\.\d+)&mlon=(-?\d{1,3}\.\d+)`)

// placeIn finds a place in what people paste: two numbers, or the address of a map.
func placeIn(t string) *place {
	m := coordsIn.FindStringSubmatch(t)
	if two := coordsOnly.FindStringSubmatch(t); two != nil {
		m = two
	} else if m != nil {
		m = []string{"", m[1] + m[3], m[2] + m[4]}
	} else if m = coords.FindStringSubmatch(strings.ReplaceAll(t, "%2C", ",")); m == nil {
		return nil
	}
	a, _ := strconv.ParseFloat(m[1], 64)
	b, _ := strconv.ParseFloat(m[2], 64)
	if math.Abs(a) > 90 || math.Abs(b) > 180 || a == 0 && b == 0 {
		return nil
	}
	return &place{a, b}
}

func placeOf(lat, lng *float64) *place {
	if lat == nil || lng == nil {
		return nil
	}
	return &place{*lat, *lng}
}

// ── a day ──

// dayOf reads the day and the person of a request.
func (s *Server) dayOf(r *http.Request, id *Ident, day string, user int64) (time.Time, int64, error) {
	now := time.Now().In(s.locationOf(r.Context(), id.Company))
	d := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if day != "" {
		x, err := time.Parse("2006-01-02", day)
		if err != nil || x.Before(d.AddDate(-5, 0, 0)) || x.After(d.AddDate(2, 0, 0)) {
			return d, 0, badField("day", "This is not a day.")
		}
		d = x
	}
	if user == 0 {
		user = id.User
	}
	if user != id.User && !id.Can(roadEdit) {
		return d, 0, forbidden()
	}
	return d, user, nil
}

const visitCols = `v.id,v.contact_id,k.name,coalesce(nullif(k.organization,''),'') AS organization,k.phone,k.address,k.city,k.lat,k.lng,v.user_id,v.kind_id,(SELECT g.name FROM visit_kinds g WHERE g.id=v.kind_id) AS kind,v.day::text AS day,to_char(v.at,'HH24:MI') AS at,v.position,v.minutes,v.aim,v.status,v.result,
	v.in_at,v.out_at,v.away,v.quote_id,v.bill_id,v.deal_id,v.source,(SELECT a.name FROM areas a WHERE a.id=k.area_id) AS area,(SELECT count(*) FROM record_files x WHERE x.visit_id=v.id) AS photos`

func (s *Server) visitDay(r *http.Request, id *Ident) (any, error) {
	ctx, q := r.Context(), r.URL.Query()
	day, user, err := s.dayOf(r, id, q.Get("day"), atoi(q.Get("user")))
	if err != nil {
		return nil, err
	}
	set, err := s.roadSetup(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	loc := s.locationOf(ctx, id.Company)
	out := M{"day": day.Format("2006-01-02"), "today": time.Now().In(loc).Format("2006-01-02"), "user_id": user, "need_place": set.NeedPlace, "km_price": set.KmPrice, "currency": s.currencyOf(ctx, id.Company)}
	return out, s.tenant(r, id, func(tx pgx.Tx) error {
		var name, note string
		var km *float64
		if err := tx.QueryRow(ctx, "SELECT name FROM users WHERE id=$1", user).Scan(&name); err != nil {
			return notFound()
		}
		if err := tx.QueryRow(ctx, "SELECT km::float8,note FROM visit_days WHERE user_id=$1 AND day=$2", user, day).Scan(&km, &note); err != nil && !db.NotFound(err) {
			return err
		}
		out["user"], out["km"], out["note"] = name, km, note
		rows, err := tx.Query(ctx, "SELECT "+visitCols+" FROM field_visits v JOIN contacts k ON k.id=v.contact_id WHERE v.user_id=$1 AND v.day=$2 AND v.status<>'cancelled' ORDER BY v.position,v.at NULLS LAST,v.id", user, day)
		if err != nil {
			return err
		}
		l, err := pgx.CollectRows(rows, pgx.RowToMap)
		if err != nil {
			return err
		}
		start, _ := minutesOf(set.Starts)
		now, whole, unknown := float64(start), 0.0, 0
		var at *place
		for _, m := range l {
			a, _ := m["lat"].(float64)
			b, ok := m["lng"].(float64)
			km := 0.0
			if p := (place{a, b}); ok {
				if at != nil {
					km = at.kmTo(p) * streets
				}
				at = &p
				m["km"] = math.Round(km*10) / 10
			} else if unknown++; true {
				m["km"] = nil
			}
			whole += km
			now += km * 60 / float64(set.Speed)
			if t, ok := minutesOf(txt(m["at"])); ok {
				m["late"] = m["status"] == "planned" && now > float64(t)+5
				now = math.Max(now, float64(t))
			}
			if t, ok := m["in_at"].(time.Time); ok {
				t = t.In(loc)
				now = float64(t.Hour()*60 + t.Minute())
			}
			m["eta"] = clock(int(now))
			now += float64(m["minutes"].(int32))
		}
		out["rows"], out["way"], out["unknown"], out["ends"] = noNil(l), math.Round(whole*10)/10, unknown, clock(int(now))
		return nil
	})
}

func (s *Server) visitOrder(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Day  string  `json:"day"`
		User int64   `json:"user_id"`
		IDs  []int64 `json:"ids"`
		Best bool    `json:"best"`
		Lat  float64 `json:"lat"`
		Lng  float64 `json:"lng"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	ctx := r.Context()
	day, user, err := s.dayOf(r, id, in.Day, in.User)
	if err != nil {
		return nil, err
	}
	set, err := s.roadSetup(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		type row struct {
			ID       int64
			At       *string
			Minutes  int
			Lat, Lng *float64
			Status   string
		}
		rows, err := tx.Query(ctx, "SELECT v.id,to_char(v.at,'HH24:MI'),v.minutes,k.lat,k.lng,v.status FROM field_visits v JOIN contacts k ON k.id=v.contact_id WHERE v.user_id=$1 AND v.day=$2 AND v.status<>'cancelled' ORDER BY v.position,v.at NULLS LAST,v.id", user, day)
		if err != nil {
			return err
		}
		l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
		if err != nil {
			return err
		}
		ids := []int64{}
		if in.Best { // what is over stays at the top, the way goes on from there
			start, _ := minutesOf(set.Starts)
			var open []stop
			var from *place
			if in.Lat != 0 || in.Lng != 0 {
				from = &place{in.Lat, in.Lng}
			}
			for _, x := range l {
				p := placeOf(x.Lat, x.Lng)
				if x.Status != "planned" {
					ids = append(ids, x.ID)
					if p != nil {
						from = p
					}
					continue
				}
				t := stop{ID: x.ID, Place: p, Minutes: x.Minutes}
				if x.At != nil {
					if m, ok := minutesOf(*x.At); ok {
						t.At = &m
					}
				}
				open = append(open, t)
			}
			if len(ids) > 0 {
				now := time.Now().In(s.locationOf(ctx, id.Company))
				start = max(start, now.Hour()*60+now.Minute())
			}
			for _, x := range bestWay(open, from, start, set.Speed) {
				ids = append(ids, x.ID)
			}
		} else {
			for _, n := range in.IDs {
				if slices.ContainsFunc(l, func(x row) bool { return x.ID == n }) && !slices.Contains(ids, n) {
					ids = append(ids, n)
				}
			}
			for _, x := range l { // planned by somebody else in the meantime
				if !slices.Contains(ids, x.ID) {
					ids = append(ids, x.ID)
				}
			}
		}
		_, err = tx.Exec(ctx, "UPDATE field_visits v SET position=x.n FROM unnest($1::bigint[]) WITH ORDINALITY x(id,n) WHERE v.id=x.id", ids)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.changed("field_visits", id.Company)
	return s.visitDay(withQuery(r, "day", day.Format("2006-01-02"), "user", itoa(user)), id)
}

// withQuery is the same request with these values in the address.
func withQuery(r *http.Request, kv ...string) *http.Request {
	c := r.Clone(r.Context())
	q := c.URL.Query()
	for i := 0; i+1 < len(kv); i += 2 {
		q.Set(kv[i], kv[i+1])
	}
	c.URL.RawQuery = q.Encode()
	return c
}

// ── planning ──

type newVisit struct {
	Contacts []int64 `json:"contact_ids"`
	Contact  int64   `json:"contact_id"`
	User     int64   `json:"user_id"`
	Kind     int64   `json:"kind_id"`
	Deal     int64   `json:"deal_id"`
	Day      string  `json:"day"`
	At       string  `json:"at"`
	Minutes  int     `json:"minutes"`
	Aim      string  `json:"aim"`
	source   string
	rhythm   int64
}

// visitAdd plans visits. Customers who have a visit of this person on this day already are left out.
func (s *Server) visitAdd(ctx context.Context, tx pgx.Tx, company, by int64, in newVisit) (ids []int64, err error) {
	if in.Contact != 0 {
		in.Contacts = append(in.Contacts, in.Contact)
	}
	if len(in.Contacts) == 0 {
		return nil, badField("contact_id", "Choose a customer.")
	} else if len(in.Contacts) > dayStops {
		return nil, badField("contact_ids", fmt.Sprintf("At most %d visits at once.", dayStops))
	}
	day, err := time.Parse("2006-01-02", in.Day)
	if err != nil {
		return nil, badField("day", "Choose a day.")
	}
	now := time.Now().In(s.locationOf(ctx, company))
	if today := now.Format("2006-01-02"); in.Day < today || day.After(now.AddDate(2, 0, 0)) {
		return nil, badField("day", "Choose today or a later day.")
	}
	if _, ok := minutesOf(in.At); in.At != "" && !ok {
		return nil, badField("at", "Write the time like 14:30.")
	}
	var there bool
	if err = tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM users WHERE id=$1 AND status='active')", in.User).Scan(&there); err != nil {
		return nil, err
	} else if !there {
		return nil, badField("user_id", "Choose who goes there.")
	}
	if in.Kind != 0 {
		var m int
		if tx.QueryRow(ctx, "SELECT minutes FROM visit_kinds WHERE id=$1 AND active", in.Kind).Scan(&m) != nil {
			return nil, badField("kind_id", "This kind of visit does not exist anymore.")
		}
		if in.Minutes == 0 {
			in.Minutes = m
		}
	}
	if in.Minutes = first0(in.Minutes, 30); in.Minutes < 1 || in.Minutes > 1440 {
		return nil, badField("minutes", "Enter a number from 1 to 1440.")
	}
	var full int
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM field_visits WHERE user_id=$1 AND day=$2 AND status<>'cancelled'", in.User, day).Scan(&full); err != nil {
		return nil, err
	} else if full+len(in.Contacts) > dayStops {
		return nil, badField("day", fmt.Sprintf("This day would have more than %d visits.", dayStops))
	}
	rows, err := tx.Query(ctx, `INSERT INTO field_visits(company_id,contact_id,user_id,kind_id,deal_id,day,at,minutes,aim,source,rhythm_id,created_by,position)
		SELECT $1,k.id,$3,nullif($4,0),(SELECT d.id FROM deals d WHERE d.id=$5 AND d.contact_id=k.id),$6,nullif($7,'')::time,$8,$9,$10,nullif($11,0),nullif($12,0),1000+x.n::int FROM unnest($2::bigint[]) WITH ORDINALITY x(id,n) JOIN contacts k ON k.id=x.id
		WHERE k.company_id=$1 AND NOT EXISTS (SELECT 1 FROM field_visits v WHERE v.contact_id=k.id AND v.user_id=$3 AND v.day=$6 AND v.status IN ('planned','there')) ORDER BY x.n RETURNING id`,
		company, in.Contacts, in.User, in.Kind, in.Deal, day, in.At, in.Minutes, cutRunes(line(in.Aim), 300), first(in.source, "hand"), in.rhythm, by)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

func (s *Server) visitPlan(r *http.Request, id *Ident) (any, error) {
	var in newVisit
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if in.User == 0 {
		in.User = id.User
	}
	if in.User != id.User && !id.Can(roadEdit) {
		return nil, badField("user_id", "You can plan visits only for yourself.")
	}
	var ids []int64
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) { ids, err = s.visitAdd(r.Context(), tx, id.Company, id.User, in); return })
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, badField("contact_id", "There is a visit on this day already.")
	}
	s.audit(r, id, "planned", "field_visits", ids[0], M{"count": len(ids), "day": in.Day})
	if in.User != id.User {
		s.Hub.ToUser(in.User, "notice", M{"text": many(len(ids), "A new visit", "new visits") + " for you on " + in.Day, "path": "/my-route?day=" + in.Day, "about": "tasks"})
	}
	s.changed("field_visits", id.Company)
	return M{"ids": ids}, nil
}

// visitIdeas names customers worth a visit on that day: near the other stops, and those who were not visited for the longest time.
func (s *Server) visitIdeas(r *http.Request, id *Ident) (any, error) {
	ctx, q := r.Context(), r.URL.Query()
	day, user, err := s.dayOf(r, id, q.Get("day"), atoi(q.Get("user")))
	if err != nil {
		return nil, err
	}
	var out json.RawMessage
	return M{"rows": &out}, s.tenant(r, id, func(tx pgx.Tx) (err error) {
		out, err = db.List(ctx, tx, `WITH stops AS (SELECT k.id,k.lat,k.lng,k.name FROM field_visits v JOIN contacts k ON k.id=v.contact_id WHERE v.user_id=$1 AND v.day=$2 AND v.status<>'cancelled')
			SELECT x.id,x.name,x.city,x.address,x.area,x.last,round(x.km::numeric,1)::float8 AS km,x.near FROM (SELECT k.id,k.name,k.city,k.address,(SELECT a.name FROM areas a WHERE a.id=k.area_id) AS area,(SELECT max(v.day) FROM field_visits v WHERE v.contact_id=k.id AND v.status='done') AS last,n.km,n.name AS near
				FROM contacts k LEFT JOIN LATERAL (SELECT s.name,km_between(s.lat,s.lng,k.lat,k.lng)*1.3 AS km FROM stops s WHERE s.lat IS NOT NULL AND k.lat IS NOT NULL ORDER BY 2 LIMIT 1) n ON true
				WHERE (k.owner_id=$1 OR k.area_id IN (SELECT a.id FROM areas a WHERE a.user_id=$1)) AND NOT EXISTS (SELECT 1 FROM field_visits v WHERE v.contact_id=k.id AND v.status IN ('planned','there') AND v.day>=current_date-1)
					AND NOT EXISTS (SELECT 1 FROM field_visits v WHERE v.contact_id=k.id AND v.status='done' AND v.day>$2::date-7)) x
			ORDER BY (x.km IS NOT NULL AND x.km<=5) DESC,x.last NULLS FIRST,x.km NULLS LAST,x.id LIMIT 12`, user, day)
		return
	})
}

// ── one visit ──

type fieldVisit struct {
	ID, Company, Contact int64
	User                 *int64
	Kind, Deal           *int64
	Day                  time.Time
	Status               string
	Steps                []visitStep
	Answers              M
	In, Out              *time.Time
	Lat, Lng             *float64 // of the customer
	Name                 string
	Quote, Bill, Rhythm  *int64
	Minutes              int
	Aim                  string
}

func (s *Server) visitBy(r *http.Request, id *Ident, tx pgx.Tx, n int64, change bool) (*fieldVisit, error) {
	var v fieldVisit
	err := tx.QueryRow(r.Context(), `SELECT v.id,v.company_id,v.contact_id,v.user_id,v.kind_id,v.deal_id,v.day,v.status,coalesce(v.steps,g.steps,'[]'),v.answers,v.in_at,v.out_at,k.lat,k.lng,k.name,v.quote_id,v.bill_id,v.rhythm_id,v.minutes,v.aim
		FROM field_visits v JOIN contacts k ON k.id=v.contact_id LEFT JOIN visit_kinds g ON g.id=v.kind_id WHERE v.id=$1`+map[bool]string{true: " FOR UPDATE OF v"}[change], n).
		Scan(&v.ID, &v.Company, &v.Contact, &v.User, &v.Kind, &v.Deal, &v.Day, &v.Status, &v.Steps, &v.Answers, &v.In, &v.Out, &v.Lat, &v.Lng, &v.Name, &v.Quote, &v.Bill, &v.Rhythm, &v.Minutes, &v.Aim)
	if db.NotFound(err) {
		return nil, notFound()
	}
	if err == nil && change && deref(v.User) != id.User && !id.Can(roadEdit) {
		return nil, forbidden()
	}
	return &v, err
}

func (s *Server) visitSee(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	set, err := s.roadSetup(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	out := M{"need_place": set.NeedPlace, "order_as": set.OrderAs, "currency": s.currencyOf(ctx, id.Company), "today": time.Now().In(s.locationOf(ctx, id.Company)).Format("2006-01-02")}
	return out, s.tenant(r, id, func(tx pgx.Tx) error {
		v, err := s.visitBy(r, id, tx, n, false)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "SELECT "+visitCols+",v.notes,v.in_lat,v.in_lng,v.next_id,(SELECT x.day::text FROM field_visits x WHERE x.id=v.next_id) AS next_day,"+who("v.user_id")+" AS person,(SELECT x.name FROM visit_rhythms x WHERE x.id=v.rhythm_id) AS rhythm,k.email,k.place_from FROM field_visits v JOIN contacts k ON k.id=v.contact_id WHERE v.id=$1", n)
		if err != nil {
			return err
		}
		if out["visit"], err = pgx.CollectOneRow(rows, pgx.RowToMap); err != nil {
			return err
		}
		out["steps"], out["answers"], out["mine"] = noNil(v.Steps), v.Answers, deref(v.User) == id.User || id.Can(roadEdit)
		if out["files"], err = db.List(ctx, tx, "SELECT "+fileCols+" FROM record_files f WHERE f.visit_id=$1 ORDER BY f.id", n); err != nil {
			return err
		}
		if out["before"], err = db.List(ctx, tx, "SELECT v.id,v.day,v.status,v.result,v.notes,"+who("v.user_id")+" AS person FROM field_visits v WHERE v.contact_id=$1 AND v.id<>$2 AND v.status IN ('done','nobody') ORDER BY v.day DESC,v.id DESC LIMIT 5", v.Contact, n); err != nil {
			return err
		}
		facts := []M{}
		for _, x := range []struct{ perm, one, more, path, sql string }{
			{"deals.view", "open deal", "open deals", "/deals?contact=", "SELECT count(*) FROM deals d JOIN stages g ON g.id=d.stage_id WHERE d.contact_id=$1 AND g.kind='open'"},
			{"deals.view", "quote waits for an answer", "quotes wait for an answer", "/quotes?contact=", "SELECT count(*) FROM quotes WHERE contact_id=$1 AND status='sent'"},
			{"bills.view", "invoice is not paid", "invoices are not paid", "/customer-invoices?contact=", "SELECT count(*) FROM bills WHERE contact_id=$1 AND kind='invoice' AND status='open'"},
			{"tickets.view", "open ticket", "open tickets", "/tickets?contact=", "SELECT count(*) FROM tickets WHERE contact_id=$1 AND status<>'resolved'"}} {
			if !id.Can(x.perm) {
				continue
			}
			var c int
			if err = tx.QueryRow(ctx, x.sql, v.Contact).Scan(&c); err != nil {
				return err
			}
			if c > 0 {
				facts = append(facts, M{"text": many(c, "1 "+x.one, x.more), "path": x.path + itoa(v.Contact)})
			}
		}
		out["facts"] = facts
		return nil
	})
}

type fix struct {
	Lat float64 `json:"lat"`
	Lng float64 `json:"lng"`
	Acc int     `json:"acc"`
}

func (f fix) ok() bool {
	return (f.Lat != 0 || f.Lng != 0) && math.Abs(f.Lat) <= 90 && math.Abs(f.Lng) <= 180
}

// visitIn is arriving at the customer.
func (s *Server) visitIn(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in fix
	if err = body(r, &in); err != nil {
		return nil, err
	}
	set, err := s.roadSetup(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	if !in.ok() && set.NeedPlace {
		return nil, &Err{422, "no_place", "Your company wants to know where you arrive. Allow this page to see your position, and try again.", ""}
	}
	today := time.Now().In(s.locationOf(ctx, id.Company)).Format("2006-01-02")
	var v *fieldVisit
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		if v, err = s.visitBy(r, id, tx, n, true); err != nil {
			return err
		}
		switch {
		case v.Status == "there":
			return conflict("You have arrived here already.")
		case v.Status != "planned" && v.Status != "missed":
			return conflict("This visit is over.")
		case v.Day.Format("2006-01-02") > today:
			return conflict("This visit is planned for a later day. Move it to today first.")
		}
		var other string
		if tx.QueryRow(ctx, "SELECT k.name FROM field_visits x JOIN contacts k ON k.id=x.contact_id WHERE x.user_id=$1 AND x.status='there' AND x.id<>$2 LIMIT 1", deref(v.User), n).Scan(&other) == nil {
			return conflict("Finish the visit at " + other + " first.")
		}
		var away *int
		if p := placeOf(v.Lat, v.Lng); in.ok() && p != nil {
			m := int(p.kmTo(place{in.Lat, in.Lng}) * 1000)
			if away = &m; m > set.Far+min(in.Acc, 500) && set.BlockFar {
				return &Err{422, "far", fmt.Sprintf("You are %s away from this customer. Your company lets you arrive only at the place.", metres(m)), ""}
			}
		} else if in.ok() && in.Acc <= goodFix { // the first visit teaches us where the customer is
			if _, err = tx.Exec(ctx, "UPDATE contacts SET lat=$2,lng=$3,place_from='visit' WHERE id=$1", v.Contact, in.Lat, in.Lng); err != nil {
				return err
			}
		}
		var lat, lng *float64
		var acc *int
		if in.ok() {
			lat, lng, acc = &in.Lat, &in.Lng, &in.Acc
		}
		_, err = tx.Exec(ctx, "UPDATE field_visits SET status='there',day=$2,in_at=now(),in_lat=$3,in_lng=$4,in_acc=$5,away=$6,steps=$7,updated_at=now() WHERE id=$1", n, today, lat, lng, acc, away, v.Steps)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.visitEvent(ctx, id.Company, n, "visit.started")
	s.changed("field_visits", id.Company)
	return s.visitSee(r, id)
}

// asRow is what the panel would send.
func asRow(m M) map[string]any {
	out := map[string]any{}
	json.Unmarshal([]byte(mustJSON(m)), &out)
	return out
}

// noNil makes an empty list out of none, for the panel.
func noNil[T any](l []T) []T {
	if l == nil {
		return []T{}
	}
	return l
}

func metres(m int) string {
	if m < 1000 {
		return strconv.Itoa(m) + " metres"
	}
	return fmt.Sprintf("%.1f km", float64(m)/1000)
}

// visitAnswers keeps what the person wrote, also in between.
func visitAnswers(steps []visitStep, was, in M, done bool, photos map[string]bool) (M, error) {
	if was == nil {
		was = M{}
	}
	for _, p := range steps {
		v, ok := in[p.ID]
		if ok && v == nil {
			delete(was, p.ID)
			ok = false
		}
		wrong := badField(p.ID, "“"+p.Label+"” is not right.")
		if ok {
			switch p.Kind {
			case "check":
				if _, is := v.(bool); !is {
					return nil, wrong
				}
			case "number":
				f, is := v.(float64)
				if !is || math.Abs(f) > 1e12 {
					return nil, wrong
				}
			case "choice":
				if t, is := v.(string); !is || t != "" && !slices.Contains(p.Of, t) {
					return nil, wrong
				}
			case "text":
				t, is := v.(string)
				if !is || utf8.RuneCountInString(t) > 3000 {
					return nil, wrong
				}
				v = strings.TrimSpace(strings.ReplaceAll(t, "\x00", ""))
			case "signature":
				t, is := v.(string)
				if !is || t != "" && (!strings.HasPrefix(t, "data:image/png;base64,") || len(t) > 200_000) {
					return nil, wrong
				}
			default:
				continue
			}
			was[p.ID] = v
		}
		if x := was[p.ID]; done && p.Need && (p.Kind == "photo" && !photos[p.ID] || p.Kind != "photo" && (x == nil || x == "" || x == false)) {
			return nil, &Err{422, "missing", "Still to do: " + p.Label, p.ID}
		}
	}
	return was, nil
}

func (s *Server) visitSave(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Answers M       `json:"answers"`
		Notes   *string `json:"notes"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	return M{"ok": true}, s.tenant(r, id, func(tx pgx.Tx) error {
		v, err := s.visitBy(r, id, tx, n, true)
		if err != nil {
			return err
		}
		if v.Status == "planned" || v.Status == "cancelled" {
			return conflict("Arrive at the customer first.")
		}
		a, err := visitAnswers(v.Steps, v.Answers, in.Answers, false, nil)
		if err != nil {
			return err
		}
		if in.Notes != nil {
			*in.Notes = cutRunes(strings.ReplaceAll(*in.Notes, "\x00", ""), 5000)
		}
		_, err = tx.Exec(r.Context(), "UPDATE field_visits SET answers=$2,notes=coalesce($3,notes),updated_at=now() WHERE id=$1", n, a, in.Notes)
		return err
	})
}

// visitOut ends a visit: done, or nobody was there.
func (s *Server) visitOut(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		fix
		Nobody  bool   `json:"nobody"`
		Result  string `json:"result"`
		Notes   string `json:"notes"`
		Answers M      `json:"answers"`
		Next    string `json:"next_day"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if !slices.Contains([]string{"", "good", "later", "no"}, in.Result) {
		return nil, badField("result", "Choose from the list.")
	}
	if !in.Nobody && in.Result == "" {
		return nil, badField("result", "Say how it went.")
	}
	set, err := s.roadSetup(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	today := time.Now().In(s.locationOf(ctx, id.Company))
	var next int64
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		v, err := s.visitBy(r, id, tx, n, true)
		if err != nil {
			return err
		}
		if v.Status != "there" {
			return conflict("Arrive at the customer first.")
		}
		rows, err := tx.Query(ctx, "SELECT note FROM record_files WHERE visit_id=$1", n)
		if err != nil {
			return err
		}
		notes, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		photos := map[string]bool{}
		for _, p := range v.Steps {
			photos[p.ID] = slices.Contains(notes, p.Label)
		}
		a, err := visitAnswers(v.Steps, v.Answers, in.Answers, !in.Nobody, photos)
		if err != nil {
			return err
		}
		state := map[bool]string{true: "nobody", false: "done"}[in.Nobody]
		if in.Nobody {
			in.Result = ""
		}
		var lat, lng *float64
		if in.ok() {
			lat, lng = &in.Lat, &in.Lng
		}
		if _, err = tx.Exec(ctx, "UPDATE field_visits SET status=$2,result=$3,notes=$4,answers=$5,out_at=now(),out_lat=$6,out_lng=$7,updated_at=now() WHERE id=$1", n, state, in.Result, cutRunes(strings.ReplaceAll(strings.TrimSpace(in.Notes), "\x00", ""), 5000), a, lat, lng); err != nil {
			return err
		}
		day := in.Next
		if day == "" && in.Nobody && set.AgainDays > 0 {
			day = today.AddDate(0, 0, set.AgainDays).Format("2006-01-02")
		}
		if day == "" {
			return nil
		}
		ids, err := s.visitAdd(ctx, tx, id.Company, id.User, newVisit{Contact: v.Contact, User: deref(v.User), Kind: deref(v.Kind), Deal: deref(v.Deal), Minutes: v.Minutes, Day: day, Aim: v.Aim, source: "again", rhythm: deref(v.Rhythm)})
		if err != nil {
			if e, is := err.(*Err); is && e.Field == "day" {
				e.Field = "next_day"
			}
			return err
		}
		if len(ids) > 0 {
			next = ids[0]
			_, err = tx.Exec(ctx, "UPDATE field_visits SET next_id=$2 WHERE id=$1", n, next)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	s.visitEvent(ctx, id.Company, n, map[bool]string{true: "visit.nobody", false: "visit.done"}[in.Nobody])
	s.changed("field_visits", id.Company)
	s.changed("contacts", id.Company)
	return M{"ok": true, "next_id": null(next)}, nil
}

// visitMove plans a visit anew: another day, time or person, or not at all.
func (s *Server) visitMove(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Day     *string `json:"day"`
		At      *string `json:"at"`
		User    *int64  `json:"user_id"`
		Minutes *int    `json:"minutes"`
		Aim     *string `json:"aim"`
		Kind    *int64  `json:"kind_id"`
		Cancel  bool    `json:"cancel"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	today := time.Now().In(s.locationOf(ctx, id.Company)).Format("2006-01-02")
	var told int64
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		v, err := s.visitBy(r, id, tx, n, true)
		if err != nil {
			return err
		}
		if v.Status != "planned" && v.Status != "missed" {
			return conflict("Only a visit that is still planned can change.")
		}
		if in.Cancel {
			_, err = tx.Exec(ctx, "UPDATE field_visits SET status='cancelled',updated_at=now() WHERE id=$1", n)
			return err
		}
		day := v.Day.Format("2006-01-02")
		if in.Day != nil {
			if _, e := time.Parse("2006-01-02", *in.Day); e != nil || *in.Day < today {
				return badField("day", "Choose today or a later day.")
			}
			day = *in.Day
		}
		if in.At != nil && *in.At != "" {
			if _, ok := minutesOf(*in.At); !ok {
				return badField("at", "Write the time like 14:30.")
			}
		}
		if in.Minutes != nil && (*in.Minutes < 1 || *in.Minutes > 1440) {
			return badField("minutes", "Enter a number from 1 to 1440.")
		}
		if in.User != nil && *in.User != deref(v.User) {
			if !id.Can(roadEdit) {
				return badField("user_id", "You cannot give visits to others.")
			}
			var ok bool
			if err = tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM users WHERE id=$1 AND status='active')", *in.User).Scan(&ok); err != nil {
				return err
			} else if !ok {
				return badField("user_id", "Choose who goes there.")
			}
			told = *in.User
		}
		if in.Kind != nil && *in.Kind != 0 {
			var ok bool
			if err = tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM visit_kinds WHERE id=$1)", *in.Kind).Scan(&ok); err != nil {
				return err
			} else if !ok {
				return badField("kind_id", "This kind of visit does not exist anymore.")
			}
		}
		if in.Aim != nil {
			*in.Aim = cutRunes(line(*in.Aim), 300)
		}
		_, err = tx.Exec(ctx, `UPDATE field_visits SET status='planned',told_at=CASE WHEN day=$2::date AND ($3::text IS NULL OR at IS NOT DISTINCT FROM nullif($3,'')::time) THEN told_at END,position=CASE WHEN day=$2::date THEN position ELSE 1000 END,day=$2::date,at=CASE WHEN $3::text IS NULL THEN at ELSE nullif($3,'')::time END,
			user_id=coalesce($4,user_id),minutes=coalesce($5,minutes),aim=coalesce($6,aim),kind_id=CASE WHEN $7::bigint IS NULL THEN kind_id ELSE nullif($7,0) END,updated_at=now() WHERE id=$1`, n, day, in.At, in.User, in.Minutes, in.Aim, in.Kind)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, map[bool]string{true: "cancelled", false: "changed"}[in.Cancel], "field_visits", n, in)
	if told != 0 && told != id.User {
		s.Hub.ToUser(told, "notice", M{"text": "A visit was given to you", "path": "/visits/" + itoa(n), "about": "tasks"})
	}
	s.changed("field_visits", id.Company)
	return M{"ok": true}, nil
}

// visitFile keeps photos of a visit as files of the customer.
func (s *Server) visitFile(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var v *fieldVisit
	if err = s.tenant(r, id, func(tx pgx.Tx) (err error) { v, err = s.visitBy(r, id, tx, n, true); return }); err != nil {
		return nil, err
	}
	if v.Status == "planned" || v.Status == "cancelled" {
		return nil, conflict("Arrive at the customer first.")
	}
	label := ""
	if p := slices.IndexFunc(v.Steps, func(p visitStep) bool { return p.ID == r.URL.Query().Get("step") }); p >= 0 {
		label = v.Steps[p].Label
	}
	out, err := s.fileAdd(r, id, "contacts", v.Contact, "visit")
	if err != nil {
		return nil, err
	}
	return out, s.tenant(r, id, func(tx pgx.Tx) error {
		_, err := tx.Exec(r.Context(), "UPDATE record_files SET visit_id=$2,note=CASE WHEN note='' THEN $3 ELSE note END WHERE id=ANY($1)", out.(M)["ids"], n, label)
		return err
	})
}

// visitSale makes a quote or an invoice out of what the customer orders on the spot, with the prices of this customer.
func (s *Server) visitSale(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Lines []struct {
			Product int64   `json:"product_id"`
			Qty     float64 `json:"qty"`
		} `json:"lines"`
		As string `json:"as"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if len(in.Lines) == 0 || len(in.Lines) > 100 {
		return nil, badField("lines", "Choose between 1 and 100 products.")
	}
	set, err := s.roadSetup(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	as := first(in.As, set.OrderAs)
	if as != "quote" && as != "invoice" {
		return nil, badField("as", "Choose from the list.")
	}
	if !id.Can(map[string]string{"quote": "deals.edit", "invoice": "bills.edit"}[as]) {
		return nil, forbidden()
	}
	cur := s.currencyOf(ctx, id.Company)
	var v *fieldVisit
	items, asked := []quoteItem{}, []priced{}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		if v, err = s.visitBy(r, id, tx, n, true); err != nil {
			return err
		}
		if v.Status != "there" && v.Status != "done" {
			return conflict("Arrive at the customer first.")
		}
		for _, l := range in.Lines {
			if l.Qty <= 0 || l.Qty > 1e6 {
				return badField("lines", "Enter how many.")
			}
			asked = append(asked, priced{Product: l.Product, Qty: l.Qty})
		}
		if _, err := pricesFor(ctx, tx, id.Company, v.Contact, 0, cur, asked); err != nil {
			return err
		}
		for i, p := range asked {
			x := quoteItem{ID: fmt.Sprintf("v%d", i+1), Product: p.Product, Qty: in.Lines[i].Qty, Price: p.Price}
			if p.Product == 0 || tx.QueryRow(ctx, "SELECT name,coalesce(unit,'') FROM products WHERE id=$1", p.Product).Scan(&x.Name, &x.Unit) != nil {
				return badField("lines", "One of these products does not exist anymore.")
			}
			items = append(items, x)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	res := map[string]string{"quote": "quotes", "invoice": "bills"}[as]
	m := M{"title": "Visit on " + v.Day.Format("2 January 2006"), "contact_id": v.Contact, "items": items, "currency": cur}
	if v.Deal != nil {
		m["deal_id"] = *v.Deal
	}
	made, err := s.saveRow(r, id, s.resOf(ctx, id, res), 0, asRow(m))
	if err != nil {
		return nil, err
	}
	var new struct{ ID int64 }
	json.Unmarshal([]byte(mustJSON(made)), &new)
	row := new.ID
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "UPDATE field_visits SET "+map[string]string{"quote": "quote_id", "invoice": "bill_id"}[as]+"=$2,updated_at=now() WHERE id=$1", n, row)
		return err
	}); err != nil {
		return nil, err
	}
	s.changed("field_visits", id.Company)
	return M{"id": row, "as": as, "path": map[string]string{"quote": "/quotes/", "invoice": "/customer-invoices/"}[as] + itoa(row)}, nil
}

// ── the place of a customer ──

func (s *Server) contactPlace(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	if r.Method == "PUT" {
		if !id.Can("contacts.edit") {
			return nil, forbidden()
		}
		var in struct {
			Text *string `json:"text"`
			Area *int64  `json:"area_id"`
			Auto bool    `json:"auto"`
		}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		err = s.tenant(r, id, func(tx pgx.Tx) error {
			if in.Text != nil {
				p := placeIn(*in.Text)
				if p == nil && strings.TrimSpace(*in.Text) != "" {
					return badField("text", "Write two numbers like 31.5204, 74.3587, or paste the address of a map.")
				}
				var lat, lng *float64
				if p != nil {
					lat, lng = &p.Lat, &p.Lng
				}
				if tag, err := tx.Exec(ctx, "UPDATE contacts SET lat=$2,lng=$3,place_from=CASE WHEN $2::float8 IS NULL THEN '' ELSE 'hand' END WHERE id=$1", n, lat, lng); err != nil {
					return err
				} else if tag.RowsAffected() == 0 {
					return notFound()
				}
			}
			if in.Auto || in.Area != nil {
				if in.Area != nil {
					var ok bool
					if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM areas WHERE id=$1)", *in.Area).Scan(&ok); err != nil {
						return err
					} else if !ok {
						return badField("area_id", "This area does not exist anymore.")
					}
				}
				if _, err := tx.Exec(ctx, "UPDATE contacts SET area_by_hand=$2,area_id=$3 WHERE id=$1", n, !in.Auto, in.Area); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		s.audit(r, id, "changed the place of", "contacts", n, in)
		s.changed("contacts", id.Company)
	}
	out := M{"today": time.Now().In(s.locationOf(ctx, id.Company)).Format("2006-01-02")}
	return out, s.tenant(r, id, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT k.id,k.name,k.address,k.city,k.lat,k.lng,k.place_from,k.area_id,k.area_by_hand,(SELECT a.name FROM areas a WHERE a.id=k.area_id) AS area,EXISTS (SELECT 1 FROM areas) AS areas FROM contacts k WHERE k.id=$1`, n)
		if err != nil {
			return err
		}
		if out["place"], err = pgx.CollectOneRow(rows, pgx.RowToMap); err != nil {
			return notFound()
		}
		out["next"], err = db.List(ctx, tx, "SELECT v.id,v.day,to_char(v.at,'HH24:MI') AS at,v.status,"+who("v.user_id")+" AS person FROM field_visits v WHERE v.contact_id=$1 AND v.status IN ('planned','there') ORDER BY v.day,v.id LIMIT 3", n)
		if err == nil {
			out["last"], err = db.List(ctx, tx, "SELECT v.id,v.day,v.status,v.result,v.notes,"+who("v.user_id")+" AS person FROM field_visits v WHERE v.contact_id=$1 AND v.status IN ('done','nobody') ORDER BY v.day DESC,v.id DESC LIMIT 3", n)
		}
		return err
	})
}

// placeFromChat keeps the place that a customer sent in a chat, when none is known yet.
func (s *Server) placeFromChat(ctx context.Context, conv int64, m M) {
	lat, _ := m["lat"].(float64)
	lng, _ := m["lng"].(float64)
	if (fix{Lat: lat, Lng: lng}).ok() {
		s.DB.Sys.Exec(ctx, "UPDATE contacts k SET lat=$2,lng=$3,place_from='chat' FROM conversations v WHERE v.id=$1 AND k.id=v.contact_id AND k.lat IS NULL", conv, lat, lng)
	}
}

// ── everybody on the road ──

func (s *Server) roadNow(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	day, _, err := s.dayOf(r, id, r.URL.Query().Get("day"), 0)
	if err != nil {
		return nil, err
	}
	set, err := s.roadSetup(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	out := M{"day": day.Format("2006-01-02"), "today": time.Now().In(s.locationOf(ctx, id.Company)).Format("2006-01-02"), "km_price": set.KmPrice, "currency": s.currencyOf(ctx, id.Company)}
	return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
		out["rows"], err = db.List(ctx, tx, `SELECT u.id,u.name,count(*) FILTER (WHERE v.status<>'cancelled') AS planned,count(*) FILTER (WHERE v.status='done') AS done,count(*) FILTER (WHERE v.status='nobody') AS nobody,count(*) FILTER (WHERE v.status='missed') AS missed,
			count(*) FILTER (WHERE v.away>$2) AS away,min(v.in_at) AS first_at,max(coalesce(v.out_at,v.in_at)) AS last_at,(array_agg(k.name) FILTER (WHERE v.status='there'))[1] AS now_at,(array_agg(v.in_at) FILTER (WHERE v.status='there'))[1] AS now_since,
			(SELECT x.km::float8 FROM visit_days x WHERE x.user_id=u.id AND x.day=$1) AS km,(SELECT x.note FROM visit_days x WHERE x.user_id=u.id AND x.day=$1) AS note,
			coalesce(json_agg(json_build_object('id',v.id,'name',k.name,'status',v.status,'at',to_char(v.at,'HH24:MI'),'result',v.result,'lat',k.lat,'lng',k.lng) ORDER BY v.position,v.at NULLS LAST,v.id) FILTER (WHERE v.status<>'cancelled'),'[]') AS stops
			FROM field_visits v JOIN users u ON u.id=v.user_id JOIN contacts k ON k.id=v.contact_id WHERE v.day=$1 GROUP BY u.id ORDER BY u.name`, day, set.Far)
		return
	})
}

// ── by itself ──

func (s *Server) visitEvent(ctx context.Context, company, n int64, event string) {
	var m M
	if s.DB.Sys.QueryRow(ctx, `SELECT jsonb_build_object('id',v.id,'visit_id',v.id,'contact_id',v.contact_id,'name',k.name,'phone',k.phone,'email',k.email,'city',k.city,'area',coalesce((SELECT a.name FROM areas a WHERE a.id=k.area_id),''),'day',v.day,'kind',coalesce(g.name,''),
		'user_id',v.user_id,'user',coalesce(u.name,''),'status',v.status,'result',v.result,'notes',v.notes,'deal_id',v.deal_id,'quote_id',v.quote_id,'bill_id',v.bill_id,
		'answers',coalesce((SELECT jsonb_object_agg(p->>'label',v.answers->(p->>'id')) FROM jsonb_array_elements(coalesce(v.steps,'[]')) p WHERE p->>'kind'<>'signature' AND v.answers ? (p->>'id')),'{}'))
		FROM field_visits v JOIN contacts k ON k.id=v.contact_id LEFT JOIN visit_kinds g ON g.id=v.kind_id LEFT JOIN users u ON u.id=v.user_id WHERE v.id=$1`, n).Scan(&m) == nil {
		s.Emit(company, event, m)
	}
}

// visitTick closes days that are over, plans the regular visits and tells customers who comes tomorrow.
func (s *Server) visitTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, `UPDATE field_visits v SET status=CASE WHEN v.status='there' THEN 'done' ELSE 'missed' END,out_at=CASE WHEN v.status='there' THEN v.in_at+make_interval(mins=>v.minutes) END,notes=CASE WHEN v.status='there' AND v.notes='' THEN 'Not finished by hand' ELSE v.notes END,updated_at=now()
		FROM companies c WHERE c.id=v.company_id AND v.status IN ('planned','there') AND v.day<(now() AT TIME ZONE c.timezone)::date RETURNING v.company_id,v.id,v.status,v.contact_id,coalesce(v.user_id,0),coalesce(v.kind_id,0),coalesce(v.rhythm_id,0),coalesce(v.deal_id,0),v.minutes,v.aim`)
	if err != nil {
		slog.Error("visits", "err", err)
		return
	}
	type over struct {
		Company, ID                        int64
		Status                             string
		Contact, User, Kind, Rhythm, Deal_ int64
		Minutes                            int
		Aim                                string
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[over])
	if err != nil {
		slog.Error("visits", "err", err)
		return
	}
	for _, v := range l {
		s.visitEvent(ctx, v.Company, v.ID, "visit."+v.Status)
		s.changed("field_visits", v.Company)
		set, err := s.roadSetup(ctx, v.Company)
		if err != nil || v.Status != "missed" || set.AgainDays == 0 || v.User == 0 {
			continue
		}
		day := time.Now().In(s.locationOf(ctx, v.Company)).AddDate(0, 0, set.AgainDays).Format("2006-01-02")
		if err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
			var waits bool
			if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM field_visits WHERE contact_id=$1 AND status='planned')", v.Contact).Scan(&waits); err != nil || waits {
				return err
			}
			ids, err := s.visitAdd(ctx, tx, v.Company, 0, newVisit{Contact: v.Contact, User: v.User, Kind: v.Kind, Deal: v.Deal_, Minutes: v.Minutes, Day: day, Aim: v.Aim, source: "again", rhythm: v.Rhythm})
			if err == nil && len(ids) > 0 {
				_, err = tx.Exec(ctx, "UPDATE field_visits SET next_id=$2 WHERE id=$1", v.ID, ids[0])
			}
			return err
		}); err != nil {
			slog.Warn("visits: plan again", "visit", v.ID, "err", err)
		}
	}
	s.rhythmTick(ctx)
	s.visitTell(ctx)
}

type rhythm struct {
	ID, Company   int64
	Segment       *int64
	Areas         []int64
	Every         int
	Days          []int64
	Kind          *int64
	Who           string
	User          *int64
	PerDay, Ahead int
	Aim           string
}

func (s *Server) rhythmTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, `UPDATE visit_rhythms t SET ran_at=now() WHERE t.active AND (t.ran_at IS NULL OR t.updated_at>t.ran_at OR t.ran_at<now()-interval '1 hour') AND EXISTS (SELECT 1 FROM companies c WHERE c.id=t.company_id AND c.status<>'suspended' AND 'crm'=ANY(c.modules))
		RETURNING t.id,t.company_id,t.segment_id,t.area_ids,t.every_days,t.weekdays,t.kind_id,t.who,t.user_id,t.per_day,t.ahead,t.aim`)
	if err != nil {
		slog.Error("regular visits", "err", err)
		return
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[rhythm])
	if err != nil {
		slog.Error("regular visits", "err", err)
		return
	}
	for _, x := range l {
		n, skipped := 0, 0
		err := s.DB.Tenant(ctx, x.Company, func(tx pgx.Tx) (err error) { n, skipped, err = s.rhythmPlan(ctx, tx, x); return })
		problem := ""
		if err != nil {
			problem = inWords(err)
		} else if skipped > 0 {
			problem = many(skipped, "1 customer has nobody who could go there.", "customers have nobody who could go there.")
		}
		s.DB.Sys.Exec(ctx, "UPDATE visit_rhythms SET problem=$2 WHERE id=$1 AND problem<>$2", x.ID, problem)
		if n > 0 {
			s.changed("field_visits", x.Company)
		}
	}
}

// rhythmPlan plans the next visit of every customer who has none yet, on a day when the person works and has room.
func (s *Server) rhythmPlan(ctx context.Context, tx pgx.Tx, x rhythm) (made, skipped int, err error) {
	where, args := "true", []any{}
	if x.Segment != nil {
		g, err := readSegment(ctx, tx, *x.Segment)
		if err != nil {
			return 0, 0, err
		}
		if where, args, err = segmentWhere(g.Match, g.Rules, 5); err != nil {
			return 0, 0, err
		}
	}
	now := time.Now().In(s.locationOf(ctx, x.Company))
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	rows, err := tx.Query(ctx, `SELECT k.id,coalesce(CASE $4 WHEN 'owner' THEN coalesce(k.owner_id,a.user_id) WHEN 'area' THEN a.user_id END,0),(SELECT max(v.day) FROM field_visits v WHERE v.contact_id=k.id AND v.status IN ('done','nobody','missed'))
		FROM contacts k LEFT JOIN areas a ON a.id=k.area_id WHERE k.company_id=$1 AND (cardinality($2::bigint[])=0 OR k.area_id=ANY($2)) AND `+where+`
		AND NOT EXISTS (SELECT 1 FROM field_visits v WHERE v.contact_id=k.id AND (v.status IN ('planned','there') OR v.rhythm_id=$3 AND v.status='cancelled' AND v.day>=current_date)) ORDER BY 3 NULLS FIRST,k.area_id,k.city,k.address,k.id LIMIT 5000`, append([]any{x.Company, x.Areas, x.ID, x.Who}, args...)...)
	if err != nil {
		return
	}
	type due struct {
		Contact, User int64
		Last          *time.Time
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[due])
	if err != nil {
		return
	}
	full, active := map[string]int{}, map[int64]bool{}
	if rows, err = tx.Query(ctx, "SELECT user_id::text||to_char(day,'YYYY-MM-DD'),count(*)::int FROM field_visits WHERE day>=$1 AND status<>'cancelled' AND user_id IS NOT NULL GROUP BY 1", today); err != nil {
		return
	}
	var key string
	var c int
	if _, err = pgx.ForEachRow(rows, []any{&key, &c}, func() error { full[key] = c; return nil }); err != nil {
		return
	}
	if rows, err = tx.Query(ctx, "SELECT id FROM users WHERE status='active'"); err != nil {
		return
	}
	var u int64
	if _, err = pgx.ForEachRow(rows, []any{&u}, func() error { active[u] = true; return nil }); err != nil {
		return
	}
	free, err := daysOff(ctx, tx, s.zone(ctx, x.Company), today, today.AddDate(0, 0, x.Ahead))
	if err != nil {
		return
	}
	for _, d := range l {
		if x.Who == "user" {
			d.User = deref(x.User)
		}
		if !active[d.User] {
			skipped++
			continue
		}
		day := today
		if d.Last != nil && d.Last.AddDate(0, 0, x.Every).After(today) {
			day = d.Last.AddDate(0, 0, x.Every)
		}
		for ; !day.After(today.AddDate(0, 0, x.Ahead)); day = day.AddDate(0, 0, 1) {
			iso := day.Format("2006-01-02")
			wd := int64(day.Weekday()+6)%7 + 1
			if k := itoa(d.User) + iso; slices.Contains(x.Days, wd) && full[k] < min(x.PerDay, dayStops) && !free[k] {
				ids, err := s.visitAdd(ctx, tx, x.Company, 0, newVisit{Contact: d.Contact, User: d.User, Kind: deref(x.Kind), Day: iso, Aim: x.Aim, source: "rhythm", rhythm: x.ID})
				if err != nil {
					return made, skipped, err
				}
				full[k] += len(ids)
				made += len(ids)
				break
			}
		}
	}
	return
}

// daysOff are the days on which people are on leave.
func daysOff(ctx context.Context, tx pgx.Tx, zone string, from, to time.Time) (map[string]bool, error) {
	rows, err := tx.Query(ctx, "SELECT l.user_id::text||to_char(g,'YYYY-MM-DD') FROM generate_series($1::date::timestamp,$2::date::timestamp,interval '1 day') g JOIN leaves l ON l.state='approved' AND l.starts_at<=(g+interval '12 hours') AT TIME ZONE $3 AND l.ends_at>(g+interval '12 hours') AT TIME ZONE $3", from, to, zone)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	var k string
	_, err = pgx.ForEachRow(rows, []any{&k}, func() error { out[k] = true; return nil })
	return out, err
}

// visitTell writes to the customers of tomorrow who comes, and when about.
func (s *Server) visitTell(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, `SELECT v.id FROM field_visits v JOIN visit_setup p ON p.company_id=v.company_id AND p.tell<>'' JOIN companies c ON c.id=v.company_id AND c.status<>'suspended'
		WHERE v.status='planned' AND v.told_at IS NULL AND v.day=(now() AT TIME ZONE c.timezone)::date+1 AND (now() AT TIME ZONE c.timezone)::time>=p.tell_at ORDER BY v.id LIMIT 500`)
	if err != nil {
		slog.Error("visits: telling", "err", err)
		return
	}
	ids, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
	etas := map[string]map[int64]string{}
	for _, n := range ids {
		var co, contact int64
		var user *int64
		var name, phone, email, person, company, aim string
		var day time.Time
		var at *string
		if s.DB.Sys.QueryRow(ctx, `UPDATE field_visits v SET told_at=now() FROM contacts k,companies c WHERE v.id=$1 AND v.told_at IS NULL AND k.id=v.contact_id AND c.id=v.company_id
			RETURNING v.company_id,v.contact_id,v.user_id,k.name,k.phone,k.email,coalesce((SELECT u.name FROM users u WHERE u.id=v.user_id),''),c.name,v.day,to_char(v.at,'HH24:MI'),v.aim`, n).Scan(&co, &contact, &user, &name, &phone, &email, &person, &company, &day, &at, &aim) != nil || user == nil {
			continue
		}
		set, err := s.roadSetup(ctx, co)
		if err != nil {
			continue
		}
		key := itoa(*user) + day.Format("2006-01-02")
		if etas[key] == nil {
			etas[key] = s.etasOf(ctx, *user, day, set)
		}
		vars := map[string]string{"name": name, "person": person, "company": company, "aim": aim, "day": day.Format("Monday, 2 January"), "time": first(deref2(at), etas[key][n], set.Starts)}
		text := flow.Fill(first(set.TellText, tellVisit), vars)
		if (set.Tell == "sms" || set.Tell == "both") && phone != "" {
			if _, err := s.sendSMS(ctx, outSMS{Company: co, Phone: phone, Text: text, Contact: contact, Source: "visit"}); err != nil {
				slog.Info("visits: SMS", "visit", n, "err", err)
			}
		}
		if (set.Tell == "email" || set.Tell == "both") && email != "" {
			if err := s.mail(ctx, outMail{Company: co, Kind: "meeting", To: email, Contact: contact, Subject: "Our visit on " + vars["day"], Text: text, Once: "visit" + itoa(n) + day.Format("0102")}); err != nil {
				slog.Info("visits: email", "visit", n, "err", err)
			}
		}
	}
}

// etasOf is about when a person arrives at each stop of a day, to the quarter of an hour.
func (s *Server) etasOf(ctx context.Context, user int64, day time.Time, set *roadSetup) map[int64]string {
	out := map[int64]string{}
	rows, err := s.DB.Sys.Query(ctx, "SELECT v.id,v.minutes,to_char(v.at,'HH24:MI'),k.lat,k.lng FROM field_visits v JOIN contacts k ON k.id=v.contact_id WHERE v.user_id=$1 AND v.day=$2 AND v.status<>'cancelled' ORDER BY v.position,v.at NULLS LAST,v.id", user, day)
	if err != nil {
		return out
	}
	start, _ := minutesOf(set.Starts)
	now := float64(start)
	var last *place
	var n int64
	var mins int
	var at *string
	var lat, lng *float64
	pgx.ForEachRow(rows, []any{&n, &mins, &at, &lat, &lng}, func() error {
		if p := placeOf(lat, lng); p != nil {
			if last != nil {
				now += last.kmTo(*p) * streets * 60 / float64(set.Speed)
			}
			last = p
		}
		if t, ok := minutesOf(deref2(at)); ok {
			now = math.Max(now, float64(t))
		}
		out[n] = clock(int(now/15) * 15)
		now += float64(mins)
		return nil
	})
	return out
}

// visitStepRun is the step "Plan a visit" of automations.
func (s *Server) visitStepRun(ctx context.Context, company, contact int64, a action, text string) error {
	if contact == 0 {
		return errNoContact
	}
	var ids []int64
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		var owner, boss, waits int64
		if err := tx.QueryRow(ctx, "SELECT coalesce(k.owner_id,0),coalesce(a.user_id,0),(SELECT count(*) FROM field_visits v WHERE v.contact_id=k.id AND v.status IN ('planned','there')) FROM contacts k LEFT JOIN areas a ON a.id=k.area_id WHERE k.id=$1 AND k.company_id=$2", contact, company).Scan(&owner, &boss, &waits); err != nil {
			return err
		}
		if waits > 0 { // one is coming anyway
			return nil
		}
		user := a.User
		if user == 0 {
			if user = owner; user == 0 {
				user = boss
			}
		}
		if user == 0 {
			return errors.New("nobody looks after this customer, so nobody can visit")
		}
		day := time.Now().In(s.locationOf(ctx, company)).AddDate(0, 0, a.Days)
		for i := 0; i < 2 && a.Days > 0 && (day.Weekday() == time.Saturday || day.Weekday() == time.Sunday); i++ {
			day = day.AddDate(0, 0, 1)
		}
		var err error
		ids, err = s.visitAdd(ctx, tx, company, 0, newVisit{Contact: contact, User: user, Kind: a.Kind, Day: day.Format("2006-01-02"), Aim: text, source: "automation"})
		return err
	})
	if err == nil && len(ids) > 0 {
		s.changed("field_visits", company)
	}
	return err
}

// ── routes ──

func (s *Server) visitRoutes() {
	h := s.handle
	crm := func(fn handler) handler {
		return func(r *http.Request, id *Ident) (any, error) {
			if !id.moduleOn("crm") {
				return nil, forbidden()
			}
			return fn(r, id)
		}
	}
	h("GET /api/visit-setup", roadSee, crm(func(r *http.Request, id *Ident) (any, error) {
		u, err := s.roadSetup(r.Context(), id.Company)
		return M{"setup": u, "text": tellVisit, "currency": s.currencyOf(r.Context(), id.Company), "sms": id.moduleOn("outreach"), "edit": id.Can(roadEdit)}, err
	}))
	h("PUT /api/visit-setup", roadEdit, crm(func(r *http.Request, id *Ident) (any, error) {
		u, err := s.roadSetup(r.Context(), id.Company)
		if err != nil {
			return nil, err
		}
		if err = body(r, u); err != nil {
			return nil, err
		}
		for _, x := range []struct {
			f         string
			v, lo, hi int
		}{{"far_metres", u.Far, 20, 100000}, {"speed", u.Speed, 1, 200}, {"again_days", u.AgainDays, 0, 90}} {
			if x.v < x.lo || x.v > x.hi {
				return nil, badField(x.f, fmt.Sprintf("Enter a number from %d to %d.", x.lo, x.hi))
			}
		}
		for k, v := range map[string]string{"starts": u.Starts, "tell_at": u.TellAt} {
			if _, ok := minutesOf(v); !ok {
				return nil, badField(k, "Write the time like 09:00.")
			}
		}
		if u.KmPrice < 0 || u.KmPrice > 1e6 {
			return nil, badField("km_price", "Enter an amount of zero or more.")
		}
		if !slices.Contains([]string{"", "sms", "email", "both"}, u.Tell) {
			return nil, badField("tell", "Choose from the list.")
		}
		if u.OrderAs != "quote" && u.OrderAs != "invoice" {
			return nil, badField("order_as", "Choose from the list.")
		}
		if u.TellText = strings.TrimSpace(u.TellText); u.TellText == tellVisit {
			u.TellText = ""
		} else if utf8.RuneCountInString(u.TellText) > 1000 {
			return nil, badField("tell_text", "At most 1000 letters.")
		}
		if err = s.tenant(r, id, func(tx pgx.Tx) error {
			_, err := tx.Exec(r.Context(), `INSERT INTO visit_setup(company_id,need_place,far_metres,block_far,starts,speed,km_price,tell,tell_at,tell_text,again_days,order_as) VALUES($1,$2,$3,$4,$5::text::time,$6,$7,$8,$9::text::time,$10,$11,$12) ON CONFLICT (company_id) DO UPDATE SET
				need_place=excluded.need_place,far_metres=excluded.far_metres,block_far=excluded.block_far,starts=excluded.starts,speed=excluded.speed,km_price=excluded.km_price,tell=excluded.tell,tell_at=excluded.tell_at,tell_text=excluded.tell_text,again_days=excluded.again_days,order_as=excluded.order_as,updated_at=now()`,
				id.Company, u.NeedPlace, u.Far, u.BlockFar, u.Starts, u.Speed, u.KmPrice, u.Tell, u.TellAt, u.TellText, u.AgainDays, u.OrderAs)
			return err
		}); err != nil {
			return nil, err
		}
		s.audit(r, id, "changed", "visit_setup", itoa(id.Company), u)
		return u, nil
	}))
	h("GET /api/visit-day", roadSee, crm(s.visitDay))
	h("GET /api/visit-ideas", roadSee, crm(s.visitIdeas))
	h("PUT /api/visit-day", roadSee, crm(func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			Day  string   `json:"day"`
			User int64    `json:"user_id"`
			Km   *float64 `json:"km"`
			Note string   `json:"note"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		day, user, err := s.dayOf(r, id, in.Day, in.User)
		if err != nil {
			return nil, err
		}
		if in.Km != nil && (*in.Km < 0 || *in.Km > 5000) {
			return nil, badField("km", "Enter a number from 0 to 5000.")
		}
		err = s.tenant(r, id, func(tx pgx.Tx) error {
			_, err := tx.Exec(r.Context(), "INSERT INTO visit_days(company_id,user_id,day,km,note) VALUES($1,$2,$3,$4,$5) ON CONFLICT (user_id,day) DO UPDATE SET km=excluded.km,note=excluded.note", id.Company, user, day, in.Km, cutRunes(line(in.Note), 500))
			return err
		})
		s.changed("field_visits", id.Company)
		return M{"ok": true}, err
	}))
	h("POST /api/visit-day/order", roadSee, crm(s.visitOrder))
	h("GET /api/road", roadEdit, crm(s.roadNow))
	h("POST /api/visits", roadSee, crm(s.visitPlan))
	h("GET /api/visits/{id}", roadSee, crm(s.visitSee))
	h("PUT /api/visits/{id}", roadSee, crm(s.visitMove))
	h("PATCH /api/visits/{id}", roadSee, crm(s.visitSave))
	h("POST /api/visits/{id}/in", roadSee, crm(s.visitIn))
	h("POST /api/visits/{id}/out", roadSee, crm(s.visitOut))
	h("POST /api/visits/{id}/files", roadSee, crm(s.visitFile))
	h("POST /api/visits/{id}/order", roadSee, crm(s.visitSale))
	h("GET /api/contacts/{id}/place", roadSee, crm(s.contactPlace))
	h("PUT /api/contacts/{id}/place", roadSee, crm(s.contactPlace))
	s.v1("GET /v1/visits", "contacts", func(r *http.Request, k *apiKey) (any, error) {
		out, q := M{}, r.URL.Query()
		for _, d := range []string{"from", "to"} {
			if v := q.Get(d); v != "" {
				if _, err := time.Parse("2006-01-02", v); err != nil {
					return nil, badField(d, "Write the day like 2026-08-01.")
				}
			}
		}
		return out, s.DB.Tenant(r.Context(), k.Company, func(tx pgx.Tx) (err error) {
			out["visits"], err = db.List(r.Context(), tx, `SELECT v.id,v.day,to_char(v.at,'HH24:MI') AS at,v.status,v.result,v.contact_id,k.name,v.user_id,u.name AS user,g.name AS kind,v.aim,v.notes,v.in_at,v.out_at,v.away,v.quote_id,v.bill_id FROM field_visits v JOIN contacts k ON k.id=v.contact_id LEFT JOIN users u ON u.id=v.user_id LEFT JOIN visit_kinds g ON g.id=v.kind_id
				WHERE ($1::bigint=0 OR v.contact_id=$1) AND ($2::bigint=0 OR v.id<$2) AND ($3='' OR v.day>=nullif($3,'')::date) AND ($4='' OR v.day<=nullif($4,'')::date) ORDER BY v.id DESC LIMIT 200`, qInt(r, "contact_id", 0, 1<<62), qInt(r, "before", 0, 1<<62), q.Get("from"), q.Get("to"))
			return
		})
	})
	s.v1("POST /v1/visits", "contacts", func(r *http.Request, k *apiKey) (any, error) {
		var in newVisit
		if err := body(r, &in); err != nil {
			return nil, err
		}
		in.source, in.Contacts = "api", nil
		var ids []int64
		err := s.DB.Tenant(r.Context(), k.Company, func(tx pgx.Tx) (err error) {
			if in.User == 0 {
				tx.QueryRow(r.Context(), "SELECT coalesce(k.owner_id,a.user_id,0) FROM contacts k LEFT JOIN areas a ON a.id=k.area_id WHERE k.id=$1", in.Contact).Scan(&in.User)
			}
			ids, err = s.visitAdd(r.Context(), tx, k.Company, 0, in)
			return
		})
		if err != nil {
			return nil, err
		}
		if len(ids) == 0 {
			return nil, badField("contact_id", "There is no such contact, or a visit on this day already.")
		}
		s.changed("field_visits", k.Company)
		return M{"id": ids[0]}, nil
	})
}

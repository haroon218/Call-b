package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Cond is one more comparison of an If step.
type Cond struct {
	Var   string `json:"var"`
	Op    string `json:"op"`
	Value string `json:"value"`
}

// Load says how busy a queue is.
type Load struct {
	Free, In, Waiting int // agents who are free, agents who are signed in, callers who wait
	Seconds           int // how long a new caller will wait, as far as one can tell
}

// Callback is the promise to call somebody.
type Callback struct {
	Queue    int64
	Number   string
	Schedule int64 // not before these hours open
	Minutes  int   // not before this many minutes
	Note     string
}

// secretMark names the values that must not be seen by anybody or stored after the call.
const secretMark = "_secret"

func hide(vars map[string]string, name string) {
	if l := strings.Split(vars[secretMark], ","); !slices.Contains(l, name) {
		vars[secretMark] = strings.Trim(vars[secretMark]+","+name, ",")
	}
}

// Shown are the values that people may see and that are kept: no secrets, and nothing that only the flow uses.
func Shown(vars map[string]string) map[string]string {
	out := make(map[string]string, len(vars))
	no := strings.Split(vars[secretMark], ",")
	for k, v := range vars {
		if !strings.HasPrefix(k, "_") && !slices.Contains(no, k) {
			out[k] = v
		}
	}
	return out
}

func masked(note string, vars map[string]string) string {
	if vars[secretMark] == "" {
		return note
	}
	for _, k := range strings.Split(vars[secretMark], ",") {
		if v := vars[k]; v != "" {
			note = strings.ReplaceAll(note, v, "••••")
		}
	}
	return note
}

var fillRe = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_.]+)\s*(?:\|\s*(?:or\s+([^{}|]*[^{}|\s])|([a-z]+))\s*)?\}\}`)

// Forms are the ways to say a value: {{order | digits}}.
var Forms = []string{"digits", "money", "date", "time", "first", "upper"}

// Fill replaces {{name}} with values, and {{name | digits}} with the value in that form.
func Fill(s string, vars map[string]string) string {
	return fillRe.ReplaceAllStringFunc(s, func(m string) string {
		p := fillRe.FindStringSubmatch(m)
		if v := vars[p[1]]; p[2] != "" && strings.TrimSpace(v) == "" { // {{first_name | or friend}}
			return p[2]
		}
		return form(vars[p[1]], p[3])
	})
}

func form(v, how string) string {
	switch how {
	case "digits": // said one by one
		return strings.Join(strings.Split(strings.ReplaceAll(v, " ", ""), ""), " ")
	case "money":
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return strings.TrimSuffix(strconv.FormatFloat(f, 'f', 2, 64), ".00")
		}
	case "date", "time":
		for _, l := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02", "15:04"} {
			if t, err := time.Parse(l, v); err == nil {
				return t.Format(map[string]string{"date": "Monday, 2 January", "time": "3:04 PM"}[how])
			}
		}
	case "first":
		v, _, _ = strings.Cut(strings.TrimSpace(v), " ")
	case "upper":
		return strings.ToUpper(v)
	}
	return v
}

// Clock gives a flow the time of the company, for example to compare.
func Clock(t time.Time, vars map[string]string) {
	vars["time"], vars["date"], vars["weekday"], vars["hour"] = t.Format("15:04"), t.Format("2006-01-02"), t.Format("Monday"), strconv.Itoa(t.Hour())
}

func (d Data) holds(vars map[string]string) (bool, string) {
	note := d.Var + " = " + vars[d.Var]
	ok := Compare(vars[d.Var], d.Op, Fill(d.Value, vars))
	for _, c := range d.More {
		if c.Var == "" {
			continue
		}
		x := Compare(vars[c.Var], c.Op, Fill(c.Value, vars))
		note += ", " + c.Var + " = " + vars[c.Var]
		if d.Any {
			ok = ok || x
		} else {
			ok = ok && x
		}
	}
	return ok, note
}

var notDigit = regexp.MustCompile(`[^0-9]`)

// work changes a value: what the "Set value" step can do besides storing.
func (d Data) work(vars map[string]string) string {
	v, was := Fill(d.Value, vars), vars[d.Var]
	switch d.Op {
	case "add", "subtract", "multiply":
		a, _ := strconv.ParseFloat(strings.TrimSpace(was), 64)
		b, _ := strconv.ParseFloat(strings.TrimSpace(v), 64)
		switch d.Op {
		case "add":
			a += b
		case "subtract":
			a -= b
		default:
			a *= b
		}
		return strconv.FormatFloat(a, 'f', -1, 64)
	case "digits":
		return notDigit.ReplaceAllString(v, "")
	case "lower":
		return strings.ToLower(v)
	case "length":
		return strconv.Itoa(utf8.RuneCountInString(v))
	case "random": // a code with this many digits
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		out := ""
		if vars["_test"] != "" { // the same each time
			return "1234567890"[:max(1, min(n, 10))]
		}
		for range max(1, min(n, 10)) {
			out += strconv.Itoa(rand.IntN(10))
		}
		return out
	}
	return v
}

// ask plays a question and collects digits.
func ask(ctx context.Context, io IO, d Data, vars map[string]string, most int) (string, error) {
	first, err := "", error(nil)
	if p := d.prompt(vars); !p.Empty() {
		if first, err = io.Play(ctx, p, "0123456789"); err != nil {
			return "", err
		}
	}
	if len(first) >= most {
		return first, nil
	}
	rest, err := io.Digits(ctx, most-len(first), time.Duration(or(d.Timeout, 5))*time.Second)
	return first + rest, err
}

// heard finds the option whose words are in the sentence. It only counts when exactly one fits.
func heard(said string, os []Option) int {
	flat := func(s string) string {
		return " " + strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return strings.ContainsRune(" .,;:!?¿¡،؟۔\"'()\n\t", r) }), " ") + " "
	}
	at, text := -1, flat(said)
	for i, o := range os {
		for _, w := range append(strings.Split(o.Say, ","), o.Label) {
			if w = flat(w); w != "  " && w != " " && strings.Contains(text, w) {
				if at >= 0 && at != i {
					return -1
				}
				at = i
			}
		}
	}
	return at
}

// more are the steps that came later than the first ones.
func more(ctx context.Context, n *Node, d Data, io IO, vars map[string]string) (port, note string, err error) {
	switch n.Type {
	case "listen":
		for range or(d.Tries, 2) {
			said, key, err := io.Listen(ctx, d.prompt(vars), time.Duration(or(d.Timeout, 6))*time.Second)
			if err != nil {
				return "", "", err
			}
			if said == "" {
				continue
			}
			if d.Var != "" {
				vars[d.Var] = said
			}
			if len(d.Options) == 0 {
				return "ok", said, nil
			}
			at := -1
			if key {
				at = slices.IndexFunc(d.Options, func(o Option) bool { return o.Key == said })
			} else if at = heard(said, d.Options); at < 0 {
				if at, err = io.Choose(ctx, d.prompt(vars).Text, said, d.Options); err != nil {
					if ctx.Err() != nil {
						return "", "", ctx.Err()
					}
					at = -1
				}
			}
			if at >= 0 {
				vars["last_key"] = d.Options[at].Key
				return "key:" + d.Options[at].Key, "“" + said + "”: " + d.Options[at].Label, nil
			}
			return "other", said, nil
		}
		return "none", "nothing understood", nil
	case "code":
		want := strings.TrimSpace(Fill(d.Value, vars))
		if want == "" {
			return "wrong", "there is no code to compare with", nil
		}
		for range or(d.Tries, 3) {
			got, err := ask(ctx, io, d, vars, or(d.Max, min(max(len(want), 4), 20)))
			if err != nil {
				return "", "", err
			}
			if got == want {
				return "ok", "the code is right", nil
			}
		}
		return "wrong", "the code is wrong", nil
	case "rating":
		most := min(or(d.Max, 5), 9)
		for range or(d.Tries, 2) {
			k, err := ask(ctx, io, d, vars, 1)
			if err != nil {
				return "", "", err
			}
			if v, _ := strconv.Atoi(k); v >= 1 && v <= most {
				vars["rating"] = k
				if err = io.Rate(ctx, v, most); err != nil {
					return "", "", err
				}
				if v*2 > most+1 {
					return "good", fmt.Sprintf("%d of %d", v, most), nil
				}
				return "bad", fmt.Sprintf("%d of %d", v, most), nil
			}
		}
		return "none", "no rating", nil
	case "directory":
		for range or(d.Tries, 3) {
			got, err := ask(ctx, io, d, vars, or(d.Max, 4))
			if err != nil {
				return "", "", err
			}
			if got == "" {
				continue
			}
			if port, err = io.DialIn(ctx, got); err != nil || port != "unknown" {
				return port, got, err
			}
		}
		return "none", "no such extension", nil
	case "language":
		vars["_lang"] = d.Lang
		return "next", d.Lang, nil
	case "owner":
		port, note, err = io.Owner(ctx, d.Who, or(d.Days, 30))
		return
	case "load":
		l, err := io.Load(ctx, d.Queue)
		if errors.Is(err, ErrStop) {
			return "", "", err
		} else if err != nil {
			return "nobody", err.Error(), nil
		}
		mins := (l.Seconds + 59) / 60
		vars["queue_waiting"], vars["queue_free"], vars["queue_people"], vars["queue_minutes"] = strconv.Itoa(l.Waiting), strconv.Itoa(l.Free), strconv.Itoa(l.In), strconv.Itoa(mins)
		note = fmt.Sprintf("%d free, %d waiting, about %d min", l.Free, l.Waiting, mins)
		switch {
		case l.In == 0:
			return "nobody", note, nil
		case l.Free > 0 && l.Waiting == 0:
			return "free", note, nil
		case mins > or(d.Minutes, 5):
			return "long", note, nil
		}
		return "wait", note, nil
	case "callback":
		num := notDigit.ReplaceAllString(Fill(d.Number, vars), "")
		if d.Number == "" {
			num = notDigit.ReplaceAllString(vars["phone"], "")
		}
		if len(num) < 5 {
			return "error", "there is no number to call", nil
		}
		if err := io.Callback(ctx, Callback{Queue: d.Queue, Number: num, Schedule: d.Schedule, Minutes: d.Minutes, Note: Fill(d.Body, vars)}); err != nil {
			return "error", err.Error(), nil
		}
		return "next", num, nil
	case "repeat":
		k := "_repeat_" + n.ID
		i, _ := strconv.Atoi(vars[k])
		if i >= or(d.Tries, 3) {
			delete(vars, k)
			return "done", fmt.Sprintf("after %d times", i), nil
		}
		vars[k] = strconv.Itoa(i + 1)
		return "again", fmt.Sprintf("time %d of %d", i+1, or(d.Tries, 3)), nil
	case "find_order":
		got, err := io.FindOrder(ctx, strings.TrimSpace(Fill(d.Number, vars)), !d.Anyone)
		if err != nil {
			return "", "", err
		}
		for _, k := range OrderVars {
			vars[k] = got[k]
		}
		if len(got) == 0 {
			return "none", "", nil
		}
		return "found", strings.TrimSpace(got["order_number"] + " " + got["order_status"]), nil
	case "save_contact":
		f := make([]Save, len(d.Save))
		for i, x := range d.Save {
			f[i] = Save{x.Var, Fill(x.Path, vars)}
		}
		if err := io.SaveContact(ctx, f); err != nil {
			return "error", err.Error(), nil
		}
		return "next", "", nil
	case "pay":
		amount, _ := strconv.ParseFloat(strings.TrimSpace(Fill(d.Amount, vars)), 64)
		link, err := io.PayLink(ctx, amount, d.Currency, Fill(d.Subject, vars), d.Minutes)
		if err != nil {
			return "error", err.Error(), nil
		}
		vars["pay_link"] = link
		return "next", link, nil
	case "crm":
		if err := io.Do(ctx, d.Action, vars); err != nil {
			return "error", err.Error(), nil
		}
		return "next", "", nil
	}
	return "", "", fmt.Errorf("unknown step %s", n.Type)
}

// OrderVars are the values that "Find order" gives to later steps.
var OrderVars = []string{"order_number", "order_status", "order_total", "order_currency", "order_items", "order_date", "parcel_status", "parcel_number", "parcel_place", "parcel_expected"}

// Quiet are the steps that need nobody on the line. Only they run after the caller has left.
func Quiet(typ string) bool {
	switch typ {
	case "start", "hours", "condition", "switch", "split", "contact", "set", "http", "tag", "ticket", "whatsapp", "sms", "load", "callback", "find_order", "save_contact", "pay", "crm", "wait", "language", "repeat":
		return true
	}
	return false
}

// After runs what the first flow does when a caller left before anybody spoke to them.
func After(ctx context.Context, g *Graph, io IO, vars map[string]string) error {
	from := ""
	for _, n := range g.Nodes {
		if n.Type == "start" {
			from = n.ID
		}
	}
	for _, e := range g.Edges {
		if e.From == from && e.Port == "left" {
			steps := 0
			return walk(ctx, g, e.To, io, vars, &steps, true)
		}
	}
	return nil
}

// HasAfter says whether there is anything to do when a caller leaves.
func (g *Graph) HasAfter() bool {
	for _, e := range g.Edges {
		if e.Port == "left" {
			return true
		}
	}
	return false
}

// Hints are not mistakes, but most people do not want this.
func (g *Graph) Hints() []Problem {
	out := []Problem{}
	next, types := map[string][]string{}, map[string]string{}
	has := map[string]bool{}
	for _, n := range g.Nodes {
		types[n.ID] = n.Type
	}
	for _, e := range g.Edges {
		has[e.From+"|"+e.Port] = true
		next[e.From] = append(next[e.From], e.To)
	}
	seen := map[string]bool{}
	var visit func(string)
	visit = func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		for _, t := range next[id] {
			visit(t)
		}
	}
	for _, n := range g.Nodes {
		if n.Type == "start" {
			visit(n.ID)
		}
	}
	words := map[string]string{"none": "Without an answer", "no_answer": "When nobody answers", "timeout": "When nobody answers in time", "full": "When the queue is full", "empty": "When no agent is there", "closed": "When you are closed", "error": "When this fails", "wrong": "With a wrong code", "nobody": "When nobody is there", "long": "When the wait is long",
		"other": "With anything else", "yes": "With “yes”", "no": "With “no”", "open": "When you are open", "known": "For known callers", "new": "For new callers", "found": "When the order was found", "free": "When somebody is free", "wait": "When the wait is short", "bad": "After a bad rating", "again": "For another round"}
	for i := range g.Nodes {
		n := &g.Nodes[i]
		if !seen[n.ID] {
			if n.Type != "start" {
				out = append(out, Problem{Node: n.ID, Message: "No path leads here."})
			}
			continue
		}
		for _, p := range n.Ports() {
			if has[n.ID+"|"+p] || p == "empty" && has[n.ID+"|timeout"] || n.Type == "rating" || words[p] == "" && p != "next" && p != "ok" || p == "next" && (n.Type != "say" && n.Type != "set") {
				continue
			}
			if p == "next" && n.Type == "say" { // the last words before the call ends are fine
				continue
			}
			w := words[p]
			if w == "" {
				w = "After this"
			}
			out = append(out, Problem{Node: n.ID, Message: w + " the call ends without a word."})
		}
	}
	return out
}

// known actions of the CRM step are checked by the caller; here only that one is chosen.
func hasAction(raw json.RawMessage) bool {
	var a struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(raw, &a) == nil && a.Type != ""
}

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/hours"
)

// Automations drawn on a canvas. The boxes are the same steps as in a list; lines say where each way out of a box goes.

type autoNode struct {
	ID   string  `json:"id"`
	Type string  `json:"type"`
	Name string  `json:"name,omitempty"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	Data step    `json:"data"`
}

type autoEdge struct {
	From string `json:"from"`
	Port string `json:"port"`
	To   string `json:"to"`
}

type autoGraph struct {
	Nodes []autoNode `json:"nodes"`
	Edges []autoEdge `json:"edges"`
}

// autoWay is one way out of a box: an answer of a customer, a branch with conditions, or a share.
type autoWay struct {
	ID     string     `json:"id"`
	Label  string     `json:"label,omitempty"`
	Key    string     `json:"key,omitempty"`  // on the phone
	Say    string     `json:"say,omitempty"`  // what the phone says then
	Then   string     `json:"then,omitempty"` // agent or stop: what the call does besides
	Words  []string   `json:"words,omitempty"`
	Share  int        `json:"share,omitempty"`
	Match  string     `json:"match,omitempty"`
	Conds  []autoCond `json:"conds,omitempty"`
	Hidden bool       `json:"hidden,omitempty"`
}

// canvasSteps are steps that need more ways out than a list can show.
var canvasSteps = []string{"ask_chat", "ask_call", "choose", "split", "each", "find", "calc", "fork", "join", "answer_web", "wait_open", "to_queue", "call_person", "hand_chat", "make_order", "send_chat", "book", "choose_products", "ask_details"}

const maxNodes, maxWalk, maxItems = 200, 3000, 500

// steps are all boxes except the start, in a list: what other pages look through.
func (g *autoGraph) steps() []step {
	out := []step{}
	for _, n := range g.Nodes {
		if n.Type != "start" {
			n.Data.Type = n.Type
			out = append(out, n.Data)
		}
	}
	return out
}

// ports are the ways out of a box.
func (x *step) ports() []string {
	out := []string{}
	switch x.Type {
	case "stop", "answer_web":
		if x.Type == "stop" {
			return nil
		}
		out = []string{"ok"}
	case "if":
		out = []string{"yes", "no"}
	case "wait_for":
		out = []string{"ok", "late"}
	case "find":
		out = []string{"ok", "none"}
	case "each":
		out = []string{"item", "ok"}
	case "choose", "split", "fork":
		for _, w := range x.Ways {
			out = append(out, "w:"+w.ID)
		}
		if x.Type == "choose" {
			out = append(out, "other")
		}
	case "ask_chat":
		if first(x.Answer, "choice") == "choice" {
			for _, w := range x.Ways {
				out = append(out, "w:"+w.ID)
			}
		} else {
			out = append(out, "ok")
		}
		if x.Answer == "list" {
			out = append(out, "none")
		}
		out = append(out, "other", "late", "failed")
	case "book", "choose_products", "ask_details":
		out = []string{"ok", "none", "other", "late", "failed"}
	case "ask_call":
		if x.Flow != 0 {
			out = append(out, "ok")
		} else {
			for _, w := range x.Ways {
				out = append(out, "w:"+w.ID)
			}
			out = append(out, "none")
		}
		out = append(out, "no_answer", "failed")
	default:
		out = []string{"ok"}
	}
	if x.OnError == "way" && !slices.Contains(out, "failed") {
		out = append(out, "failed")
	}
	return out
}

// compile makes the program of a canvas. Line 0 leads to the first box.
func (g *autoGraph) compile() []op {
	at, out := map[string]int{}, []op{{Step: step{action: action{Type: "jump"}}, Path: "start"}}
	for _, n := range g.Nodes {
		if n.Type == "start" {
			continue
		}
		x := n.Data
		x.Type, x.Then, x.Else = n.Type, nil, nil
		at[n.ID] = len(out)
		out = append(out, op{Step: x, Path: n.ID, Name: n.Name, G: true, Ports: map[string]int{}})
	}
	out[0].To = len(out)
	for _, e := range g.Edges {
		to, ok := at[e.To]
		if !ok {
			continue
		}
		if e.From == "start" {
			out[0].To = to
		} else if from, ok := at[e.From]; ok {
			out[from].Ports[e.Port] = to
		}
	}
	return out
}

func (a *automation) program() []op {
	if a.Graph != nil {
		return a.Graph.compile()
	}
	return compile(a.Steps, "", nil)
}

// way says which line comes after a way out. -1 ends the run.
func (r *autoRun) way(o op, port string) int {
	switch {
	case o.Step.Type == "jump":
		return o.To
	case port == "-":
		return -1
	case !o.G:
		if port == "no" || port == "late" {
			return o.To
		}
		return r.PC + 1
	}
	if n, ok := o.Ports[first(port, "ok")]; ok {
		return n
	}
	// Nothing comes next. Inside a loop the next item is on, otherwise this way is over.
	if l := strings.Fields(r.Vars["_loops"]); len(l) > 0 {
		if i := slices.IndexFunc(r.Prog, func(x op) bool { return x.Path == l[len(l)-1] }); i >= 0 {
			return i
		}
	}
	return -1
}

// ── checking ──

type nodeProblem struct {
	Node    string `json:"node"`
	Message string `json:"message"`
}

// checkGraph finds what is missing. Nothing is saved as “on” while there are problems.
func (s *Server) checkGraph(h *hook, id *Ident, g *autoGraph, entity string, own []customField) (out []nodeProblem, err error) {
	if len(g.Nodes) > maxNodes || len(g.Edges) > maxNodes*12 {
		return nil, badField("graph", "A workflow has at most "+strconv.Itoa(maxNodes)+" boxes. Move a part into another workflow and start that one.")
	}
	byID := map[string]*autoNode{}
	starts := 0
	for i := range g.Nodes {
		n := &g.Nodes[i]
		if n.ID == "" || len(n.ID) > 60 || byID[n.ID] != nil || len([]rune(n.Name)) > 120 {
			return nil, badField("graph", "The workflow is not in the right format.")
		}
		if byID[n.ID] = n; n.Type == "start" {
			starts++
			if n.ID != "start" {
				return nil, badField("graph", "The workflow is not in the right format.")
			}
		}
	}
	if starts != 1 {
		return nil, badField("graph", "A workflow has one start.")
	}
	next, seen := map[string][]string{}, map[string]bool{}
	for _, e := range g.Edges {
		a, b := byID[e.From], byID[e.To]
		if a == nil || b == nil || b.Type == "start" || seen[e.From+"|"+e.Port] {
			return nil, badField("graph", "A line leads nowhere.")
		}
		seen[e.From+"|"+e.Port] = true
		next[e.From] = append(next[e.From], e.To)
	}
	if len(next["start"]) == 0 {
		return []nodeProblem{{"start", "Connect the start with the first step."}}, nil
	}
	reach := map[string]bool{"start": true}
	for l := []string{"start"}; len(l) > 0; l = l[1:] {
		for _, t := range next[l[0]] {
			if !reach[t] {
				reach[t] = true
				l = append(l, t)
			}
		}
	}
	for i := range g.Nodes {
		n := &g.Nodes[i]
		if n.Type == "start" || !reach[n.ID] { // what nothing leads to is a draft
			continue
		}
		n.Data.Type = n.Type
		e := s.checkStep(h, id, &n.Data, entity, own, true)
		var w *Err
		if e != nil && !errors.As(e, &w) {
			out = append(out, nodeProblem{n.ID, upper(e.Error())})
		} else if e != nil {
			return nil, e
		}
		if n.Data.OnError == "way" && !seen[n.ID+"|failed"] {
			out = append(out, nodeProblem{n.ID, "Connect the way for mistakes, or choose what else happens then."})
		}
	}
	if n := endless(g, next, reach); n != "" {
		out = append(out, nodeProblem{n, "This goes in a circle and never ends. Put a question, a waiting time or a decision into it."})
	}
	return out, nil
}

// endless finds a circle that nothing leaves: every box in it has one line only, and none of them waits.
func endless(g *autoGraph, next map[string][]string, reach map[string]bool) string {
	stops := map[string]bool{}
	for i := range g.Nodes {
		n := &g.Nodes[i]
		stops[n.ID] = !reach[n.ID] || len(next[n.ID]) != 1 || slices.Contains([]string{"wait", "wait_for", "wait_open", "ask_chat", "ask_call", "book", "choose_products", "ask_details", "stop", "each", "join"}, n.Type) || len(n.Data.ports()) > 1
	}
	for i := range g.Nodes {
		id := g.Nodes[i].ID
		at := id
		for range g.Nodes {
			if stops[at] {
				break
			}
			if at = next[at][0]; at == id {
				return id
			}
		}
	}
	return ""
}

func (s *Server) checkWays(ctx context.Context, h *hook, id *Ident, x *step, entity string, own []customField, least int) error {
	if len(x.Ways) < least || len(x.Ways) > 20 {
		return wrong(fmt.Sprintf("add between %d and 20 ways.", least))
	}
	ids, labels, keys := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, w := range x.Ways {
		if w.ID == "" || len(w.ID) > 20 || ids[w.ID] || len([]rune(w.Label)) > 60 {
			return wrong("a way is not right.")
		}
		ids[w.ID] = true
		switch x.Type {
		case "ask_chat":
			if l := strings.ToLower(strings.TrimSpace(w.Label)); l == "" || labels[l] {
				return wrong("every answer needs other words.")
			} else {
				labels[l] = true
			}
		case "ask_call":
			if len(w.Key) != 1 || !strings.Contains("0123456789", w.Key) || keys[w.Key] {
				return wrong("every answer needs its own key from 0 to 9.")
			}
			if keys[w.Key] = true; w.Then == "agent" && x.Queue == 0 {
				return wrong("choose the queue that talks to the customer.")
			}
		case "choose":
			if len(w.Conds) == 0 {
				return wrong("say when “" + first(w.Label, "a way") + "” is taken.")
			}
			if err := s.checkConds(ctx, h, id, w.Conds, entity, own); err != nil {
				return wrong(err.Error())
			}
		case "split":
			if w.Share < 0 || w.Share > 100 {
				return wrong("a share is between 0 and 100.")
			}
		}
	}
	if x.Type == "split" {
		sum := 0
		for _, w := range x.Ways {
			sum += w.Share
		}
		if sum != 100 {
			return wrong(fmt.Sprintf("the shares make %d %%. They must make 100 %%.", sum))
		}
	}
	return nil
}

var answerKinds = []string{"choice", "text", "number", "date", "email", "phone", "file", "list"}

// checkCanvasStep checks the steps that only a canvas has.
func (s *Server) checkCanvasStep(h *hook, id *Ident, x *step, entity string, own []customField, there func(string, int64) bool) error {
	ctx := h.R.Context()
	long := func(least time.Duration) error {
		if d := x.length(); d < least || d > 400*24*time.Hour {
			return wrong("say how long it waits, up to 400 days.")
		}
		return nil
	}
	if (x.As != "" || slices.Contains([]string{"ask_chat", "calc"}, x.Type)) && !sharedName.MatchString(first(x.As, "answer")) {
		return wrong("the name of the value has letters, digits and _ only.")
	}
	switch x.Type {
	case "ask_chat":
		if strings.TrimSpace(x.Text) == "" && x.Template == 0 || len([]rune(x.Text)) > 1000 {
			return wrong("write the question, with at most 1000 characters.")
		}
		if !slices.Contains([]string{"", "chat", "sms"}, x.Way) || !slices.Contains(answerKinds, first(x.Answer, "choice")) || x.Tries < 0 || x.Tries > 10 {
			return wrong("choose how the customer is asked.")
		}
		if x.Way == "sms" && !id.moduleOn(smsMod) || x.Way != "sms" && !allows(id.mods(), chatMod) {
			return wrong("your company does not have the module for this.")
		}
		if x.Template != 0 && !there("wa_templates", x.Template) {
			return wrong("the template does not exist any more.")
		}
		if x.Smart && !id.moduleOn("ai") {
			return wrong("understanding free words needs the AI module.")
		}
		if x.Answer == "list" && strings.TrimSpace(x.List) == "" {
			return wrong("choose the list that the customer picks from.")
		}
		if first(x.Answer, "choice") == "choice" {
			if err := s.checkWays(ctx, h, id, x, entity, own, 1); err != nil {
				return err
			}
			labels := []string{}
			for _, w := range x.Ways {
				labels = append(labels, w.Label)
			}
			if x.Way != "sms" && buttonsOK(labels) != nil {
				return wrong("use at most 10 answers of 1 to 20 characters.")
			}
		}
		return long(time.Minute)
	case "ask_call":
		if !id.moduleOn(smsMod) {
			return wrong("your company does not have the module for robo calls.")
		}
		if x.Flow != 0 {
			var live bool
			if h.Tx.QueryRow(ctx, "SELECT published IS NOT NULL FROM flows WHERE id=$1", x.Flow).Scan(&live) != nil || !live {
				return wrong("choose a call flow that is published.")
			}
		} else {
			if strings.TrimSpace(x.Text) == "" && x.Audio == 0 || len([]rune(x.Text)) > 2000 {
				return wrong("write what the call says.")
			}
			if err := s.checkWays(ctx, h, id, x, entity, own, 0); err != nil {
				return err
			}
			if x.Audio != 0 && !there("audio_files", x.Audio) {
				return wrong("the recording does not exist any more.")
			}
		}
		if x.Queue != 0 && !there("queues", x.Queue) {
			return wrong("the queue does not exist any more.")
		}
		if x.Tries < 0 || x.Tries > 10 || x.RetryMin < 0 || x.RetryMin > 1440 || x.FromHour < 0 || x.FromHour > 23 || x.ToHour < 0 || x.ToHour > 24 || x.ToHour != 0 && x.ToHour <= x.FromHour {
			return wrong("the times of the calls are not right.")
		}
	case "choose", "split":
		return s.checkWays(ctx, h, id, x, entity, own, map[string]int{"choose": 1, "split": 2}[x.Type])
	case "fork":
		return s.checkWays(ctx, h, id, x, entity, own, 2)
	case "each":
		if strings.TrimSpace(x.List) == "" {
			return wrong("choose the list.")
		}
	case "find":
		res := s.autoRes(ctx, id, x.Entity)
		if res == nil {
			return wrong("choose what it looks for.")
		}
		if err := s.checkFind(ctx, h, res, x, own); err != nil {
			return wrong(err.Error())
		}
		if x.Limit < 0 || x.Limit > maxItems {
			return wrong(fmt.Sprintf("it finds at most %d at a time.", maxItems))
		}
	case "calc":
		if !slices.Contains([]string{"number", "text", "date", "code"}, first(x.How, "number")) || strings.TrimSpace(x.Value) == "" && x.How != "code" {
			return wrong("write what is worked out.")
		}
		if first(x.How, "number") == "number" {
			if _, err := reckon(flow.Fill(x.Value, map[string]string{}), true); err != nil {
				return wrong(err.Error() + ".")
			}
		}
	case "answer_web":
		if x.Code != 0 && (x.Code < 200 || x.Code > 599) || len(x.Send) > 60 || len(x.Body) > 100000 {
			return wrong("the answer is not right.")
		}
	case "wait_open":
		if x.Schedule == 0 || !there("schedules", x.Schedule) {
			return wrong("choose the opening hours.")
		}
	case "to_queue":
		if x.Queue == 0 || !there("queues", x.Queue) {
			return wrong("choose the queue that calls.")
		}
	case "call_person":
		if x.Who != "owner" && x.User == 0 {
			return wrong("choose who calls.")
		}
	case "hand_chat":
		if !allows(id.mods(), chatMod) {
			return wrong("your company does not have the module for this.")
		}
		if x.Who == "person" && x.User == 0 || x.Who == "ai" && (x.Agent == 0 || !there("ai_agents", x.Agent)) {
			return wrong("choose who gets the chat.")
		}
	case "send_chat":
		if !allows(id.mods(), chatMod) {
			return wrong("your company does not have the module for this.")
		}
		if strings.TrimSpace(x.Text) == "" && x.File == 0 || len([]rune(x.Text)) > 2000 || len([]rune(x.LinkText)) > 20 {
			return wrong("write the message, with at most 2000 characters, or choose a file.")
		}
		if x.File != 0 && !there("media_files", x.File) {
			return wrong("the file does not exist any more.")
		}
		if u := strings.TrimSpace(x.URL); u != "" && !strings.HasPrefix(u, "{{") && httpURL("url", flow.Fill(u, map[string]string{})) != nil {
			return wrong("enter a web address that begins with https://.")
		}
	case "book", "choose_products", "ask_details":
		if !allows(id.mods(), chatMod) {
			return wrong("your company does not have the module for this.")
		}
		if x.Tries < 0 || x.Tries > 10 || len([]rune(x.Text)) > 1000 || len(x.Phrases) > 40 || len(x.Choices) > 9 {
			return wrong("the settings are not right.")
		}
		for _, v := range x.Phrases {
			if len([]rune(v)) > 500 {
				return wrong("a sentence has at most 500 characters.")
			}
		}
		if x.Type == "book" {
			if !id.moduleOn("crm") || x.Page == 0 || !there("booking_pages", x.Page) {
				return wrong("choose the booking page.")
			}
			if x.Who == "person" && x.User == 0 {
				return wrong("choose the person.")
			}
		} else if x.Service == 0 || !there("chat_services", x.Service) {
			return wrong("choose what kind of order it is.")
		}
		var kind string
		if h.Tx.QueryRow(h.R.Context(), "SELECT kind FROM chat_services WHERE id=$1", x.Service).Scan(&kind); x.Type == "choose_products" && kind != "order" {
			return wrong("choose a kind of order, not a booking or a request.")
		}
		return long(time.Minute)
	case "make_order":
		if x.Service == 0 || !there("chat_services", x.Service) {
			return wrong("choose what kind of order it is.")
		}
	}
	return nil
}

func (s *Server) checkFind(ctx context.Context, h *hook, res *Resource, x *step, own []customField) error {
	l := []cond{}
	for _, c := range x.Conds {
		name, ok := strings.CutPrefix(c.F, "record:")
		if !ok {
			return wrong("a condition is not in the right format.")
		}
		v := c.V
		if t, ok := v.(string); ok && strings.Contains(t, "{{") {
			continue // known when it runs
		}
		l = append(l, cond{name, c.O, v})
	}
	n := 0
	if _, err := res.filter(l, own, 0, "UTC", func(any) string { n++; return "$" + strconv.Itoa(n) }); err != nil {
		return wrong("a condition uses a field that does not exist any more.")
	}
	return nil
}

// ── the steps ──

// canvasStep does the steps that only a canvas has. ok is false for every other one.
func (s *Server) canvasStep(ctx context.Context, id *Ident, r *autoRun, o op, vars map[string]string, say func(string)) (port string, wait *pause, ok bool, err error) {
	x := &o.Step
	ok = true
	switch x.Type {
	case "choose":
		for _, w := range x.Ways {
			yes, _, err := s.holds(ctx, id, w.Conds, w.Match, r.Entity, r.Row, r.Contact, vars)
			if err != nil {
				return "", nil, true, err
			}
			if yes {
				say(w.Label)
				return "w:" + w.ID, nil, true, nil
			}
		}
		say("None of them")
		return "other", nil, true, nil
	case "split":
		n := rand.IntN(100)
		if who := max(r.Contact, r.Row); who != 0 { // the same customer always goes the same way
			h := fnv.New32a()
			fmt.Fprintf(h, "%d|%s|%d", r.Auto, o.Path, who)
			n = int(h.Sum32() % 100)
		}
		for _, w := range x.Ways {
			if n -= w.Share; n < 0 {
				say(first(w.Label, strconv.Itoa(w.Share)+" %"))
				return "w:" + w.ID, nil, true, nil
			}
		}
		return "-", nil, true, nil
	case "fork":
		return s.forkStep(ctx, r, o, say)
	case "join":
		if r.dry || r.Root == 0 {
			say("Nothing else to wait for.")
			return "", nil, true, nil
		}
		say("Waits for the other ways.")
		return "", &pause{until: time.Now().AddDate(1, 0, 0), event: "ways", ref: "join:" + o.Path}, true, nil
	case "each":
		port, err = r.eachStep(o, vars, say)
	case "find":
		port, err = s.findStep(ctx, id, r, x, vars, say)
	case "calc":
		name, v := "calc."+first(x.As, "value"), flow.Fill(x.Value, vars)
		switch first(x.How, "number") {
		case "number":
			f, e := reckon(v, false)
			if e != nil {
				return "", nil, true, e
			}
			v = strconv.FormatFloat(f, 'f', -1, 64)
			if x.Limit > 0 {
				v = strconv.FormatFloat(f, 'f', min(x.Limit-1, 6), 64)
			}
		case "date":
			t, clock, good := dayOf(v, s.loc(ctx, r.Company))
			if !good {
				return "", nil, true, errors.New("“" + cutRunes(v, 40) + "” is not a date")
			}
			if v = t.Format("2006-01-02"); clock {
				v = t.Format("2006-01-02 15:04")
			}
		case "code":
			b := []byte{}
			for range min(max(x.N, 4), 20) {
				b = append(b, byte('0'+rand.IntN(10)))
			}
			v = string(b)
		}
		r.Vars[name] = cutRunes(v, 8000)
		say(name + " = " + v)
	case "answer_web":
		m := M{"code": first0(x.Code, 200)}
		if b := strings.TrimSpace(x.Body); b != "" {
			m["body"] = flow.Fill(b, jsonSafe(vars))
			if !json.Valid([]byte(m["body"].(string))) {
				return "", nil, true, errors.New("the answer is not valid JSON")
			}
		} else {
			d := M{}
			for _, p := range x.Send {
				if p.Name != "" {
					d[p.Name] = flow.Fill(p.Value, vars)
				}
			}
			b, _ := json.Marshal(d)
			m["body"] = string(b)
		}
		say(cutRunes(m["body"].(string), 400))
		if !r.dry {
			_, err = s.DB.Sys.Exec(ctx, "UPDATE automation_runs SET reply=$2 WHERE id=coalesce((SELECT root_id FROM automation_runs WHERE id=$1),$1)", r.ID, m)
		}
	case "wait_open":
		var tz string
		var weekly map[string][][2]string
		var special []string
		if s.DB.Sys.QueryRow(ctx, "SELECT timezone,weekly,special_days(schedules) FROM schedules WHERE id=$1 AND company_id=$2", x.Schedule, r.Company).Scan(&tz, &weekly, &special) != nil {
			return "", nil, true, errors.New("the opening hours do not exist any more")
		}
		h := hours.New(tz, weekly, special)
		if h.Open(time.Now()) {
			say("It is open now.")
			break
		}
		t := h.Next(time.Now())
		if t.IsZero() {
			return "", nil, true, errors.New("these hours never open")
		}
		if say("Until " + t.In(s.loc(ctx, r.Company)).Format("2 Jan 2006, 15:04")); !r.dry {
			wait = &pause{until: t}
		}
	case "to_queue":
		err = s.queueStep(ctx, r, x, vars, say)
	case "call_person":
		err = s.personStep(ctx, r, x, vars, say)
	case "hand_chat":
		err = s.handStep(ctx, r, x, vars, say)
	case "make_order":
		err = s.orderStep(ctx, r, x, vars, say)
	case "send_chat":
		err = s.chatStep(ctx, r, x, vars, say)
	case "ask_chat", "book", "choose_products", "ask_details":
		port, wait, err = s.askChat(ctx, r, o, vars, say)
	case "ask_call":
		port, wait, err = s.askCall(ctx, r, o, vars, say)
	default:
		return "", nil, false, nil
	}
	return port, wait, true, err
}

func first0(n, or int) int {
	if n == 0 {
		return or
	}
	return n
}

// jsonSafe makes values fit between the quotes of a JSON text.
func jsonSafe(vars map[string]string) map[string]string {
	out := make(map[string]string, len(vars))
	for k, v := range vars {
		b, _ := json.Marshal(v)
		out[k] = string(b[1 : len(b)-1])
	}
	return out
}

// forkStep goes all ways at the same time: one goes on here, the others become runs of their own.
func (s *Server) forkStep(ctx context.Context, r *autoRun, o op, say func(string)) (string, *pause, bool, error) {
	go1, names := []autoWay{}, []string{}
	for _, w := range o.Step.Ways {
		if _, ok := o.Ports["w:"+w.ID]; ok {
			go1 = append(go1, w)
			names = append(names, first(w.Label, "Way "+w.ID))
		}
	}
	say(strings.Join(names, ", "))
	if len(go1) == 0 {
		return "-", nil, true, nil
	}
	if r.dry { // a test goes one way after the other
		for _, w := range go1[1:] {
			r.later = append(r.later, o.Ports["w:"+w.ID])
		}
		return "w:" + go1[0].ID, nil, true, nil
	}
	if r.Root == 0 {
		r.Root = r.ID
	}
	vars := cloneMap(r.Vars)
	delete(vars, "_loops") // the next item of a loop is the matter of this way
	v, _ := json.Marshal(vars)
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "UPDATE automation_runs SET root_id=$2 WHERE id=$1", r.ID, r.Root); err != nil {
			return err
		}
		for _, w := range go1[1:] {
			if _, err := tx.Exec(ctx, `INSERT INTO automation_runs(company_id,automation_id,event,entity,row_id,contact_id,title,vars,given,steps,pc,hops,user_id,parent_id,root_id,version)
				SELECT company_id,automation_id,event,entity,row_id,contact_id,title,$2,$2,steps,$3,hops,user_id,id,$4,version FROM automation_runs WHERE id=$1`, r.ID, v, o.Ports["w:"+w.ID], r.Root); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return "", nil, true, err
	}
	wake(s.autoWake)
	return "w:" + go1[0].ID, nil, true, nil
}

// joined lets the ways of one run go on together as soon as all of them have arrived or ended.
func (s *Server) joined(ctx context.Context, root int64) {
	if root == 0 {
		return
	}
	var wakeUp bool
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", 7_200_000_000+root); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "SELECT id,status='waiting' AND wait_event='ways',wait_ref,vars FROM automation_runs WHERE root_id=$1 AND status IN ('ready','running','waiting') ORDER BY id", root)
		if err != nil {
			return err
		}
		type one struct {
			ID   int64
			Here bool
			Ref  string
			Vars map[string]string
		}
		l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[one])
		if err != nil || len(l) == 0 || slices.ContainsFunc(l, func(x one) bool { return !x.Here }) {
			return err
		}
		ref, all, ids := l[0].Ref, map[string]string{}, []int64{}
		for _, x := range l {
			if x.Ref != ref { // another place to meet: they go on when these are through
				continue
			}
			for k, v := range x.Vars {
				all[k] = v
			}
			if x.ID != l[0].ID {
				ids = append(ids, x.ID)
			}
		}
		if _, err = tx.Exec(ctx, "UPDATE automation_runs SET status='done',ended_at=now(),wait_event='',wait_ref='',wake_at=NULL WHERE id=ANY($1)", ids); err != nil {
			return err
		}
		v, _ := json.Marshal(all)
		// The run that goes on finds the port of its box like after a time that is over: see autoGo.
		_, err = tx.Exec(ctx, "UPDATE automation_runs SET vars=$2,wake_at=now() WHERE id=$1", l[0].ID, v)
		wakeUp = err == nil
		return err
	})
	if err != nil {
		return
	}
	if wakeUp {
		wake(s.autoWake)
	}
}

// eachStep goes through a list. Every item goes the way “item”; when that way ends, the next one is on.
func (r *autoRun) eachStep(o op, vars map[string]string, say func(string)) (string, error) {
	at, list := "_at."+o.Path, "_list."+o.Path
	loops := strings.Fields(r.Vars["_loops"])
	i := slices.Index(loops, o.Path)
	if i < 0 { // it begins
		name := strings.TrimSpace(o.Step.List)
		v, known := vars[name]
		if !known {
			v = flow.Fill(name, vars)
		}
		items := listOf(v)
		if len(items) == 0 {
			say("The list is empty.")
			return "ok", nil
		}
		if most := min(first0(o.Step.Limit, maxItems), maxItems); len(items) > most {
			items = items[:most]
		}
		b, _ := json.Marshal(items)
		r.Vars[list], r.Vars[at] = string(b), "0"
		loops = append(loops, o.Path)
	} else {
		loops = loops[:i+1] // loops inside are over
	}
	r.Vars["_loops"] = strings.Join(loops, " ")
	var items []any
	json.Unmarshal([]byte(r.Vars[list]), &items)
	n, _ := strconv.Atoi(r.Vars[at])
	for k := range r.Vars {
		if strings.HasPrefix(k, "item.") {
			delete(r.Vars, k)
		}
	}
	if n >= len(items) || r.dry && n >= 3 {
		delete(r.Vars, list)
		delete(r.Vars, at)
		r.Vars["_loops"] = strings.Join(loops[:len(loops)-1], " ")
		say(fmt.Sprintf("All %d are done.", len(items)))
		return "ok", nil
	}
	r.Vars[at] = strconv.Itoa(n + 1)
	if m, ok := items[n].(map[string]any); ok {
		for k, v := range m {
			if _, deep := v.(map[string]any); !deep {
				r.Vars["item."+k] = plain(v)
			}
		}
		flatten("item.", m, r.Vars, 0)
	}
	r.Vars["item.value"], r.Vars["item.number"], r.Vars["item.of"] = plain(items[n]), strconv.Itoa(n+1), strconv.Itoa(len(items))
	say(fmt.Sprintf("%d of %d: %s", n+1, len(items), cutRunes(first(r.Vars["item.title"], r.Vars["item.name"], r.Vars["item.value"]), 100)))
	return "item", nil
}

// listOf reads a list: JSON, or texts with commas or line breaks between them.
func listOf(v string) []any {
	v = strings.TrimSpace(v)
	var doc any
	if json.Unmarshal([]byte(v), &doc) == nil {
		switch d := doc.(type) {
		case []any:
			return d
		case map[string]any:
			for _, k := range []string{"items", "rows", "data", "results", "records"} {
				if l, ok := d[k].([]any); ok {
					return l
				}
			}
			return []any{d}
		}
	}
	out := []any{}
	for _, p := range strings.FieldsFunc(v, func(r rune) bool { return r == '\n' || r == ',' || r == ';' }) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// findStep looks for records and gives the first one and the list to the next steps.
func (s *Server) findStep(ctx context.Context, id *Ident, r *autoRun, x *step, vars map[string]string, say func(string)) (string, error) {
	res := s.autoRes(ctx, id, x.Entity)
	if res == nil {
		return "", errors.New("this kind of record does not exist any more")
	}
	own, conds := s.ownOf(ctx, id, res), []cond{}
	for _, c := range x.Conds {
		v := c.V
		if t, ok := v.(string); ok {
			v = flow.Fill(t, vars)
		}
		conds = append(conds, cond{strings.TrimPrefix(c.F, "record:"), c.O, v})
	}
	args := []any{}
	arg := func(v any) string { args = append(args, v); return "$" + strconv.Itoa(len(args)) }
	w, err := res.filter(conds, own, 0, s.zone(ctx, r.Company), arg)
	if err != nil {
		return "", errors.New("a condition uses a field that does not exist any more")
	}
	if x.Mine {
		if r.Contact == 0 {
			return "", errNoContact
		}
		if x.Entity == "contacts" {
			w = append(w, "t.id="+arg(r.Contact))
		} else {
			w = append(w, "t.contact_id="+arg(r.Contact))
		}
	}
	if res.Where != "" {
		w = append(w, res.Where)
	}
	if len(w) == 0 {
		w = []string{"true"}
	}
	most := min(first0(x.Limit, 50), maxItems)
	var rows []map[string]any
	err = s.DB.Tenant(ctx, r.Company, func(tx pgx.Tx) error {
		got, err := tx.Query(ctx, "SELECT row_to_json(x) FROM ("+res.selectWith(own)+" WHERE "+strings.Join(w, " AND ")+" ORDER BY t.id "+map[bool]string{true: "ASC", false: "DESC"}[x.Oldest]+" LIMIT "+strconv.Itoa(most)+") x", args...)
		if err != nil {
			return err
		}
		rows, err = pgx.CollectRows(got, pgx.RowTo[map[string]any])
		return err
	})
	if err != nil {
		return "", errors.New("the search did not work")
	}
	for k := range r.Vars {
		if strings.HasPrefix(k, "found.") {
			delete(r.Vars, k)
		}
	}
	loc, list := s.loc(ctx, r.Company), []map[string]string{}
	for _, row := range rows {
		m := map[string]string{}
		for k, v := range res.said(own, row, loc) {
			if v != "" && len(v) < 2000 {
				m[k] = v
			}
		}
		m["title"] = first(m["title"], m["name"], m["subject"], m["number"])
		list = append(list, m)
	}
	r.Vars["found.count"], r.Vars["found.kind"] = strconv.Itoa(len(list)), x.Entity
	if say(fmt.Sprintf("%d %s", len(list), strings.ToLower(first(map[bool]string{true: res.One}[len(list) == 1], res.Label)))); len(list) == 0 {
		return "none", nil
	}
	b, _ := json.Marshal(list)
	if len(b) > 400000 {
		return "", errors.New("these records are too large for one step. Find fewer at a time")
	}
	r.Vars["found.list"] = string(b)
	for k, v := range list[0] {
		r.Vars["found."+k] = v
	}
	return "ok", nil
}

// ── reckoning ──

// reckon works out (a + b) * c, with round, min and max. dry only looks whether it is written well: values may be missing.
func reckon(t string, dry bool) (float64, error) {
	p := &sum{t: []rune(t), dry: dry}
	v, err := p.add()
	if p.skip(); err == nil && p.i < len(p.t) {
		err = errors.New("“" + cutRunes(string(p.t[p.i:]), 20) + "” does not belong into a sum")
	}
	return v, err
}

type sum struct {
	t    []rune
	i    int
	dry  bool
	deep int
}

func (p *sum) skip() {
	for p.i < len(p.t) && (p.t[p.i] == ' ' || p.t[p.i] == '\n' || p.t[p.i] == '\t') {
		p.i++
	}
}

func (p *sum) eat(c rune) bool {
	if p.skip(); p.i < len(p.t) && p.t[p.i] == c {
		p.i++
		return true
	}
	return false
}

func (p *sum) add() (v float64, err error) {
	if p.deep++; p.deep > 50 {
		return 0, errors.New("the sum is too deep")
	}
	defer func() { p.deep-- }()
	if v, err = p.mul(); err != nil {
		return
	}
	for {
		plus := p.eat('+')
		if !plus && !p.eat('-') {
			return
		}
		b, err := p.mul()
		if err != nil {
			return 0, err
		}
		if plus {
			v += b
		} else {
			v -= b
		}
	}
}

func (p *sum) mul() (v float64, err error) {
	if v, err = p.one(); err != nil {
		return
	}
	for {
		var how rune
		switch {
		case p.eat('*'), p.eat('×'):
			how = '*'
		case p.eat('/'), p.eat('÷'):
			how = '/'
		case p.eat('%'):
			how = '%'
		default:
			return
		}
		b, err := p.one()
		if err != nil {
			return 0, err
		}
		switch {
		case how == '*':
			v *= b
		case b == 0 && !p.dry:
			return 0, errors.New("a number cannot be divided by 0")
		case b == 0:
			v = 0
		case how == '/':
			v /= b
		default:
			v = float64(int64(v) % max(int64(b), 1))
		}
	}
}

func (p *sum) one() (float64, error) {
	p.skip()
	if p.eat('-') {
		v, err := p.one()
		return -v, err
	}
	if p.eat('(') {
		v, err := p.add()
		if err == nil && !p.eat(')') {
			err = errors.New("a bracket is not closed")
		}
		return v, err
	}
	from := p.i
	for p.i < len(p.t) && p.t[p.i] >= 'a' && p.t[p.i] <= 'z' {
		p.i++
	}
	if name := string(p.t[from:p.i]); name != "" {
		if !slices.Contains([]string{"round", "min", "max"}, name) || !p.eat('(') {
			return 0, errors.New("“" + cutRunes(name, 20) + "” is not a number")
		}
		l := []float64{}
		for {
			v, err := p.add()
			if err != nil {
				return 0, err
			}
			if l = append(l, v); p.eat(')') {
				break
			}
			if !p.eat(',') && !p.eat(';') {
				return 0, errors.New("a bracket is not closed")
			}
		}
		switch name {
		case "min":
			return slices.Min(l), nil
		case "max":
			return slices.Max(l), nil
		}
		at := 0
		if len(l) > 1 {
			at = int(min(max(l[1], 0), 6))
		}
		v, _ := strconv.ParseFloat(strconv.FormatFloat(l[0], 'f', at, 64), 64)
		return v, nil
	}
	for p.i < len(p.t) && (p.t[p.i] >= '0' && p.t[p.i] <= '9' || p.t[p.i] == '.') {
		p.i++
	}
	v, err := strconv.ParseFloat(string(p.t[from:p.i]), 64)
	if err != nil {
		if p.dry && from == p.i { // the place of a value
			return 1, nil
		}
		return 0, errors.New("a number is missing in the sum")
	}
	return v, nil
}

// stepBox keeps the campaign on demand that makes the calls of one box.
func (s *Server) stepBox(ctx context.Context, company, auto int64, node, name string, content any, from, to int) (id int64, err error) {
	b, _ := json.Marshal(content)
	err = s.DB.Sys.QueryRow(ctx, `INSERT INTO outreach(company_id,name,channel,kind,status,content,from_hour,to_hour,started_at,automation_id,node) VALUES($1,$2,'call','step','running',$3,$4,$5,now(),$6,$7)
		ON CONFLICT (automation_id,node) WHERE automation_id IS NOT NULL DO UPDATE SET name=excluded.name,content=excluded.content,from_hour=excluded.from_hour,to_hour=excluded.to_hour RETURNING id`, company, cutRunes(name, 200), b, from, to, auto, node).Scan(&id)
	if db.NotFound(err) {
		err = errors.New("the call could not be prepared")
	}
	return
}

// ── the page of a workflow ──

// autoCheck says what is still missing on a canvas, box by box. Nothing is saved.
func (s *Server) autoCheck(r *http.Request, id *Ident) (any, error) {
	var in autoDraft
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if in.Graph == nil {
		return nil, badField("graph", "The workflow is not in the right format.")
	}
	a, out := in.rule(id.Company), []nodeProblem{}
	text := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	if in.Conds == nil {
		in.Conds = []autoCond{}
	}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		h := &hook{S: s, R: r, ID: id, Tx: tx, Vals: map[string]any{"event": a.Event, "entity": a.Entity, "trigger": text(in.Trigger), "conditions": text(in.Conds), "graph": text(in.Graph), "enabled": "false"}}
		if err := s.checkAuto(h); err != nil {
			var e *Err
			if errors.As(err, &e) && e.Field != "graph" && e.Status < 500 {
				out = append(out, nodeProblem{"start", e.Message})
				return nil
			}
			return err
		}
		own, err := s.customFields(r.Context(), tx, id.Company)
		if err != nil {
			return err
		}
		l, err := s.checkGraph(h, s.engine(r.Context(), id.Company, "", 0), in.Graph, h.str("entity"), own)
		out = append(out, l...)
		return err
	})
	return M{"problems": out}, err
}

// autoTraffic counts how many runs went each way lately, and how many wait where.
func (s *Server) autoTraffic(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	days := qInt(r, "days", 30, 60)
	out := M{"days": days}
	return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
		ctx := r.Context()
		var there bool
		if tx.QueryRow(ctx, "SELECT true FROM automations WHERE id=$1", n).Scan(&there) != nil {
			return notFound()
		}
		if out["ways"], err = db.List(ctx, tx, `SELECT l->>'p' AS node,l->>'o' AS port,count(*) AS n FROM automation_runs r,jsonb_array_elements(r.log) l WHERE r.automation_id=$1 AND r.started_at>now()-make_interval(days=>$2) AND l ? 'o' GROUP BY 1,2`, n, days); err != nil {
			return
		}
		if out["failed"], err = db.List(ctx, tx, `SELECT l->>'p' AS node,count(*) AS n,max(l->>'error') AS error FROM automation_runs r,jsonb_array_elements(r.log) l WHERE r.automation_id=$1 AND r.started_at>now()-make_interval(days=>$2) AND l->>'ok'='false' GROUP BY 1`, n, days); err != nil {
			return
		}
		if out["waiting"], err = db.List(ctx, tx, `SELECT r.log->-1->>'p' AS node,count(*) AS n FROM automation_runs r WHERE r.automation_id=$1 AND r.status='waiting' GROUP BY 1`, n); err != nil {
			return
		}
		out["runs"], err = db.One(ctx, tx, `SELECT count(*) AS all,count(*) FILTER (WHERE status='done') AS done,count(*) FILTER (WHERE status='failed') AS failed,count(*) FILTER (WHERE status IN ('ready','running','waiting')) AS going FROM automation_runs WHERE automation_id=$1 AND started_at>now()-make_interval(days=>$2) AND root_id IS NOT DISTINCT FROM CASE WHEN root_id=id THEN id END`, n, days)
		return
	})
}

// autoFrom runs a run once more: from the start with the same values, or from one box with the values of then. It uses the workflow as it is now.
func (s *Server) autoFrom(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct{ Node string }
	if err = body(r, &in); err != nil {
		return nil, err
	}
	ctx := r.Context()
	old, err := s.autoLoad(ctx, n)
	if err != nil || old.Company != id.Company {
		return nil, notFound()
	}
	l, err := s.autoList(ctx, "a.id=$1 AND a.company_id=$2", old.Auto, id.Company)
	if err != nil || len(l) == 0 {
		return nil, notFound()
	}
	a, prog, pc, vars := &l[0], l[0].program(), 0, old.Vars
	if in.Node == "" {
		if err = s.DB.Sys.QueryRow(ctx, "SELECT given FROM automation_runs WHERE id=$1", n).Scan(&vars); err != nil {
			return nil, err
		}
	} else if pc = slices.IndexFunc(prog, func(o op) bool { return o.Path == in.Node && o.Step.Type != "jump" }); pc < 0 {
		return nil, conflict("This box is not in the workflow any more.")
	}
	if !a.Enabled(ctx, s) {
		return nil, conflict("Turn the workflow on first.")
	}
	for k := range vars {
		if strings.HasPrefix(k, "_") {
			delete(vars, k)
		}
	}
	v, _ := json.Marshal(vars)
	p, _ := json.Marshal(prog)
	var run int64
	if err = s.DB.Sys.QueryRow(ctx, `INSERT INTO automation_runs(company_id,automation_id,event,entity,row_id,contact_id,title,vars,given,steps,pc,user_id,version) SELECT company_id,automation_id,event,entity,row_id,contact_id,title,$2,CASE WHEN $4=0 THEN $2::jsonb ELSE given END,$3,$4,$5,$6 FROM automation_runs WHERE id=$1 RETURNING id`, n, v, p, pc, id.User, a.Version).Scan(&run); err != nil {
		return nil, err
	}
	s.DB.Sys.Exec(ctx, "UPDATE automations SET runs=runs+1,last_run_at=now() WHERE id=$1", a.ID)
	s.audit(r, id, "ran again", "automation_runs", n, M{"run": run, "box": in.Node})
	wake(s.autoWake)
	return M{"id": run}, nil
}

func (a *automation) Enabled(ctx context.Context, s *Server) (on bool) {
	s.DB.Sys.QueryRow(ctx, "SELECT enabled FROM automations WHERE id=$1", a.ID).Scan(&on)
	return
}

// workflows lists everything that runs by itself, by what starts it: calls, chats, orders, marketing, the clock, other systems.
func (s *Server) workflows(r *http.Request, id *Ident) (any, error) {
	parts := []string{}
	add := func(perm, module, sql string) {
		if id.Can(perm) && (module == "" || allows(id.mods(), module)) {
			parts = append(parts, sql)
		}
	}
	add("api.edit", "", `SELECT CASE WHEN a.event='chat' THEN 'chat' ELSE 'automation' END AS kind,a.id,a.name,a.about,a.enabled AS on,a.event AS start,a.entity,a.graph IS NOT NULL AS canvas,(SELECT count(*) FROM automation_runs r WHERE r.automation_id=a.id AND r.started_at>now()-interval '30 days' AND coalesce(r.root_id,r.id)=r.id) AS runs,(SELECT count(*) FROM automation_runs r WHERE r.automation_id=a.id AND r.status='waiting') AS going,(SELECT count(*) FROM automation_runs r WHERE r.automation_id=a.id AND r.status='failed' AND r.started_at>now()-interval '30 days') AS failed,a.last_run_at AS last,a.last_error AS problem FROM automations a`)
	add("flows.view", "", `SELECT 'flow',f.id,f.name,'',f.published IS NOT NULL,'call.in','',true,(SELECT count(*) FROM calls c WHERE c.flow_id=f.id AND c.started_at>now()-interval '30 days'),(SELECT count(*) FROM calls c WHERE c.flow_id=f.id AND c.ended_at IS NULL AND c.started_at>now()-interval '6 hours'),0,(SELECT max(c.started_at) FROM calls c WHERE c.flow_id=f.id),'' FROM flows f`)
	add("meta.edit|outreach.edit", "meta|outreach", `SELECT 'series',q.id,q.name,'',q.enabled,'series','',false,(SELECT count(*) FROM sequence_people p WHERE p.sequence_id=q.id AND p.started_at>now()-interval '30 days'),(SELECT count(*) FROM sequence_people p WHERE p.sequence_id=q.id AND p.status='active'),0,(SELECT max(p.started_at) FROM sequence_people p WHERE p.sequence_id=q.id),'' FROM sequences q`)
	add("outreach.view", smsMod, `SELECT 'outreach',o.id,o.name,'',o.status IN ('running','scheduled'),'campaign.'||o.channel,o.kind,false,(SELECT count(*) FROM outreach_people p WHERE p.outreach_id=o.id AND p.sent_at>now()-interval '30 days' AND p.turn NOT LIKE 'test%'),(SELECT count(*) FROM outreach_people p WHERE p.outreach_id=o.id AND p.status IN ('pending','working')),(SELECT count(*) FROM outreach_people p WHERE p.outreach_id=o.id AND p.status='failed' AND p.sent_at>now()-interval '30 days'),(SELECT max(p.sent_at) FROM outreach_people p WHERE p.outreach_id=o.id),'' FROM outreach o WHERE o.kind IN ('reminder','demand') OR o.repeat<>'' OR o.status IN ('running','scheduled')`)
	add("campaigns.view", "dialer", `SELECT 'dialer',c.id,c.name,'',c.status='running','call.out','',false,(SELECT count(*) FROM calls x WHERE x.campaign_id=c.id AND x.started_at>now()-interval '30 days'),(SELECT count(*) FROM campaign_contacts p WHERE p.campaign_id=c.id AND p.status='pending'),0,(SELECT max(x.started_at) FROM calls x WHERE x.campaign_id=c.id),'' FROM campaigns c`)
	if len(parts) == 0 {
		return M{"rows": []M{}}, nil
	}
	out := M{}
	return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
		out["rows"], err = db.List(r.Context(), tx, "SELECT * FROM ("+strings.Join(parts, " UNION ALL ")+") x(kind,id,name,about,\"on\",start,entity,canvas,runs,going,failed,last,problem) ORDER BY x.\"on\" DESC,x.runs DESC,x.name")
		return
	})
}

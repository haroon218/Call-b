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

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/hours"
)

// Chat flows are workflows that begin when somebody writes. Each question is a small conversation of its own:
// dialogAsk says the first thing, dialogTake hears the answer and says the next thing, or which way the run goes on.
// The same two are used by a real chat and by the page on which a flow is tried out.

// pick is something that a customer can choose from a list.
type pick struct {
	L string            `json:"l"`           // on the button
	T string            `json:"t,omitempty"` // in full, in the text
	V map[string]string `json:"v,omitempty"`
}

var chatPhrases = map[string]map[string]string{
	"en": {"skip": "Skip", "yes": "Yes", "no": "No", "slot": "Which time suits you?", "shut": "There is no free time on that day.", "clock": "Please send a time, for example 15:30.", "who": "Who would you like to see?", "anyone": "Anyone", "day": "Which day suits you?", "time": "Which time on {{day}}?", "name": "What is your name?", "phone": "What is your phone number?", "email": "What is your email address?", "taken": "This time was taken a moment ago.",
		"done": "You are booked: {{when}}, with {{with}}. To change or cancel it: {{link}}", "find": "What are you looking for?", "item": "Which one do you like?", "nothing": "I found nothing for “{{text}}”.", "option": "Which kind of {{product}}?", "many": "How many?", "next": "In your basket: {{cart}}. Anything else?",
		"add": "Add something", "end": "That is all", "sold": "Sorry, this is sold out.", "more": "More", "most": "There are only {{n}}.",
		"choice": "Please choose one of these.", "number": "Please send a number.", "date": "Please send a day, for example 31.12.2026 or tomorrow.", "mail": "Please send an email address.", "call": "Please send a phone number.", "file": "Please send a picture or a file.", "text": "Please send an answer."},
	"es": {"skip": "Omitir", "yes": "Sí", "no": "No", "slot": "¿A qué hora le viene bien?", "shut": "Ese día no hay horas libres.", "clock": "Envíe una hora, por ejemplo 15:30.", "who": "¿Con quién quiere la cita?", "anyone": "Cualquiera", "day": "¿Qué día le viene bien?", "time": "¿A qué hora el {{day}}?", "name": "¿Cómo se llama?", "phone": "¿Cuál es su número de teléfono?", "email": "¿Cuál es su correo electrónico?", "taken": "Esta hora se acaba de ocupar.",
		"done": "Su cita: {{when}}, con {{with}}. Para cambiarla o cancelarla: {{link}}", "find": "¿Qué está buscando?", "item": "¿Cuál le gusta?", "nothing": "No he encontrado nada para «{{text}}».", "option": "¿Qué tipo de {{product}}?", "many": "¿Cuántos?", "next": "En su cesta: {{cart}}. ¿Algo más?",
		"add": "Añadir algo", "end": "Es todo", "sold": "Lo sentimos, está agotado.", "more": "Más", "most": "Solo hay {{n}}.",
		"choice": "Elija una de estas opciones, por favor.", "number": "Envíe un número, por favor.", "date": "Envíe un día, por ejemplo 31.12.2026 o mañana.", "mail": "Envíe una dirección de correo, por favor.", "call": "Envíe un número de teléfono, por favor.", "file": "Envíe una imagen o un archivo, por favor.", "text": "Envíe una respuesta, por favor."},
	"fr": {"skip": "Passer", "yes": "Oui", "no": "Non", "slot": "Quelle heure vous convient ?", "shut": "Il n'y a plus d'heure libre ce jour-là.", "clock": "Envoyez une heure, par exemple 15:30.", "who": "Avec qui souhaitez-vous prendre rendez-vous ?", "anyone": "Peu importe", "day": "Quel jour vous convient ?", "time": "À quelle heure le {{day}} ?", "name": "Quel est votre nom ?", "phone": "Quel est votre numéro de téléphone ?", "email": "Quelle est votre adresse e-mail ?", "taken": "Cette heure vient d'être prise.",
		"done": "Votre rendez-vous : {{when}}, avec {{with}}. Pour le modifier ou l'annuler : {{link}}", "find": "Que cherchez-vous ?", "item": "Lequel vous plaît ?", "nothing": "Je n'ai rien trouvé pour « {{text}} ».", "option": "Quel type de {{product}} ?", "many": "Combien ?", "next": "Dans votre panier : {{cart}}. Autre chose ?",
		"add": "Ajouter", "end": "C'est tout", "sold": "Désolé, cet article est épuisé.", "more": "Plus", "most": "Il n'en reste que {{n}}.",
		"choice": "Choisissez une de ces réponses, s'il vous plaît.", "number": "Envoyez un nombre, s'il vous plaît.", "date": "Envoyez un jour, par exemple 31.12.2026 ou demain.", "mail": "Envoyez une adresse e-mail, s'il vous plaît.", "call": "Envoyez un numéro de téléphone, s'il vous plaît.", "file": "Envoyez une image ou un fichier, s'il vous plaît.", "text": "Envoyez une réponse, s'il vous plaît."},
}

// word gives a sentence of a step: the own words of the company, otherwise ours in the language of the step.
func (x *step) word(k string, vars map[string]string) string {
	t := strings.TrimSpace(x.Phrases[k])
	if t == "" {
		if t = chatPhrases[x.Lang][k]; t == "" {
			t = chatPhrases["en"][k]
		}
	}
	return flow.Fill(t, vars)
}

var dayNames = map[string][2][]string{
	"en": {{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}, {"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}},
	"es": {{"dom", "lun", "mar", "mié", "jue", "vie", "sáb"}, {"ene", "feb", "mar", "abr", "may", "jun", "jul", "ago", "sep", "oct", "nov", "dic"}},
	"fr": {{"dim", "lun", "mar", "mer", "jeu", "ven", "sam"}, {"janv", "févr", "mars", "avr", "mai", "juin", "juil", "août", "sept", "oct", "nov", "déc"}},
}

func shortDay(t time.Time, lang string) string {
	n, ok := dayNames[lang]
	if !ok {
		n = dayNames["en"]
	}
	return fmt.Sprintf("%s %d %s", n[0][t.Weekday()], t.Day(), n[1][t.Month()-1])
}

const perPage = 9 // and one for “more”

// offer shows the page of a list that the customer is on. Names that do not fit on a button are written out in the text.
func (w *waiting) offer(text, more string) content {
	q := content{Text: text}
	l := w.Picks
	if len(l) > perPage+1 {
		if w.Page*perPage >= len(l) {
			w.Page = 0
		}
		l = l[w.Page*perPage : min((w.Page+1)*perPage, len(l))]
	}
	full := slices.ContainsFunc(l, func(p pick) bool { return p.T != "" && p.T != p.L })
	for i, p := range l {
		if full {
			q.Text += map[bool]string{true: "\n"}[i == 0] + fmt.Sprintf("\n%d. %s", i+1, first(p.T, p.L))
		}
		q.Buttons = append(q.Buttons, p.L)
	}
	if len(w.Picks) > perPage+1 {
		q.Buttons = append(q.Buttons, more)
	}
	return q
}

// names makes the buttons of a list short and different from each other.
func names(l []pick, more string) []pick {
	seen := map[string]bool{strings.ToLower(more): true}
	for i := range l {
		t := strings.Join(strings.Fields(l[i].L), " ")
		if t == "" {
			t = strconv.Itoa(i + 1)
		}
		s := cutRunes(t, 20)
		for n := 2; seen[strings.ToLower(s)]; n++ {
			end := " " + strconv.Itoa(n)
			s = strings.TrimSpace(cutRunes(t, 20-len(end))) + end
		}
		if seen[strings.ToLower(s)] = true; l[i].T == "" && s != t {
			l[i].T = t
		}
		l[i].L = s
	}
	return l
}

// choose finds what somebody means: the button, its number on this page, or words that fit only one of the whole list.
func (w *waiting) choose(text, more string) (p *pick, next bool) {
	x := step{}
	q := w.offer("", more)
	for _, b := range q.Buttons {
		x.Ways = append(x.Ways, autoWay{ID: b, Label: b})
	}
	if y := x.pickWay(text); y != nil {
		if y.Label == more && len(w.Picks) > perPage+1 {
			return nil, true
		}
		for i := range w.Picks {
			if w.Picks[i].L == y.Label {
				return &w.Picks[i], false
			}
		}
	}
	t := strings.ToLower(strings.TrimSpace(text))
	if len([]rune(t)) < 3 {
		return nil, false
	}
	for i := range w.Picks {
		if a := &w.Picks[i]; strings.ToLower(a.T) == t || strings.ToLower(a.L) == t {
			return a, false
		} else if strings.Contains(strings.ToLower(first(a.T, a.L)), t) {
			if p != nil {
				return nil, false
			}
			p = a
		}
	}
	return p, false
}

// turn is what comes after a question or an answer: another question, or the way on.
type turn struct {
	ask  *content
	port string
	note string
	set  map[string]string
	bad  bool // the answer did not fit
}

func asks(c content) turn { return turn{ask: &c} }

func (w *waiting) said(q *content) { w.Last = append([]string{q.Text}, q.Buttons...) }

// dialogAsk begins a step that talks with a customer.
func (s *Server) dialogAsk(ctx context.Context, r *autoRun, x *step, vars map[string]string, w *waiting) (turn, error) {
	switch x.Type {
	case "book":
		p, err := s.bookFor(ctx, r, x)
		if err != nil {
			return turn{}, err
		}
		w.Got = map[string]string{}
		if x.Who == "person" {
			w.Got["who"] = itoa(x.User)
		}
		return s.bookNext(ctx, r, x, p, vars, w, "")
	case "choose_products":
		return s.pickNext(ctx, r, x, vars, w, "")
	case "ask_details":
		w.Got = map[string]string{}
		return s.detailNext(ctx, r, x, vars, w, "")
	}
	if x.Answer == "list" {
		return x.listAsk(vars, w), nil
	}
	return asks(x.question(vars)), nil
}

func (x *step) listAsk(vars map[string]string, w *waiting) turn {
	v, ok := vars[x.List]
	if !ok {
		v = flow.Fill(x.List, vars)
	}
	l := []pick{}
	for _, it := range listOf(v) {
		vals := map[string]string{}
		if m, ok := it.(map[string]any); ok {
			for k, a := range m {
				if t := plain(a); len(vals) < 40 {
					vals[k] = cutRunes(t, 1000)
				}
			}
			flatten("", m, vals, 0)
		} else {
			vals["name"] = plain(it)
		}
		full := cloneMap(vars)
		for k, a := range vals {
			full["item."+k] = a
		}
		label := strings.TrimSpace(flow.Fill(first(x.Value, "{{item.name}}"), full))
		if label == "" {
			label = first(vals["title"], vals["name"], vals["number"], vals["id"])
		}
		if l = append(l, pick{L: label, V: vals}); len(l) == 90 {
			break
		}
	}
	if len(l) == 0 {
		return turn{port: "none", note: "There is nothing to choose from."}
	}
	more := x.word("more", nil)
	w.Picks = names(l, more)
	return asks(w.offer(flow.Fill(x.Text, vars), more))
}

// dialogTake hears an answer.
func (s *Server) dialogTake(ctx context.Context, r *autoRun, x *step, vars map[string]string, w *waiting, text, kind string, media M, conv int64) (turn, error) {
	if w.Got == nil {
		w.Got = map[string]string{}
	}
	if slices.Contains(dialogSteps, x.Type) && strings.TrimSpace(text) == "" && len(w.Last) > 0 { // a picture or a voice message
		return turn{ask: &content{Text: x.word("text", nil) + "\n\n" + w.Last[0], Buttons: w.Last[1:]}, bad: true}, nil
	}
	switch x.Type {
	case "book":
		p, err := s.bookFor(ctx, r, x)
		if err != nil {
			return turn{}, err
		}
		return s.bookNext(ctx, r, x, p, vars, w, text)
	case "choose_products":
		return s.pickNext(ctx, r, x, vars, w, text)
	case "ask_details":
		return s.detailNext(ctx, r, x, vars, w, text)
	}
	name := "ask." + first(x.As, "answer")
	t := turn{set: map[string]string{"ask.text": cutRunes(text, 4000), name: ""}}
	value := ""
	switch answer := first(x.Answer, "choice"); answer {
	case "choice":
		way := x.pickWay(text)
		if way == nil && x.Smart && strings.TrimSpace(text) != "" && !r.dry {
			way = s.meant(ctx, r.Company, conv, x, text)
		}
		if way != nil {
			t.port, value = "w:"+way.ID, way.Label
		}
	case "list":
		more := x.word("more", nil)
		p, next := w.choose(text, more)
		if next {
			w.Page++
			return asks(w.offer(flow.Fill(x.Text, vars), more)), nil
		}
		if p != nil {
			t.port, value = "ok", first(p.T, p.L)
			for k, v := range p.V {
				t.set[name+"."+k] = v
			}
		}
	case "file":
		if slices.Contains([]string{"image", "document", "video", "audio", "file"}, kind) {
			t.port, value = "ok", first(txt(media["file"]), txt(media["url"]), txt(media["id"]), kind)
		}
	case "text":
		if value = strings.TrimSpace(text); value != "" {
			t.port = "ok"
		}
	default:
		if value = s.understood(answer, text, s.countryOf(ctx, r.Company), s.loc(ctx, r.Company)); value != "" {
			t.port = "ok"
		}
	}
	if t.port != "" {
		if r.Contact != 0 && !r.dry && (x.Answer == "phone" || x.Answer == "email") {
			s.fillContact(ctx, r.Company, r.Contact, map[bool]string{true: value}[x.Answer == "phone"], map[bool]string{true: value}[x.Answer == "email"])
		}
		t.set[name], t.note = cutRunes(value, 4000), "Answered: "+cutRunes(value, 200)
		return t, nil
	}
	if w.Asked++; w.Asked < first0(x.Tries, 2) { // once more, in other words
		q := x.question(vars)
		if x.Answer == "list" {
			q = w.offer(flow.Fill(x.Text, vars), x.word("more", nil))
		}
		if again := flow.Fill(x.Again, vars); again != "" {
			q.Text = again
		} else {
			q.Text = x.word(first(map[string]string{"email": "mail", "phone": "call", "list": "choice"}[x.Answer], x.Answer, "choice"), vars) + "\n\n" + q.Text
		}
		return turn{ask: &q, bad: true}, nil
	}
	t.port, t.note = "other", "Wrote something else: "+cutRunes(first(text, kind), 200)
	return t, nil
}

// again is the same question once more, or the way for everything else when it was asked often enough.
func (x *step) again(w *waiting, q content, hint, text string) turn {
	if w.Asked++; w.Asked < first0(x.Tries, 3) {
		q.Text = hint + "\n\n" + q.Text
		return turn{ask: &q, bad: true}
	}
	return turn{port: "other", note: "Wrote something else: " + cutRunes(text, 200)}
}

// ── booking a time ──

func (s *Server) bookFor(ctx context.Context, r *autoRun, x *step) (*bookPage, error) {
	p, err := s.bookPage(ctx, "p.id=$1", x.Page)
	if err != nil || p.Company != r.Company || !p.On {
		return nil, errors.New("the booking page does not exist any more, or it is off")
	}
	if x.Who == "person" && !slices.Contains(p.People, x.User) {
		return nil, errors.New("this person is not on the booking page any more")
	}
	return p, nil
}

var clockWords = regexp.MustCompile(`(?i)^\s*(?:at\s+)?(\d{1,2})(?:\s*[:.h]\s*(\d{2}))?\s*(am|pm|a\.m\.|p\.m\.)?\s*$`)

// hourIn understands 15:30, 3.30 pm, 15h30 and 9.
func hourIn(t string) string {
	m := clockWords.FindStringSubmatch(t)
	if m == nil {
		return ""
	}
	h, _ := strconv.Atoi(m[1])
	n, _ := strconv.Atoi(m[2])
	if half := strings.ToLower(m[3]); half != "" {
		if h > 12 || h == 0 {
			return ""
		}
		if h %= 12; strings.HasPrefix(half, "p") {
			h += 12
		}
	}
	if h > 23 || n > 59 {
		return ""
	}
	return fmt.Sprintf("%02d:%02d", h, n)
}

// bookNext asks for what is missing for a booking: with whom, the day, the time, who it is. Then it books.
func (s *Server) bookNext(ctx context.Context, r *autoRun, x *step, p *bookPage, vars map[string]string, w *waiting, text string) (turn, error) {
	loc := hours.Zone(p.Zone)
	more := x.word("more", nil)
	show := func(stage, say string, l []pick) turn {
		w.Stage, w.Picks, w.Page = stage, names(l, more), 0
		return asks(w.offer(say, more))
	}
	free, err := p.free(ctx, s.DB.Sys, time.Now(), time.Now().AddDate(0, 0, p.Days+1), 0)
	if err != nil {
		return turn{}, err
	}
	who := func() int64 { return atoi(w.Got["who"]) }
	open := func(t freeTime) bool { return who() == 0 || slices.Contains(t.Free, who()) }
	days := func() []pick {
		l := []pick{}
		for _, t := range free {
			at := t.At.In(loc)
			if k := at.Format("2006-01-02"); open(t) && (len(l) == 0 || l[len(l)-1].V["day"] != k) {
				l = append(l, pick{L: shortDay(at, x.Lang), V: map[string]string{"day": k}})
			}
		}
		return l
	}
	times := func(day string) []pick {
		l := []pick{}
		for _, t := range free {
			if at := t.At.In(loc); open(t) && at.Format("2006-01-02") == day {
				l = append(l, pick{L: at.Format("15:04"), V: map[string]string{"at": t.At.UTC().Format(time.RFC3339)}})
			}
		}
		return l
	}
	hint := ""
	if text != "" { // the answer to the question before
		q := w.offer(x.Text, more)
		var got *pick
		switch w.Stage {
		case "who", "day", "time":
			var next bool
			if w.Stage == "time" && !w.Plain {
				if c := hourIn(text); c != "" {
					if i := slices.IndexFunc(w.Picks, func(a pick) bool { return a.L == c }); i >= 0 {
						got = &w.Picks[i]
					}
				}
			}
			if got == nil {
				got, next = w.choose(text, more)
			}
			if got == nil && !next && w.Stage != "who" {
				if d := dayIn(text, time.Now().In(loc)); d != "" { // a day in words, also when the question was about the time
					if i := slices.IndexFunc(days(), func(a pick) bool { return a.V["day"] == d }); i >= 0 {
						delete(w.Got, "at")
						w.Got["day"], w.Asked = d, 0
						w.Stage = ""
						break
					}
				}
			}
			if next {
				w.Page++
			}
			if got == nil {
				say := x.word(w.Stage, map[string]string{"day": dayLabel(w.Got["day"], loc, x.Lang)})
				if w.Stage == "day" && strings.TrimSpace(x.Text) != "" {
					say = flow.Fill(x.Text, vars)
				}
				if q = w.offer(say, more); next {
					return asks(q), nil
				}
				return x.again(w, q, x.word("choice", nil), text), nil
			}
			for k, v := range got.V {
				w.Got[k] = v
			}
			w.Asked = 0
		case "name", "phone", "email":
			v := strings.TrimSpace(text)
			if w.Stage == "name" {
				if v = cutRunes(line(v), 120); len([]rune(v)) < 2 {
					v = ""
				}
			} else {
				v = s.understood(w.Stage, text, s.countryOf(ctx, p.Company), loc)
			}
			if v == "" {
				return x.again(w, content{Text: x.word(w.Stage, vars)}, x.word(map[string]string{"name": "text", "phone": "call", "email": "mail"}[w.Stage], nil), text), nil
			}
			w.Got[w.Stage], w.Asked = v, 0
		}
	}
	none := turn{port: "none", note: "There is no free time."}
	for range 3 {
		if x.Who == "ask" && w.Got["who"] == "" && len(p.People) > 1 {
			l := []pick{{L: x.word("anyone", nil), V: map[string]string{"who": "0"}}}
			rows, err := s.DB.Sys.Query(ctx, "SELECT id,name FROM users WHERE id=ANY($1) ORDER BY name", p.People)
			if err != nil {
				return turn{}, err
			}
			var n int64
			var name string
			if _, err = pgx.ForEachRow(rows, []any{&n, &name}, func() error {
				if slices.ContainsFunc(free, func(t freeTime) bool { return slices.Contains(t.Free, n) }) {
					l = append(l, pick{L: name, V: map[string]string{"who": itoa(n)}})
				}
				return nil
			}); err != nil {
				return turn{}, err
			}
			if len(l) < 2 {
				return none, nil
			}
			return show("who", hint+x.word("who", vars), l), nil
		}
		if w.Got["at"] == "" {
			l := times(w.Got["day"])
			if len(l) > 0 {
				return show("time", hint+x.word("time", map[string]string{"day": dayLabel(w.Got["day"], loc, x.Lang)}), l), nil
			}
			if l = days(); len(l) == 0 {
				return none, nil
			}
			return show("day", hint+first(strings.TrimSpace(flow.Fill(x.Text, vars)), x.word("day", vars)), l), nil
		}
		g := guest{Name: first(w.Got["name"], vars["name"]), Phone: first(w.Got["phone"], vars["phone"]), Email: first(w.Got["email"], vars["email"]), Zone: p.Zone}
		if g.Name == g.Phone {
			g.Name = w.Got["name"]
		}
		for _, k := range []string{"name", "phone", "email"} {
			if k == "name" && g.Name == "" || k == "phone" && g.Phone == "" && (p.NeedPhone || !p.NeedEmail) || k == "email" && g.Email == "" && g.Phone == "" && p.NeedEmail {
				w.Stage, w.Picks = k, nil
				return asks(content{Text: x.word(k, vars)}), nil
			}
		}
		at, err := time.Parse(time.RFC3339, w.Got["at"])
		if err != nil {
			return turn{}, err
		}
		local := at.In(loc)
		set := map[string]string{"meeting.at": local.Format("2006-01-02 15:04"), "meeting.when": shortDay(local, x.Lang) + ", " + local.Format("15:04"), "meeting.place": p.PlaceText}
		if r.dry {
			if set["meeting.with"] = "…"; who() != 0 {
				var name string
				s.DB.Sys.QueryRow(ctx, "SELECT name FROM users WHERE id=$1 AND company_id=$2", who(), r.Company).Scan(&name)
				set["meeting.with"] = name
			}
			set["meeting.link"] = s.Cfg.PublicURL + "/booked/…"
			return turn{port: "ok", note: "Books " + set["meeting.when"], set: set, ask: &content{Text: x.word("done", map[string]string{"when": set["meeting.when"], "with": set["meeting.with"], "link": set["meeting.link"]})}}, nil
		}
		if !s.limits.ok("chat-booking:"+itoa(r.Company)+":"+first(vars["conversation_id"], g.Phone), 6, 24*time.Hour) {
			return turn{}, errors.New("this customer booked too often today")
		}
		if l, e := p.free(ctx, s.DB.Sys, at.Add(-time.Minute), at.Add(time.Minute), 0); e != nil {
			return turn{}, e
		} else if len(l) > 0 && open(l[0]) {
			if r.Contact == 0 {
				in := leadIn{Name: g.Name, Phone: g.Phone, Email: g.Email}
				if p.Tag != "" {
					in.Tags = []string{p.Tag}
				}
				if r.Contact, _, err = s.lead(ctx, r.Company, "api", in); err != nil {
					return turn{}, err
				}
				s.DB.Sys.Exec(ctx, "UPDATE automation_runs SET contact_id=$2 WHERE id=$1", r.ID, r.Contact)
				s.DB.Sys.Exec(ctx, "UPDATE conversations SET contact_id=$2 WHERE id=$1 AND company_id=$3 AND contact_id IS NULL", atoi(vars["conversation_id"]), r.Contact, r.Company)
			} else {
				s.fillContact(ctx, r.Company, r.Contact, g.Phone, g.Email)
			}
			if p.Tag != "" {
				s.DB.Sys.Exec(ctx, "UPDATE contacts SET tags=array_append(tags,$2) WHERE id=$1 AND NOT $2=ANY(tags)", r.Contact, p.Tag)
			}
			m, e := s.bookTime(ctx, p, at, who(), g, r.Contact, nil)
			if e == nil {
				set["meeting.id"], set["meeting.with"], set["meeting.link"], set["meeting.place"] = itoa(m.ID), m.Host, s.Cfg.PublicURL+"/booked/"+m.Code, m.Place
				return turn{port: "ok", note: "Booked: " + set["meeting.when"] + ", " + m.Host, set: set, ask: &content{Text: x.word("done", map[string]string{"when": set["meeting.when"], "with": m.Host, "link": set["meeting.link"]})}}, nil
			}
			if !errors.Is(e, errTaken) {
				return turn{}, e
			}
		}
		// Somebody was faster.
		delete(w.Got, "at")
		hint = x.word("taken", nil) + "\n\n"
		if free, err = p.free(ctx, s.DB.Sys, time.Now(), time.Now().AddDate(0, 0, p.Days+1), 0); err != nil {
			return turn{}, err
		}
	}
	return none, nil
}

// fillContact keeps the number and the address that a customer gives, when the contact has none and nobody else has it.
func (s *Server) fillContact(ctx context.Context, company, contact int64, phone, email string) {
	for _, v := range [][2]string{{"phone", phone}, {"email", email}} {
		if v[1] == "" {
			continue
		}
		if _, err := s.DB.Sys.Exec(ctx, "UPDATE contacts SET "+v[0]+"=$3 WHERE id=$1 AND company_id=$2 AND coalesce("+v[0]+",'')='' AND NOT EXISTS (SELECT 1 FROM contacts o WHERE o.company_id=$2 AND o."+v[0]+"=$3)", contact, company, v[1]); err != nil {
			slog.Info("contact of a chat", "err", err)
		}
	}
}

func dayLabel(key string, loc *time.Location, lang string) string {
	t, err := time.ParseInLocation("2006-01-02", key, loc)
	if err != nil {
		return ""
	}
	return shortDay(t, lang)
}

// ── choosing products ──

type basket struct {
	ID      string  `json:"id"`
	Variant string  `json:"variant,omitempty"`
	SKU     string  `json:"sku,omitempty"`
	Name    string  `json:"name"`
	Qty     int     `json:"qty"`
	Price   float64 `json:"price"`
	Money   string  `json:"currency"`
}

func basketText(l []basket) (text string, total float64, money string) {
	p := []string{}
	for _, b := range l {
		p = append(p, fmt.Sprintf("%d × %s", b.Qty, b.Name))
		total += b.Price * float64(b.Qty)
		money = b.Money
	}
	total = math.Round(total*100) / 100
	return strings.Join(p, ", ") + " (" + cash(total, money) + ")", total, money
}

// pickNext lets a customer look for products, choose them and say how many. Prices and stock come from the shop.
func (s *Server) pickNext(ctx context.Context, r *autoRun, x *step, vars map[string]string, w *waiting, text string) (turn, error) {
	svc, err := s.service(ctx, r.Company, x.Service)
	if err != nil || svc.Kind != "order" {
		return turn{}, errors.New("this kind of order does not exist any more")
	}
	most := max(svc.MaxQty, 1)
	more := x.word("more", nil)
	show := func(stage, say string, l []pick) turn {
		w.Stage, w.Picks, w.Page = stage, names(l, more), 0
		return asks(w.offer(say, more))
	}
	begin := func(hint string) (turn, error) {
		l := []pick{}
		if x.Choices != nil {
			for _, c := range x.Choices {
				l = append(l, pick{L: c, V: map[string]string{"q": c}})
			}
		} else {
			rows, err := s.DB.Sys.Query(ctx, "SELECT i.category FROM shop_items i JOIN chat_shops h ON h.id=i.shop_id AND h.enabled WHERE i.company_id=$1 AND i.shop_id=ANY($2) AND NOT i.hidden AND i.available AND i.category<>'' GROUP BY 1 ORDER BY count(*) DESC,1 LIMIT 27", r.Company, svc.Shops)
			if err != nil {
				return turn{}, err
			}
			cats, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return turn{}, err
			}
			for _, c := range cats {
				l = append(l, pick{L: c, V: map[string]string{"cat": c}})
			}
		}
		return show("find", hint+first(strings.TrimSpace(flow.Fill(x.Text, vars)), x.word("find", vars)), l), nil
	}
	list := func(items []shopItem) turn {
		l := []pick{}
		for _, i := range items {
			price, from := i.Price, ""
			for k, v := range i.Variants {
				if k == 0 || v.Price < price {
					price = v.Price
				}
			}
			if slices.ContainsFunc(i.Variants, func(v variant) bool { return v.Price != price }) {
				from = "≥ "
			}
			l = append(l, pick{L: i.Name, T: i.Name + ", " + from + cash(price, i.Money), V: map[string]string{"item": itoa(i.ID)}})
		}
		return show("item", x.word("item", vars), l)
	}
	look := func(q, cat string) (turn, bool, error) {
		var items []shopItem
		var err error
		if cat != "" {
			items, err = s.items(ctx, "JOIN chat_shops s ON s.id=i.shop_id AND s.enabled WHERE i.company_id=$1 AND i.shop_id=ANY($2) AND NOT i.hidden AND i.available AND i.category=$3 ORDER BY i.name LIMIT 45", r.Company, svc.Shops, cat)
		} else {
			if items, err = s.searchItems(ctx, r.Company, svc.Shops, q, 30); err == nil {
				items = slices.DeleteFunc(items, func(i shopItem) bool { return !i.Available })
			}
		}
		if err != nil || len(items) == 0 {
			return turn{}, false, err
		}
		return list(items), true, nil
	}
	askMany := func() turn {
		w.Stage, w.Picks = "many", nil
		q := content{Text: x.word("many", vars), Buttons: []string{"1", "2", "3"}[:min(most, 3)]}
		return asks(q)
	}
	current := func() (*shopItem, error) {
		l, err := s.items(ctx, "JOIN chat_shops s ON s.id=i.shop_id AND s.enabled WHERE i.company_id=$1 AND i.id=$2 AND i.shop_id=ANY($3) AND NOT i.hidden", r.Company, atoi(w.Got["item"]), svc.Shops)
		if err != nil || len(l) == 0 {
			return nil, err
		}
		s.fresh(ctx, &l[0])
		return &l[0], nil
	}
	if text == "" && w.Stage == "" {
		w.Got = map[string]string{}
		if q := strings.TrimSpace(flow.Fill(x.Value, vars)); q != "" { // what the customer said before
			if t, ok, err := look(q, ""); err != nil || ok {
				return t, err
			}
		}
		return begin("")
	}
	var p *pick
	if w.Stage != "many" {
		var next bool
		if p, next = w.choose(text, more); next {
			w.Page++
			say := map[string]string{"find": first(strings.TrimSpace(flow.Fill(x.Text, vars)), x.word("find", vars)), "item": x.word("item", vars), "option": x.word("option", map[string]string{"product": w.Got["name"]}), "next": x.word("next", vars)}[w.Stage]
			return asks(w.offer(say, more)), nil
		}
	}
	if (w.Stage == "find" || w.Stage == "item") && p == nil { // other words: look again
		t, ok, err := look(text, "")
		if err != nil {
			return turn{}, err
		}
		if ok {
			w.Asked = 0
			return t, nil
		}
		if w.Asked++; w.Asked >= first0(x.Tries, 3) {
			if len(w.Cart) > 0 {
				return s.basketDone(w), nil
			}
			return turn{port: "none", note: "Found nothing for: " + cutRunes(text, 200), set: map[string]string{"ask.text": cutRunes(text, 4000)}}, nil
		}
		t, err = begin(x.word("nothing", map[string]string{"text": cutRunes(text, 80)}) + "\n\n")
		t.bad = true
		return t, err
	}
	switch w.Stage {
	case "find":
		t, ok, err := look(p.V["q"], p.V["cat"])
		if err != nil {
			return turn{}, err
		}
		if !ok {
			return begin(x.word("nothing", map[string]string{"text": p.L}) + "\n\n")
		}
		w.Asked = 0
		return t, nil
	case "item":
		w.Got["item"], w.Asked = p.V["item"], 0
		i, err := current()
		if err != nil {
			return turn{}, err
		}
		if i == nil || !i.Available {
			return begin(x.word("sold", nil) + "\n\n")
		}
		w.Got["name"] = i.Name
		delete(w.Got, "variant")
		l := []pick{}
		for _, v := range i.Variants {
			if v.Available && (v.Stock == nil || *v.Stock > 0) {
				l = append(l, pick{L: v.Name, T: v.Name + ", " + cash(v.Price, i.Money), V: map[string]string{"variant": v.ID}})
			}
		}
		if len(i.Variants) > 0 && len(l) == 0 {
			return begin(x.word("sold", nil) + "\n\n")
		}
		if len(l) == 1 {
			w.Got["variant"] = l[0].V["variant"]
		} else if len(l) > 1 {
			return show("option", x.word("option", map[string]string{"product": i.Name}), l), nil
		}
		return askMany(), nil
	case "option":
		if p == nil {
			return x.again(w, w.offer(x.word("option", map[string]string{"product": w.Got["name"]}), more), x.word("choice", nil), text), nil
		}
		w.Got["variant"], w.Asked = p.V["variant"], 0
		return askMany(), nil
	case "many":
		n, _ := strconv.Atoi(s.understood("number", text, "", time.UTC))
		if n < 1 {
			return x.again(w, *askMany().ask, x.word("number", nil), text), nil
		}
		i, err := current()
		if err != nil {
			return turn{}, err
		}
		if i == nil || !i.Available {
			return begin(x.word("sold", nil) + "\n\n")
		}
		b := basket{ID: i.External, SKU: i.SKU, Name: i.Name, Qty: n, Price: i.Price, Money: i.Money}
		left := i.Stock
		for _, v := range i.Variants {
			if v.ID == w.Got["variant"] {
				b.Variant, b.Name, b.Price, left = v.ID, i.Name+" ("+v.Name+")", v.Price, v.Stock
			}
		}
		at := slices.IndexFunc(w.Cart, func(c basket) bool { return c.ID == b.ID && c.Variant == b.Variant })
		if at >= 0 {
			n += w.Cart[at].Qty
		}
		limit := most
		if left != nil {
			limit = min(limit, *left)
		}
		if n > limit {
			return x.again(w, *askMany().ask, x.word("most", map[string]string{"n": strconv.Itoa(limit)}), text), nil
		}
		if at >= 0 {
			w.Cart[at].Qty = n
		} else {
			w.Cart = append(w.Cart, b)
		}
		if w.Asked = 0; x.One || len(w.Cart) >= 30 {
			return s.basketDone(w), nil
		}
		say, _, _ := basketText(w.Cart)
		return show("next", x.word("next", map[string]string{"cart": say}), []pick{{L: x.word("end", nil), V: map[string]string{"end": "1"}}, {L: x.word("add", nil)}}), nil
	case "next":
		if p == nil { // they may say at once what else they want
			if t, ok, err := look(text, ""); err != nil || ok {
				return t, err
			}
			say, _, _ := basketText(w.Cart)
			return x.again(w, w.offer(x.word("next", map[string]string{"cart": say}), more), x.word("choice", nil), text), nil
		}
		if p.V["end"] != "" {
			return s.basketDone(w), nil
		}
		return begin("")
	}
	return begin("")
}

func (s *Server) basketDone(w *waiting) turn {
	text, total, money := basketText(w.Cart)
	b, _ := json.Marshal(w.Cart)
	n := 0
	for _, c := range w.Cart {
		n += c.Qty
	}
	return turn{port: "ok", note: text, set: map[string]string{"cart.list": string(b), "cart.text": text, "cart.total": strconv.FormatFloat(total, 'f', 2, 64), "cart.currency": money, "cart.count": strconv.Itoa(n)}}
}

// ── what an order, a booking or a request needs ──

var dialogSteps = []string{"book", "choose_products", "ask_details"}

// detailNext goes through the questions of a chat service. What is known already is not asked again.
func (s *Server) detailNext(ctx context.Context, r *autoRun, x *step, vars map[string]string, w *waiting, text string) (turn, error) {
	svc, err := s.service(ctx, r.Company, x.Service)
	if err != nil {
		return turn{}, errors.New("this kind of order or request does not exist any more")
	}
	more, skip := x.word("more", nil), x.word("skip", nil)
	field := func(key string) *serviceField {
		i := slices.IndexFunc(svc.Fields, func(f serviceField) bool { return f.Key == key })
		if i < 0 {
			return nil
		}
		return &svc.Fields[i]
	}
	data := func() map[string]string { // answers, without the marks for what was skipped
		m := map[string]string{}
		for k, v := range w.Got {
			if v != "" {
				m[k] = v
			}
		}
		return m
	}
	if text == "" && w.Stage == "" {
		for k, v := range map[string]string{"name": vars["name"], "phone": vars["phone"], "email": vars["email"], "address": vars["contact.address"], "city": vars["city"]} {
			if f := field(k); f != nil && v != "" && !(k == "name" && v == vars["phone"]) {
				if v, err := s.checked(ctx, svc, *f, v); err == nil && v != "" {
					w.Got[k] = v
				}
			}
		}
		for k, v := range x.Values { // what earlier steps found out
			if f := field(k); f != nil {
				if v, err := s.checked(ctx, svc, *f, flow.Fill(v, vars)); err == nil && v != "" {
					w.Got[k] = v
				}
			}
		}
	}
	ask := func(f *serviceField, hint string) (turn, error) {
		w.Stage, w.Picks, w.Page = f.Key, nil, 0
		say := strings.TrimSpace(flow.Fill(x.Phrases["q."+f.Key], vars))
		if say == "" {
			if own := chatPhrases["en"][f.Key]; own != "" && slices.Contains([]string{"name", "phone", "email"}, f.Key) {
				say = x.word(f.Key, vars)
			} else if say = strings.TrimSpace(f.Label); say != "" && !strings.HasSuffix(say, "?") {
				say += "?"
			}
		}
		l := []pick{}
		switch {
		case svc.Kind == "booking" && f.Key == "day":
			if x.Phrases["q.day"] == "" {
				say = x.word("day", vars)
			}
			loc := hours.Zone(svc.Zone)
			for i, d := 0, time.Now().In(loc); i <= svc.Days && i < 45 && len(l) < 14; i++ {
				day := d.AddDate(0, 0, i)
				if free, why := s.slots(ctx, svc, day.Format("2006-01-02")); why == "" && len(free) > 0 {
					l = append(l, pick{L: shortDay(day, x.Lang), V: map[string]string{"v": day.Format("2006-01-02")}})
				}
			}
			if len(l) == 0 {
				return turn{port: "none", note: "There is no free time."}, nil
			}
		case svc.Kind == "booking" && f.Key == "time":
			if x.Phrases["q.time"] == "" {
				say = x.word("slot", vars)
			}
			free, _ := s.slots(ctx, svc, w.Got["day"])
			for _, t := range free {
				l = append(l, pick{L: t.at.Format("15:04"), V: map[string]string{"v": t.at.Format("15:04")}})
			}
			if len(l) == 0 {
				return turn{port: "none", note: "There is no free time."}, nil
			}
		case f.Kind == "choice":
			for _, o := range f.Options {
				l = append(l, pick{L: o, V: map[string]string{"v": o}})
			}
		case f.Kind == "yesno":
			l = []pick{{L: x.word("yes", nil), V: map[string]string{"v": "yes"}}, {L: x.word("no", nil), V: map[string]string{"v": "no"}}}
		}
		if !f.Required {
			l = append(l, pick{L: skip, V: map[string]string{"v": ""}})
		}
		if len(l) > 0 {
			w.Picks = names(l, more)
			return asks(w.offer(hint+say, more)), nil
		}
		return asks(content{Text: hint + say}), nil
	}
	hint := ""
	if f := field(w.Stage); text != "" && f != nil {
		p, next := w.choose(text, more)
		if next {
			w.Page++
			return asks(w.offer(strings.SplitN(w.Last[0], "\n\n", 2)[0], more)), nil
		}
		v, ok := "", false
		if p != nil {
			v, ok = p.V["v"], true
		} else if f.Kind == "date" && svc.Kind == "booking" && f.Key == "day" {
			if d := dayIn(text, time.Now().In(hours.Zone(svc.Zone))); d != "" {
				if free, why := s.slots(ctx, svc, d); why == "" && len(free) > 0 {
					v, ok = d, true
				} else {
					hint = x.word("shut", nil)
				}
			}
		} else if f.Kind == "time" {
			if v = hourIn(text); v != "" {
				ok = svc.Kind != "booking" || slices.ContainsFunc(w.Picks, func(p pick) bool { return p.V["v"] == v })
			}
		} else if f.Kind != "choice" && f.Kind != "yesno" {
			v = text
			if slices.Contains([]string{"number", "phone", "email", "date"}, f.Kind) {
				v = s.understood(f.Kind, text, s.countryOf(ctx, r.Company), s.loc(ctx, r.Company))
			}
			if v, err = s.checked(ctx, svc, *f, v); err == nil && v != "" {
				ok = true
			}
		}
		if !ok {
			if w.Asked++; w.Asked >= first0(x.Tries, 3) {
				return turn{port: "other", note: "Wrote something else: " + cutRunes(text, 200), set: map[string]string{"ask.text": cutRunes(text, 4000)}}, nil
			}
			hint = first(hint, x.word(first(map[string]string{"email": "mail", "phone": "call", "yesno": "choice", "time": "clock"}[f.Kind], f.Kind), nil))
			t, err := ask(f, hint+"\n\n")
			t.bad = true
			return t, err
		}
		w.Got[w.Stage], w.Asked = v, 0
	}
	for i := range svc.Fields {
		f := &svc.Fields[i]
		if _, done := w.Got[f.Key]; !done && f.asked(data()) {
			return ask(f, "")
		}
	}
	t := turn{port: "ok", set: map[string]string{}}
	l := []string{}
	for _, f := range svc.Fields {
		if v := w.Got[f.Key]; v != "" && f.asked(data()) {
			t.set["form."+f.Key] = v
			l = append(l, f.Label+": "+v)
		}
	}
	t.set["form.text"], t.note = strings.Join(l, "\n"), strings.Join(l, ", ")
	if r.Contact != 0 && !r.dry {
		s.fillContact(ctx, r.Company, r.Contact, w.Got["phone"], w.Got["email"])
	}
	return t, nil
}

// serve hands an order or request over to the same place where the AI and the team hand in theirs:
// with the words of the service, the payment link, the call to confirm, the tag and the deal.
func (s *Server) serve(ctx context.Context, r *autoRun, svc *service, d *draft, vars map[string]string) (int64, error) {
	a, c, err := s.chatOf(ctx, r, vars)
	if err != nil {
		return 0, err
	}
	d.Conv = c.id
	if err = s.keepDraft(ctx, r.Company, d, 0, 0); err != nil {
		return 0, err
	}
	id, again, err := s.finish(ctx, a, c, svc, d, "flow", 0)
	if err != nil {
		return 0, err
	}
	if again || id == 0 {
		s.DB.Sys.Exec(ctx, "DELETE FROM chat_drafts WHERE id=$1", d.ID)
		return 0, errors.New("something changed in the meantime: " + strings.Join(append(d.Problems, d.Missing...), " "))
	}
	if r.Contact == 0 && c.contact != nil {
		r.Contact = *c.contact
		s.DB.Sys.Exec(ctx, "UPDATE automation_runs SET contact_id=$2 WHERE id=$1", r.ID, r.Contact)
	}
	return id, nil
}

// ── saying something ──

// chatStep writes into the chat and does not wait for an answer.
func (s *Server) chatStep(ctx context.Context, r *autoRun, x *step, vars map[string]string, say func(string)) error {
	q := content{Text: flow.Fill(x.Text, vars)}
	if u := strings.TrimSpace(flow.Fill(x.URL, vars)); u != "" {
		q.Link = [2]string{first(x.LinkText, "Open"), u}
	}
	if x.File != 0 {
		f, err := s.fileOf(ctx, r.Company, x.File)
		if err != nil {
			return errors.New("the file does not exist any more")
		}
		q.File = f
	}
	if r.dry {
		r.says(q)
		say(first(q.Text, "A file"))
		return nil
	}
	a, c, err := s.chatOf(ctx, r, vars)
	if err != nil {
		return err
	}
	if _, err = c.window(a.Channel, false); err != nil {
		return err
	}
	if err = s.post(ctx, a, c, q, "", nil); err == nil {
		say(first(q.Text, "Sent a file."))
	}
	return err
}

// says keeps what a flow would write, for the page on which it is tried out.
func (r *autoRun) says(q content) {
	if r.talk == nil {
		return
	}
	m := M{"who": "flow", "text": q.Text}
	if len(q.Buttons) > 0 {
		m["buttons"] = q.Buttons
	}
	if q.Link[1] != "" {
		m["link"] = q.Link
	}
	if q.File != nil {
		m["file"] = M{"name": q.File.Name, "mime": q.File.Mime, "token": q.File.Token}
	}
	*r.talk = append(*r.talk, m)
}

// ── the start ──

var chatStarts = []string{"new", "quiet", "words", "any"}

func (t *autoTrigger) checkChat() error {
	if !slices.Contains(chatStarts, t.When) {
		return badField("trigger", "Choose when the chat flow begins.")
	}
	l := slices.DeleteFunc(slices.Clone(t.Words), func(w string) bool { return plainText(w) == "" })
	if t.When == "words" && len(l) == 0 {
		return badField("trigger", "Add the words that start the chat flow.")
	}
	if len(t.Words) > 100 || len(t.Restart) > 20 || len(t.Human) > 20 || t.Quiet < 0 || t.Quiet > 8760 || !slices.Contains([]string{"", "contains", "exact", "starts"}, t.How) || !slices.Contains([]string{"", "open", "closed"}, t.Hours) {
		return badField("trigger", "The start is not in the right format.")
	}
	if t.Hours != "" && t.Schedule == 0 {
		return badField("trigger", "Choose the opening hours.")
	}
	return nil
}

func isOneOf(l []string, text string) bool {
	t := plainText(text)
	return t != "" && slices.ContainsFunc(l, func(w string) bool { return plainText(w) == t })
}

// begins says whether this message starts the flow. gap is how long the customer was quiet before.
func (t *autoTrigger) begins(text string, isNew bool, gap time.Duration) bool {
	switch t.When {
	case "new":
		return isNew
	case "quiet":
		return isNew || gap >= time.Duration(first0(t.Quiet, 24))*time.Hour
	case "words":
		r := rule{Words: t.Words, Match: t.How}
		return r.fits(text)
	case "any":
		return true
	}
	return false
}

func (s *Server) inHours(ctx context.Context, company int64, t *autoTrigger) bool {
	if t.Hours == "" {
		return true
	}
	var tz string
	var weekly map[string][][2]string
	var special []string
	if s.DB.Sys.QueryRow(ctx, "SELECT coalesce(nullif(timezone,''),(SELECT timezone FROM companies WHERE id=company_id)),weekly,special_days(schedules) FROM schedules WHERE id=$1 AND company_id=$2", t.Schedule, company).Scan(&tz, &weekly, &special) != nil {
		return false
	}
	h := hours.New(tz, weekly, special)
	return h.Open(time.Now()) == (t.Hours == "open")
}

// chatFlow starts the first chat flow that fits. words are looked at before the answers to certain words, the others after them.
func (s *Server) chatFlow(ctx context.Context, a *metaAccount, c *conv, text string, isNew, words bool) bool {
	l, err := s.autoList(ctx, "a.company_id=$1 AND a.event='chat' AND a.enabled AND (a.trigger->>'when'='words')=$2 ORDER BY CASE a.trigger->>'when' WHEN 'new' THEN 0 WHEN 'quiet' THEN 1 ELSE 2 END,a.position,a.id", a.Company, words)
	if err != nil {
		slog.Error("chat flows", "err", err)
		return false
	}
	if len(l) == 0 || c.kind != "dm" {
		return false
	}
	gap := 365 * 24 * time.Hour
	var before *time.Time
	var many int
	s.DB.Sys.QueryRow(ctx, "SELECT (SELECT created_at FROM messages WHERE conversation_id=$1 AND kind<>'note' ORDER BY id DESC OFFSET 1 LIMIT 1),(SELECT count(*) FROM automation_runs WHERE conversation_id=$1 AND event='chat' AND started_at>now()-interval '1 hour')", c.id).Scan(&before, &many)
	if before != nil {
		gap = time.Since(*before)
	}
	if many >= 30 { // two machines that answer each other
		return false
	}
	for i := range l {
		t := &l[i].Trigger
		if len(t.Accounts) > 0 && !slices.Contains(t.Accounts, a.ID) || !t.begins(text, isNew, gap) || !s.inHours(ctx, a.Company, t) {
			continue
		}
		if s.chatBegin(ctx, &l[i], a, c, text) {
			return true
		}
	}
	return false
}

func (s *Server) chatBegin(ctx context.Context, f *automation, a *metaAccount, c *conv, text string) bool {
	vars := map[string]string{"conversation_id": itoa(c.id), "channel": a.Channel, "account": a.name(ctx, s), "text": cutRunes(text, 4000), "name": c.name}
	if a.Channel == "whatsapp" || a.Channel == "sms" {
		vars["phone"] = c.peer
	}
	contact := int64(0)
	if c.contact != nil {
		contact = *c.contact
	}
	s.DB.Sys.Exec(ctx, "UPDATE conversations SET ai_due_at=NULL WHERE id=$1", c.id)
	n, err := s.autoStart(ctx, f, "", 0, contact, vars, 0, 0)
	if err != nil {
		slog.Warn("chat flow", "flow", f.ID, "err", err)
	}
	return n != 0
}

// chatLive finds the flow that talks in this chat at the moment.
func (s *Server) chatLive(ctx context.Context, conv int64) (run, auto int64, asks bool) {
	s.DB.Sys.QueryRow(ctx, "SELECT r.id,r.automation_id,r.status='waiting' FROM automation_runs r JOIN automations a ON a.id=r.automation_id AND a.enabled WHERE r.conversation_id=$1 AND r.event='chat' AND (r.status IN ('ready','running') AND r.touched_at>now()-interval '10 minutes' OR r.status='waiting' AND r.wait_event='ask.chat') ORDER BY r.id DESC LIMIT 1", conv).Scan(&run, &auto, &asks)
	return
}

// chatEnd ends the flows of a chat, because a person goes on with it or the customer wants to begin again.
func (s *Server) chatEnd(ctx context.Context, conv int64, why string) {
	s.DB.Sys.Exec(ctx, "UPDATE automation_runs SET status='stopped',ended_at=now(),wait_event='',wait_ref='',wake_at=NULL,error='',log=log||jsonb_build_array(jsonb_build_object('at',now(),'p','','type','stop','ok',true,'text',$2::text)) WHERE conversation_id=$1 AND event='chat' AND status IN ('ready','running','waiting')", conv, why)
}

// chatWords hears the words that always work while a flow talks: begin again, or a person please.
func (s *Server) chatWords(ctx context.Context, a *metaAccount, c *conv, text string) bool {
	_, auto, _ := s.chatLive(ctx, c.id)
	if auto == 0 {
		return false
	}
	l, err := s.autoList(ctx, "a.id=$1", auto)
	if err != nil || len(l) == 0 {
		return false
	}
	f := &l[0]
	switch {
	case isOneOf(f.Trigger.Human, text):
		s.chatEnd(ctx, c.id, "The customer wants to talk to a person.")
		if err = s.handOver(ctx, a, c, &agent{}, "The customer wants to talk to a person.", "", flow.Fill(f.Trigger.HumanText, map[string]string{"name": c.name})); err != nil {
			slog.Warn("chat flow", "err", err)
		}
		return true
	case isOneOf(f.Trigger.Restart, text):
		s.chatEnd(ctx, c.id, "The customer began again.")
		return s.chatBegin(ctx, f, a, c, text)
	}
	return false
}

// ── trying it out ──

type autoTalk struct {
	autoDraft
	Says []string `json:"says"`
}

// autoTalking plays a chat with a flow that is not saved yet: the page sends everything that the person wrote so far.
func (s *Server) autoTalking(r *http.Request, id *Ident) (any, error) {
	var in autoTalk
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if in.Graph == nil || len(in.Graph.Nodes) > maxNodes || len(in.Says) == 0 || len(in.Says) > 200 {
		return nil, bad("Write something first.")
	}
	ctx, a := r.Context(), in.rule(id.Company)
	talk := []M{{"who": "me", "text": in.Says[0]}}
	vars := map[string]string{"text": in.Says[0], "channel": "web", "account": "Test"}
	run := &autoRun{Company: id.Company, Auto: in.ID, Name: a.Name, Event: a.Event, Contact: in.Contact, Vars: vars, Prog: a.program(), dry: true, talk: &talk, script: in.Says[1:]}
	eng := s.engine(ctx, id.Company, "Automation: "+a.Name, 1)
	full := cloneMap(vars)
	s.contactVars(ctx, eng, in.Contact, full)
	fits := a.Event != "chat" || a.Trigger.begins(in.Says[0], true, 365*24*time.Hour)
	ok, _, err := s.holds(ctx, eng, a.Conds, a.Match, "", 0, in.Contact, full)
	if err != nil {
		return nil, bad(inWords(err) + ".")
	}
	s.dryRun(ctx, eng, run)
	if run.Log == nil {
		run.Log = []M{}
	}
	return M{"starts": ok && fits, "talk": talk, "log": run.Log, "waits": run.hold}, nil
}

// dryTalk plays a question with the answers that were given. Without a next answer it stops there.
func (s *Server) dryTalk(ctx context.Context, r *autoRun, x *step, vars map[string]string, say func(string)) (string, error) {
	w := &waiting{}
	t, err := s.dialogAsk(ctx, r, x, vars, w)
	for n := 0; n < 200; n++ {
		if err != nil {
			return "", err
		}
		if t.ask != nil {
			w.said(t.ask)
			r.says(*t.ask)
		}
		if t.port != "" {
			for k, v := range t.set {
				r.Vars[k] = v
			}
			say(t.note)
			return t.port, nil
		}
		if len(r.script) == 0 {
			r.hold = true
			return "-", nil
		}
		text := r.script[0]
		r.script = r.script[1:]
		*r.talk = append(*r.talk, M{"who": "me", "text": text})
		t, err = s.dialogTake(ctx, r, x, vars, w, text, "text", M{}, 0)
	}
	return "", errors.New("the conversation does not end")
}

// ── report ──

func chatFlowReport(sp span, one, list query, grid func(cols, table, at, where string) string) {
	const runs = " FROM automation_runs r JOIN automations a ON a.id=r.automation_id WHERE r.event='chat' AND (r.root_id IS NULL OR r.root_id=r.id) AND r.started_at>=$1 AND r.started_at<$2 "
	did := func(what string) string { return "r.log @> '[" + what + "]'" }
	sums := "count(*) AS runs,count(*) FILTER (WHERE r.status='done' AND NOT " + did(`{"o":"late"}`) + ") AS done,count(*) FILTER (WHERE " + did(`{"type":"hand_chat"}`) + " OR r.log::text LIKE '%wants to talk to a person%') AS handed,count(*) FILTER (WHERE r.log::text LIKE '%A colleague goes on with the chat%') AS taken,count(*) FILTER (WHERE " + did(`{"o":"late"}`) + ") AS silent,count(*) FILTER (WHERE r.status='failed') AS failed,count(*) FILTER (WHERE r.vars ? 'meeting.id') AS booked,count(*) FILTER (WHERE r.vars ? 'order.id') AS orders,count(DISTINCT r.conversation_id) AS chats"
	one("totals", "SELECT "+sums+",count(*) FILTER (WHERE r.status IN ('ready','running','waiting')) AS going"+runs, sp.from, sp.to)
	list("series", grid("count(x.id) AS runs", "automation_runs", "started_at", " AND x.event='chat'"), sp.from, sp.to, sp.tz)
	list("flows", "SELECT a.id,a.name,a.enabled,"+sums+runs+"GROUP BY a.id ORDER BY runs DESC,a.name", sp.from, sp.to)
	list("leave", "SELECT x.id,x.name,coalesce((SELECT coalesce(nullif(n->>'name',''),nullif(left(n->'data'->>'text',90),''),n->>'type') FROM automations a,jsonb_array_elements(a.graph->'nodes') n WHERE a.id=x.id AND n->>'id'=x.p LIMIT 1),x.p) AS step,x.late,x.other FROM (SELECT a.id,a.name,l->>'p' AS p,count(*) FILTER (WHERE l->>'o'='late') AS late,count(*) FILTER (WHERE l->>'o'='other') AS other FROM automation_runs r JOIN automations a ON a.id=r.automation_id CROSS JOIN LATERAL jsonb_array_elements(r.log) l WHERE r.event='chat' AND r.started_at>=$1 AND r.started_at<$2 AND l->>'o' IN ('late','other') AND l->>'type' IN ('ask_chat','book','choose_products','ask_details') GROUP BY 1,2,3 ORDER BY count(*) DESC LIMIT 15) x ORDER BY x.late+x.other DESC,x.name", sp.from, sp.to)
}

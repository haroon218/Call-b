package api

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/safe"
	"github.com/jackc/pgx/v5"
)

// Lists from a file and back. Every row goes the same way as one that somebody types into the panel, with the same checks
// and the same rights. A run is written down, so that everybody sees what came in, and can take it back.

const importSee = "contacts.edit|deals.edit|tickets.edit|telephony.edit|callcentre.edit|users.edit|settings.edit"

// lists that can come from a file: what finds a row that is there already, and the days of old records.
var fromFile = map[string]struct {
	Match []string
	Days  []string
	NoWay string // why the new rows cannot be taken back
}{
	"organizations": {Match: []string{"name", "website", "email", "phone"}, Days: []string{"created_at"}},
	"deals":         {Match: []string{"title"}, Days: []string{"created_at", "closed_at"}},
	"tickets":       {Match: []string{"subject"}, Days: []string{"created_at", "resolved_at"}},
	"tasks":         {Match: []string{"title"}, Days: []string{"created_at"}},
	"products":      {Match: []string{"sku", "name"}},
	"extensions":    {Match: []string{"number"}},
	"phonebook":     {Match: []string{"phone", "name"}},
	"saved_replies": {Match: []string{"shortcut", "title"}},
	"users":         {Match: []string{"email"}, NoWay: "People stay, because calls and notes carry their name. Disable them on the page Team."},
}

const importMost = 50000

var errDry = errors.New("only a check")

// fileRun goes with the identity while rows come from a file.
type fileRun struct {
	dry  bool
	loud bool // automations, webhooks and messages start as if a person had typed it
	row  int64
	days map[string]time.Time
}

func (f *fileRun) quiet() bool { return f != nil && !f.loud }

func orElse(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

// stamp gives an old record its own days, in the same step in which it is saved.
func (f *fileRun) stamp(h *hook, res *Resource) error {
	ctx := h.R.Context()
	set, args := []string{}, []any{h.Row}
	for k, t := range f.days {
		if args = append(args, t); slices.Contains(fromFile[res.Name].Days, k) {
			set = append(set, fmt.Sprintf("%s=$%d", k, len(args)))
		}
	}
	made, has := f.days["created_at"]
	switch res.Name {
	case "deals":
		if len(set) == 0 {
			return nil
		}
		// A closed day counts only for a deal that is closed.
		if _, err := h.Tx.Exec(ctx, "UPDATE deals SET "+strings.Join(set, ",")+" WHERE id=$1", args...); err != nil {
			return err
		}
		_, err := h.Tx.Exec(ctx, `UPDATE deals d SET closed_at=CASE WHEN g.kind='open' THEN NULL ELSE coalesce(d.closed_at,now()) END,stage_since=CASE WHEN g.kind='open' THEN d.stage_since ELSE coalesce(d.closed_at,now()) END FROM stages g WHERE g.id=d.stage_id AND d.id=$1`, h.Row)
		if err == nil && h.New {
			_, err = h.Tx.Exec(ctx, "UPDATE deal_moves m SET at=d.stage_since FROM deals d WHERE d.id=m.deal_id AND d.id=$1", h.Row)
		}
		return err
	case "tickets":
		if h.New && has {
			set = append(set, fmt.Sprintf("last_at=greatest($%d,resolved_at)", len(args)+1))
			args = append(args, made)
		}
		if h.New && !f.loud { // nobody is told about a ticket from long ago, and nobody gets it by turns
			set = append(set, "ready=true", "dirty=status<>'resolved' AND (assignee_id IS NOT NULL OR team_id IS NULL)",
				"told=CASE WHEN assignee_id IS NULL THEN '{}'::jsonb ELSE jsonb_build_object('person',assignee_id) END||CASE WHEN status='resolved' THEN jsonb_build_object('solved:'||extract(epoch FROM status_at)::bigint,true) ELSE '{}'::jsonb END")
		}
		if len(set) == 0 {
			return nil
		}
		if _, err := h.Tx.Exec(ctx, "UPDATE tickets SET "+strings.Join(set, ",")+" WHERE id=$1", args...); err != nil {
			return err
		}
		_, err := h.Tx.Exec(ctx, "UPDATE tickets SET resolved_at=CASE WHEN status='resolved' THEN coalesce(resolved_at,now()) END,last_at=CASE WHEN status='resolved' AND $2 THEN coalesce(resolved_at,last_at) ELSE last_at END WHERE id=$1", h.Row, has)
		return err
	}
	if len(set) == 0 {
		return nil
	}
	_, err := h.Tx.Exec(ctx, "UPDATE "+res.Table+" SET "+strings.Join(set, ",")+" WHERE id=$1", args...)
	return err
}

// ── what a list can take ──

type fileField struct {
	Key   string   `json:"key"`
	Label string   `json:"label"`
	Kind  string   `json:"kind"`
	Req   bool     `json:"req,omitempty"`
	Help  string   `json:"help,omitempty"`
	Ref   string   `json:"ref,omitempty"`
	Enum  []string `json:"enum,omitempty"`
	Names any      `json:"names,omitempty"`
	Group string   `json:"group,omitempty"`
	Fixed bool     `json:"fixed,omitempty"` // may be the same for every line
}

func (s *Server) fileFields(ctx context.Context, id *Ident, res *Resource, own []customField) []fileField {
	l := []fileField{}
	for i := range res.Fields {
		f := &res.Fields[i]
		if (f.Read || f.Expr != "") && f.Name != "pipeline_id" || slices.Contains([]string{"json", "virtual", "secret", "ints"}, f.Kind) || f.Name == "position" && res.Name == "deals" {
			continue
		}
		x := fileField{Key: f.Name, Label: f.Label, Kind: f.Kind, Req: f.Req && f.Default == nil && f.Name != "stage_id", Help: f.Help, Ref: f.Ref, Enum: slices.DeleteFunc(slices.Clone(f.Enum), func(o string) bool { return o == "" }), Fixed: f.Kind == "ref" || f.Kind == "enum" || f.Kind == "bool" || f.Kind == "tags" || f.Name == "currency"}
		if f.Names != nil {
			x.Names = f.Names
		}
		switch {
		case f.Name == "contact_id":
			x.Ref, x.Group, x.Fixed = "", "The contact", false
			for _, c := range [][3]string{{"contact.name", "Name of the contact", "text"}, {"contact.phone", "Phone of the contact", "phone"}, {"contact.email", "Email of the contact", "email"}} {
				x.Key, x.Label, x.Kind, x.Help, x.Req = c[0], c[1], c[2], "", false
				l = append(l, x)
			}
			l[len(l)-3].Help = "We look for the contact by phone, then by email, then by name. Nobody there: a new contact."
			continue
		case f.Name == "org_id":
			x.Kind, x.Help, x.Fixed = "text", "A company that is not there yet is added.", false
		}
		l = append(l, x)
	}
	for _, d := range fromFile[res.Name].Days {
		l = append(l, fileField{Key: "day." + d, Label: map[string]string{"created_at": "Created on", "closed_at": "Closed on", "resolved_at": "Solved on"}[d], Kind: "ts", Group: "Old records", Help: map[string]string{"created_at": "For records from another program. Empty: today."}[d]})
	}
	for _, c := range own {
		if c.Entity == res.Name && c.Kind != "sum" {
			l = append(l, fileField{Key: "custom." + c.Key, Label: c.Name, Kind: c.Kind, Req: c.Required, Help: c.Help, Enum: c.Options, Group: "Own fields"})
		}
	}
	return l
}

func (s *Server) listRes(r *http.Request, id *Ident) (*Resource, error) {
	name := r.PathValue("res")
	if _, ok := fromFile[name]; !ok && !isOwnType(name) {
		return nil, notFound()
	}
	return s.res(r, id, true)
}

func matchable(res *Resource, l []fileField) []string {
	out := []string{}
	if isOwnType(res.Name) {
		for _, f := range l {
			if (f.Kind == "text" || f.Kind == "number" || f.Kind == "phone" || f.Kind == "email" || f.Kind == "int" || f.Kind == "num") && f.Key != "org_id" && !strings.HasPrefix(f.Key, "contact.") {
				out = append(out, f.Key)
			}
		}
		return out
	}
	out = append(out, fromFile[res.Name].Match...)
	for _, f := range l {
		if strings.HasPrefix(f.Key, "custom.") && (f.Kind == "text" || f.Kind == "number") {
			out = append(out, f.Key)
		}
	}
	return out
}

func (s *Server) listForm(r *http.Request, id *Ident) (any, error) {
	res, err := s.listRes(r, id)
	if err != nil {
		return nil, err
	}
	own, err := s.customFields(r.Context(), s.DB.Sys, id.Company)
	if err != nil {
		return nil, err
	}
	l := s.fileFields(r.Context(), id, res, own)
	out := M{"res": res.Name, "label": res.Label, "one": res.One, "fields": l, "match": matchable(res, l), "most": importMost, "stop": s.fileStop(r.Context(), id, res)}
	return out, nil
}

// fileStop says why a list cannot come from a file now.
func (s *Server) fileStop(ctx context.Context, id *Ident, res *Resource) string {
	if res.Name == "users" {
		if _, _, err := s.mailFrom(ctx, id.Company, true); err != nil {
			return "Connect a mail server first. New people get an email with a link to choose their password."
		}
	}
	return ""
}

// ── a run ──

type listJob struct {
	s     *Server
	r     *http.Request
	id    *Ident
	res   *Resource
	own   []customField
	in    listIn
	cols  map[string]*fileField
	loc   *time.Location
	cc    string
	match string
	asked func(phone, mail string) bool
	fresh map[string]bool // what a check would have added
	seen  map[string]bool

	row, lines                          int64
	added, updated, skipped, same, also int
	n                                   int
	problems                            []M
	why                                 map[string]int
	rest                                *bytes.Buffer
	restW                               *csv.Writer
	made                                map[string][]int64
}

type listIn struct {
	CSV   string            `json:"csv"`
	File  string            `json:"file"`
	Map   map[string]string `json:"map"`
	Fixed map[string]string `json:"fixed"`
	Match string            `json:"match"`
	Same  string            `json:"same"`  // update, or leave
	Loose bool              `json:"loose"` // an unknown name leaves its field empty instead of the whole line out
	Loud  bool              `json:"loud"`
	Check bool              `json:"check"`
}

func (s *Server) fileImport(r *http.Request, id *Ident) (any, error) {
	res, err := s.listRes(r, id)
	if err != nil {
		return nil, err
	}
	if why := s.fileStop(r.Context(), id, res); why != "" {
		return nil, conflict(why)
	}
	j := &listJob{s: s, res: res, fresh: map[string]bool{}, seen: map[string]bool{}, why: map[string]int{}, made: map[string][]int64{}, problems: []M{}, rest: &bytes.Buffer{}}
	if err = bigBody(r, &j.in); err != nil {
		return nil, err
	}
	ctx := context.WithoutCancel(r.Context())
	if j.own, err = s.customFields(ctx, s.DB.Sys, id.Company); err != nil {
		return nil, err
	}
	fields := s.fileFields(ctx, id, res, j.own)
	j.cols = map[string]*fileField{}
	for i := range fields {
		j.cols[fields[i].Key] = &fields[i]
	}
	for k, h := range j.in.Map {
		if h == "" {
			delete(j.in.Map, k)
		} else if j.cols[k] == nil {
			return nil, badField("map", "There is no field “"+cutRunes(k, 60)+"”.")
		}
	}
	for k, v := range j.in.Fixed {
		if v == "" {
			delete(j.in.Fixed, k)
		} else if j.cols[k] == nil {
			return nil, badField("fixed", "There is no field “"+cutRunes(k, 60)+"”.")
		}
	}
	for _, f := range fields {
		if f.Req && j.in.Map[f.Key] == "" && j.in.Fixed[f.Key] == "" {
			return nil, badField("map", "Choose the column for “"+f.Label+"”.")
		}
	}
	if j.in.Match != "" {
		if !slices.Contains(matchable(res, fields), j.in.Match) || j.in.Map[j.in.Match] == "" {
			return nil, badField("match", "Choose a field that is in the file.")
		}
		j.match, _ = res.column(j.in.Match, j.own)
	}
	if j.lines, err = csvLines(j.in.CSV); err != nil {
		return nil, err
	}
	if j.asked, err = s.erasedBefore(ctx, id.Company); err != nil {
		return nil, err
	}
	c := *id
	c.file = &fileRun{dry: j.in.Check, loud: j.in.Loud}
	j.id, j.r, j.loc, j.cc = &c, r.WithContext(ctx), s.loc(ctx, id.Company), s.countryOf(ctx, id.Company)
	if j.in.Check {
		stop := time.Now().Add(8 * time.Second)
		err = j.each(func() bool { return j.n >= 1000 || time.Now().After(stop) })
		if err != nil && !errors.Is(err, errEnough) {
			return nil, err
		}
		return M{"check": true, "lines": j.lines, "seen": j.n, "added": j.added, "updated": j.updated, "same": j.same, "skipped": j.skipped, "also": j.also, "problems": j.problems}, nil
	}
	err = s.DB.Sys.QueryRow(ctx, "INSERT INTO list_imports(company_id,res,file,user_id,lines) VALUES($1,$2,$3,$4,$5) RETURNING id", id.Company, res.Name, cutRunes(line(j.in.File), 200), owner(id), j.lines).Scan(&j.row)
	if dup(err) {
		return nil, conflict("Another file is coming in right now. Wait until it is finished.")
	} else if err != nil {
		return nil, err
	}
	done := make(chan struct{})
	go func() { defer close(done); defer safe.Catch(); j.run() }()
	select { // a short list is ready with the answer
	case <-done:
	case <-time.After(4 * time.Second):
	}
	return s.oneImport(ctx, id, j.row)
}

var errEnough = errors.New("enough")

func csvLines(text string) (n int64, err error) {
	err = readCSV(text, func(_ func(string) string, m map[string]string) error {
		for _, v := range m {
			if v != "" {
				n++
				break
			}
		}
		return nil
	})
	if err == nil && n == 0 {
		err = badField("csv", "There are no lines in this file.")
	}
	return
}

func (j *listJob) run() {
	ctx := j.r.Context()
	fail := "It broke off in the middle."
	defer func() {
		if _, err := j.s.DB.Sys.Exec(ctx, "UPDATE list_imports SET done_at=now(),seen=$2,added=$3,updated=$4,skipped=$5,also=$6,problems=$7,rest=$8,made=$9,error=$10 WHERE id=$1", j.row, j.n, j.added, j.updated, j.skipped+j.same, j.also, mustJSON(j.problems), j.left(), mustJSON(j.made), fail); err != nil {
			slog.Error("import", "err", err)
		}
		j.tell()
		j.s.audit(j.r, j.id, "imported", j.res.Name, "", M{"file": j.in.File, "added": j.added, "updated": j.updated, "skipped": j.skipped + j.same})
	}()
	last := time.Now()
	err := j.each(func() bool {
		if time.Since(last) > time.Second {
			last = time.Now()
			if _, err := j.s.DB.Sys.Exec(ctx, "UPDATE list_imports SET beat=now(),seen=$2,added=$3,updated=$4,skipped=$5,also=$6,made=$7 WHERE id=$1", j.row, j.n, j.added, j.updated, j.skipped+j.same, j.also, mustJSON(j.made)); err != nil {
				slog.Error("import", "err", err)
			}
			j.s.Hub.ToPerm(j.id.Company, importSee, "import", M{"id": j.row, "seen": j.n, "lines": j.lines})
		}
		return false
	})
	var why *Err
	switch {
	case err == nil:
		fail = ""
	case errors.As(err, &why):
		fail = why.Message
	default:
		slog.Error("import", "res", j.res.Name, "err", err)
	}
}

// tell wakes the lists that got new rows.
func (j *listJob) tell() {
	j.s.changed(j.res.Name, j.id.Company)
	for k := range j.made {
		if k != j.res.Name {
			j.s.changed(k, j.id.Company)
		}
	}
	j.s.changed("list_imports", j.id.Company)
	if j.res.Name == "tickets" {
		j.s.wakeTickets()
	}
}

func (j *listJob) left() string {
	if j.restW == nil {
		return ""
	}
	j.restW.Flush()
	return j.rest.String()
}

// each goes through the lines. stop is asked before every line.
func (j *listJob) each(stop func() bool) error {
	n := 1
	var head []string
	return readCSV(j.in.CSV, func(get func(string) string, all map[string]string) error {
		if n++; stop() {
			return errEnough
		}
		vals, some := map[string]string{}, false
		for _, v := range all {
			some = some || v != ""
		}
		if !some {
			return nil
		}
		for k, h := range j.in.Map {
			if x := get(h); x != "" {
				vals[k] = x
			}
		}
		for k, v := range j.in.Fixed {
			if vals[k] == "" {
				vals[k] = v
			}
		}
		j.n++
		err := j.one(vals)
		var why *Err
		if err == nil || !errors.As(err, &why) {
			return err
		}
		j.skipped++
		if j.why[why.Message]++; j.why[why.Message] == 1 && len(j.problems) < 200 {
			j.problems = append(j.problems, M{"line": n, "text": why.Message, "field": why.Field, "count": 1})
		} else {
			for _, p := range j.problems {
				if p["text"] == why.Message {
					p["count"] = j.why[why.Message]
				}
			}
		}
		if !j.in.Check && j.rest.Len() < 5<<20 {
			if j.restW == nil {
				j.restW = csv.NewWriter(j.rest)
				head = headOf(j.in.CSV)
				j.restW.Write(append(slices.Clone(head), "Why it stayed out"))
			}
			l := make([]string, len(head)+1)
			for i, h := range head {
				l[i] = all[h]
			}
			l[len(head)] = why.Message
			j.restW.Write(l)
		}
		return nil
	})
}

func headOf(text string) []string {
	rd := csv.NewReader(strings.NewReader(strings.TrimPrefix(text, "\ufeff")))
	rd.FieldsPerRecord, rd.LazyQuotes = -1, true
	if a, _, _ := strings.Cut(text, "\n"); strings.Count(a, ";") > strings.Count(a, ",") {
		rd.Comma = ';'
	}
	h, _ := rd.Read()
	for i := range h {
		h[i] = strings.TrimSpace(h[i])
	}
	return h
}

// readWhen reads a day, with or without a time, in the time zone of the company.
func readWhen(v string, loc *time.Location) (time.Time, bool) {
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, true
	}
	day, clock, _ := strings.Cut(strings.Replace(v, "T", " ", 1), " ")
	if d := day10(v); len(d) == 10 && d != v || clock == "" {
		if t, err := time.ParseInLocation("2006-01-02", d, loc); err == nil {
			for _, l := range []string{"15:04:05", "15:04"} {
				if c, err := time.Parse(l, clock); err == nil {
					return t.Add(time.Duration(c.Hour())*time.Hour + time.Duration(c.Minute())*time.Minute + time.Duration(c.Second())*time.Second), true
				}
			}
			return t, true
		}
		return time.Time{}, false
	}
	t, err := time.ParseInLocation("2006-01-02", day10(day), loc)
	if err != nil {
		return t, false
	}
	for _, l := range []string{"15:04:05", "15:04", "3:04 PM", "3:04:05 PM", "15:04:05Z07:00", "15:04:05.999999999Z07:00", "15:04:05.999999999"} {
		if c, err := time.Parse(l, strings.TrimSpace(clock)); err == nil {
			y, m, d := t.Date()
			return time.Date(y, m, d, c.Hour(), c.Minute(), c.Second(), 0, loc), true
		}
	}
	return t, false
}

// one brings in one line.
func (j *listJob) one(vals map[string]string) error {
	ctx, s, run := j.r.Context(), j.s, j.id.file
	run.row, run.days = 0, map[string]time.Time{}
	for _, f := range j.cols {
		v := vals[f.Key]
		if v == "" {
			if f.Req {
				return badField(f.Key, "“"+f.Label+"” is empty.")
			}
			continue
		}
		if f.Kind == "ts" {
			t, ok := readWhen(v, j.loc)
			if !ok {
				return badField(f.Key, f.Label+": “"+cutRunes(v, 30)+"” is not a day that we can read. Write it like 2027-01-31 or 2027-01-31 15:04.")
			}
			if d, ok := strings.CutPrefix(f.Key, "day."); ok {
				if t.After(time.Now().Add(24*time.Hour)) || t.Year() < 1970 {
					return badField(f.Key, f.Label+": this day is not in the past.")
				}
				run.days[d] = t
				delete(vals, f.Key)
			} else {
				vals[f.Key] = t.Format(time.RFC3339)
			}
		} else if f.Kind == "tags" {
			vals[f.Key] = strings.NewReplacer("|", ",", ";", ",").Replace(v)
		}
	}
	// A row that is there already.
	var row int64
	var was map[string]any
	key := strings.ToLower(vals[j.in.Match])
	if j.match != "" && key != "" {
		custom := "'{}'::jsonb"
		if j.res.field("custom") != nil {
			custom = "t.custom"
		}
		look, on := key, "lower(("+j.match+")::text)=$1"
		if f := j.cols[j.in.Match]; f.Kind == "phone" {
			look, on = NormPhone(key, j.cc), "regexp_replace(t."+j.in.Match+",'\\D','','g') IN ($1,ltrim($1,'+'),regexp_replace($2::text,'\\D','','g'))"
		}
		args := []any{look}
		if strings.Contains(on, "$2") {
			args = append(args, key)
		}
		err := s.tenant(j.r, j.id, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, "SELECT t.id,"+custom+" FROM "+j.res.Table+" t WHERE "+first(j.res.Where, "true")+" AND "+on+" ORDER BY t.id LIMIT 1", args...).Scan(&row, &was)
		})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if (row != 0 || run.dry && j.seen[key]) && j.in.Same == "leave" {
			j.same++
			return nil
		}
		if run.dry && row == 0 && j.seen[key] {
			j.updated++
			return nil
		}
		j.seen[key] = true
	}
	if err := j.links(vals); err != nil {
		return err
	}
	var full map[string]any
	contact, org := vals["contact_id"], vals["org_id"]
	delete(vals, "contact_id")
	delete(vals, "org_id")
	err := s.tenant(j.r, j.id, func(tx pgx.Tx) (err error) {
		if err = j.stage(ctx, tx, vals, row); err != nil {
			return err
		}
		if j.in.Loose {
			if err = j.loosen(ctx, tx, vals); err != nil {
				return err
			}
		}
		full, err = s.rowIn(ctx, tx, j.id.Company, j.res, j.own, vals, was)
		return err
	})
	if err != nil {
		return err
	}
	if contact != "" {
		full["contact_id"] = contact
	}
	if org != "" {
		full["org_id"] = org
	}
	if row != 0 && len(full) == 0 && len(run.days) == 0 {
		j.same++
		return nil
	}
	if _, err = s.saveRow(j.r, j.id, j.res, row, full); err != nil && !errors.Is(err, errDry) {
		return err
	}
	if row != 0 {
		j.updated++
		return nil
	}
	j.added++
	if !run.dry {
		j.made[j.res.Name] = append(j.made[j.res.Name], run.row)
	}
	return nil
}

// loosen empties links and choices that nobody knows, except the ones that must be there.
func (j *listJob) loosen(ctx context.Context, tx pgx.Tx, vals map[string]string) error {
	for k, v := range vals {
		f := j.res.field(k)
		if f == nil || f.Req {
			continue
		}
		var why *Err
		if x, err := j.s.readValue(ctx, tx, j.id.Company, f, v); errors.As(err, &why) || f.Kind == "enum" && !slices.Contains(f.Enum, plain(x)) {
			delete(vals, k)
		} else if err != nil {
			return err
		}
	}
	return nil
}

// stage finds the stage of a deal by its name, inside the pipeline that the line names.
func (j *listJob) stage(ctx context.Context, tx pgx.Tx, vals map[string]string, row int64) error {
	if j.res.Name != "deals" {
		return nil
	}
	pipe, name := vals["pipeline_id"], vals["stage_id"]
	delete(vals, "pipeline_id")
	var line *int64
	if pipe != "" {
		if tx.QueryRow(ctx, "SELECT id FROM pipelines WHERE lower(name)=lower($1) OR id::text=$1 ORDER BY lower(name)=lower($1) DESC,position,id LIMIT 1", pipe).Scan(&line); line == nil {
			if !j.in.Loose {
				return badField("pipeline_id", "Pipeline: nothing is called “"+cutRunes(pipe, 40)+"”.")
			}
		}
	}
	if name == "" && (line == nil || row != 0) {
		return nil
	}
	var id int64
	err := tx.QueryRow(ctx, `SELECT g.id FROM stages g JOIN pipelines p ON p.id=g.pipeline_id WHERE ($1::bigint IS NULL OR p.id=$1) AND ($2='' AND g.kind='open' OR lower(g.name)=lower($2) OR g.kind=lower($2) OR g.kind='won' AND lower($2) IN ('closed won','closedwon') OR g.kind='lost' AND lower($2) IN ('closed lost','closedlost') OR g.id::text=$2)
		ORDER BY p.id=coalesce((SELECT g2.pipeline_id FROM deals d JOIN stages g2 ON g2.id=d.stage_id WHERE d.id=$3),0) DESC,lower(g.name)=lower($2) DESC,p.position,p.id,g.position,g.id LIMIT 1`, line, name, row).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		if j.in.Loose {
			delete(vals, "stage_id")
			return nil
		}
		return badField("stage_id", "Stage: nothing is called “"+cutRunes(name, 40)+"”.")
	}
	vals["stage_id"] = itoa(id)
	return err
}

// links finds the contact and the company of a line, and adds the ones that are not there yet.
func (j *listJob) links(vals map[string]string) error {
	ctx, s := j.r.Context(), j.s
	if v := vals["org_id"]; v != "" {
		n, err := j.company(v)
		if err != nil {
			return err
		}
		delete(vals, "org_id")
		if n != 0 {
			vals["org_id"] = itoa(n)
		}
	}
	name, phone, mail := vals["contact.name"], vals["contact.phone"], vals["contact.email"]
	delete(vals, "contact.name")
	delete(vals, "contact.phone")
	delete(vals, "contact.email")
	if name+phone+mail == "" {
		return nil
	}
	norm := NormPhone(phone, j.cc)
	var n int64
	err := s.tenant(j.r, j.id, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id FROM contacts WHERE $1<>'' AND (phone_norm=$1 OR alt_norm=$1) OR $2<>'' AND lower(email)=lower($2) OR $1='' AND $2='' AND lower(name)=lower($3) ORDER BY $1<>'' AND phone_norm=$1 DESC,$1<>'' AND alt_norm=$1 DESC,id LIMIT 1`, norm, mail, name).Scan(&n)
	})
	if err == nil {
		vals["contact_id"] = itoa(n)
		return nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if j.asked(norm, mail) {
		return badField("contact.name", "This person asked to be deleted.")
	}
	res := s.resOf(ctx, j.id, "contacts")
	if res == nil || !j.id.Can(res.Edit) || !j.id.hasRes(res) {
		return badField("contact.name", "There is no contact “"+cutRunes(first(name, phone, mail), 40)+"”, and you may not add contacts.")
	}
	key := "contact:" + first(norm, strings.ToLower(mail), strings.ToLower(name))
	if j.fresh[key] {
		return nil
	}
	in := map[string]any{"name": first(name, phone, mail)}
	if phone != "" {
		in["phone"] = phone
	}
	if mail != "" {
		in["email"] = mail
	}
	if vals["owner_id"] != "" && res.field("owner_id") != nil {
		if s.tenant(j.r, j.id, func(tx pgx.Tx) (err error) {
			n, err = s.linkByName(ctx, tx, j.id.Company, "users", vals["owner_id"])
			return
		}) == nil {
			in["owner_id"] = itoa(n)
		}
	}
	days := j.id.file.days
	j.id.file.days = nil
	_, err = s.saveRow(j.r, j.id, res, 0, in)
	j.id.file.days = days
	if errors.Is(err, errDry) {
		j.fresh[key] = true
		j.also++
		return nil
	}
	var why *Err
	if errors.As(err, &why) {
		return badField("contact.name", "Contact: "+why.Message)
	} else if err != nil {
		return err
	}
	j.also++
	j.made["contacts"] = append(j.made["contacts"], j.id.file.row)
	vals["contact_id"] = itoa(j.id.file.row)
	return nil
}

func (j *listJob) company(name string) (n int64, err error) {
	ctx, s := j.r.Context(), j.s
	name = strings.Join(strings.Fields(name), " ")
	err = s.tenant(j.r, j.id, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT id FROM organizations WHERE lower(name)=lower($1) LIMIT 1", name).Scan(&n)
	})
	if !errors.Is(err, pgx.ErrNoRows) {
		return n, err
	}
	res := s.resOf(ctx, j.id, "organizations")
	if res == nil || !j.id.Can(res.Edit) || !j.id.hasRes(res) {
		return 0, badField("org_id", "There is no company “"+cutRunes(name, 40)+"”, and you may not add companies.")
	}
	key := "org:" + strings.ToLower(name)
	if j.fresh[key] {
		return 0, nil
	}
	days := j.id.file.days
	j.id.file.days = nil
	_, err = s.saveRow(j.r, j.id, res, 0, map[string]any{"name": name})
	j.id.file.days = days
	if errors.Is(err, errDry) {
		j.fresh[key] = true
		j.also++
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	j.also++
	j.made["organizations"] = append(j.made["organizations"], j.id.file.row)
	return j.id.file.row, nil
}

// ── what came in, and back again ──

const runCols = "i.id,i.res,i.file,i.at,i.done_at,i.lines,i.seen,i.added,i.updated,i.skipped,i.also,i.problems,i.rest<>'' AS rest,i.error,i.undone_at,i.undone,(SELECT name FROM users u WHERE u.id=i.user_id) AS person,(SELECT name FROM users u WHERE u.id=i.undone_by) AS undone_by"

// importable are the lists that this person may change, with their names.
func (s *Server) importable(ctx context.Context, id *Ident) []M {
	l := []M{}
	add := func(name string) {
		if res := s.resOf(ctx, id, name); res != nil && id.hasRes(res) && id.Can(res.Edit) {
			l = append(l, M{"res": name, "label": res.Label, "one": res.One, "way": name == "contacts"})
		}
	}
	for _, n := range []string{"contacts", "organizations", "deals", "products", "tickets", "tasks", "phonebook", "extensions", "users", "saved_replies"} {
		add(n)
	}
	for _, t := range must(s.recordTypes(ctx, id.Company)) {
		add(t.Key)
	}
	return l
}

func (s *Server) mayImport(ctx context.Context, id *Ident) []string {
	keys := []string{}
	for _, x := range s.importable(ctx, id) {
		keys = append(keys, x["res"].(string))
	}
	return keys
}

func (s *Server) listImports(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	l := s.importable(ctx, id)
	rows, err := db.List(ctx, s.DB.Sys, "SELECT "+runCols+" FROM list_imports i WHERE i.company_id=$1 AND i.res=ANY($2) ORDER BY i.id DESC LIMIT 200", id.Company, s.mayImport(ctx, id))
	return M{"lists": l, "rows": rows}, err
}

func (s *Server) oneImport(ctx context.Context, id *Ident, n int64) (any, error) {
	x, err := db.One(ctx, s.DB.Sys, "SELECT "+runCols+" FROM list_imports i WHERE i.company_id=$1 AND i.id=$2 AND i.res=ANY($3)", id.Company, n, s.mayImport(ctx, id))
	if db.NotFound(err) {
		return nil, notFound()
	}
	return x, err
}

func (s *Server) importRest(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var text string
	err = s.DB.Sys.QueryRow(r.Context(), "SELECT rest FROM list_imports WHERE company_id=$1 AND id=$2 AND res=ANY($3) AND rest<>''", id.Company, n, s.mayImport(r.Context(), id)).Scan(&text)
	if db.NotFound(err) {
		return nil, notFound()
	} else if err != nil {
		return nil, err
	}
	return fileReply(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="lines-that-stayed-out.csv"`)
		w.Write([]byte("\xEF\xBB\xBF" + text))
	}), nil
}

// lonely are contacts and companies that came along with a line and that nothing else uses.
var lonely = map[string]string{
	"contacts":      "NOT EXISTS (SELECT 1 FROM deals x WHERE x.contact_id=t.id) AND NOT EXISTS (SELECT 1 FROM tickets x WHERE x.contact_id=t.id) AND NOT EXISTS (SELECT 1 FROM tasks x WHERE x.contact_id=t.id) AND NOT EXISTS (SELECT 1 FROM calls x WHERE x.contact_id=t.id) AND NOT EXISTS (SELECT 1 FROM conversations x WHERE x.contact_id=t.id) AND NOT EXISTS (SELECT 1 FROM orders x WHERE x.contact_id=t.id) AND NOT EXISTS (SELECT 1 FROM records x WHERE x.contact_id=t.id) AND NOT EXISTS (SELECT 1 FROM quotes x WHERE x.contact_id=t.id) AND NOT EXISTS (SELECT 1 FROM bills x WHERE x.contact_id=t.id)",
	"organizations": "NOT EXISTS (SELECT 1 FROM deals x WHERE x.org_id=t.id) AND NOT EXISTS (SELECT 1 FROM contacts x WHERE x.org_id=t.id) AND NOT EXISTS (SELECT 1 FROM records x WHERE x.org_id=t.id)",
}

// importUndo puts the new rows of a run into the recycle bin. What was only changed stays as it is.
func (s *Server) importUndo(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	ctx := context.WithoutCancel(r.Context())
	var name string
	var made map[string][]int64
	var done, undone *time.Time
	err = s.DB.Sys.QueryRow(ctx, "SELECT res,made,done_at,undone_at FROM list_imports WHERE company_id=$1 AND id=$2 AND res=ANY($3)", id.Company, n, s.mayImport(ctx, id)).Scan(&name, &made, &done, &undone)
	if db.NotFound(err) {
		return nil, notFound()
	} else if err != nil {
		return nil, err
	}
	switch {
	case done == nil:
		return nil, conflict("Wait until the file is in.")
	case undone != nil:
		return nil, conflict("This was taken back already.")
	case fromFile[name].NoWay != "":
		return nil, conflict(fromFile[name].NoWay)
	case len(made) == 0:
		return nil, conflict("There are no new rows to take back.")
	}
	tag, err := s.DB.Sys.Exec(ctx, "UPDATE list_imports SET undone_at=now(),undone_by=$2 WHERE id=$1 AND undone_at IS NULL", n, owner(id))
	if err != nil {
		return nil, err
	} else if tag.RowsAffected() == 0 {
		return nil, conflict("This was taken back already.")
	}
	c := *id
	c.file = &fileRun{}
	r = r.WithContext(ctx)
	count := 0
	order := []string{name}
	for _, k := range []string{"contacts", "organizations"} {
		if k != name && len(made[k]) > 0 {
			order = append(order, k)
		}
	}
	work := func() {
		for _, k := range order {
			res := s.resOf(ctx, &c, k)
			if res == nil || !c.Can(res.Edit) {
				continue
			}
			ids := made[k]
			if k != name {
				err := s.tenant(r, &c, func(tx pgx.Tx) error {
					rows, err := tx.Query(ctx, "SELECT t.id FROM "+res.Table+" t WHERE t.id=ANY($1) AND "+lonely[k], ids)
					if err == nil {
						ids, err = pgx.CollectRows(rows, pgx.RowTo[int64])
					}
					return err
				})
				if err != nil {
					slog.Error("import back", "err", err)
					continue
				}
			}
			count += s.removeAll(r, &c, res, ids)
			s.changed(k, id.Company)
		}
		s.DB.Sys.Exec(ctx, "UPDATE list_imports SET undone=$2 WHERE id=$1", n, count)
		s.changed("bin", id.Company)
		s.changed("list_imports", id.Company)
		s.audit(r, id, "took back an import of", name, n, M{"rows": count})
	}
	ready := make(chan struct{})
	go func() { defer close(ready); defer safe.Catch(); work() }()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
	}
	return s.oneImport(ctx, id, n)
}

// importTick ends runs that a restart cut off, and forgets the lines that stayed out after a month.
// removeAll deletes many rows, a few at the same time. What failed beside others is tried once more alone. It says how many are gone.
func (s *Server) removeAll(r *http.Request, id *Ident, res *Resource, ids []int64) int {
	var at, gone atomic.Int64
	var mu sync.Mutex
	var again []int64
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer safe.Catch()
			for {
				n := int(at.Add(1)) - 1
				if n >= len(ids) {
					return
				}
				if _, err := s.removeRow(r, id, res, ids[n]); err == nil {
					gone.Add(1)
				} else {
					mu.Lock()
					again = append(again, ids[n])
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	for _, x := range again {
		if _, err := s.removeRow(r, id, res, x); err == nil {
			gone.Add(1)
		}
	}
	return int(gone.Load())
}

func (s *Server) importTick(ctx context.Context) {
	for _, q := range []string{
		"UPDATE list_imports SET done_at=now(),error='The server was restarted in the middle. Send the file again and choose a field that finds the rows which are there already.' WHERE done_at IS NULL AND beat<now()-interval '3 minutes'",
		"UPDATE list_imports SET rest='',problems='[]' WHERE (rest<>'' OR problems<>'[]') AND at<now()-interval '30 days'",
	} {
		if _, err := s.DB.Sys.Exec(ctx, q); err != nil {
			slog.Error("imports", "err", err)
		}
	}
}

// ── out ──

// listExport saves a list as a file, with the filters of the page.
func (s *Server) listExport(r *http.Request, id *Ident) (any, error) {
	name := r.PathValue("res")
	if name == "contacts" && !id.Can("contacts.export") {
		return nil, forbidden()
	}
	res, err := s.res(r, id, false)
	if err != nil {
		return nil, err
	}
	if res.Platform {
		return nil, notFound()
	}
	where, args, own, err := s.where(r, id, res)
	if err != nil {
		return nil, err
	}
	own = slices.DeleteFunc(slices.Clone(own), func(c customField) bool { return c.Entity != res.Name })
	type col struct{ key, label, kind string }
	cols := []col{}
	for _, f := range res.Fields {
		if f.Name != "custom" && f.Label != "" && !slices.Contains([]string{"json", "virtual", "secret", "ints"}, f.Kind) {
			cols = append(cols, col{strings.TrimSuffix(f.Name, "_id"), f.Label, f.Kind})
			if f.Name == "contact_id" {
				cols = append(cols, col{"contact_phone", "Phone of the contact", "text"})
			}
		}
	}
	for _, c := range own {
		cols = append(cols, col{"custom." + c.Key, c.Name, c.Kind})
	}
	loc, xlsx := s.loc(r.Context(), id.Company), r.URL.Query().Get("as") == "xlsx"
	each := func(r *http.Request, put func(v map[string]string) error) error {
		return s.tenant(r, id, func(tx pgx.Tx) error {
			rows, err := tx.Query(r.Context(), "SELECT row_to_json(x) FROM ("+res.selectWith(own)+" WHERE "+strings.Join(where, " AND ")+" ORDER BY t.id) x", args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var x map[string]any
				if err := rows.Scan(&x); err != nil {
					return err
				}
				v := res.said(own, x, loc)
				v["contact_phone"] = plain(x["contact_phone"])
				if err := put(v); err != nil {
					return err
				}
			}
			return rows.Err()
		})
	}
	file := strings.ToLower(fileName(res.Label))
	var book []byte
	if xlsx {
		sh := repSheet{Title: res.Label, Zone: loc}
		for _, c := range cols {
			sh.Head = append(sh.Head, repHead{c.label, map[string]string{"num": "num", "int": "num", "number": "num", "sum": "num"}[c.kind]})
		}
		err = each(r, func(v map[string]string) error {
			if len(sh.Rows) >= importMost {
				return errEnough
			}
			l := make([]any, len(cols))
			for i, c := range cols {
				l[i] = v[c.key]
				if sh.Head[i].Kind == "num" && v[c.key] != "" {
					var f float64
					if json.Unmarshal([]byte(v[c.key]), &f) == nil {
						l[i] = f
					}
				}
			}
			sh.Rows = append(sh.Rows, l)
			return nil
		})
		if errors.Is(err, errEnough) {
			return nil, badField("as", "Excel files hold at most 50,000 lines here. Save it as CSV, or filter the list first.")
		} else if err != nil {
			return nil, err
		}
		if book, err = xlsxFile([]repSheet{sh}); err != nil {
			return nil, err
		}
	}
	s.audit(r, id, "exported", res.Name, "", nil)
	return fileReply(func(w http.ResponseWriter, r *http.Request) {
		if xlsx {
			w.Header().Set("Content-Type", xlsxMime)
			w.Header().Set("Content-Disposition", `attachment; filename="`+file+`.xlsx"`)
			w.Write(book)
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+file+`.csv"`)
		cw := csv.NewWriter(w)
		defer cw.Flush()
		l := make([]string, len(cols))
		for i, c := range cols {
			l[i] = csvSafe(c.label)
		}
		cw.Write(l)
		if err := each(r, func(v map[string]string) error {
			for i, c := range cols {
				l[i] = csvSafe(v[c.key])
			}
			return cw.Write(l)
		}); err != nil {
			slog.Error("export", "res", res.Name, "err", err)
		}
	}), nil
}

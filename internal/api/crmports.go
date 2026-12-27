package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/flow"
	"github.com/jackc/pgx/v5/pgconn"
)

// The other CRMs. Each one lists its kinds of records and their fields, gives what changed, and takes new and changed records.
// Keys that start with ~ are made here from several fields of the other side, such as the full name.

type crmOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type crmField struct {
	Key     string      `json:"key"`
	Label   string      `json:"label"`
	Kind    string      `json:"kind"` // text, long, number, date, time, yes_no, choice, choices, email, phone, link, name, owner, record
	Options []crmOption `json:"options,omitempty"`
	To      string      `json:"to,omitempty"`   // the kind of record a record field points to
	Read    bool        `json:"read,omitempty"` // cannot be written
	Once    bool        `json:"once,omitempty"` // only while a record is created
	Need    bool        `json:"need,omitempty"` // a new record needs it
	Ints    bool        `json:"-"`              // options are numbers
}

type crmRec struct {
	ID   string
	At   time.Time
	Vals map[string]any
}

// crmCur is how far reading has come.
type crmCur struct {
	Since time.Time `json:"since"`
	Last  string    `json:"last,omitempty"`
	After string    `json:"after,omitempty"`
	N     int       `json:"n,omitempty"`
	Top   time.Time `json:"top"` // the newest change seen since the reading began
}

type crmOwner struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Email  string `json:"email"`
	User   int64  `json:"user_id,omitempty"`
	Chosen bool   `json:"chosen,omitempty"`
}

type crmAct struct {
	Kind                      string // calls, notes, tasks, meetings
	Title, Body, State, Type  string
	Start                     time.Time
	End                       *time.Time
	Seconds                   int
	In, Done                  bool
	From, To                  string
	Owner, Person, PersonKind string
	Org, Deal                 string
}

type crmPort interface {
	Check(ctx context.Context) (string, error)
	Objects(ctx context.Context) ([]crmOption, error)
	Fields(ctx context.Context, object string) ([]crmField, error)
	Page(ctx context.Context, object string, keys []string, cur *crmCur) (l []crmRec, more bool, err error)
	Get(ctx context.Context, object, id string, keys []string) (*crmRec, error) // nil when it is gone
	Find(ctx context.Context, object string, f *crmField, value string, keys []string) ([]crmRec, error)
	Create(ctx context.Context, object string, vals map[string]any) (string, error)
	Update(ctx context.Context, object, id string, vals map[string]any) error
	Act(ctx context.Context, a *crmAct, id string) (string, error)
	Owners(ctx context.Context) ([]crmOwner, error)
	Link(object, id string) string
}

// crmErr tells a wrong record from a system that is not there for a moment.
type crmErr struct {
	Code  int
	Text  string
	After time.Duration // wait so long before the next request
}

func (e *crmErr) Error() string { return e.Text }

func crmLater(err error) (time.Duration, bool) {
	var e *crmErr
	var u *Err
	var p *pgconn.PgError
	if errors.As(err, &u) || errors.As(err, &p) && (p.Code[:2] == "22" || p.Code[:2] == "23") {
		return 0, false // this record does not fit, the next one may
	}
	if !errors.As(err, &e) {
		return time.Minute, true // not reached
	}
	if e.After > 0 {
		return e.After, true
	}
	if e.Code >= 500 || e.Code == 408 {
		return time.Minute, true
	}
	return 0, false
}

func crmClosed(err error) bool {
	var e *crmErr
	return errors.As(err, &e) && (e.Code == 401 || e.Code == -401)
}

// crmWeb sends JSON and knows who answers.
type crmWeb struct {
	http *http.Client
	who  string
	base string
	head map[string]string
	gap  time.Duration
	last time.Time
	why  func(x any) string
	got  http.Header // of the last answer
}

func (w *crmWeb) do(ctx context.Context, method, path string, in any) (any, error) {
	if d := w.gap - time.Since(w.last); d > 0 {
		time.Sleep(d)
	}
	defer func() { w.last = time.Now() }()
	u := path
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		u = w.base + path
	}
	var rd io.Reader
	mime := "application/json"
	switch b := in.(type) {
	case nil:
	case url.Values:
		rd, mime = strings.NewReader(b.Encode()), "application/x-www-form-urlencoded"
	default:
		j, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(j)
	}
	r, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, &crmErr{Code: 400, Text: "The address of " + w.who + " is not valid."}
	}
	r.Header.Set("Accept", "application/json")
	r.Header.Set("User-Agent", "Switchyard/1.0")
	if rd != nil {
		r.Header.Set("Content-Type", mime)
	}
	for k, v := range w.head {
		r.Header.Set(k, v)
	}
	res, err := w.http.Do(r)
	if err != nil {
		return nil, errors.New(w.who + " could not be reached")
	}
	defer res.Body.Close()
	w.got = res.Header
	b, err := io.ReadAll(io.LimitReader(res.Body, 12<<20))
	if err != nil {
		return nil, errors.New(w.who + " could not be reached")
	}
	var x any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	broken := d.Decode(&x)
	if res.StatusCode >= 200 && res.StatusCode < 300 || res.StatusCode == 304 {
		if len(bytes.TrimSpace(b)) == 0 {
			return nil, nil
		}
		if broken != nil {
			return nil, &crmErr{Code: 502, Text: w.who + " did not answer with JSON."}
		}
		return x, nil
	}
	e := &crmErr{Code: res.StatusCode, Text: w.who + " answered " + strconv.Itoa(res.StatusCode)}
	if res.StatusCode == 429 {
		n, _ := strconv.Atoi(res.Header.Get("Retry-After"))
		e.After = time.Duration(min(max(n, 11), 3600)) * time.Second
	}
	if t := w.why(x); t != "" {
		e.Text += ": " + cutRunes(t, 400)
	}
	return nil, e
}

func crmWhy(paths ...string) func(any) string {
	return func(x any) string {
		for _, p := range append(paths, "message", "error_description", "error.message", "error") {
			if t := flow.Pick(x, p); t != "" && t[0] != '{' && t[0] != '[' {
				return t
			}
		}
		return ""
	}
}

func crmTime(v any) time.Time {
	t := strings.TrimSpace(plain(v))
	if t == "" {
		return time.Time{}
	}
	if n, err := strconv.ParseInt(t, 10, 64); err == nil && n > 1e11 {
		return time.UnixMilli(n).UTC()
	}
	for _, f := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.000-0700", "2006-01-02T15:04:05-0700", "2006-01-02 15:04:05", "2006-01-02"} {
		if x, err := time.Parse(f, t); err == nil {
			return x.UTC()
		}
	}
	return time.Time{}
}

// plain is a value as text.
func plain(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case crmRef:
		return string(x)
	case json.Number:
		return x.String()
	case bool:
		return map[bool]string{true: "yes", false: "no"}[x]
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int64:
		return strconv.FormatInt(x, 10)
	}
	return ""
}

func rows(x any, path string) []any {
	for _, k := range strings.Split(path, ".") {
		if k == "" {
			continue
		}
		m, _ := x.(map[string]any)
		x = m[k]
	}
	l, _ := x.([]any)
	return l
}

func crmSub(x any, key string) any { m, _ := x.(map[string]any); return m[key] }

func splitName(n string) (string, string) {
	w := strings.Fields(n)
	if len(w) < 2 {
		return "", strings.Join(w, "")
	}
	return strings.Join(w[:len(w)-1], " "), w[len(w)-1]
}

// lastDigits compares phone numbers that are written in different ways.
func lastDigits(p string) string {
	d := strings.TrimLeft(digitsOnly.ReplaceAllString(p, ""), "0")
	return d[max(0, len(d)-9):]
}

// ── HubSpot ──

type hubspot struct {
	*crmWeb
	portal string
	pipe   map[string]string // stage → pipeline
}

var hubTypes = map[string]string{"contacts": "0-1", "companies": "0-2", "deals": "0-3", "tickets": "0-5"}

func (h *hubspot) Check(ctx context.Context) (string, error) {
	x, err := h.do(ctx, "GET", "/account-info/v3/details", nil)
	if err != nil {
		return "", err
	}
	h.portal = flow.Pick(x, "portalId")
	return h.portal, nil
}

func (h *hubspot) Objects(ctx context.Context) ([]crmOption, error) {
	l := []crmOption{{"contacts", "Contacts"}, {"companies", "Companies"}, {"deals", "Deals"}, {"tickets", "Tickets"}}
	if x, err := h.do(ctx, "GET", "/crm/v3/schemas", nil); err == nil { // own objects need a bigger plan of HubSpot
		for _, o := range rows(x, "results") {
			l = append(l, crmOption{flow.Pick(o, "objectTypeId"), first(flow.Pick(o, "labels.plural"), flow.Pick(o, "name"))})
		}
	}
	return l, nil
}

func (h *hubspot) stages(ctx context.Context, object string) ([]crmOption, error) {
	x, err := h.do(ctx, "GET", "/crm/v3/pipelines/"+object, nil)
	if err != nil {
		return nil, err
	}
	h.pipe = map[string]string{}
	l, many := []crmOption{}, len(rows(x, "results")) > 1
	for _, p := range rows(x, "results") {
		for _, g := range rows(p, "stages") {
			id, name := flow.Pick(g, "id"), flow.Pick(g, "label")
			if many {
				name = flow.Pick(p, "label") + ": " + name
			}
			h.pipe[id] = flow.Pick(p, "id")
			l = append(l, crmOption{id, name})
		}
	}
	return l, nil
}

func (h *hubspot) Fields(ctx context.Context, object string) ([]crmField, error) {
	x, err := h.do(ctx, "GET", "/crm/v3/properties/"+object, nil)
	if err != nil {
		return nil, err
	}
	l := []crmField{}
	if object == "contacts" {
		l = append(l, crmField{Key: "~name", Label: "Full name", Kind: "name"}, crmField{Key: "~company", Label: "Company (record)", Kind: "record", To: "companies"})
	}
	if object == "deals" || object == "tickets" {
		l = append(l, crmField{Key: "~contact", Label: "Contact (record)", Kind: "record", To: "contacts"}, crmField{Key: "~company", Label: "Company (record)", Kind: "record", To: "companies"})
	}
	for _, p := range rows(x, "results") {
		if flow.Pick(p, "hidden") == "true" {
			continue
		}
		f := crmField{Key: flow.Pick(p, "name"), Label: flow.Pick(p, "label"), Kind: "text", Read: flow.Pick(p, "modificationMetadata.readOnlyValue") == "true" || flow.Pick(p, "calculated") == "true"}
		ft := flow.Pick(p, "fieldType")
		switch flow.Pick(p, "type") {
		case "number":
			f.Kind = "number"
		case "date":
			f.Kind = "date"
		case "datetime":
			f.Kind = "time"
		case "bool":
			f.Kind = "yes_no"
		case "phone_number":
			f.Kind = "phone"
		case "enumeration":
			f.Kind = "choice"
			if ft == "checkbox" {
				f.Kind = "choices"
			}
			if ft == "booleancheckbox" {
				f.Kind = "yes_no"
			}
			for _, o := range rows(p, "options") {
				if flow.Pick(o, "hidden") != "true" {
					f.Options = append(f.Options, crmOption{flow.Pick(o, "value"), flow.Pick(o, "label")})
				}
			}
		default:
			if ft == "textarea" || ft == "html" {
				f.Kind = "long"
			}
			if ft == "phonenumber" {
				f.Kind = "phone"
			}
			if f.Key == "email" {
				f.Kind = "email"
			}
		}
		switch f.Key {
		case "hubspot_owner_id":
			f.Kind, f.Options = "owner", nil
		case "dealstage", "hs_pipeline_stage":
			if f.Options, err = h.stages(ctx, object); err != nil {
				return nil, err
			}
			f.Kind, f.Need = "choice", true
		case "pipeline", "hs_pipeline": // follows from the stage
			continue
		case "dealname", "subject":
			f.Need = true
		}
		l = append(l, f)
	}
	return l, nil
}

func (h *hubspot) stamp(object string) string {
	if object == "contacts" {
		return "lastmodifieddate"
	}
	return "hs_lastmodifieddate"
}

// props are the real fields behind the keys.
func hubProps(keys []string) []string {
	l := []string{}
	for _, k := range keys {
		switch {
		case k == "~name":
			l = append(l, "firstname", "lastname")
		case !strings.HasPrefix(k, "~"):
			l = append(l, k)
		}
	}
	return l
}

func (h *hubspot) recs(ctx context.Context, object string, list []any, keys []string) ([]crmRec, error) {
	out := []crmRec{}
	for _, x := range list {
		p := crmSub(x, "properties")
		r := crmRec{ID: flow.Pick(x, "id"), At: crmTime(first(flow.Pick(p, h.stamp(object)), flow.Pick(x, "updatedAt"))), Vals: map[string]any{}}
		for _, k := range keys {
			if k == "~name" {
				r.Vals[k] = strings.TrimSpace(flow.Pick(p, "firstname") + " " + flow.Pick(p, "lastname"))
			} else if !strings.HasPrefix(k, "~") {
				r.Vals[k] = crmSub(p, k)
			}
		}
		out = append(out, r)
	}
	for k, to := range map[string]string{"~company": "companies", "~contact": "contacts"} {
		if !slices.Contains(keys, k) || len(out) == 0 {
			continue
		}
		in := []M{}
		for _, r := range out {
			in = append(in, M{"id": r.ID})
		}
		x, err := h.do(ctx, "POST", "/crm/v4/associations/"+object+"/"+to+"/batch/read", M{"inputs": in})
		if err != nil {
			return nil, err
		}
		for _, a := range rows(x, "results") {
			for i := range out {
				if out[i].ID == flow.Pick(a, "from.id") {
					out[i].Vals[k] = flow.Pick(a, "to.0.toObjectId")
				}
			}
		}
	}
	return out, nil
}

func (h *hubspot) search(ctx context.Context, object string, q M, keys []string) ([]crmRec, any, error) {
	q["properties"] = append(hubProps(keys), h.stamp(object))
	x, err := h.do(ctx, "POST", "/crm/v3/objects/"+object+"/search", q)
	if err != nil {
		return nil, nil, err
	}
	l, err := h.recs(ctx, object, rows(x, "results"), keys)
	return l, x, err
}

func (h *hubspot) Page(ctx context.Context, object string, keys []string, cur *crmCur) ([]crmRec, bool, error) {
	at := h.stamp(object)
	q := M{"limit": 100, "sorts": []M{{"propertyName": at, "direction": "ASCENDING"}}, "filterGroups": []M{{"filters": []M{{"propertyName": at, "operator": "GTE", "value": strconv.FormatInt(max(cur.Since.UnixMilli(), 0), 10)}}}}}
	if cur.After != "" {
		q["after"] = cur.After
	}
	l, x, err := h.search(ctx, object, q, keys)
	if err != nil {
		return nil, false, err
	}
	cur.N += len(l)
	cur.After = flow.Pick(x, "paging.next.after")
	more := cur.After != ""
	if more && cur.N >= 9800 { // a search ends after 10,000 records: start a new one where this one is
		at := l[len(l)-1].At
		if !at.After(cur.Since) {
			at = cur.Since.Add(time.Millisecond)
		}
		cur.Since, cur.After, cur.N = at, "", 0
	}
	return l, more, nil
}

func (h *hubspot) Get(ctx context.Context, object, id string, keys []string) (*crmRec, error) {
	x, err := h.do(ctx, "GET", "/crm/v3/objects/"+object+"/"+url.PathEscape(id)+"?properties="+url.QueryEscape(strings.Join(append(hubProps(keys), h.stamp(object)), ",")), nil)
	if crmGone(err) || err == nil && flow.Pick(x, "archived") == "true" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	l, err := h.recs(ctx, object, []any{x}, keys)
	if err != nil {
		return nil, err
	}
	return &l[0], nil
}

func crmGone(err error) bool {
	var e *crmErr
	return errors.As(err, &e) && (e.Code == 404 || e.Code == 410)
}

func (h *hubspot) Find(ctx context.Context, object string, f *crmField, value string, keys []string) ([]crmRec, error) {
	one := func(k, op, v string) M { return M{"filters": []M{{"propertyName": k, "operator": op, "value": v}}} }
	groups := []M{one(f.Key, "EQ", value)}
	if f.Kind == "phone" {
		d := lastDigits(value)
		groups = append(groups, one(f.Key, "CONTAINS_TOKEN", "*"+d))
		if object == "contacts" {
			groups = append(groups, one("hs_searchable_calculated_phone_number", "CONTAINS_TOKEN", "*"+d))
		}
	}
	if f.Key == "~name" {
		a, b := splitName(value)
		groups = []M{{"filters": []M{{"propertyName": "firstname", "operator": "EQ", "value": a}, {"propertyName": "lastname", "operator": "EQ", "value": b}}}}
	}
	l, _, err := h.search(ctx, object, M{"limit": 10, "filterGroups": groups}, keys)
	return l, err
}

func (h *hubspot) write(ctx context.Context, object, id string, vals map[string]any) (string, error) {
	p, ties := M{}, map[string]string{}
	for k, v := range vals {
		switch k {
		case "~name":
			p["firstname"], p["lastname"] = splitName(plain(v))
		case "~company":
			ties["companies"] = plain(v)
		case "~contact":
			ties["contacts"] = plain(v)
		case "dealstage", "hs_pipeline_stage":
			if h.pipe == nil {
				if _, err := h.stages(ctx, object); err != nil {
					return "", err
				}
			}
			p[k] = v
			if q := h.pipe[plain(v)]; q != "" {
				p[map[string]string{"dealstage": "pipeline", "hs_pipeline_stage": "hs_pipeline"}[k]] = q
			}
		default:
			switch x := v.(type) {
			case []string:
				p[k] = strings.Join(x, ";")
			case bool:
				p[k] = strconv.FormatBool(x)
			case time.Time:
				p[k] = strconv.FormatInt(x.UnixMilli(), 10)
			default:
				p[k] = v
			}
		}
	}
	if id == "" {
		x, err := h.do(ctx, "POST", "/crm/v3/objects/"+object, M{"properties": p})
		if err != nil {
			return "", err
		}
		id = flow.Pick(x, "id")
	} else if len(p) > 0 {
		if _, err := h.do(ctx, "PATCH", "/crm/v3/objects/"+object+"/"+id, M{"properties": p}); err != nil {
			return id, err
		}
	}
	for to, other := range ties {
		if other != "" {
			if err := h.tie(ctx, object, id, to, other); err != nil {
				return id, err
			}
		}
	}
	return id, nil
}

func (h *hubspot) tie(ctx context.Context, a, x, b, y string) error {
	_, err := h.do(ctx, "PUT", "/crm/v4/objects/"+a+"/"+x+"/associations/default/"+b+"/"+y, nil)
	return err
}
func (h *hubspot) Create(ctx context.Context, object string, v map[string]any) (string, error) {
	return h.write(ctx, object, "", v)
}
func (h *hubspot) Update(ctx context.Context, object, id string, v map[string]any) error {
	_, err := h.write(ctx, object, id, v)
	return err
}

func (h *hubspot) Act(ctx context.Context, a *crmAct, id string) (string, error) {
	ms := func(t time.Time) string { return strconv.FormatInt(t.UnixMilli(), 10) }
	text := strings.ReplaceAll(crmHTML(a.Body), "\n", "<br>")
	p := M{"hs_timestamp": ms(a.Start)}
	if a.Owner != "" {
		p["hubspot_owner_id"] = a.Owner
	}
	switch a.Kind {
	case "calls":
		p["hs_call_title"], p["hs_call_body"], p["hs_call_duration"], p["hs_call_from_number"], p["hs_call_to_number"] = a.Title, text, strconv.Itoa(a.Seconds*1000), a.From, a.To
		p["hs_call_direction"] = map[bool]string{true: "INBOUND", false: "OUTBOUND"}[a.In]
		p["hs_call_status"] = first(map[string]string{"answered": "COMPLETED", "busy": "BUSY", "failed": "FAILED"}[a.State], "NO_ANSWER")
	case "notes":
		p["hs_note_body"] = text
	case "tasks":
		p["hs_task_subject"], p["hs_task_body"], p["hs_task_status"], p["hs_task_type"] = a.Title, a.Body, map[bool]string{true: "COMPLETED", false: "NOT_STARTED"}[a.Done], first(map[string]string{"call": "CALL", "email": "EMAIL"}[a.Type], "TODO")
	case "meetings":
		p["hs_meeting_title"], p["hs_meeting_body"], p["hs_meeting_start_time"] = a.Title, text, ms(a.Start)
		if a.End != nil {
			p["hs_meeting_end_time"] = ms(*a.End)
		}
		p["hs_meeting_outcome"] = first(map[string]string{"held": "COMPLETED", "missed": "NO_SHOW", "cancelled": "CANCELED"}[a.State], "SCHEDULED")
	}
	if id != "" {
		_, err := h.do(ctx, "PATCH", "/crm/v3/objects/"+a.Kind+"/"+id, M{"properties": p})
		return id, err
	}
	x, err := h.do(ctx, "POST", "/crm/v3/objects/"+a.Kind, M{"properties": p})
	if err != nil {
		return "", err
	}
	id = flow.Pick(x, "id")
	for _, t := range [][2]string{{a.PersonKind, a.Person}, {"companies", a.Org}, {"deals", a.Deal}} {
		if t[1] != "" && err == nil {
			err = h.tie(ctx, a.Kind, id, t[0], t[1])
		}
	}
	return id, err
}

func crmHTML(t string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(t)
}

func (h *hubspot) Owners(ctx context.Context) ([]crmOwner, error) {
	l, after := []crmOwner{}, ""
	for range 20 {
		x, err := h.do(ctx, "GET", "/crm/v3/owners?limit=100"+after, nil)
		if err != nil {
			return nil, err
		}
		for _, o := range rows(x, "results") {
			l = append(l, crmOwner{ID: flow.Pick(o, "id"), Email: flow.Pick(o, "email"), Name: strings.TrimSpace(flow.Pick(o, "firstName") + " " + flow.Pick(o, "lastName"))})
		}
		n := flow.Pick(x, "paging.next.after")
		if n == "" {
			break
		}
		after = "&after=" + url.QueryEscape(n)
	}
	return l, nil
}

func (h *hubspot) Link(object, id string) string {
	return "https://app.hubspot.com/contacts/" + h.portal + "/record/" + first(hubTypes[object], object) + "/" + id
}

// ── Salesforce ──

type salesforce struct {
	*crmWeb
	link string
}

const sfPath = "/services/data/v62.0"

func soql(v string) string { return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(v) + "'" }

func (h *salesforce) Check(ctx context.Context) (string, error) {
	l, err := h.query(ctx, "SELECT Name FROM Organization LIMIT 1")
	if err != nil {
		return "", err
	}
	if len(l) == 0 {
		return "", nil
	}
	return flow.Pick(l[0], "Name"), nil
}

func (h *salesforce) query(ctx context.Context, q string) ([]any, error) {
	x, err := h.do(ctx, "GET", sfPath+"/query?q="+url.QueryEscape(q), nil)
	return rows(x, "records"), err
}

func (h *salesforce) Objects(ctx context.Context) ([]crmOption, error) {
	l := []crmOption{{"Contact", "Contacts"}, {"Lead", "Leads"}, {"Account", "Accounts"}, {"Opportunity", "Opportunities"}, {"Case", "Cases"}}
	x, err := h.do(ctx, "GET", sfPath+"/sobjects", nil)
	if err != nil {
		return nil, err
	}
	for _, o := range rows(x, "sobjects") {
		if flow.Pick(o, "custom") == "true" && flow.Pick(o, "createable") == "true" && flow.Pick(o, "queryable") == "true" && flow.Pick(o, "customSetting") != "true" {
			l = append(l, crmOption{flow.Pick(o, "name"), first(flow.Pick(o, "labelPlural"), flow.Pick(o, "label"))})
		}
	}
	return l, nil
}

func (h *salesforce) Fields(ctx context.Context, object string) ([]crmField, error) {
	x, err := h.do(ctx, "GET", sfPath+"/sobjects/"+url.PathEscape(object)+"/describe", nil)
	if err != nil {
		return nil, err
	}
	l := []crmField{}
	for _, p := range rows(x, "fields") {
		is := func(k string) bool { return flow.Pick(p, k) == "true" }
		f := crmField{Key: flow.Pick(p, "name"), Label: flow.Pick(p, "label"), Read: !is("updateable") && !is("createable"), Once: !is("updateable") && is("createable"), Need: is("createable") && !is("nillable") && !is("defaultedOnCreate")}
		switch t := flow.Pick(p, "type"); t {
		case "string", "id", "encryptedstring", "combobox":
			f.Kind = "text"
		case "textarea":
			f.Kind = "long"
		case "email", "phone":
			f.Kind = t
		case "url":
			f.Kind = "link"
		case "boolean":
			f.Kind, f.Need = "yes_no", false
		case "int", "double", "currency", "percent", "long":
			f.Kind = "number"
		case "date":
			f.Kind = "date"
		case "datetime":
			f.Kind = "time"
		case "picklist", "multipicklist":
			f.Kind = map[string]string{"picklist": "choice", "multipicklist": "choices"}[t]
			for _, o := range rows(p, "picklistValues") {
				if flow.Pick(o, "active") != "false" {
					f.Options = append(f.Options, crmOption{flow.Pick(o, "value"), first(flow.Pick(o, "label"), flow.Pick(o, "value"))})
				}
			}
		case "reference":
			f.Kind, f.To = "record", flow.Pick(p, "referenceTo.0")
			if f.Label = strings.TrimSuffix(f.Label, " ID"); f.Key == "OwnerId" {
				f.Kind, f.To, f.Need = "owner", "", false
			}
		default:
			continue
		}
		if object == "Contact" || object == "Lead" {
			if f.Key == "FirstName" {
				l = append(l, crmField{Key: "~name", Label: "Full name", Kind: "name"})
			}
			if f.Key == "Name" {
				continue
			}
			if f.Key == "LastName" { // comes with the full name
				f.Need = false
			}
		}
		l = append(l, f)
	}
	return l, nil
}

func (h *salesforce) cols(object string, keys []string) string {
	l := []string{"Id", "SystemModstamp"}
	for _, k := range keys {
		if k == "~name" {
			l = append(l, "FirstName", "LastName")
		} else if !strings.HasPrefix(k, "~") && !slices.Contains(l, k) {
			l = append(l, k)
		}
	}
	return strings.Join(l, ",")
}

func (h *salesforce) recs(l []any, keys []string) []crmRec {
	out := []crmRec{}
	for _, x := range l {
		r := crmRec{ID: flow.Pick(x, "Id"), At: crmTime(flow.Pick(x, "SystemModstamp")), Vals: map[string]any{}}
		for _, k := range keys {
			if k == "~name" {
				r.Vals[k] = strings.TrimSpace(flow.Pick(x, "FirstName") + " " + flow.Pick(x, "LastName"))
			} else {
				r.Vals[k] = crmSub(x, k)
			}
		}
		out = append(out, r)
	}
	return out
}

func (h *salesforce) Page(ctx context.Context, object string, keys []string, cur *crmCur) ([]crmRec, bool, error) {
	at := cur.Since.UTC().Format("2006-01-02T15:04:05.000Z")
	where := "SystemModstamp>=" + at
	if cur.Last != "" {
		where = "SystemModstamp>" + at + " OR (SystemModstamp=" + at + " AND Id>" + soql(cur.Last) + ")"
	}
	l, err := h.query(ctx, "SELECT "+h.cols(object, keys)+" FROM "+object+" WHERE "+where+" ORDER BY SystemModstamp,Id LIMIT 200")
	if err != nil {
		return nil, false, err
	}
	out := h.recs(l, keys)
	if n := len(out); n > 0 {
		cur.Since, cur.Last = out[n-1].At, out[n-1].ID
	}
	return out, len(out) == 200, nil
}

func (h *salesforce) Get(ctx context.Context, object, id string, keys []string) (*crmRec, error) {
	l, err := h.query(ctx, "SELECT "+h.cols(object, keys)+" FROM "+object+" WHERE Id="+soql(id))
	if err != nil || len(l) == 0 {
		return nil, err
	}
	return &h.recs(l, keys)[0], nil
}

func (h *salesforce) Find(ctx context.Context, object string, f *crmField, value string, keys []string) ([]crmRec, error) {
	cond := f.Key + "=" + soql(value)
	if f.Kind == "phone" { // Salesforce finds a phone number however it is written
		x, err := h.do(ctx, "GET", sfPath+"/parameterizedSearch?q="+url.QueryEscape(lastDigits(value))+"&in=PHONE&sobject="+url.QueryEscape(object)+"&"+url.QueryEscape(object+".fields")+"=id", nil)
		if err != nil {
			return nil, err
		}
		ids := []string{}
		for _, r := range rows(x, "searchRecords") {
			ids = append(ids, soql(flow.Pick(r, "Id")))
		}
		if len(ids) == 0 {
			return nil, nil
		}
		cond = "Id IN (" + strings.Join(ids[:min(len(ids), 10)], ",") + ")"
	}
	if f.Key == "~name" {
		cond = "Name=" + soql(value)
	}
	l, err := h.query(ctx, "SELECT "+h.cols(object, keys)+" FROM "+object+" WHERE "+cond+" ORDER BY SystemModstamp DESC LIMIT 10")
	return h.recs(l, keys), err
}

func (h *salesforce) body(vals map[string]any) M {
	p := M{}
	for k, v := range vals {
		switch x := v.(type) {
		case []string:
			p[k] = strings.Join(x, ";")
		case time.Time:
			p[k] = x.Format("2006-01-02T15:04:05.000Z")
		case crmRef:
			p[k] = nil
			if x != "" {
				p[k] = string(x)
			}
		default:
			p[k] = v
			if v == "" {
				p[k] = nil
			}
		}
		if k == "~name" {
			delete(p, k)
			p["FirstName"], p["LastName"] = splitName(plain(v))
		}
	}
	return p
}

func (h *salesforce) Create(ctx context.Context, object string, vals map[string]any) (string, error) {
	x, err := h.do(ctx, "POST", sfPath+"/sobjects/"+url.PathEscape(object), h.body(vals))
	return flow.Pick(x, "id"), err
}
func (h *salesforce) Update(ctx context.Context, object, id string, vals map[string]any) error {
	_, err := h.do(ctx, "PATCH", sfPath+"/sobjects/"+url.PathEscape(object)+"/"+id, h.body(vals))
	return err
}

func (h *salesforce) Act(ctx context.Context, a *crmAct, id string) (string, error) {
	object, p := "Task", M{"Subject": cutRunes(a.Title, 255), "Description": a.Body, "ActivityDate": a.Start.Format("2006-01-02"), "Status": "Completed"}
	if a.Owner != "" {
		p["OwnerId"] = a.Owner
	}
	switch a.Kind {
	case "calls":
		p["CallDurationInSeconds"], p["CallType"], p["CallDisposition"] = a.Seconds, map[bool]string{true: "Inbound", false: "Outbound"}[a.In], a.State
		if id == "" {
			p["TaskSubtype"] = "Call"
		}
	case "tasks":
		if !a.Done {
			p["Status"] = "Not Started"
		}
	case "meetings":
		end := a.Start.Add(30 * time.Minute)
		if a.End != nil {
			end = *a.End
		}
		object = "Event"
		delete(p, "Status")
		delete(p, "ActivityDate")
		p["StartDateTime"], p["EndDateTime"] = a.Start.Format("2006-01-02T15:04:05Z"), end.UTC().Format("2006-01-02T15:04:05Z")
	}
	if id != "" {
		return id, h.Update(ctx, object, id, p)
	}
	if a.PersonKind == "Contact" || a.PersonKind == "Lead" {
		p["WhoId"] = a.Person
	} else if a.Person != "" {
		p["WhatId"] = a.Person
	}
	if w := first(a.Deal, a.Org); w != "" && a.PersonKind != "Lead" { // a task of a lead cannot have another record
		p["WhatId"] = w
	}
	return h.Create(ctx, object, p)
}

func (h *salesforce) Owners(ctx context.Context) ([]crmOwner, error) {
	l, err := h.query(ctx, "SELECT Id,Name,Email FROM User WHERE IsActive=true AND UserType='Standard' ORDER BY Name LIMIT 1000")
	out := []crmOwner{}
	for _, x := range l {
		out = append(out, crmOwner{ID: flow.Pick(x, "Id"), Name: flow.Pick(x, "Name"), Email: flow.Pick(x, "Email")})
	}
	return out, err
}
func (h *salesforce) Link(_, id string) string { return h.link + "/" + id }

// ── Zoho CRM ──

type zoho struct {
	*crmWeb
	page string
}

const zohoPath = "/crm/v8"

func (h *zoho) Check(ctx context.Context) (string, error) {
	x, err := h.do(ctx, "GET", zohoPath+"/org", nil)
	return flow.Pick(x, "org.0.company_name"), err
}

func (h *zoho) Objects(ctx context.Context) ([]crmOption, error) {
	x, err := h.do(ctx, "GET", zohoPath+"/settings/modules", nil)
	if err != nil {
		return nil, err
	}
	l, own := []crmOption{}, []crmOption{}
	for _, m := range rows(x, "modules") {
		o := crmOption{flow.Pick(m, "api_name"), flow.Pick(m, "plural_label")}
		if flow.Pick(m, "api_supported") != "true" || flow.Pick(m, "creatable") == "false" {
			continue
		}
		if slices.Contains([]string{"Contacts", "Leads", "Accounts", "Deals", "Cases"}, o.Value) {
			l = append(l, o)
		} else if flow.Pick(m, "generated_type") == "custom" {
			own = append(own, o)
		}
	}
	return append(l, own...), nil
}

func (h *zoho) Fields(ctx context.Context, object string) ([]crmField, error) {
	x, err := h.do(ctx, "GET", zohoPath+"/settings/fields?module="+url.QueryEscape(object), nil)
	if err != nil {
		return nil, err
	}
	l := []crmField{}
	if object == "Contacts" || object == "Leads" {
		l = append(l, crmField{Key: "~name", Label: "Full name", Kind: "name"})
	}
	for _, p := range rows(x, "fields") {
		f := crmField{Key: flow.Pick(p, "api_name"), Label: flow.Pick(p, "field_label"), Read: flow.Pick(p, "read_only") == "true" || flow.Pick(p, "field_read_only") == "true", Need: flow.Pick(p, "system_mandatory") == "true"}
		switch t := flow.Pick(p, "data_type"); t {
		case "text", "autonumber":
			f.Kind = "text"
		case "textarea":
			f.Kind = "long"
		case "email", "phone":
			f.Kind = t
		case "website":
			f.Kind = "link"
		case "boolean":
			f.Kind = "yes_no"
		case "integer", "bigint", "double", "currency", "percent", "decimal":
			f.Kind = "number"
		case "date":
			f.Kind = "date"
		case "datetime":
			f.Kind = "time"
		case "picklist", "multiselectpicklist":
			f.Kind = map[string]string{"picklist": "choice", "multiselectpicklist": "choices"}[t]
			for _, o := range rows(p, "pick_list_values") {
				if v := flow.Pick(o, "actual_value"); v != "-None-" {
					f.Options = append(f.Options, crmOption{v, first(flow.Pick(o, "display_value"), v)})
				}
			}
		case "ownerlookup":
			if f.Key != "Owner" {
				continue
			}
			f.Kind = "owner"
		case "lookup":
			f.Kind, f.To = "record", first(flow.Pick(p, "lookup.module.api_name"), flow.Pick(p, "lookup.module"))
		default:
			continue
		}
		if f.Key == "Full_Name" {
			continue
		}
		if f.Key == "Last_Name" {
			f.Need = false
		}
		l = append(l, f)
	}
	return l, nil
}

func (h *zoho) cols(keys []string) string {
	l := []string{"Modified_Time"}
	for _, k := range keys {
		if k == "~name" {
			l = append(l, "First_Name", "Last_Name")
		} else if !slices.Contains(l, k) {
			l = append(l, k)
		}
	}
	return strings.Join(l, ",")
}

func (h *zoho) recs(l []any, keys []string) []crmRec {
	out := []crmRec{}
	for _, x := range l {
		r := crmRec{ID: flow.Pick(x, "id"), At: crmTime(flow.Pick(x, "Modified_Time")), Vals: map[string]any{}}
		for _, k := range keys {
			v := crmSub(x, k)
			if m, ok := v.(map[string]any); ok { // an owner or another record
				v = m["id"]
			}
			if k == "~name" {
				v = strings.TrimSpace(flow.Pick(x, "First_Name") + " " + flow.Pick(x, "Last_Name"))
			}
			r.Vals[k] = v
		}
		out = append(out, r)
	}
	return out
}

func (h *zoho) Page(ctx context.Context, object string, keys []string, cur *crmCur) ([]crmRec, bool, error) {
	h.head["If-Modified-Since"] = cur.Since.UTC().Format("2006-01-02T15:04:05-07:00")
	if cur.Since.Unix() <= 0 {
		delete(h.head, "If-Modified-Since")
	}
	u := zohoPath + "/" + url.PathEscape(object) + "?per_page=200&sort_by=Modified_Time&sort_order=asc&fields=" + url.QueryEscape(h.cols(keys))
	if cur.After != "" {
		u += "&page_token=" + url.QueryEscape(cur.After)
	}
	x, err := h.do(ctx, "GET", u, nil)
	delete(h.head, "If-Modified-Since")
	if err != nil {
		cur.After = "" // a page token lives one day
		return nil, false, err
	}
	l := h.recs(rows(x, "data"), keys)
	cur.After = ""
	if flow.Pick(x, "info.more_records") == "true" {
		cur.After = flow.Pick(x, "info.next_page_token")
	}
	return l, cur.After != "", nil
}

func (h *zoho) Get(ctx context.Context, object, id string, keys []string) (*crmRec, error) {
	x, err := h.do(ctx, "GET", zohoPath+"/"+url.PathEscape(object)+"/"+id+"?fields="+url.QueryEscape(h.cols(keys)), nil)
	if crmGone(err) || err == nil && len(rows(x, "data")) == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &h.recs(rows(x, "data"), keys)[0], nil
}

func (h *zoho) Find(ctx context.Context, object string, f *crmField, value string, keys []string) ([]crmRec, error) {
	q := "criteria=" + url.QueryEscape("("+map[bool]string{true: "Full_Name", false: f.Key}[f.Key == "~name"]+":equals:"+strings.NewReplacer("(", `\(`, ")", `\)`, ",", `\,`, `\`, `\\`).Replace(value)+")")
	if f.Kind == "phone" {
		q = "phone=" + url.QueryEscape(lastDigits(value))
	}
	x, err := h.do(ctx, "GET", zohoPath+"/"+url.PathEscape(object)+"/search?"+q+"&per_page=10&fields="+url.QueryEscape(h.cols(keys)), nil)
	return h.recs(rows(x, "data"), keys), err
}

func (h *zoho) send(ctx context.Context, method, path string, p M) (string, error) {
	x, err := h.do(ctx, method, zohoPath+path, M{"data": []M{p}, "trigger": []string{"workflow"}})
	if err != nil {
		return "", err
	}
	if c := flow.Pick(x, "data.0.code"); c != "SUCCESS" {
		what := first(flow.Pick(x, "data.0.details.api_name"), flow.Pick(x, "data.0.details.json_path"))
		return "", &crmErr{Code: 400, Text: "Zoho did not take it: " + first(flow.Pick(x, "data.0.message"), c) + map[bool]string{true: " (" + what + ")"}[what != ""]}
	}
	return flow.Pick(x, "data.0.details.id"), nil
}

func (h *zoho) body(ctx context.Context, object string, vals map[string]any) M {
	p := M{}
	for k, v := range vals {
		switch x := v.(type) {
		case time.Time:
			p[k] = x.Format("2006-01-02T15:04:05-07:00")
		case crmRef:
			p[k] = M{"id": string(x)}
			if x == "" {
				p[k] = nil
			}
		default:
			p[k] = v
			if v == "" {
				p[k] = nil
			}
		}
		if k == "~name" {
			delete(p, k)
			p["First_Name"], p["Last_Name"] = splitName(plain(v))
		}
	}
	return p
}

// crmRef is the id of another record or of an owner.
type crmRef string

func (h *zoho) Create(ctx context.Context, object string, vals map[string]any) (string, error) {
	return h.send(ctx, "POST", "/"+url.PathEscape(object), h.body(ctx, object, vals))
}
func (h *zoho) Update(ctx context.Context, object, id string, vals map[string]any) error {
	_, err := h.send(ctx, "PUT", "/"+url.PathEscape(object)+"/"+id, h.body(ctx, object, vals))
	return err
}

func (h *zoho) Act(ctx context.Context, a *crmAct, id string) (string, error) {
	day := func(t time.Time) string { return t.Format("2006-01-02T15:04:05-07:00") }
	object, p := map[string]string{"calls": "Calls", "notes": "Notes", "tasks": "Tasks", "meetings": "Events"}[a.Kind], M{}
	switch a.Kind {
	case "calls":
		p["Subject"], p["Call_Start_Time"], p["Description"], p["Call_Type"] = a.Title, day(a.Start), a.Body, map[bool]string{true: "Inbound", false: "Outbound"}[a.In]
		if a.In && a.State != "answered" {
			p["Call_Type"] = "Missed"
		} else {
			m := max(1, int(math.Ceil(float64(a.Seconds)/60)))
			p["Call_Duration"] = fmt.Sprintf("%02d:%02d", m/60, m%60)
		}
	case "notes":
		p["Note_Content"] = a.Body
	case "tasks":
		p["Subject"], p["Description"], p["Status"], p["Due_Date"] = a.Title, a.Body, map[bool]string{true: "Completed", false: "Not Started"}[a.Done], a.Start.Format("2006-01-02")
	case "meetings":
		end := a.Start.Add(30 * time.Minute)
		if a.End != nil {
			end = *a.End
		}
		p["Event_Title"], p["Description"], p["Start_DateTime"], p["End_DateTime"] = a.Title, a.Body, day(a.Start), day(end.UTC())
	}
	if a.Owner != "" {
		p["Owner"] = M{"id": a.Owner}
	}
	if id != "" {
		_, err := h.send(ctx, "PUT", "/"+object+"/"+id, p)
		return id, err
	}
	switch {
	case a.Kind == "notes":
		p["Parent_Id"] = M{"id": a.Person, "module": M{"api_name": a.PersonKind}}
	case a.PersonKind == "Contacts":
		p["Who_Id"] = M{"id": a.Person}
		if a.Deal != "" {
			p["What_Id"], p["$se_module"] = M{"id": a.Deal}, "Deals"
		} else if a.Org != "" {
			p["What_Id"], p["$se_module"] = M{"id": a.Org}, "Accounts"
		}
	default:
		p["What_Id"], p["$se_module"] = M{"id": a.Person}, a.PersonKind
	}
	return h.send(ctx, "POST", "/"+object, p)
}

func (h *zoho) Owners(ctx context.Context) ([]crmOwner, error) {
	x, err := h.do(ctx, "GET", zohoPath+"/users?type=ActiveUsers&per_page=200", nil)
	l := []crmOwner{}
	for _, u := range rows(x, "users") {
		l = append(l, crmOwner{ID: flow.Pick(u, "id"), Name: first(flow.Pick(u, "full_name"), flow.Pick(u, "last_name")), Email: flow.Pick(u, "email")})
	}
	return l, err
}
func (h *zoho) Link(object, id string) string { return h.page + "/crm/tab/" + object + "/" + id }

// ── Pipedrive ──

type pipedrive struct {
	*crmWeb
	link string
	own  map[string]string // kinds of own fields
}

var pipeStd = map[string][]crmField{
	"persons":       {{Key: "name", Label: "Name", Kind: "text", Need: true}, {Key: "emails", Label: "Email", Kind: "email"}, {Key: "phones", Label: "Phone", Kind: "phone"}, {Key: "org_id", Label: "Organization", Kind: "record", To: "organizations", Ints: true}, {Key: "owner_id", Label: "Owner", Kind: "owner", Ints: true}},
	"organizations": {{Key: "name", Label: "Name", Kind: "text", Need: true}, {Key: "address", Label: "Address", Kind: "long"}, {Key: "owner_id", Label: "Owner", Kind: "owner", Ints: true}},
	"deals": {{Key: "title", Label: "Title", Kind: "text", Need: true}, {Key: "value", Label: "Value", Kind: "number"}, {Key: "currency", Label: "Currency", Kind: "text"}, {Key: "~stage", Label: "Stage, won or lost", Kind: "choice"}, {Key: "person_id", Label: "Person", Kind: "record", To: "persons", Ints: true}, {Key: "org_id", Label: "Organization", Kind: "record", To: "organizations", Ints: true},
		{Key: "expected_close_date", Label: "Expected close date", Kind: "date"}, {Key: "lost_reason", Label: "Lost reason", Kind: "text"}, {Key: "owner_id", Label: "Owner", Kind: "owner", Ints: true}},
}

func (h *pipedrive) Check(ctx context.Context) (string, error) {
	x, err := h.do(ctx, "GET", "/v1/users/me", nil)
	return flow.Pick(x, "data.company_name"), err
}
func (h *pipedrive) Objects(context.Context) ([]crmOption, error) {
	return []crmOption{{"persons", "People"}, {"organizations", "Organizations"}, {"deals", "Deals"}}, nil
}

func (h *pipedrive) all(ctx context.Context, path string) ([]any, error) {
	out, after := []any{}, ""
	for range 40 {
		x, err := h.do(ctx, "GET", path+map[bool]string{true: "&", false: "?"}[strings.Contains(path, "?")]+"limit=500"+after, nil)
		if err != nil {
			return nil, err
		}
		out = append(out, rows(x, "data")...)
		n := flow.Pick(x, "additional_data.next_cursor")
		if n == "" {
			break
		}
		after = "&cursor=" + url.QueryEscape(n)
	}
	return out, nil
}

func (h *pipedrive) Fields(ctx context.Context, object string) ([]crmField, error) {
	l := slices.Clone(pipeStd[object])
	one := map[string]string{"persons": "person", "organizations": "organization", "deals": "deal"}[object]
	if one == "" {
		return nil, bad("Pipedrive does not have this kind of record.")
	}
	x, err := h.all(ctx, "/api/v2/"+one+"Fields")
	if err != nil {
		return nil, err
	}
	for _, p := range x {
		if flow.Pick(p, "is_custom_field") != "true" {
			continue
		}
		f := crmField{Key: "custom." + flow.Pick(p, "field_code"), Label: flow.Pick(p, "field_name")}
		switch t := flow.Pick(p, "field_type"); t {
		case "varchar", "varchar_auto":
			f.Kind = "text"
		case "text":
			f.Kind = "long"
		case "double", "int":
			f.Kind = "number"
		case "monetary":
			f.Kind, f.Read = "number", true // needs a currency of its own
		case "phone", "date":
			f.Kind = t
		case "address":
			f.Kind = "long"
		case "enum", "set":
			f.Kind, f.Ints = map[string]string{"enum": "choice", "set": "choices"}[t], true
			for _, o := range rows(p, "options") {
				f.Options = append(f.Options, crmOption{flow.Pick(o, "id"), flow.Pick(o, "label")})
			}
		default:
			continue
		}
		l = append(l, f)
	}
	for i := range l {
		if l[i].Key != "~stage" {
			continue
		}
		pipes, err := h.all(ctx, "/api/v2/pipelines")
		if err != nil {
			return nil, err
		}
		st, err := h.all(ctx, "/api/v2/stages")
		if err != nil {
			return nil, err
		}
		for _, g := range st {
			name := flow.Pick(g, "name")
			for _, p := range pipes {
				if len(pipes) > 1 && flow.Pick(p, "id") == flow.Pick(g, "pipeline_id") {
					name = flow.Pick(p, "name") + ": " + name
				}
			}
			l[i].Options = append(l[i].Options, crmOption{flow.Pick(g, "id"), name})
		}
		l[i].Options = append(l[i].Options, crmOption{"won", "Won"}, crmOption{"lost", "Lost"})
	}
	return l, nil
}

func (h *pipedrive) recs(l []any, keys []string) []crmRec {
	out := []crmRec{}
	for _, x := range l {
		r := crmRec{ID: flow.Pick(x, "id"), At: crmTime(flow.Pick(x, "update_time")), Vals: map[string]any{}}
		for _, k := range keys {
			v := crmSub(x, k)
			if own, ok := strings.CutPrefix(k, "custom."); ok {
				v = crmSub(crmSub(x, "custom_fields"), own)
			}
			switch k {
			case "emails", "phones":
				list, _ := v.([]any)
				v = nil
				for _, e := range list {
					if v == nil || flow.Pick(e, "primary") == "true" {
						v = flow.Pick(e, "value")
					}
				}
			case "~stage":
				if v = flow.Pick(x, "status"); v == "open" {
					v = flow.Pick(x, "stage_id")
				}
			}
			if m, ok := v.(map[string]any); ok { // money, an address
				v = m["value"]
			}
			r.Vals[k] = v
		}
		out = append(out, r)
	}
	return out
}

func (h *pipedrive) Page(ctx context.Context, object string, keys []string, cur *crmCur) ([]crmRec, bool, error) {
	u := "/api/v2/" + object + "?limit=200&sort_by=update_time&sort_direction=asc"
	if cur.Since.Unix() > 0 {
		u += "&updated_since=" + url.QueryEscape(cur.Since.UTC().Format("2006-01-02T15:04:05Z"))
	}
	if cur.After != "" {
		u += "&cursor=" + url.QueryEscape(cur.After)
	}
	x, err := h.do(ctx, "GET", u, nil)
	if err != nil {
		return nil, false, err
	}
	cur.After = flow.Pick(x, "additional_data.next_cursor")
	return h.recs(rows(x, "data"), keys), cur.After != "", nil
}

func (h *pipedrive) Get(ctx context.Context, object, id string, keys []string) (*crmRec, error) {
	x, err := h.do(ctx, "GET", "/api/v2/"+object+"/"+id, nil)
	if crmGone(err) || err == nil && flow.Pick(x, "data.is_deleted") == "true" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &h.recs([]any{crmSub(x, "data")}, keys)[0], nil
}

func (h *pipedrive) Find(ctx context.Context, object string, f *crmField, value string, keys []string) ([]crmRec, error) {
	in, exact := map[string]string{"emails": "email", "phones": "phone"}[f.Key], "&exact_match=true"
	if in == "" {
		if in = f.Key; strings.HasPrefix(in, "custom.") {
			in = "custom_fields"
		}
	}
	if f.Kind == "phone" {
		value, exact = lastDigits(value), ""
	}
	if len([]rune(value)) < 2 {
		return nil, nil
	}
	x, err := h.do(ctx, "GET", "/api/v2/"+object+"/search?limit=10&fields="+in+exact+"&term="+url.QueryEscape(value), nil)
	if err != nil {
		return nil, err
	}
	out := []crmRec{}
	for _, i := range rows(x, "data.items") {
		r, err := h.Get(ctx, object, flow.Pick(i, "item.id"), keys)
		if err != nil {
			return nil, err
		}
		if r != nil {
			out = append(out, *r)
		}
	}
	return out, nil
}

func (h *pipedrive) body(vals map[string]any) M {
	p, own := M{}, M{}
	for k, v := range vals {
		switch x := v.(type) {
		case crmRef:
			v = nil
			if n, err := strconv.ParseInt(string(x), 10, 64); err == nil {
				v = n
			}
		case string:
			if x == "" {
				v = nil
			}
		}
		if c, ok := strings.CutPrefix(k, "custom."); ok {
			own[c] = v
			continue
		}
		switch k {
		case "emails", "phones":
			if v == nil {
				p[k] = []M{}
			} else {
				p[k] = []M{{"value": v, "primary": true, "label": "work"}}
			}
		case "address":
			p[k] = M{"value": v}
			if v == nil {
				p[k] = nil
			}
		case "~stage":
			switch n, err := strconv.Atoi(plain(v)); {
			case err == nil:
				p["stage_id"], p["status"] = n, "open"
			case v != nil:
				p["status"] = v
			}
		default:
			p[k] = v
		}
	}
	if len(own) > 0 {
		p["custom_fields"] = own
	}
	return p
}

func (h *pipedrive) Create(ctx context.Context, object string, vals map[string]any) (string, error) {
	x, err := h.do(ctx, "POST", "/api/v2/"+object, h.body(vals))
	return flow.Pick(x, "data.id"), err
}
func (h *pipedrive) Update(ctx context.Context, object, id string, vals map[string]any) error {
	_, err := h.do(ctx, "PATCH", "/api/v2/"+object+"/"+id, h.body(vals))
	return err
}

func (h *pipedrive) Act(ctx context.Context, a *crmAct, id string) (string, error) {
	n := func(t string) any {
		if v, err := strconv.ParseInt(t, 10, 64); err == nil {
			return v
		}
		return nil
	}
	p, path := M{}, "/api/v2/activities"
	if a.Kind == "notes" { // notes still have the first version of the interface
		path = "/v1/notes"
		p["content"] = strings.ReplaceAll(crmHTML(a.Body), "\n", "<br>")
	} else {
		p["subject"], p["note"], p["due_date"], p["due_time"], p["done"] = a.Title, strings.ReplaceAll(crmHTML(a.Body), "\n", "<br>"), a.Start.Format("2006-01-02"), a.Start.Format("15:04"), a.Done
		p["type"] = map[string]string{"calls": "call", "meetings": "meeting", "tasks": first(map[string]string{"call": "call", "email": "email", "meeting": "meeting"}[a.Type], "task")}[a.Kind]
		if s := a.Seconds; s > 0 {
			m := (s + 59) / 60
			p["duration"] = fmt.Sprintf("%02d:%02d", m/60, m%60)
		} else if a.End != nil {
			m := int(a.End.Sub(a.Start).Minutes())
			p["duration"] = fmt.Sprintf("%02d:%02d", m/60, m%60)
		}
		if a.Owner != "" {
			p["owner_id"] = n(a.Owner)
		}
	}
	if id != "" {
		_, err := h.do(ctx, map[bool]string{true: "PUT", false: "PATCH"}[a.Kind == "notes"], path+"/"+id, p)
		return id, err
	}
	switch {
	case a.PersonKind == "organizations":
		p["org_id"] = n(a.Person)
	case a.Kind == "notes":
		p["person_id"] = n(a.Person)
	default:
		p["participants"] = []M{{"person_id": n(a.Person), "primary": true}}
	}
	if a.Org != "" {
		p["org_id"] = n(a.Org)
	}
	if a.Deal != "" {
		p["deal_id"] = n(a.Deal)
	}
	x, err := h.do(ctx, "POST", path, p)
	return flow.Pick(x, "data.id"), err
}

func (h *pipedrive) Owners(ctx context.Context) ([]crmOwner, error) {
	x, err := h.do(ctx, "GET", "/v1/users", nil)
	l := []crmOwner{}
	for _, u := range rows(x, "data") {
		if flow.Pick(u, "active_flag") != "false" {
			l = append(l, crmOwner{ID: flow.Pick(u, "id"), Name: flow.Pick(u, "name"), Email: flow.Pick(u, "email")})
		}
	}
	return l, err
}
func (h *pipedrive) Link(object, id string) string {
	return h.link + "/" + first(map[string]string{"persons": "person", "organizations": "organization", "deals": "deal"}[object], object) + "/" + id
}

// ── any other system, described in the panel ──

type crmCall struct {
	Method string `json:"method,omitempty"`
	URL    string `json:"url,omitempty"`
	Body   string `json:"body,omitempty"`
}

type crmThing struct {
	Object  string     `json:"object"`
	Label   string     `json:"label"`
	List    string     `json:"list,omitempty"`    // GET with {{since}} and {{page}}
	Items   string     `json:"items,omitempty"`   // where the answer has the records
	Size    int        `json:"size,omitempty"`    // records on a full page
	One     string     `json:"one,omitempty"`     // GET with {{id}}
	OneAt   string     `json:"one_at,omitempty"`  // where that answer has the record
	Find    string     `json:"find,omitempty"`    // GET with {{value}}
	ID      string     `json:"id,omitempty"`      // where a record has its id
	Updated string     `json:"updated,omitempty"` // and the time of its last change
	Create  crmCall    `json:"create,omitempty"`
	Update  crmCall    `json:"update,omitempty"`
	Wrap    string     `json:"wrap,omitempty"`   // the record is sent inside this key
	NewID   string     `json:"new_id,omitempty"` // where the answer to a new record has the id
	Page    string     `json:"page,omitempty"`   // the page of a record, with {{id}}
	Fields  []crmField `json:"fields"`
}

type crmRecipe struct {
	Test    string     `json:"test,omitempty"`
	Objects []crmThing `json:"objects"`
	History crmCall    `json:"history,omitempty"` // calls, notes, tasks and meetings
}

type customCRM struct {
	*crmWeb
	r crmRecipe
}

func fillURL(u string, v map[string]string) string {
	esc := map[string]string{}
	for k, x := range v {
		esc[k] = strings.ReplaceAll(url.QueryEscape(x), "+", "%20")
	}
	return flow.Fill(u, esc)
}

func (h *customCRM) thing(object string) (*crmThing, error) {
	for i := range h.r.Objects {
		if h.r.Objects[i].Object == object {
			return &h.r.Objects[i], nil
		}
	}
	return nil, bad("This kind of record is not described: " + object + ".")
}

func (h *customCRM) Check(ctx context.Context) (string, error) {
	u := h.r.Test
	if u == "" && len(h.r.Objects) > 0 {
		u = fillURL(h.r.Objects[0].List, map[string]string{"since": "1970-01-01T00:00:00Z", "page": "1"})
	}
	if u == "" {
		return "", bad("Describe at least one kind of record.")
	}
	_, err := h.do(ctx, "GET", u, nil)
	return "", err
}
func (h *customCRM) Objects(context.Context) ([]crmOption, error) {
	l := []crmOption{}
	for _, t := range h.r.Objects {
		l = append(l, crmOption{t.Object, first(t.Label, t.Object)})
	}
	return l, nil
}
func (h *customCRM) Fields(_ context.Context, object string) ([]crmField, error) {
	t, err := h.thing(object)
	if err != nil {
		return nil, err
	}
	return t.Fields, nil
}

func (h *customCRM) recs(t *crmThing, l []any, keys []string) []crmRec {
	out := []crmRec{}
	for _, x := range l {
		r := crmRec{ID: flow.Pick(x, first(t.ID, "id")), At: crmTime(flow.Pick(x, t.Updated)), Vals: map[string]any{}}
		for _, k := range keys {
			r.Vals[k] = flow.Pick(x, k)
			if strings.HasPrefix(plain(r.Vals[k]), "[") { // several choices
				var l []any
				if json.Unmarshal([]byte(plain(r.Vals[k])), &l) == nil {
					r.Vals[k] = l
				}
			}
		}
		if r.ID != "" {
			out = append(out, r)
		}
	}
	return out
}

func (h *customCRM) Page(ctx context.Context, object string, keys []string, cur *crmCur) ([]crmRec, bool, error) {
	t, err := h.thing(object)
	if err != nil || t.List == "" {
		return nil, false, err
	}
	n, _ := strconv.Atoi(cur.After)
	n = max(n, 1)
	x, err := h.do(ctx, "GET", fillURL(t.List, map[string]string{"since": cur.Since.UTC().Format("2006-01-02T15:04:05Z"), "page": strconv.Itoa(n)}), nil)
	if err != nil {
		return nil, false, err
	}
	l := h.recs(t, rows(x, t.Items), keys)
	cur.After = ""
	more := strings.Contains(t.List, "{{page}}") && len(l) > 0 && len(l) >= t.Size && n < 5000
	if more {
		cur.After = strconv.Itoa(n + 1)
	}
	return l, more, nil
}

func (h *customCRM) Get(ctx context.Context, object, id string, keys []string) (*crmRec, error) {
	t, err := h.thing(object)
	if err != nil {
		return nil, err
	}
	if t.One == "" {
		return nil, bad("The request for one record is not described.")
	}
	x, err := h.do(ctx, "GET", fillURL(t.One, map[string]string{"id": id}), nil)
	if crmGone(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, k := range strings.Split(t.OneAt, ".") {
		if k != "" {
			x = crmSub(x, k)
		}
	}
	l := h.recs(t, []any{x}, keys)
	if len(l) == 0 {
		return nil, nil
	}
	return &l[0], nil
}

func (h *customCRM) Find(ctx context.Context, object string, f *crmField, value string, keys []string) ([]crmRec, error) {
	t, err := h.thing(object)
	if err != nil || t.Find == "" {
		return nil, err
	}
	x, err := h.do(ctx, "GET", fillURL(t.Find, map[string]string{"value": value, "field": f.Key}), nil)
	if crmGone(err) {
		return nil, nil
	}
	return h.recs(t, rows(x, t.Items), keys), err
}

func (h *customCRM) body(t *crmThing, vals map[string]any) any {
	p := M{}
	for k, v := range vals {
		if x, ok := v.(time.Time); ok {
			v = x.Format(time.RFC3339)
		}
		at, parts := p, strings.Split(k, ".")
		for _, s := range parts[:len(parts)-1] {
			n, ok := at[s].(M)
			if !ok {
				n = M{}
				at[s] = n
			}
			at = n
		}
		at[parts[len(parts)-1]] = v
	}
	if t.Wrap != "" {
		return M{t.Wrap: p}
	}
	return p
}

func (h *customCRM) Create(ctx context.Context, object string, vals map[string]any) (string, error) {
	t, err := h.thing(object)
	if err != nil {
		return "", err
	}
	if t.Create.URL == "" {
		return "", bad("The request for a new record is not described.")
	}
	x, err := h.do(ctx, first(t.Create.Method, "POST"), t.Create.URL, h.body(t, vals))
	if err != nil {
		return "", err
	}
	id := flow.Pick(x, first(t.NewID, t.ID, "id"))
	if id == "" {
		return "", &crmErr{Code: 400, Text: "The answer to the new record has no id at “" + first(t.NewID, t.ID, "id") + "”."}
	}
	return id, nil
}

func (h *customCRM) Update(ctx context.Context, object, id string, vals map[string]any) error {
	t, err := h.thing(object)
	if err != nil {
		return err
	}
	if t.Update.URL == "" {
		return bad("The request for changes is not described.")
	}
	_, err = h.do(ctx, first(t.Update.Method, "PATCH"), fillURL(t.Update.URL, map[string]string{"id": id}), h.body(t, vals))
	return err
}

func (h *customCRM) Act(ctx context.Context, a *crmAct, id string) (string, error) {
	if h.r.History.URL == "" || id != "" { // what is there stays as it is
		return id, nil
	}
	end := ""
	if a.End != nil {
		end = a.End.UTC().Format(time.RFC3339)
	}
	v := map[string]string{"kind": strings.TrimSuffix(a.Kind, "s"), "title": a.Title, "text": a.Body, "person_id": a.Person, "company_id": a.Org, "deal_id": a.Deal, "owner_id": a.Owner, "seconds": strconv.Itoa(a.Seconds), "direction": map[bool]string{true: "inbound", false: "outbound"}[a.In], "result": a.State, "from": a.From, "to": a.To, "start": a.Start.UTC().Format(time.RFC3339), "end": end}
	b, _, err := payBody(h.r.History.Body, v)
	if err != nil {
		return "", bad("The text of the history request is not valid JSON.")
	}
	var in any = v
	if strings.TrimSpace(b) != "" {
		in = json.RawMessage(b)
	}
	x, err := h.do(ctx, first(h.r.History.Method, "POST"), fillURL(h.r.History.URL, v), in)
	return first(flow.Pick(x, "id"), flow.Pick(x, "data.id"), "sent"), err
}
func (h *customCRM) Owners(context.Context) ([]crmOwner, error) { return nil, nil }
func (h *customCRM) Link(object, id string) string {
	if t, err := h.thing(object); err == nil && t.Page != "" {
		return fillURL(t.Page, map[string]string{"id": id})
	}
	return ""
}

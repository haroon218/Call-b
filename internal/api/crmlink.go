package api

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/flow"
	"github.com/jackc/pgx/v5"
)

// Keeping records the same here and in another CRM. A database trigger notices every change on this side (crm_queue), the other side is asked
// for its changes. Both ends of a pair are compared field by field with what they had last time (base), so nobody loses a change to another field.

type crmActs struct {
	Calls    bool   `json:"calls"`
	Notes    bool   `json:"notes"`
	Tasks    bool   `json:"tasks"`
	Meetings bool   `json:"meetings"`
	Unknown  string `json:"unknown"` // skip, or create a person
}

type crmLink struct {
	ID, Company          int64
	Provider, Name       string
	Address, Cred, Token string
	Until                *time.Time
	Host, Account        string
	Recipe               json.RawMessage
	Every                int
	Acts                 crmActs
	People               []crmOwner
	PeopleAt             *time.Time
	Country, Zone, Coin  string
	keys                 map[string]string
}

// crmTie connects one of our fields with one of theirs.
type crmTie struct {
	Ours   string            `json:"ours"`
	Theirs string            `json:"theirs"`
	Way    string            `json:"way,omitempty"`    // both, in, out
	Values map[string]string `json:"values,omitempty"` // our value → their value
	Fixed  string            `json:"fixed,omitempty"`  // for new records without a value
}

type crmOnly struct {
	Field string   `json:"field,omitempty"`
	Is    []string `json:"is,omitempty"`
}

type crmMap struct {
	ID          int64
	Entity      string
	Object      string
	Label       string
	Enabled     bool
	Way, Winner string
	Here, There bool
	Match       []string
	Ties        []crmTie
	Only        crmOnly
	Segment     *int64
	Cur         crmCur
	First       bool
	theirs      map[string]*crmField
	ours        map[string]*crmField
	keys        []string // what is read from their side
}

type crmPair struct {
	ID     int64
	Row    int64
	Object string
	Remote string
	Base   map[string]string
	Gone   bool
}

const crmLinkCols = "SELECT l.id,l.company_id,l.provider,l.name,l.address,l.credentials_enc,l.token_enc,l.token_until,l.host,l.account,l.recipe,l.every_minutes,l.acts,l.people,l.people_at,c.country_code,c.timezone,coalesce(nullif(c.settings->>'currency',''),'USD') FROM crm_links l JOIN companies c ON c.id=l.company_id WHERE "
const crmMapCols = "SELECT id,entity,object,label,enabled,way,winner,create_here,create_there,match,fields,only_in,segment_id,cur,first_done FROM crm_maps WHERE "

var crmOrder = []string{"organizations", "contacts", "deals", "tickets", "notes", "tasks", "meetings", "calls"}
var crmEntities = map[string]string{"contacts": "", "organizations": "crm", "deals": "crm", "tickets": "tickets"} // the module each one needs

func (s *Server) crmLinkBy(ctx context.Context, where string, args ...any) (*crmLink, error) {
	l := &crmLink{}
	err := s.DB.Sys.QueryRow(ctx, crmLinkCols+where, args...).Scan(&l.ID, &l.Company, &l.Provider, &l.Name, &l.Address, &l.Cred, &l.Token, &l.Until, &l.Host, &l.Account, &l.Recipe, &l.Every, &l.Acts, &l.People, &l.PeopleAt, &l.Country, &l.Zone, &l.Coin)
	if err != nil {
		return nil, err
	}
	l.keys = map[string]string{}
	if l.Cred != "" {
		t, err := s.Box.Open(l.Cred)
		if err != nil {
			return nil, bad("The keys could not be read. Enter them again.")
		}
		json.Unmarshal([]byte(t), &l.keys)
	}
	return l, nil
}

func (s *Server) crmMaps(ctx context.Context, where string, args ...any) ([]*crmMap, error) {
	q, err := s.DB.Sys.Query(ctx, crmMapCols+where+" ORDER BY array_position('{organizations,contacts,deals,tickets}'::text[],entity) NULLS LAST,id", args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(q, func(r pgx.CollectableRow) (*crmMap, error) {
		m := &crmMap{}
		return m, r.Scan(&m.ID, &m.Entity, &m.Object, &m.Label, &m.Enabled, &m.Way, &m.Winner, &m.Here, &m.There, &m.Match, &m.Ties, &m.Only, &m.Segment, &m.Cur, &m.First)
	})
}

// ── signing in ──

var zohoPlaces = []string{"com", "eu", "in", "com.au", "jp", "ca", "sa", "com.cn", "uk"}

func crmHost(typed, end string) (string, error) {
	t := strings.TrimRight(strings.TrimSpace(typed), "/")
	if t != "" && !strings.Contains(t, "://") {
		if !strings.Contains(t, ".") {
			t += end
		}
		t = "https://" + t
	}
	u, err := url.Parse(t)
	if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
		return "", badField("address", "Enter the address of your account, for example your-company"+end+".")
	}
	if h := u.Hostname(); h != "localhost" && !strings.HasPrefix(h, "127.") {
		u.Scheme = "https" // keys never travel in the open
	}
	return u.Scheme + "://" + u.Host + strings.TrimRight(u.Path, "/"), nil
}

// crmOpen gives the way into the other system, with a token that still works.
func (s *Server) crmOpen(ctx context.Context, l *crmLink) (crmPort, error) {
	w := &crmWeb{http: s.Out.HTTP(40 * time.Second), head: map[string]string{}, why: crmWhy()}
	test := s.Cfg.CRMTestHost // a stand-in for development
	switch l.Provider {
	case "hubspot":
		w.who, w.base, w.gap = "HubSpot", first(test, "https://api.hubapi.com")+map[bool]string{true: "/hubspot"}[test != ""], 110*time.Millisecond
		w.head["Authorization"] = "Bearer " + l.keys["token"]
		w.why = crmWhy("errors.0.message")
		return &hubspot{crmWeb: w, portal: l.Account}, nil
	case "pipedrive":
		b, err := crmHost(l.Address, ".pipedrive.com")
		if err != nil {
			return nil, err
		}
		w.who, w.base, w.gap = "Pipedrive", b, 110*time.Millisecond
		w.head["x-api-token"] = l.keys["token"]
		return &pipedrive{crmWeb: w, link: b}, nil
	case "custom":
		w.who = l.Name
		for _, h := range strings.Split(l.keys["headers"], "\n") {
			if k, v, ok := strings.Cut(h, ":"); ok && strings.TrimSpace(k) != "" {
				w.head[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
		c := &customCRM{crmWeb: w}
		json.Unmarshal(l.Recipe, &c.r)
		return c, nil
	}
	tok := ""
	if l.Token != "" && l.Until != nil && time.Until(*l.Until) > time.Minute {
		tok, _ = s.Box.Open(l.Token)
	}
	place := "https://accounts.zoho." + first(l.Address, "com")
	if test != "" {
		place = test + "/zoho"
	}
	if tok == "" {
		var err error
		if tok, err = s.crmToken(ctx, l, w, place); err != nil {
			return nil, err
		}
	}
	w.base = l.Host
	if l.Provider == "salesforce" {
		w.who = "Salesforce"
		w.head["Authorization"] = "Bearer " + tok
		w.why = crmWhy("0.message")
		return &salesforce{crmWeb: w, link: l.Host}, nil
	}
	w.who, w.gap = "Zoho", 60*time.Millisecond
	w.head["Authorization"] = "Zoho-oauthtoken " + tok
	return &zoho{crmWeb: w, page: strings.Replace(place, "accounts.", "crm.", 1)}, nil
}

// crmToken gets a new token and keeps it for the next runs.
func (s *Server) crmToken(ctx context.Context, l *crmLink, w *crmWeb, place string) (string, error) {
	q, u, lives := url.Values{"client_id": {l.keys["client_id"]}, "client_secret": {l.keys["client_secret"]}}, place+"/oauth/v2/token", 50*time.Minute
	w.who = "Zoho"
	if l.Provider == "salesforce" {
		b, err := crmHost(l.Address, ".my.salesforce.com")
		if err != nil {
			return "", err
		}
		w.who, u, lives = "Salesforce", b+"/services/oauth2/token", 25*time.Minute
		q.Set("grant_type", "client_credentials")
	} else if code := l.keys["code"]; code != "" { // the first time: the code of a self client is good for one use
		q.Set("grant_type", "authorization_code")
		q.Set("code", code)
	} else {
		q.Set("grant_type", "refresh_token")
		q.Set("refresh_token", l.keys["refresh_token"])
	}
	x, err := w.do(ctx, "POST", u, q)
	if err != nil {
		var e *crmErr
		if errors.As(err, &e) && e.Code < 500 && e.Code != 429 {
			e.Code = -401 // the keys are wrong, a new token does not help
		}
		return "", err
	}
	tok := flow.Pick(x, "access_token")
	if tok == "" { // Zoho answers 200 with an error
		return "", &crmErr{Code: -401, Text: w.who + " did not accept the keys: " + first(w.why(x), "no token in the answer")}
	}
	if l.Host = strings.TrimRight(first(flow.Pick(x, "instance_url"), flow.Pick(x, "api_domain")), "/"); l.Host == "" {
		return "", &crmErr{Code: -401, Text: w.who + " did not say which server has your data."}
	}
	if r := flow.Pick(x, "refresh_token"); r != "" && l.Provider == "zoho" {
		l.keys["refresh_token"] = r
		delete(l.keys, "code")
	}
	until := time.Now().Add(lives)
	l.Token, l.Until = s.Box.Seal(tok), &until
	if l.ID != 0 {
		_, err = s.DB.Sys.Exec(ctx, "UPDATE crm_links SET token_enc=$2,token_until=$3,host=$4,credentials_enc=$5 WHERE id=$1", l.ID, l.Token, until, l.Host, s.crmSeal(l.keys))
	}
	return tok, err
}

func (s *Server) crmSeal(k map[string]string) string {
	b, _ := json.Marshal(k)
	return s.Box.Seal(string(b))
}

// ── our fields ──

var crmHide = []string{"position", "pipeline_id", "currency_id", "calls", "ref"}

// crmOurs lists the fields of our records with the same kinds as theirs.
func (s *Server) crmOurs(ctx context.Context, company int64, entity string) ([]crmField, error) {
	res := resources[entity]
	if _, ok := crmEntities[entity]; !ok || res == nil {
		return nil, bad("This kind of record cannot be connected.")
	}
	out := []crmField{}
	for i := range res.Fields {
		x := &res.Fields[i]
		if x.Expr != "" || slices.Contains(crmHide, x.Name) {
			continue
		}
		f := crmField{Key: x.Name, Label: x.Label, Read: x.Read, Need: x.Req}
		if x.Name == "organization" {
			f.Label = "Company name"
		}
		switch x.Kind {
		case "text", "long", "phone", "email":
			f.Kind = x.Kind
		case "num", "int":
			f.Kind = "number"
		case "date":
			f.Kind = "date"
		case "ts":
			f.Kind = "time"
		case "bool":
			f.Kind = "yes_no"
		case "tags":
			f.Kind = "choices"
		case "enum":
			f.Kind = "choice"
			for _, e := range x.Enum {
				f.Options = append(f.Options, crmOption{e, strings.ToUpper(e[:1]) + strings.ReplaceAll(e[1:], "_", " ")})
			}
		case "ref":
			switch x.Ref {
			case "users":
				f.Kind = "owner"
			case "organizations", "contacts":
				f.Kind, f.To = "record", x.Ref
				f.Read = false
			default:
				t := resources[x.Ref]
				if t == nil {
					continue
				}
				f.Kind = "choice"
				name := "t.name"
				if x.Ref == "stages" {
					name = "CASE WHEN (SELECT count(*) FROM pipelines p WHERE p.company_id=$1)>1 THEN (SELECT p.name||': ' FROM pipelines p WHERE p.id=t.pipeline_id) ELSE '' END||t.name"
				}
				q, err := s.DB.Sys.Query(ctx, "SELECT t.id::text,"+name+" FROM "+t.Table+" t WHERE t.company_id=$1 ORDER BY "+first(t.Order, "t.id")+" LIMIT 500", company)
				if err != nil {
					return nil, err
				}
				if f.Options, err = pgx.CollectRows(q, pgx.RowToStructByPos[crmOption]); err != nil {
					return nil, err
				}
			}
		default:
			continue
		}
		out = append(out, f)
	}
	own, err := s.customFields(ctx, s.DB.Sys, company)
	if err != nil {
		return nil, err
	}
	for _, c := range own {
		if c.Entity != entity {
			continue
		}
		f := crmField{Key: "custom." + c.Key, Label: c.Name, Kind: c.Kind}
		for _, o := range c.Options {
			f.Options = append(f.Options, crmOption{o, o})
		}
		out = append(out, f)
	}
	return append(out, crmField{Key: "~link", Label: "Address of the record here", Kind: "link", Read: true}), nil
}

// ── one run ──

type crmRun struct {
	s     *Server
	l     *crmLink
	p     crmPort
	maps  []*crmMap
	who   map[string]int64 // their user → ours
	whose map[int64]string // our user → theirs
	depth int
	loc   *time.Location
}

func (s *Server) crmStart(ctx context.Context, l *crmLink) (w *crmRun, err error) {
	w = &crmRun{s: s, l: l, loc: zone(l.Zone)}
	if w.p, err = s.crmOpen(ctx, l); err != nil {
		return nil, err
	}
	if w.maps, err = s.crmMaps(ctx, "link_id=$1 AND enabled", l.ID); err != nil {
		return nil, err
	}
	for _, m := range w.maps {
		if err = w.learn(ctx, m); err != nil {
			return nil, err
		}
	}
	if l.PeopleAt == nil || time.Since(*l.PeopleAt) > 6*time.Hour {
		if err = s.crmPeople(ctx, l, w.p); err != nil {
			return nil, err
		}
	}
	w.who, w.whose = map[string]int64{}, map[int64]string{}
	for _, o := range l.People {
		if o.User != 0 {
			w.who[o.ID] = o.User
			if w.whose[o.User] == "" || o.Chosen {
				w.whose[o.User] = o.ID
			}
		}
	}
	return w, nil
}

// learn reads the fields of both sides, so values can be translated.
func (w *crmRun) learn(ctx context.Context, m *crmMap) error {
	th, err := w.s.crmTheirs(ctx, w.l, w.p, m.Object)
	if err != nil {
		return err
	}
	us, err := w.s.crmOurs(ctx, w.l.Company, m.Entity)
	if err != nil {
		return err
	}
	m.theirs, m.ours, m.keys = map[string]*crmField{}, map[string]*crmField{}, nil
	for i := range th {
		m.theirs[th[i].Key] = &th[i]
	}
	for i := range us {
		m.ours[us[i].Key] = &us[i]
	}
	m.Ties = slices.DeleteFunc(m.Ties, func(t crmTie) bool { // fields that were deleted meanwhile
		return m.theirs[t.Theirs] == nil || t.Ours != "" && m.ours[t.Ours] == nil
	})
	for _, t := range m.Ties {
		if t.Ours != "" && !slices.Contains(m.keys, t.Theirs) {
			m.keys = append(m.keys, t.Theirs)
		}
	}
	if m.Only.Field != "" && m.theirs[m.Only.Field] != nil && !slices.Contains(m.keys, m.Only.Field) {
		m.keys = append(m.keys, m.Only.Field)
	}
	return nil
}

type crmSeen struct {
	at time.Time
	l  []crmField
}

// crmTheirs remembers the fields of the other side for ten minutes.
func (s *Server) crmTheirs(ctx context.Context, l *crmLink, p crmPort, object string) ([]crmField, error) {
	key := itoa(l.ID) + "/" + object
	if v, ok := s.crmFields.Load(key); ok && l.ID != 0 && time.Since(v.(crmSeen).at) < 10*time.Minute {
		return slices.Clone(v.(crmSeen).l), nil
	}
	f, err := p.Fields(ctx, object)
	if err == nil && l.ID != 0 {
		s.crmFields.Store(key, crmSeen{time.Now(), slices.Clone(f)})
	}
	return f, err
}

// crmPeople finds our person behind each of their users by the email.
func (s *Server) crmPeople(ctx context.Context, l *crmLink, p crmPort) error {
	list, err := p.Owners(ctx)
	if err != nil {
		var e *crmErr
		if !errors.As(err, &e) || e.Code != 403 { // some keys may not see the users
			return err
		}
		list = nil
	}
	q, err := s.DB.Sys.Query(ctx, "SELECT lower(email),id FROM users WHERE company_id=$1 AND client_id IS NULL", l.Company)
	if err != nil {
		return err
	}
	by, id, mail := map[string]int64{}, int64(0), ""
	if _, err = pgx.ForEachRow(q, []any{&mail, &id}, func() error { by[mail] = id; return nil }); err != nil {
		return err
	}
	for i := range list {
		list[i].User = by[strings.ToLower(list[i].Email)]
		for _, o := range l.People {
			if o.ID == list[i].ID && o.Chosen {
				list[i].User, list[i].Chosen = o.User, true
			}
		}
	}
	l.People = list
	if l.People == nil {
		l.People = []crmOwner{}
	}
	_, err = s.DB.Sys.Exec(ctx, "UPDATE crm_links SET people=$2,people_at=now() WHERE id=$1", l.ID, l.People)
	return err
}

func (s *Server) crmTick(ctx context.Context) {
	free := cap(s.crmSlots) - len(s.crmSlots)
	if free == 0 {
		return
	}
	q, err := s.DB.Sys.Query(ctx, `UPDATE crm_links SET busy_until=now()+interval '6 minutes' WHERE id=ANY(ARRAY(SELECT l.id FROM crm_links l JOIN companies c ON c.id=l.company_id AND c.status<>'suspended' WHERE l.enabled AND (l.busy_until IS NULL OR l.busy_until<now()) AND (l.wait_until IS NULL OR l.wait_until<now())
		AND (l.next_at<=now() OR EXISTS (SELECT 1 FROM crm_queue x WHERE x.link_id=l.id AND x.due_at<=now())) ORDER BY l.next_at LIMIT $1 FOR UPDATE OF l SKIP LOCKED)) RETURNING id`, free)
	if err != nil {
		slog.Error("crm links", "err", err)
		return
	}
	ids, _ := pgx.CollectRows(q, pgx.RowTo[int64])
	for _, id := range ids {
		s.crmSlots <- struct{}{}
		go func() {
			defer func() {
				if p := recover(); p != nil {
					slog.Error("crm link", "link", id, "err", p)
				}
				<-s.crmSlots
			}()
			s.crmWork(ctx, id)
		}()
	}
}

func (s *Server) crmWork(ctx context.Context, id int64) {
	run, stop := context.WithTimeout(ctx, 5*time.Minute)
	defer stop()
	l, err := s.crmLinkBy(run, "l.id=$1", id)
	if err == nil {
		err = s.crmDo(run, l)
	}
	end, stop2 := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer stop2()
	if err == nil || errors.Is(err, context.DeadlineExceeded) {
		s.DB.Sys.Exec(end, "UPDATE crm_links SET busy_until=NULL,wait_until=NULL,error='',ok_at=now() WHERE id=$1", id)
	} else {
		wait, _ := crmLater(err)
		if crmClosed(err) {
			wait = 15 * time.Minute
			var e *crmErr
			if errors.As(err, &e); e.Code == 401 && l != nil && l.Token != "" { // perhaps only the token has ended
				wait = 20 * time.Second
			}
		}
		slog.Info("crm link", "link", id, "err", err)
		s.DB.Sys.Exec(end, "UPDATE crm_links SET busy_until=NULL,wait_until=now()+make_interval(secs=>$3),token_enc=CASE WHEN $4 THEN '' ELSE token_enc END,error=$2,error_at=CASE WHEN error='' THEN now() ELSE error_at END WHERE id=$1", id, cutRunes(crmSay(err), 500), max(wait, 10*time.Second).Seconds(), crmClosed(err))
	}
	if l != nil {
		s.Hub.ToPerm(l.Company, "api.edit", "crm", M{"id": id})
	}
}

// crmSay hides what only programmers understand.
func crmSay(err error) string {
	var e *crmErr
	var u *Err
	if errors.As(err, &e) || errors.As(err, &u) || strings.HasSuffix(err.Error(), "could not be reached") {
		return err.Error()
	}
	slog.Error("crm", "err", err)
	return "Something went wrong here. It is tried again."
}

func (s *Server) crmDo(ctx context.Context, l *crmLink) error {
	var read bool
	var next time.Time
	if err := s.DB.Sys.QueryRow(ctx, "SELECT next_at<=now(),next_at FROM crm_links WHERE id=$1", l.ID).Scan(&read, &next); err != nil {
		return err
	}
	w, err := s.crmStart(ctx, l)
	if err != nil {
		return err
	}
	until := time.Now().Add(4 * time.Minute)
	for time.Now().Before(until) {
		n, err := w.send(ctx)
		if err != nil {
			return err
		}
		more := false
		if read {
			for _, m := range w.maps {
				if m.Way == "out" {
					continue
				}
				x, err := w.read(ctx, m)
				if err != nil {
					return err
				}
				if more = more || x; x { // companies first, then the people in them
					break
				}
			}
		}
		if s.Hub != nil && (n > 0 || more) {
			s.Hub.ToPerm(l.Company, "api.edit", "crm", M{"id": l.ID})
		}
		if n == 0 && !more {
			_, err = s.DB.Sys.Exec(ctx, "UPDATE crm_links SET next_at=CASE WHEN $2 AND next_at=$3 THEN now()+make_interval(mins=>every_minutes) ELSE next_at END WHERE id=$1", l.ID, read, next) // started again meanwhile: go on
			return err
		}
	}
	return nil
}

// read takes one page of their changes. It says whether there is more.
func (w *crmRun) read(ctx context.Context, m *crmMap) (bool, error) {
	cur := m.Cur
	if cur.Top.IsZero() {
		cur.Top = cur.Since
	}
	l, more, err := w.p.Page(ctx, m.Object, m.keys, &cur)
	if err != nil {
		if d, later := crmLater(err); later || d > 0 || crmClosed(err) {
			return false, err
		}
		w.log(ctx, m.Entity, 0, m.Object, "", "in", "failed", first(m.Label, m.Object), nil, crmSay(err))
		return false, nil
	}
	for i := range l {
		if l[i].At.After(cur.Top) {
			cur.Top = l[i].At
		}
		if err := w.takeIn(ctx, m, &l[i]); err != nil {
			if _, later := crmLater(err); later || crmClosed(err) || ctx.Err() != nil {
				return false, err
			}
			w.log(ctx, m.Entity, 0, m.Object, l[i].ID, "in", "failed", l[i].ID, nil, crmSay(err))
		}
	}
	if !more {
		// Searches of the other side can be late: the next one starts a little earlier. What is known already changes nothing.
		since := cur.Top
		if back := time.Now().Add(-3 * time.Minute); since.After(back) {
			since = back
		}
		cur = crmCur{Since: since, Top: since}
		if w.l.Provider == "salesforce" && m.Cur.Since.After(since) {
			cur = m.Cur
		}
	}
	m.Cur = cur
	_, err = w.s.DB.Sys.Exec(ctx, "UPDATE crm_maps SET cur=$2,read_at=now(),first_done=first_done OR $3 WHERE id=$1", m.ID, cur, !more)
	m.First = m.First || !more
	return more, err
}

func (w *crmRun) log(ctx context.Context, entity string, row int64, object, remote, way, what, label string, fields []string, problem string) {
	if fields == nil {
		fields = []string{}
	}
	if what == "failed" || what == "skipped" { // the same problem again is one line
		tag, err := w.s.DB.Sys.Exec(ctx, "UPDATE crm_log SET at=now() WHERE id=(SELECT id FROM crm_log WHERE link_id=$1 AND entity=$2 AND coalesce(row_id,0)=$3 AND remote_id=$4 ORDER BY id DESC LIMIT 1) AND what=$5 AND problem=$6", w.l.ID, entity, row, remote, what, problem)
		if err == nil && tag.RowsAffected() > 0 {
			return
		}
	}
	if _, err := w.s.DB.Sys.Exec(ctx, "INSERT INTO crm_log(company_id,link_id,entity,row_id,object,remote_id,way,what,label,fields,problem) VALUES($1,$2,$3,nullif($4::bigint,0),$5,$6,$7,$8,$9,$10,$11)", w.l.Company, w.l.ID, entity, row, object, remote, way, what, cutRunes(label, 200), fields, cutRunes(problem, 600)); err != nil {
		slog.Error("crm log", "err", err)
	}
}

// ── values ──

func sameList(a, b string) bool {
	f := func(t string) []string {
		l := strings.Split(strings.ToLower(t), "\n")
		slices.Sort(l)
		return slices.Compact(l)
	}
	return slices.Equal(f(a), f(b))
}

func (w *crmRun) same(o *crmField, a, b string) bool {
	if a == b {
		return true
	}
	switch o.Kind {
	case "phone":
		return a != "" && b != "" && NormPhone(a, w.l.Country) == NormPhone(b, w.l.Country)
	case "email":
		return strings.EqualFold(a, b)
	case "choices":
		return sameList(a, b)
	case "long", "text":
		return strings.Join(strings.Fields(a), " ") == strings.Join(strings.Fields(b), " ")
	}
	return false
}

func crmNumber(t string) (string, bool) {
	t = strings.NewReplacer(",", "", " ", "", "\u00a0", "").Replace(t)
	n, err := strconv.ParseFloat(t, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return "", t == ""
	}
	return strconv.FormatFloat(n, 'f', -1, 64), true
}

func option(l []crmOption, v string) (crmOption, bool) {
	for _, o := range l {
		if o.Value == v {
			return o, true
		}
	}
	for _, o := range l {
		if strings.EqualFold(strings.TrimSpace(o.Label), strings.TrimSpace(v)) || strings.EqualFold(o.Value, v) {
			return o, true
		}
	}
	return crmOption{}, false
}

func crmMany(raw any) []string {
	l := []string{}
	switch x := raw.(type) {
	case []any:
		for _, v := range x {
			l = append(l, plain(v))
		}
	default:
		for _, v := range strings.Split(plain(raw), ";") {
			l = append(l, v)
		}
	}
	for i := range l {
		l[i] = strings.TrimSpace(l[i])
	}
	return slices.DeleteFunc(l, func(v string) bool { return v == "" })
}

// toOurs turns their value into ours, as text. Not ok: there is no value here that means the same.
func (w *crmRun) toOurs(ctx context.Context, t *crmTie, o, f *crmField, raw any) (string, bool, error) {
	v := strings.TrimSpace(plain(raw))
	switch f.Kind {
	case "owner":
		if v == "" {
			return "", true, nil
		}
		u := w.who[v]
		if o.Kind == "owner" {
			return strconv.FormatInt(u, 10), u != 0, nil
		}
		for _, p := range w.l.People {
			if p.ID == v {
				v = p.Name
			}
		}
	case "record":
		if v == "" || o.Kind != "record" {
			return "", v == "", nil
		}
		row, err := w.inRow(ctx, f.To, v)
		return strconv.FormatInt(row, 10), row != 0, err
	case "choice", "choices":
		l := crmMany(raw)
		if f.Kind == "choice" && v != "" {
			l = []string{v}
		}
		out := []string{}
		for _, x := range l {
			label := x
			if c, ok := option(f.Options, x); ok {
				label = c.Label
			}
			got := ""
			for ours, theirs := range t.Values {
				if theirs == x && (got == "" || ours < got) {
					got = ours
				}
			}
			switch {
			case got != "":
			case len(o.Options) > 0:
				c, ok := option(o.Options, label)
				if !ok {
					if c, ok = option(o.Options, x); !ok {
						return "", false, nil
					}
				}
				got = c.Value
			default:
				got = label
			}
			out = append(out, got)
		}
		if o.Kind == "choices" {
			return strings.Join(out, "\n"), true, nil
		}
		return strings.Join(out, ", "), true, nil
	case "yes_no":
		if v == "true" || v == "false" {
			v = map[string]string{"true": "yes", "false": "no"}[v]
		}
	case "date", "time":
		if v == "" {
			return "", true, nil
		}
		at := crmTime(raw)
		if at.IsZero() {
			return "", false, nil
		}
		if f.Kind == "time" && o.Kind == "date" {
			at = at.In(w.loc)
		}
		if o.Kind == "time" {
			return at.UTC().Format(time.RFC3339), true, nil
		}
		return at.Format("2006-01-02"), true, nil
	}
	if v == "" {
		return "", true, nil
	}
	switch o.Kind {
	case "number":
		n, ok := crmNumber(v)
		return n, ok, nil
	case "choice":
		for ours, theirs := range t.Values {
			if theirs == v {
				return ours, true, nil
			}
		}
		c, ok := option(o.Options, v)
		return c.Value, ok, nil
	case "choices":
		l := strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ';' || r == '\n' })
		for i := range l {
			l[i] = strings.TrimSpace(l[i])
		}
		return strings.Join(slices.DeleteFunc(l, func(x string) bool { return x == "" }), "\n"), true, nil
	case "yes_no":
		switch strings.ToLower(v) {
		case "yes", "true", "1":
			return "yes", true, nil
		case "no", "false", "0":
			return "no", true, nil
		}
		return "", false, nil
	case "date":
		at := crmTime(v)
		return at.Format("2006-01-02"), !at.IsZero(), nil
	case "time":
		at := crmTime(v)
		return at.UTC().Format(time.RFC3339), !at.IsZero(), nil
	case "owner", "record":
		return "", false, nil
	}
	return v, true, nil
}

// toTheirs is the other way round.
func (w *crmRun) toTheirs(ctx context.Context, t *crmTie, o, f *crmField, v string) (any, bool, error) {
	switch f.Kind {
	case "owner":
		if v == "" {
			return nil, false, nil // the other side always has an owner
		}
		id, _ := strconv.ParseInt(v, 10, 64)
		x := w.whose[id]
		return crmRef(x), x != "", nil
	case "record":
		if o.Kind != "record" {
			return nil, false, nil
		}
		if v == "" {
			return crmRef(""), true, nil
		}
		id, _ := strconv.ParseInt(v, 10, 64)
		x, err := w.outRow(ctx, o.To, f.To, id)
		return crmRef(x), x != "", err
	case "choice", "choices":
		l := []string{}
		for _, x := range strings.Split(v, "\n") {
			if x == "" {
				continue
			}
			to, ok := t.Values[x]
			if !ok {
				label := x
				if c, found := option(o.Options, x); found {
					label = c.Label
				}
				c, found := option(f.Options, label)
				if !found {
					c, found = option(f.Options, x)
				}
				if !found {
					if f.Kind == "choices" {
						continue
					}
					return nil, false, nil
				}
				to = c.Value
			}
			if to != "" {
				l = append(l, to)
			}
		}
		if f.Kind == "choice" {
			if len(l) == 0 {
				return "", v == "", nil
			}
			if n, err := strconv.ParseInt(l[0], 10, 64); f.Ints && err == nil {
				return n, true, nil
			}
			return l[0], true, nil
		}
		if f.Ints {
			n := []int64{}
			for _, x := range l {
				i, _ := strconv.ParseInt(x, 10, 64)
				n = append(n, i)
			}
			return n, true, nil
		}
		return l, true, nil
	}
	if v == "" {
		return "", f.Kind != "yes_no", nil
	}
	switch o.Kind {
	case "owner":
		var n string
		err := w.s.DB.Sys.QueryRow(ctx, "SELECT name FROM users WHERE id=$1::text::bigint AND company_id=$2", v, w.l.Company).Scan(&n)
		if err != nil {
			return nil, false, nil
		}
		v = n
	case "record":
		return nil, false, nil
	case "choice":
		if c, ok := option(o.Options, v); ok {
			v = c.Label
		}
	case "choices":
		v = strings.ReplaceAll(v, "\n", ", ")
	}
	switch f.Kind {
	case "number":
		n, ok := crmNumber(v)
		return json.Number(n), ok && n != "", nil
	case "yes_no":
		return v == "yes", v == "yes" || v == "no", nil
	case "date":
		at := crmTime(v)
		if o.Kind == "time" {
			at = at.In(w.loc)
		}
		return at.Format("2006-01-02"), !at.IsZero(), nil
	case "time":
		at := crmTime(v)
		return at, !at.IsZero(), nil
	}
	return v, true, nil
}

// fixed is what new records get when we have no value. "+30" is a day in 30 days.
func (w *crmRun) fixed(ctx context.Context, t *crmTie, f *crmField) (any, bool) {
	v := strings.TrimSpace(t.Fixed)
	if v == "" {
		return nil, false
	}
	if f.Kind == "date" || f.Kind == "time" {
		if n, err := strconv.Atoi(strings.TrimPrefix(v, "+")); err == nil && strings.HasPrefix(v, "+") {
			v = time.Now().In(w.loc).AddDate(0, 0, n).Format("2006-01-02")
		}
	}
	x, ok, _ := w.toTheirs(ctx, &crmTie{}, &crmField{Kind: map[bool]string{true: "choices", false: "text"}[f.Kind == "choices"]}, f, v)
	return x, ok
}

// ── pairs ──

func (w *crmRun) pair(ctx context.Context, where string, args ...any) (*crmPair, error) {
	p := &crmPair{}
	err := w.s.DB.Sys.QueryRow(ctx, "SELECT id,row_id,object,remote_id,base,gone FROM crm_pairs WHERE link_id=$1 AND "+where, append([]any{w.l.ID}, args...)...).Scan(&p.ID, &p.Row, &p.Object, &p.Remote, &p.Base, &p.Gone)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return p, err
}

func (w *crmRun) savePair(ctx context.Context, entity, object string, row int64, remote string, base map[string]string) error {
	_, err := w.s.DB.Sys.Exec(ctx, "INSERT INTO crm_pairs(company_id,link_id,entity,row_id,object,remote_id,base) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (link_id,object,row_id) DO UPDATE SET remote_id=excluded.remote_id,base=excluded.base,gone=false,synced_at=now()", w.l.Company, w.l.ID, entity, row, object, remote, base)
	return err
}

func (w *crmRun) mapFor(entity, object, not string) *crmMap {
	for _, m := range w.maps {
		if m.Entity == entity && (object == "" || m.Object == object) && m.Way != not {
			return m
		}
	}
	return nil
}

// inRow finds our record behind one of theirs, and takes it in when it is not here yet.
func (w *crmRun) inRow(ctx context.Context, object, remote string) (int64, error) {
	p, err := w.pair(ctx, "object=$2 AND remote_id=$3 AND NOT gone", object, remote)
	if err != nil || p != nil {
		return p.row(), err
	}
	i := slices.IndexFunc(w.maps, func(m *crmMap) bool { return m.Object == object && m.Way != "out" })
	if i < 0 || w.depth > 2 {
		return 0, nil
	}
	w.depth++
	defer func() { w.depth-- }()
	r, err := w.p.Get(ctx, object, remote, w.maps[i].keys)
	if err != nil || r == nil {
		return 0, err
	}
	if err = w.takeIn(ctx, w.maps[i], r); err != nil {
		return 0, err
	}
	p, err = w.pair(ctx, "object=$2 AND remote_id=$3 AND NOT gone", object, remote)
	return p.row(), err
}

func (p *crmPair) row() int64 {
	if p == nil {
		return 0
	}
	return p.Row
}

func (w *crmRun) outRow(ctx context.Context, entity, object string, row int64) (string, error) {
	p, err := w.pair(ctx, "object=$2 AND row_id=$3 AND NOT gone", object, row)
	if err != nil {
		return "", err
	}
	if p != nil {
		return p.Remote, nil
	}
	m := w.mapFor(entity, object, "in")
	if m == nil || w.depth > 2 {
		return "", nil
	}
	w.depth++
	defer func() { w.depth-- }()
	if err = w.sendOne(ctx, m, row); err != nil {
		return "", err
	}
	if p, err = w.pair(ctx, "object=$2 AND row_id=$3 AND NOT gone", object, row); p != nil {
		return p.Remote, err
	}
	return "", err
}

type crmOurRow struct {
	vals  map[string]string
	at    time.Time
	label string
	bare  bool // a caller who is only known by the number: any name is better
}

// ours reads one of our records as text values.
func (w *crmRun) ours(ctx context.Context, m *crmMap, row int64) (*crmOurRow, error) {
	res := resources[m.Entity]
	var raw json.RawMessage
	err := w.s.DB.Sys.QueryRow(ctx, "SELECT to_jsonb(t) FROM "+res.Table+" t WHERE t.id=$1 AND t.company_id=$2", row, w.l.Company).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	x, d := map[string]any{}, json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	if err = d.Decode(&x); err != nil {
		return nil, err
	}
	o := &crmOurRow{vals: map[string]string{}, at: crmTime(x["updated_at"]), label: first(plain(x["name"]), plain(x["title"]), plain(x["subject"]))}
	o.bare = m.Entity == "contacts" && plain(x["phone"]) != "" && digitsOnly.ReplaceAllString(plain(x["name"]), "") == plain(x["phone_norm"])
	for k, f := range m.ours {
		v, own := x[k], ""
		if c, ok := strings.CutPrefix(k, "custom."); ok {
			own = c
			v = crmSub(x["custom"], own)
		}
		if k == "~link" {
			o.vals[k] = w.s.Cfg.PublicURL + "/" + m.Entity + "/" + strconv.FormatInt(row, 10)
			continue
		}
		switch f.Kind {
		case "choices":
			l := []string{}
			if a, ok := v.([]any); ok {
				for _, t := range a {
					l = append(l, plain(t))
				}
			}
			o.vals[k] = strings.Join(l, "\n")
		case "number":
			o.vals[k], _ = crmNumber(plain(v))
		case "time":
			o.vals[k] = ""
			if t := crmTime(v); !t.IsZero() {
				o.vals[k] = t.Format(time.RFC3339)
			}
		default:
			o.vals[k] = strings.TrimSpace(plain(v))
		}
	}
	return o, nil
}

func goes(m *crmMap, t *crmTie, way string) bool {
	return t.Ours != "" && (m.Way == "both" || m.Way == way) && (t.Way == "" || t.Way == "both" || t.Way == way)
}

// merge compares both ends of a pair with the values they had last time, and brings each change to the other side.
func (w *crmRun) merge(ctx context.Context, m *crmMap, row int64, us *crmOurRow, r *crmRec, base map[string]string, met bool) error {
	here, there, next := map[string]string{}, map[string]any{}, map[string]string{}
	for k, v := range base {
		next[k] = v
	}
	theirsWin := m.Winner == "theirs" || m.Winner == "newest" && r.At.After(us.at)
	labels, back := []string{}, []string{}
	for i := range m.Ties {
		t := &m.Ties[i]
		if t.Ours == "" {
			continue
		}
		o, f := m.ours[t.Ours], m.theirs[t.Theirs]
		a := us.vals[t.Ours]
		b, ok, err := w.toOurs(ctx, t, o, f, r.Vals[t.Theirs])
		if err != nil {
			return err
		}
		if !ok { // no value here means the same; what we have still may go there when it changed
			if was, had := base[t.Ours]; !had || w.same(o, a, was) {
				if !had {
					next[t.Ours] = a
				}
				continue
			}
			b = base[t.Ours]
		}
		if w.same(o, a, b) {
			next[t.Ours] = a
			continue
		}
		was, had := base[t.Ours]
		usNew, themNew := !had || !w.same(o, a, was), !had || !w.same(o, b, was)
		if !had {
			usNew, themNew = a != "", b != ""
		}
		if us.bare && t.Ours == "name" && b != "" {
			usNew, themNew = false, true
		}
		if usNew && themNew {
			usNew = !theirsWin
			if usNew && !goes(m, t, "out") { // the winner cannot send this field
				usNew = false
			}
			if !usNew && !goes(m, t, "in") {
				usNew = true
			}
		}
		if usNew {
			if !goes(m, t, "out") || f.Read || f.Once || a == "" && f.Need {
				continue
			}
			v, ok, err := w.toTheirs(ctx, t, o, f, a)
			if err != nil {
				return err
			}
			if ok {
				there[t.Theirs], next[t.Ours] = v, a
				back = append(back, f.Label)
			}
		} else if themNew && goes(m, t, "in") && !o.Read && !(b == "" && o.Need) {
			here[t.Ours], next[t.Ours] = b, b
			labels = append(labels, o.Label)
		}
	}
	if len(here) > 0 {
		_, problem, err := w.writeOurs(ctx, m, row, here)
		if err != nil {
			return err
		}
		if err = w.saved(ctx, m, row, here, next); err != nil {
			return err
		}
		what := "changed"
		if problem != "" {
			what = "failed"
		}
		w.log(ctx, m.Entity, row, m.Object, r.ID, "in", what, us.label, labels, problem)
	}
	if len(there) > 0 {
		if err := w.p.Update(ctx, m.Object, r.ID, there); err != nil {
			if _, later := crmLater(err); later || crmClosed(err) {
				return err
			}
			w.log(ctx, m.Entity, row, m.Object, r.ID, "out", "failed", us.label, back, crmSay(err))
			for i := range m.Ties {
				if _, sent := there[m.Ties[i].Theirs]; sent { // tried again after the next change
					delete(next, m.Ties[i].Ours)
					if v, had := base[m.Ties[i].Ours]; had {
						next[m.Ties[i].Ours] = v
					}
				}
			}
		} else {
			w.log(ctx, m.Entity, row, m.Object, r.ID, "out", "changed", us.label, back, "")
			w.s.DB.Sys.Exec(ctx, "UPDATE crm_maps SET sent=sent+1 WHERE id=$1", m.ID)
		}
	}
	if met && len(here) == 0 && len(there) == 0 {
		w.log(ctx, m.Entity, row, m.Object, r.ID, "in", "matched", us.label, nil, "")
	}
	if len(here) > 0 {
		w.s.DB.Sys.Exec(ctx, "UPDATE crm_maps SET got=got+1 WHERE id=$1", m.ID)
	}
	return w.savePair(ctx, m.Entity, m.Object, row, r.ID, next)
}

// takeIn brings one record of the other side here.
func (w *crmRun) takeIn(ctx context.Context, m *crmMap, r *crmRec) error {
	p, err := w.pair(ctx, "object=$2 AND remote_id=$3", m.Object, r.ID)
	if err != nil {
		return err
	}
	if p != nil {
		if p.Gone {
			return nil
		}
		us, err := w.ours(ctx, m, p.Row)
		if err != nil || us == nil {
			return err
		}
		return w.merge(ctx, m, p.Row, us, r, p.Base, false)
	}
	if !m.lets(r) {
		return nil
	}
	vals, err := w.incoming(ctx, m, r)
	if err != nil {
		return err
	}
	row, taken, err := w.matchOurs(ctx, m, vals)
	if err != nil {
		return err
	}
	label := w.labelOf(m, vals)
	if taken {
		w.log(ctx, m.Entity, row, m.Object, r.ID, "in", "skipped", label, nil, "Another record there is already connected to this one. Join the two records there.")
		return nil
	}
	if row != 0 {
		us, err := w.ours(ctx, m, row)
		if err != nil || us == nil {
			return err
		}
		return w.merge(ctx, m, row, us, r, nil, true)
	}
	if !m.Here {
		return nil
	}
	if label == "" {
		w.log(ctx, m.Entity, 0, m.Object, r.ID, "in", "skipped", r.ID, nil, "It has no name, phone or email.")
		return nil
	}
	if m.Entity == "contacts" {
		asked, err := w.s.erasedBefore(ctx, w.l.Company)
		if err != nil {
			return err
		}
		if cc := w.s.countryOf(ctx, w.l.Company); asked(NormPhone(vals["phone"], cc), vals["email"]) {
			w.s.cameBack(ctx, w.l.Company, []string{w.s.mark(w.l.Company, NormPhone(vals["phone"], cc)), w.s.mark(w.l.Company, strings.ToLower(strings.TrimSpace(vals["email"])))})
			w.log(ctx, m.Entity, 0, m.Object, r.ID, "in", "skipped", r.ID, nil, "This person asked to be deleted here. Delete them on the other side too.")
			return nil
		}
	}
	row, problem, err := w.writeOurs(ctx, m, 0, vals)
	if err != nil {
		return err
	}
	if row == 0 {
		w.log(ctx, m.Entity, 0, m.Object, r.ID, "in", "failed", label, nil, problem)
		return nil
	}
	base := map[string]string{}
	if err = w.saved(ctx, m, row, vals, base); err != nil {
		return err
	}
	if err = w.savePair(ctx, m.Entity, m.Object, row, r.ID, base); err != nil {
		return err
	}
	w.log(ctx, m.Entity, row, m.Object, r.ID, "in", "created", label, nil, problem)
	w.s.DB.Sys.Exec(ctx, "UPDATE crm_maps SET got=got+1 WHERE id=$1", m.ID)
	if m.Entity == "contacts" && m.First { // not for the thousands of the first time
		w.s.Emit(w.l.Company, "contact.created", M{"id": row, "contact_id": row, "name": label, "phone": vals["phone"], "source": "crm"})
	}
	return nil
}

// saved notes what our record really has after writing: a value may have been shortened or left out.
func (w *crmRun) saved(ctx context.Context, m *crmMap, row int64, vals, base map[string]string) error {
	us, err := w.ours(ctx, m, row)
	if err != nil || us == nil {
		return err
	}
	for k := range vals {
		base[k] = us.vals[k]
	}
	return nil
}

func (m *crmMap) lets(r *crmRec) bool {
	f := m.theirs[m.Only.Field]
	if f == nil || len(m.Only.Is) == 0 {
		return true
	}
	l := []string{plain(r.Vals[f.Key])}
	if f.Kind == "choices" {
		l = crmMany(r.Vals[f.Key])
	}
	return slices.ContainsFunc(l, func(v string) bool {
		c, _ := option(f.Options, v)
		return slices.ContainsFunc(m.Only.Is, func(x string) bool { return strings.EqualFold(x, v) || c.Value != "" && strings.EqualFold(x, c.Value) })
	})
}

func (w *crmRun) incoming(ctx context.Context, m *crmMap, r *crmRec) (map[string]string, error) {
	vals := map[string]string{}
	for i := range m.Ties {
		t := &m.Ties[i]
		if !goes(m, t, "in") || m.ours[t.Ours].Read {
			continue
		}
		v, ok, err := w.toOurs(ctx, t, m.ours[t.Ours], m.theirs[t.Theirs], r.Vals[t.Theirs])
		if err != nil {
			return nil, err
		}
		if ok && v != "" {
			vals[t.Ours] = v
		}
	}
	return vals, nil
}

func (w *crmRun) labelOf(m *crmMap, v map[string]string) string {
	return first(v["name"], v["title"], v["subject"], v["email"], v["phone"])
}

// matchOurs looks for our record with the same email, phone or name. taken: it belongs to another record there.
func (w *crmRun) matchOurs(ctx context.Context, m *crmMap, vals map[string]string) (row int64, taken bool, err error) {
	res := resources[m.Entity]
	for _, k := range m.Match {
		v := vals[k]
		if v == "" {
			continue
		}
		cond := "lower(t." + k + "::text)=lower($2)"
		if own, ok := strings.CutPrefix(k, "custom."); ok {
			cond = "lower(t.custom->>'" + strings.ReplaceAll(own, "'", "") + "')=lower($2)"
		} else if m.ours[k] == nil || m.ours[k].Kind == "record" || m.ours[k].Kind == "owner" {
			continue
		}
		if k == "phone" && m.Entity == "contacts" {
			if v = NormPhone(v, w.l.Country); len(v) < 6 {
				continue
			}
			cond = "t.phone_norm=$2"
		}
		q, err := w.s.DB.Sys.Query(ctx, "SELECT t.id,exists(SELECT 1 FROM crm_pairs p WHERE p.link_id=$3 AND p.object=$4 AND p.row_id=t.id) FROM "+res.Table+" t WHERE t.company_id=$1 AND "+cond+" ORDER BY 2,t.id LIMIT 1", w.l.Company, v, w.l.ID, m.Object)
		if err != nil {
			return 0, false, err
		}
		if _, err = pgx.ForEachRow(q, []any{&row, &taken}, func() error { return nil }); err != nil || row != 0 {
			return row, taken, err
		}
	}
	return 0, false, nil
}

// writeOurs saves values into our record, or into a new one (row 0). A value that does not fit here is left out and named in problem.
func (w *crmRun) writeOurs(ctx context.Context, m *crmMap, row int64, vals map[string]string) (_ int64, problem string, err error) {
	res := resources[m.Entity]
	own, err := w.s.customFields(ctx, w.s.DB.Sys, w.l.Company)
	if err != nil {
		return 0, "", err
	}
	cols, args, extra := []string{}, []any{}, map[string]any{}
	put := func(col, cast string, v any) {
		args = append(args, v)
		cols = append(cols, col+"\x00"+fmt.Sprintf(cast, len(args)))
	}
	wrong := func(why string) { problem = strings.TrimSpace(problem + " " + why) }
	if row == 0 {
		vals = crmNew(m.Entity, vals)
	}
	for k, v := range vals {
		o := m.ours[k]
		if c, ok := strings.CutPrefix(k, "custom."); ok {
			i := slices.IndexFunc(own, func(x customField) bool { return x.Entity == m.Entity && x.Key == c })
			if i < 0 {
				continue
			}
			var in any = v
			switch own[i].Kind {
			case "yes_no":
				in = v == "yes"
			case "number":
				in, _ = strconv.ParseFloat(v, 64)
			case "choices":
				l := []any{}
				for _, x := range strings.Split(v, "\n") {
					l = append(l, x)
				}
				in = l
			}
			if v == "" {
				in = nil
			}
			x, err := own[i].value(in)
			if err != nil {
				wrong(err.Error())
				continue
			}
			extra[c] = x
			continue
		}
		f := res.field(k)
		if f == nil || o == nil {
			continue
		}
		if m.Entity == "contacts" && k == "org_id" { // the link follows the name of the company
			var n string
			if v != "" {
				if err := w.s.DB.Sys.QueryRow(ctx, "SELECT name FROM organizations WHERE id=$1::text::bigint AND company_id=$2", v, w.l.Company).Scan(&n); err != nil {
					continue
				}
			}
			put("organization", "$%d::text", n)
			continue
		}
		var in any = v
		if o.Kind == "choices" {
			l := []any{}
			for _, x := range strings.Split(v, "\n") {
				if x != "" {
					l = append(l, x)
				}
			}
			in = l
		} else if o.Kind == "yes_no" {
			in = v == "yes"
		}
		if f.Kind == "text" && len(v) > 500 {
			in = cutRunes(v, 160)
		}
		c, err := f.clean(in)
		if err != nil {
			wrong(err.Error())
			continue
		}
		if c == nil && f.Kind == "num" {
			z := "0"
			c = &z
		}
		col, cast := f.column()
		if c == nil {
			put(col, cast, nil)
		} else {
			put(col, cast, *c)
		}
		if m.Entity == "contacts" && k == "phone" {
			put("phone_norm", "$%d::text", NormPhone(v, w.l.Country))
		}
	}
	err = w.s.DB.Tenant(ctx, w.l.Company, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.crm',$1,true)", strconv.FormatInt(w.l.ID, 10)); err != nil {
			return err
		}
		if m.Entity == "organizations" && vals["name"] != "" {
			var other int64
			if err := tx.QueryRow(ctx, "SELECT coalesce((SELECT id FROM organizations WHERE lower(name)=lower($1) AND id<>$2),0)", vals["name"], row).Scan(&other); err != nil {
				return err
			}
			if other != 0 {
				wrong("There is a company with this name already.")
				if row == 0 {
					return nil
				}
				for i, c := range cols { // keep the name, but use its value so the numbers of the others stay right
					if n, cast, _ := strings.Cut(c, "\x00"); n == "name" {
						cols[i] = "name\x00CASE WHEN " + cast + "='' THEN name ELSE name END"
					}
				}
			}
		}
		if row == 0 {
			put("company_id", "$%d::bigint", w.l.Company)
			names, from := []string{}, []string{}
			switch m.Entity {
			case "contacts":
				put("source", "$%d::text", "crm")
			case "deals":
				if vals["stage_id"] == "" {
					var g *int64
					if err := tx.QueryRow(ctx, "SELECT (SELECT g.id FROM stages g JOIN pipelines p ON p.id=g.pipeline_id WHERE g.kind='open' ORDER BY p.position,p.id,g.position,g.id LIMIT 1)").Scan(&g); err != nil || g == nil {
						wrong("There is no open stage for deals.")
						return err
					}
					put("stage_id", "$%d::bigint", *g)
				}
				if vals["currency"] == "" {
					put("currency", "$%d::text", w.l.Coin)
				}
			}
			for _, c := range cols {
				a, b, _ := strings.Cut(c, "\x00")
				names, from = append(names, a), append(from, b)
			}
			if err := tx.QueryRow(ctx, "INSERT INTO "+res.Table+"("+strings.Join(names, ",")+") VALUES("+strings.Join(from, ",")+") RETURNING id", args...).Scan(&row); err != nil {
				return err
			}
		} else if len(cols) > 0 {
			set := []string{"updated_at=now()"}
			for _, c := range cols {
				a, b, _ := strings.Cut(c, "\x00")
				set = append(set, a+"="+b)
			}
			args = append(args, row)
			if _, err := tx.Exec(ctx, "UPDATE "+res.Table+" SET "+strings.Join(set, ",")+" WHERE id=$"+strconv.Itoa(len(args)), args...); err != nil {
				return err
			}
		}
		if len(extra) > 0 {
			b, _ := json.Marshal(extra)
			if _, err := tx.Exec(ctx, "UPDATE "+res.Table+" SET custom=jsonb_strip_nulls(custom||$2::text::jsonb),updated_at=now() WHERE id=$1", row, string(b)); err != nil {
				return err
			}
		}
		if m.Entity == "deals" {
			_, err := tx.Exec(ctx, "UPDATE deals d SET closed_at=CASE WHEN g.kind='open' THEN NULL ELSE coalesce(d.closed_at,now()) END FROM stages g WHERE g.id=d.stage_id AND d.id=$1", row)
			return err
		}
		return nil
	})
	if err != nil {
		return 0, "", err
	}
	w.s.changed(m.Entity, w.l.Company)
	return row, problem, nil
}

// crmNew fills what a new record of ours must have.
func crmNew(entity string, in map[string]string) map[string]string {
	v := map[string]string{}
	for k, x := range in {
		if x != "" {
			v[k] = x
		}
	}
	switch entity {
	case "contacts", "organizations":
		v["name"] = first(v["name"], v["email"], v["phone"], v["website"])
	case "deals":
		v["title"] = first(v["title"], "Deal")
	case "tickets":
		v["subject"] = first(v["subject"], "Ticket")
	}
	return v
}

// ── sending ──

type crmDue struct {
	Entity string
	Row    int64
	At     time.Time
	Tries  int
}

// send works on what changed here. It returns how much it did.
func (w *crmRun) send(ctx context.Context) (int, error) {
	q, err := w.s.DB.Sys.Query(ctx, "SELECT entity,row_id,at,tries FROM crm_queue WHERE link_id=$1 AND due_at<=now() ORDER BY array_position($2::text[],entity),due_at LIMIT 50", w.l.ID, crmOrder)
	if err != nil {
		return 0, err
	}
	l, err := pgx.CollectRows(q, pgx.RowToStructByPos[crmDue])
	if err != nil {
		return 0, err
	}
	for _, d := range l {
		var err error
		if _, rec := crmEntities[d.Entity]; rec {
			for _, m := range w.maps {
				if m.Entity == d.Entity && m.Way != "in" && err == nil {
					err = w.sendOne(ctx, m, d.Row)
				}
			}
		} else {
			err = w.sendAct(ctx, d.Entity, d.Row)
		}
		if err != nil {
			wait, later := crmLater(err)
			if crmClosed(err) || wait > time.Minute || ctx.Err() != nil {
				return 0, err
			}
			var e *crmErr
			if errors.As(err, &e) && e.After > 0 {
				return 0, err
			}
			if later && d.Tries < 8 {
				_, err2 := w.s.DB.Sys.Exec(ctx, "UPDATE crm_queue SET tries=tries+1,due_at=now()+make_interval(mins=>$4) WHERE link_id=$1 AND entity=$2 AND row_id=$3", w.l.ID, d.Entity, d.Row, 1<<min(d.Tries, 7))
				if err2 != nil {
					return 0, err2
				}
				if d.Tries == 0 && !errors.As(err, &e) { // the other side is away: no use to try the next one
					return 0, err
				}
				continue
			}
			w.log(ctx, d.Entity, d.Row, "", "", "out", "failed", w.nameOf(ctx, d), nil, crmSay(err))
		}
		if _, err = w.s.DB.Sys.Exec(ctx, "DELETE FROM crm_queue WHERE link_id=$1 AND entity=$2 AND row_id=$3 AND at=$4", w.l.ID, d.Entity, d.Row, d.At); err != nil {
			return 0, err
		}
	}
	return len(l), nil
}

func (w *crmRun) nameOf(ctx context.Context, d crmDue) (n string) {
	col := map[string]string{"contacts": "name", "organizations": "name", "deals": "title", "tickets": "subject", "tasks": "title", "meetings": "title", "notes": "left(body,80)", "calls": "CASE direction WHEN 'inbound' THEN from_number ELSE to_number END"}[d.Entity]
	if col != "" {
		w.s.DB.Sys.QueryRow(ctx, "SELECT "+col+" FROM "+d.Entity+" WHERE id=$1", d.Row).Scan(&n)
	}
	return n
}

// sendOne brings one of our records to the other side.
func (w *crmRun) sendOne(ctx context.Context, m *crmMap, row int64) error {
	us, err := w.ours(ctx, m, row)
	if err != nil || us == nil {
		return err
	}
	p, err := w.pair(ctx, "object=$2 AND row_id=$3", m.Object, row)
	if err != nil || p != nil && p.Gone {
		return err
	}
	if p != nil {
		if !w.news(m, us, p.Base) {
			return nil
		}
		r, err := w.p.Get(ctx, m.Object, p.Remote, m.keys)
		if err != nil {
			return err
		}
		if r == nil {
			w.log(ctx, m.Entity, row, m.Object, p.Remote, "out", "skipped", us.label, nil, "It was deleted there.")
			_, err = w.s.DB.Sys.Exec(ctx, "UPDATE crm_pairs SET gone=true WHERE id=$1", p.ID)
			return err
		}
		return w.merge(ctx, m, row, us, r, p.Base, false)
	}
	if ok, err := w.inGroup(ctx, m, row); err != nil || !ok {
		return err
	}
	r, err := w.matchTheirs(ctx, m, us.vals)
	if err != nil {
		return err
	}
	if r != nil {
		return w.merge(ctx, m, row, us, r, nil, true)
	}
	if !m.There {
		return nil
	}
	vals, base := map[string]any{}, map[string]string{}
	for i := range m.Ties {
		t := &m.Ties[i]
		f := m.theirs[t.Theirs]
		if f.Read || t.Ours != "" && !goes(m, t, "out") {
			continue
		}
		if t.Ours != "" && us.vals[t.Ours] != "" {
			v, ok, err := w.toTheirs(ctx, t, m.ours[t.Ours], f, us.vals[t.Ours])
			if err != nil {
				return err
			}
			if ok {
				vals[t.Theirs], base[t.Ours] = v, us.vals[t.Ours]
				continue
			}
		}
		if v, ok := w.fixed(ctx, t, f); ok {
			vals[t.Theirs] = v
		}
	}
	if len(vals) == 0 {
		return nil
	}
	id, err := w.p.Create(ctx, m.Object, vals)
	if id != "" { // it may be there although something about it failed
		if e := w.savePair(ctx, m.Entity, m.Object, row, id, base); e != nil {
			return e
		}
		w.log(ctx, m.Entity, row, m.Object, id, "out", "created", us.label, nil, "")
		w.s.DB.Sys.Exec(ctx, "UPDATE crm_maps SET sent=sent+1 WHERE id=$1", m.ID)
	}
	return err
}

// news says whether a field that goes out differs from last time.
func (w *crmRun) news(m *crmMap, us *crmOurRow, base map[string]string) bool {
	for i := range m.Ties {
		if t := &m.Ties[i]; goes(m, t, "out") {
			if was, had := base[t.Ours]; !had && us.vals[t.Ours] != "" || had && !w.same(m.ours[t.Ours], us.vals[t.Ours], was) {
				return true
			}
		}
	}
	return false
}

func (w *crmRun) inGroup(ctx context.Context, m *crmMap, row int64) (ok bool, err error) {
	if m.Segment == nil || m.Entity != "contacts" {
		return true, nil
	}
	var match string
	var rules []segRule
	if err = w.s.DB.Sys.QueryRow(ctx, "SELECT match,rules FROM segments WHERE id=$1", *m.Segment).Scan(&match, &rules); err != nil {
		return false, err
	}
	cond, args, err := segmentWhere(match, rules, 2)
	if err != nil {
		return false, err
	}
	err = w.s.DB.Tenant(ctx, w.l.Company, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT exists(SELECT 1 FROM contacts k WHERE k.id=$1 AND "+cond+")", append([]any{row}, args...)...).Scan(&ok)
	})
	return ok, err
}

// matchTheirs looks there for the same email, phone or name.
func (w *crmRun) matchTheirs(ctx context.Context, m *crmMap, vals map[string]string) (*crmRec, error) {
	for _, k := range m.Match {
		i := slices.IndexFunc(m.Ties, func(t crmTie) bool { return t.Ours == k })
		if i < 0 || vals[k] == "" {
			continue
		}
		t := &m.Ties[i]
		o, f, v := m.ours[k], m.theirs[t.Theirs], vals[k]
		if o.Kind == "phone" && len(lastDigits(v)) < 6 {
			continue
		}
		l, err := w.p.Find(ctx, m.Object, f, v, m.keys)
		if err != nil {
			return nil, err
		}
		for j := range l {
			got := strings.TrimSpace(plain(l[j].Vals[t.Theirs]))
			if o.Kind == "phone" && lastDigits(got) != lastDigits(v) || o.Kind != "phone" && !strings.EqualFold(got, v) {
				continue
			}
			p, err := w.pair(ctx, "object=$2 AND remote_id=$3", m.Object, l[j].ID)
			if err != nil {
				return nil, err
			}
			if p == nil {
				return &l[j], nil
			}
		}
	}
	return nil, nil
}

// ── history: calls, notes, tasks, meetings ──

type crmPerson struct{ object, id, org string }

var crmPhones = map[string][][2]string{"hubspot": {{"contacts", "phone"}}, "salesforce": {{"Contact", "Phone"}, {"Lead", "Phone"}}, "zoho": {{"Contacts", "Phone"}, {"Leads", "Phone"}}, "pipedrive": {{"persons", "phones"}}}

// person finds who a call or a note belongs to on the other side.
func (w *crmRun) person(ctx context.Context, contact *int64, phone string, create bool) (*crmPerson, error) {
	if contact != nil {
		for _, m := range w.maps {
			if m.Entity != "contacts" {
				continue
			}
			p, err := w.pair(ctx, "object=$2 AND row_id=$3 AND NOT gone", m.Object, *contact)
			if err != nil {
				return nil, err
			}
			if p == nil && m.Way != "in" {
				if err = w.sendOne(ctx, m, *contact); err != nil {
					return nil, err
				}
				if p, err = w.pair(ctx, "object=$2 AND row_id=$3 AND NOT gone", m.Object, *contact); err != nil {
					return nil, err
				}
			}
			if p != nil {
				who := &crmPerson{object: m.Object, id: p.Remote}
				var org *int64
				w.s.DB.Sys.QueryRow(ctx, "SELECT org_id FROM contacts WHERE id=$1", *contact).Scan(&org)
				if o := w.mapFor("organizations", "", ""); org != nil && o != nil {
					if q, err := w.pair(ctx, "object=$2 AND row_id=$3 AND NOT gone", o.Object, *org); err == nil && q != nil {
						who.org = q.Remote
					}
				}
				return who, nil
			}
		}
		if phone == "" {
			w.s.DB.Sys.QueryRow(ctx, "SELECT phone FROM contacts WHERE id=$1", *contact).Scan(&phone)
		}
	}
	if len(lastDigits(phone)) < 6 {
		return nil, nil
	}
	places := crmPhones[w.l.Provider]
	for _, m := range w.maps { // the fields that the company chose come first
		if m.Entity == "contacts" {
			for _, t := range m.Ties {
				if t.Ours == "phone" {
					places = append([][2]string{{m.Object, t.Theirs}}, places...)
				}
			}
		}
	}
	seen := map[string]bool{}
	for _, pl := range places {
		if seen[pl[0]+pl[1]] {
			continue
		}
		seen[pl[0]+pl[1]] = true
		l, err := w.p.Find(ctx, pl[0], &crmField{Key: pl[1], Kind: "phone"}, phone, []string{pl[1]})
		if err != nil {
			return nil, err
		}
		for _, r := range l {
			if lastDigits(plain(r.Vals[pl[1]])) == lastDigits(phone) {
				return &crmPerson{object: pl[0], id: r.ID}, nil
			}
		}
	}
	if !create || len(places) == 0 {
		return nil, nil
	}
	name := phone
	if contact != nil {
		w.s.DB.Sys.QueryRow(ctx, "SELECT name FROM contacts WHERE id=$1", *contact).Scan(&name)
	}
	key := "~name"
	if w.l.Provider == "pipedrive" || w.l.Provider == "custom" {
		key = "name"
	}
	id, err := w.p.Create(ctx, places[0][0], map[string]any{key: name, places[0][1]: phone})
	if err != nil {
		return nil, err
	}
	return &crmPerson{object: places[0][0], id: id}, nil
}

func (w *crmRun) sendAct(ctx context.Context, kind string, row int64) error {
	a, contact, phone, user, err := w.act(ctx, kind, row)
	if err != nil || a == nil {
		return err
	}
	b, _ := json.Marshal(a)
	h := sha256.Sum256(append(b, []byte(strconv.FormatInt(deref(user), 10))...))
	mark, object := hex.EncodeToString(h[:8]), "~"+kind
	p, err := w.pair(ctx, "object=$2 AND row_id=$3", object, row)
	if err != nil || p != nil && p.Base["h"] == mark {
		return err
	}
	if user != nil {
		a.Owner = w.whose[*user]
	}
	id := ""
	if p != nil {
		id = p.Remote
	} else {
		who, err := w.person(ctx, contact, phone, kind == "calls" && w.l.Acts.Unknown == "create")
		if err != nil {
			return err
		}
		if who == nil {
			w.log(ctx, kind, row, "", "", "out", "skipped", first(phone, a.Title), nil, "Nobody there has this number or belongs to this contact.")
			return nil
		}
		a.PersonKind, a.Person, a.Org = who.object, who.id, who.org
	}
	got, err := w.p.Act(ctx, a, id)
	if got == "sent" { // the other side gave no number
		got = "sent-" + strconv.FormatInt(row, 10)
	}
	if got != "" {
		if e := w.savePair(ctx, kind, object, row, got, map[string]string{"h": mark}); e != nil {
			return e
		}
		if id == "" {
			w.log(ctx, kind, row, "", got, "out", "created", a.Title, nil, "")
		}
	}
	return err
}

var crmResult = map[string]string{"answered": "Answered", "missed": "Missed", "abandoned": "Hung up before anybody answered", "busy": "Busy", "no_answer": "No answer", "voicemail": "Left a voicemail", "failed": "Not connected", "machine": "Answering machine"}

func (w *crmRun) act(ctx context.Context, kind string, row int64) (a *crmAct, contact *int64, phone string, user *int64, err error) {
	a = &crmAct{Kind: kind}
	switch kind {
	case "calls":
		var dir, name, agent, queue, dispo, notes, sum, result string
		var end, answered *time.Time
		var recorded bool
		err = w.s.DB.Sys.QueryRow(ctx, `SELECT c.direction,c.from_number,c.to_number,c.status,c.result,c.contact_id,c.agent_id,c.started_at,c.ended_at,c.answered_at,c.talk_seconds,c.notes,coalesce(k.name,''),coalesce(u.name,''),coalesce(q.name,''),coalesce(d.name,''),
			coalesce((SELECT t.summary FROM call_texts t WHERE t.call_id=c.id AND t.state='done' ORDER BY t.id DESC LIMIT 1),''),exists(SELECT 1 FROM recordings r WHERE r.call_id=c.id)
			FROM calls c LEFT JOIN contacts k ON k.id=c.contact_id LEFT JOIN users u ON u.id=c.agent_id LEFT JOIN queues q ON q.id=c.queue_id LEFT JOIN dispositions d ON d.id=c.disposition_id WHERE c.id=$1 AND c.company_id=$2`, row, w.l.Company).Scan(&dir, &a.From, &a.To, &a.State, &result, &contact, &user, &a.Start, &end, &answered, &a.Seconds, &notes, &name, &agent, &queue, &dispo, &sum, &recorded)
		if err != nil {
			break
		}
		if end == nil || dir != "inbound" && dir != "outbound" {
			return nil, nil, "", nil, nil
		}
		a.In, a.Done = dir == "inbound", true
		if phone = a.To; a.In {
			phone = a.From
		}
		if a.State = result; answered != nil && a.Seconds == 0 && result == "answered" {
			a.Seconds = int(end.Sub(*answered).Seconds())
		}
		a.Title = map[bool]string{true: "Call from ", false: "Call to "}[a.In] + first(name, phone)
		says := []string{first(crmResult[result], result)}
		for _, x := range [][2]string{{"Agent", agent}, {"Queue", queue}, {"Outcome", dispo}, {"Notes", notes}, {"Summary", sum}} {
			if x[1] != "" {
				says = append(says, x[0]+": "+x[1])
			}
		}
		if a.Seconds > 0 {
			says = append(says, fmt.Sprintf("Talked: %d:%02d", a.Seconds/60, a.Seconds%60))
		}
		says = append(says, map[bool]string{true: "Recording and details: ", false: "Details: "}[recorded]+w.s.Cfg.PublicURL+"/calls/"+strconv.FormatInt(row, 10))
		a.Body = strings.Join(says, "\n")
	case "notes":
		err = w.s.DB.Sys.QueryRow(ctx, "SELECT body,created_at,contact_id,user_id FROM notes WHERE id=$1 AND company_id=$2", row, w.l.Company).Scan(&a.Body, &a.Start, &contact, &user)
		a.Title = "Note"
	case "tasks":
		var due, done *time.Time
		var made time.Time
		err = w.s.DB.Sys.QueryRow(ctx, "SELECT title,notes,kind,due_at,done_at,created_at,contact_id,assignee_id FROM tasks WHERE id=$1 AND company_id=$2", row, w.l.Company).Scan(&a.Title, &a.Body, &a.Type, &due, &done, &made, &contact, &user)
		a.Start, a.Done = made, done != nil
		if due != nil {
			a.Start = *due
		}
	case "meetings":
		var end time.Time
		var place string
		err = w.s.DB.Sys.QueryRow(ctx, "SELECT title,concat_ws(E'\\n',nullif(place,''),nullif(notes,'')),starts_at,ends_at,status,contact_id,user_id,kind FROM meetings WHERE id=$1 AND company_id=$2", row, w.l.Company).Scan(&a.Title, &a.Body, &a.Start, &end, &a.State, &contact, &user, &place)
		if a.End = &end; place == "busy" {
			return nil, nil, "", nil, nil
		}
		a.Done = a.State == "held"
	}
	if errors.Is(err, pgx.ErrNoRows) || err == nil && contact == nil && phone == "" {
		return nil, nil, "", nil, nil
	}
	a.Start = a.Start.UTC()
	return a, contact, phone, user, err
}

// crmCaller looks up a caller whom we do not know, while the phone rings.
func (s *Server) crmCaller(ctx context.Context, company int64, data []byte) {
	var in struct {
		ID        int64  `json:"id"`
		Direction string `json:"direction"`
		From      string `json:"from"`
	}
	if json.Unmarshal(data, &in) != nil || in.Direction != "inbound" || len(lastDigits(in.From)) < 6 {
		return
	}
	q, err := s.DB.Sys.Query(ctx, `SELECT l.id FROM crm_links l JOIN calls c ON c.id=$2 LEFT JOIN contacts k ON k.id=c.contact_id WHERE (k.id IS NULL OR regexp_replace(k.name,'\D','','g')=k.phone_norm) AND l.company_id=$1 AND l.enabled AND l.find_callers AND l.error='' AND EXISTS (SELECT 1 FROM crm_maps m WHERE m.link_id=l.id AND m.entity='contacts' AND m.enabled AND m.way<>'out' AND m.create_here) ORDER BY l.id`, company, in.ID)
	if err != nil {
		slog.Error("crm caller", "err", err)
		return
	}
	ids, _ := pgx.CollectRows(q, pgx.RowTo[int64])
	ctx, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	for _, id := range ids {
		row, err := s.crmFind(ctx, id, in.From)
		if err != nil {
			slog.Info("crm caller", "link", id, "err", err)
		}
		if row != 0 {
			s.DB.Sys.Exec(ctx, "UPDATE calls SET contact_id=$2 WHERE id=$1", in.ID, row)
			if s.PBX != nil {
				s.PBX.KnowCaller(in.ID, row)
			}
			return
		}
	}
}

func (s *Server) crmFind(ctx context.Context, link int64, phone string) (int64, error) {
	l, err := s.crmLinkBy(ctx, "l.id=$1", link)
	if err != nil {
		return 0, err
	}
	w, err := s.crmStart(ctx, l)
	if err != nil {
		return 0, err
	}
	for _, m := range w.maps {
		i := slices.IndexFunc(m.Ties, func(t crmTie) bool { return t.Ours == "phone" })
		if m.Entity != "contacts" || m.Way == "out" || !m.Here || i < 0 {
			continue
		}
		k := m.Ties[i].Theirs
		list, err := w.p.Find(ctx, m.Object, m.theirs[k], phone, m.keys)
		if err != nil {
			return 0, err
		}
		slices.SortFunc(list, func(a, b crmRec) int { return cmp.Compare(b.At.Unix(), a.At.Unix()) })
		for i := range list {
			if lastDigits(plain(list[i].Vals[k])) != lastDigits(phone) {
				continue
			}
			if err = w.takeIn(ctx, m, &list[i]); err != nil {
				return 0, err
			}
			p, err := w.pair(ctx, "object=$2 AND remote_id=$3 AND NOT gone", m.Object, list[i].ID)
			if err != nil || p != nil {
				return p.row(), err
			}
		}
	}
	return 0, nil
}

func zone(name string) *time.Location {
	if l, err := time.LoadLocation(name); err == nil {
		return l
	}
	return time.UTC
}

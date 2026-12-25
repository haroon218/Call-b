package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// The pages of the connections to other CRMs.

var crmNames = map[string]string{"hubspot": "HubSpot", "salesforce": "Salesforce", "zoho": "Zoho CRM", "pipedrive": "Pipedrive", "custom": "Another system"}
var crmNeeds = map[string][]string{"hubspot": {"token"}, "salesforce": {"client_id", "client_secret"}, "zoho": {"client_id", "client_secret", "code"}, "pipedrive": {"token"}, "custom": {}}

// crmPlaces: which of their records belong to which of ours at the start.
var crmPlaces = map[string][][2]string{
	"hubspot":    {{"organizations", "companies"}, {"contacts", "contacts"}, {"deals", "deals"}},
	"salesforce": {{"organizations", "Account"}, {"contacts", "Contact"}, {"deals", "Opportunity"}},
	"zoho":       {{"organizations", "Accounts"}, {"contacts", "Contacts"}, {"deals", "Deals"}},
	"pipedrive":  {{"organizations", "organizations"}, {"contacts", "persons"}, {"deals", "deals"}},
}

// crmSame: the names that our fields have in other systems.
var crmSame = map[string][]string{
	"contacts.name": {"~name", "name", "full_name"}, "contacts.phone": {"phone", "phones", "telephone"}, "contacts.alt_phone": {"mobilephone", "mobile", "mobile_phone"}, "contacts.email": {"email", "emails"}, "contacts.job_title": {"jobtitle", "title", "designation", "job_title"},
	"contacts.city": {"city", "mailingcity", "mailing_city"}, "contacts.address": {"address", "mailingstreet", "mailing_street", "street"}, "contacts.org_id": {"~company", "accountid", "account_name", "org_id"}, "contacts.organization": {"company", "company_name"}, "contacts.owner_id": {"hubspot_owner_id", "ownerid", "owner", "owner_id"},
	"organizations.name": {"name", "account_name"}, "organizations.website": {"domain", "website"}, "organizations.phone": {"phone"}, "organizations.city": {"city", "billingcity", "billing_city"}, "organizations.address": {"address", "billingstreet", "billing_street"}, "organizations.about": {"description"}, "organizations.owner_id": {"hubspot_owner_id", "ownerid", "owner", "owner_id"},
	"deals.title": {"dealname", "name", "deal_name", "title"}, "deals.amount": {"amount", "value"}, "deals.currency": {"currency"}, "deals.stage_id": {"dealstage", "stagename", "stage", "~stage"}, "deals.expected_close": {"closedate", "closing_date", "expected_close_date"}, "deals.contact_id": {"~contact", "contactid", "contact_name", "person_id"},
	"deals.org_id": {"~company", "accountid", "account_name", "org_id"}, "deals.notes": {"description"}, "deals.owner_id": {"hubspot_owner_id", "ownerid", "owner", "owner_id"},
	"tickets.subject": {"subject", "title"}, "tickets.body": {"content", "description"}, "tickets.status": {"hs_pipeline_stage", "status"}, "tickets.priority": {"hs_ticket_priority", "priority"}, "tickets.contact_id": {"~contact", "contactid", "contact_name", "related_to"}, "tickets.assignee_id": {"hubspot_owner_id", "ownerid", "owner"},
}

// crmGuess connects the fields that are most likely the same.
func crmGuess(entity string, us, th []crmField, kinds map[int64]string) []crmTie {
	out, used := []crmTie{}, map[string]bool{}
	add := func(o, f *crmField) {
		t := crmTie{Ours: o.Key, Theirs: f.Key, Way: "both"}
		if o.Read && f.Read {
			return
		}
		if o.Read {
			t.Way = "out"
		}
		if f.Read || f.Once {
			t.Way = "in"
		}
		if (o.Kind == "choice" || o.Kind == "choices") && len(f.Options) > 0 {
			t.Values = crmMatch(o, f, kinds)
			if len(t.Values) == 0 {
				return
			}
		} else if len(f.Options) > 0 && o.Kind != "choice" && o.Kind != "choices" {
			t.Way = "in" // any text does not fit into a list of theirs
		}
		if f.Need && f.Kind == "date" {
			t.Fixed = "+30"
		}
		used[f.Key] = true
		out = append(out, t)
	}
	for i := range us {
		o := &us[i]
	next:
		for _, k := range crmSame[entity+"."+o.Key] {
			for j := range th {
				if f := &th[j]; strings.EqualFold(f.Key, k) && !used[f.Key] && (f.Kind == "record") == (o.Kind == "record") && (f.Kind == "owner") == (o.Kind == "owner") {
					add(o, f)
					break next
				}
			}
		}
	}
	if slices.ContainsFunc(out, func(t crmTie) bool { return t.Ours == "org_id" }) { // the company itself says more than its name
		out = slices.DeleteFunc(out, func(t crmTie) bool { return t.Ours == "organization" })
	}
	for i := range us { // the rest by the same name, and the first phone and email
		o := &us[i]
		if slices.ContainsFunc(out, func(t crmTie) bool { return t.Ours == o.Key || t.Ours == "org_id" && o.Key == "organization" }) {
			continue
		}
		for j := range th {
			f := &th[j]
			alike := strings.EqualFold(f.Label, o.Label) || f.Kind == o.Kind && (o.Key == "phone" || o.Key == "email")
			if alike && !used[f.Key] && f.Kind != "record" && f.Kind != "owner" && o.Kind != "record" && o.Kind != "owner" {
				add(o, f)
				break
			}
		}
	}
	return out
}

// crmMatch gives each of our choices the one there that means the same.
func crmMatch(o, f *crmField, kinds map[int64]string) map[string]string {
	v := map[string]string{}
	like := func(words ...string) string {
		for _, w := range words {
			for _, x := range f.Options {
				if strings.Contains(strings.ToLower(x.Label+" "+x.Value), w) {
					return x.Value
				}
			}
		}
		return ""
	}
	open := []crmOption{}
	for _, x := range f.Options {
		if l := strings.ToLower(x.Label + " " + x.Value); !strings.Contains(l, "won") && !strings.Contains(l, "lost") {
			open = append(open, x)
		}
	}
	mine := []string{}
	for _, x := range o.Options {
		if n, _ := strconv.ParseInt(x.Value, 10, 64); kinds[n] == "open" {
			mine = append(mine, x.Value)
		}
	}
	for _, x := range o.Options {
		name := x.Label
		if _, b, ok := strings.Cut(name, ": "); ok {
			name = b
		}
		if c, ok := option(f.Options, name); ok {
			v[x.Value] = c.Value
			continue
		}
		n, _ := strconv.ParseInt(x.Value, 10, 64)
		switch kinds[n] {
		case "won", "lost":
			if c := like("closed "+kinds[n], "closed"+kinds[n], kinds[n]); c != "" {
				v[x.Value] = c
			}
		case "open": // the same place in the row
			if i := slices.Index(mine, x.Value); len(open) > 0 {
				v[x.Value] = open[min(i*len(open)/len(mine), len(open)-1)].Value
			}
		}
	}
	return v
}

func (s *Server) crmAddMap(ctx context.Context, l *crmLink, p crmPort, entity, object, label string) (int64, error) {
	th, err := s.crmTheirs(ctx, l, p, object)
	if err != nil {
		return 0, err
	}
	us, err := s.crmOurs(ctx, l.Company, entity)
	if err != nil {
		return 0, err
	}
	kinds, id, kind := map[int64]string{}, int64(0), ""
	q, err := s.DB.Sys.Query(ctx, "SELECT id,kind FROM stages WHERE company_id=$1", l.Company)
	if err != nil {
		return 0, err
	}
	if _, err = pgx.ForEachRow(q, []any{&id, &kind}, func() error { kinds[id] = kind; return nil }); err != nil {
		return 0, err
	}
	ties := crmGuess(entity, us, th, kinds)
	match := map[string][]string{"contacts": {"email", "phone"}, "organizations": {"name"}}[entity]
	match = slices.DeleteFunc(match, func(k string) bool {
		return !slices.ContainsFunc(ties, func(t crmTie) bool { return t.Ours == k })
	})
	if match == nil {
		match = []string{}
	}
	err = s.DB.Sys.QueryRow(ctx, "INSERT INTO crm_maps(company_id,link_id,entity,object,label,match,fields) VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING id", l.Company, l.ID, entity, object, label, match, ties).Scan(&id)
	return id, err
}

func crmFail(err error) error {
	var e *crmErr
	if errors.As(err, &e) {
		return bad(e.Text)
	}
	if strings.HasSuffix(err.Error(), "could not be reached") {
		return bad(err.Error() + ". Check the address.")
	}
	return err
}

func (s *Server) crmRoutes() {
	h := s.handle
	mine := func(r *http.Request, id *Ident) (*crmLink, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		l, err := s.crmLinkBy(r.Context(), "l.id=$1 AND l.company_id=$2", n, id.Company)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound()
		}
		return l, err
	}
	mapOf := func(r *http.Request, id *Ident) (*crmLink, *crmMap, error) {
		n, err := pathID(r, "map")
		if err != nil {
			return nil, nil, err
		}
		l, err := s.crmLinkBy(r.Context(), "l.id=(SELECT m.link_id FROM crm_maps m WHERE m.id=$1) AND l.company_id=$2", n, id.Company)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, notFound()
		}
		if err != nil {
			return nil, nil, err
		}
		m, err := s.crmMaps(r.Context(), "id=$1", n)
		if err != nil || len(m) == 0 {
			return nil, nil, notFound()
		}
		return l, m[0], nil
	}
	allowed := func(id *Ident, entity string) bool {
		mod, ok := crmEntities[entity]
		return ok && (mod == "" || id.moduleOn(mod))
	}
	const row = `SELECT l.id,l.provider,l.name,l.enabled,l.address,l.account,l.every_minutes,l.acts,l.find_callers,l.recipe,l.error,l.error_at,l.ok_at,l.next_at,l.created_at,(l.busy_until>now()) AS busy,(SELECT count(*) FROM crm_queue q WHERE q.link_id=l.id) AS waiting,(SELECT count(*) FROM crm_pairs p WHERE p.link_id=l.id AND NOT p.gone AND p.object NOT LIKE '~%') AS pairs,
		(SELECT count(*) FROM crm_log g WHERE g.link_id=l.id AND g.what='failed' AND g.at>now()-interval '24 hours') AS failed,(SELECT count(*) FROM crm_pairs p WHERE p.link_id=l.id AND p.object LIKE '~%') AS history FROM crm_links l WHERE l.company_id=$1`
	h("GET /api/crm-links", "api.edit", func(r *http.Request, id *Ident) (any, error) {
		return db.List(r.Context(), s.DB.Sys, row+" ORDER BY l.id", id.Company)
	})
	type linkIn struct {
		Provider string
		Name     *string
		Address  *string
		Keys     map[string]string
		Enabled  *bool
		Every    *int            `json:"every_minutes"`
		Acts     *crmActs        `json:"acts"`
		Find     *bool           `json:"find_callers"`
		People   []crmOwner      `json:"people"`
		Recipe   json.RawMessage `json:"recipe"`
	}
	check := func(ctx context.Context, l *crmLink, in *linkIn) (crmPort, error) {
		if in.Recipe != nil && l.Provider == "custom" {
			var x crmRecipe
			if json.Unmarshal(in.Recipe, &x) != nil {
				return nil, badField("recipe", "The description is not valid.")
			}
			for _, t := range x.Objects {
				if t.Object == "" || len(t.Fields) == 0 {
					return nil, badField("recipe", "Each kind of record needs a name and its fields.")
				}
			}
			l.Recipe = in.Recipe
		}
		if in.Address != nil {
			l.Address = strings.TrimSpace(*in.Address)
		}
		if l.Provider == "zoho" && !slices.Contains(zohoPlaces, first(l.Address, "com")) {
			return nil, badField("address", "Choose where your Zoho account is.")
		}
		fresh := false
		for k, v := range in.Keys {
			if v = strings.TrimSpace(v); v != "" && len(v) < 5000 {
				l.keys[k], fresh = v, true
			}
		}
		for _, k := range crmNeeds[l.Provider] {
			if l.keys[k] == "" && !(k == "code" && l.keys["refresh_token"] != "") {
				return nil, badField(k, "Fill in all keys.")
			}
		}
		if fresh || in.Address != nil {
			l.Token, l.Until = "", nil
		}
		p, err := s.crmOpen(ctx, l)
		if err == nil {
			l.Account, err = p.Check(ctx)
		}
		if err != nil {
			return nil, crmFail(err)
		}
		return p, nil
	}
	h("POST /api/crm-links", "api.edit", func(r *http.Request, id *Ident) (any, error) {
		var in linkIn
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if crmNames[in.Provider] == "" {
			return nil, badField("provider", "Choose the system.")
		}
		var n int
		if s.DB.Sys.QueryRow(r.Context(), "SELECT count(*) FROM crm_links WHERE company_id=$1", id.Company).Scan(&n); n >= 10 {
			return nil, conflict("Ten connections are the most.")
		}
		l := &crmLink{Company: id.Company, Provider: in.Provider, Name: crmNames[in.Provider], Recipe: json.RawMessage("{}"), keys: map[string]string{}}
		if in.Name != nil && strings.TrimSpace(*in.Name) != "" {
			l.Name = cutRunes(strings.TrimSpace(*in.Name), 80)
		}
		p, err := check(r.Context(), l, &in)
		if err != nil {
			return nil, err
		}
		tok := l.Token
		if err = s.DB.Sys.QueryRow(r.Context(), "INSERT INTO crm_links(company_id,provider,name,address,credentials_enc,token_enc,token_until,host,account,recipe,created_by,next_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,now()+interval '1 minute') RETURNING id", id.Company, l.Provider, l.Name, l.Address, s.crmSeal(l.keys), tok, l.Until, l.Host, l.Account, l.Recipe, null(id.User)).Scan(&l.ID); err != nil {
			return nil, err
		}
		l.People = []crmOwner{}
		if err = s.crmPeople(r.Context(), l, p); err != nil {
			return nil, crmFail(err)
		}
		names, _ := p.Objects(r.Context())
		for _, x := range crmPlaces[l.Provider] {
			if !allowed(id, x[0]) {
				continue
			}
			o, _ := option(names, x[1])
			if _, err = s.crmAddMap(r.Context(), l, p, x[0], x[1], first(o.Label, x[1])); err != nil {
				return nil, crmFail(err)
			}
		}
		s.audit(r, id, "connected", "crm_links", l.ID, M{"provider": l.Provider, "name": l.Name})
		return M{"id": l.ID}, nil
	})
	h("GET /api/crm-links/{id}", "api.edit", func(r *http.Request, id *Ident) (any, error) {
		l, err := mine(r, id)
		if err != nil {
			return nil, err
		}
		one, err := db.One(r.Context(), s.DB.Sys, row+" AND l.id=$2", id.Company, l.ID)
		if err != nil {
			return nil, err
		}
		maps, err := db.List(r.Context(), s.DB.Sys, "SELECT m.id,m.entity,m.object,m.label,m.enabled,m.way,m.winner,m.got,m.sent,m.read_at,m.first_done,jsonb_array_length(m.fields) AS fields,(SELECT count(*) FROM crm_pairs p WHERE p.link_id=m.link_id AND p.object=m.object AND NOT p.gone) AS pairs,(SELECT count(*) FROM crm_queue q WHERE q.link_id=m.link_id AND q.entity=m.entity) AS waiting FROM crm_maps m WHERE m.link_id=$1 ORDER BY array_position($2::text[],m.entity),m.id", l.ID, crmOrder)
		return M{"link": one, "maps": maps, "people": l.People}, err
	})
	h("PATCH /api/crm-links/{id}", "api.edit", func(r *http.Request, id *Ident) (any, error) {
		l, err := mine(r, id)
		if err != nil {
			return nil, err
		}
		var in linkIn
		if err = body(r, &in); err != nil {
			return nil, err
		}
		ctx := r.Context()
		if in.Keys != nil || in.Address != nil || in.Recipe != nil {
			if _, err = check(ctx, l, &in); err != nil {
				return nil, err
			}
			if _, err = s.DB.Sys.Exec(ctx, "UPDATE crm_links SET address=$2,credentials_enc=$3,token_enc=$4,token_until=$5,host=$6,account=$7,recipe=$8,error='',wait_until=NULL,next_at=now() WHERE id=$1", l.ID, l.Address, s.crmSeal(l.keys), l.Token, l.Until, l.Host, l.Account, l.Recipe); err != nil {
				return nil, err
			}
			s.crmForget(l.ID)
		}
		if in.Every != nil && (*in.Every < 1 || *in.Every > 1440) {
			return nil, badField("every_minutes", "Choose between 1 minute and a day.")
		}
		if in.Acts != nil && in.Acts.Unknown != "create" {
			in.Acts.Unknown = "skip"
		}
		if in.Name != nil && strings.TrimSpace(*in.Name) == "" {
			return nil, badField("name", "Name is required.")
		}
		if in.People != nil {
			for i, o := range l.People {
				for _, x := range in.People {
					if x.ID != o.ID || x.User == o.User {
						continue
					}
					var ok bool
					if err = s.DB.Sys.QueryRow(ctx, "SELECT $1=0 OR exists(SELECT 1 FROM users WHERE id=$1 AND company_id=$2)", x.User, id.Company).Scan(&ok); err != nil || !ok {
						return nil, badField("people", "This person does not exist.")
					}
					l.People[i].User, l.People[i].Chosen = x.User, true
				}
			}
			if _, err = s.DB.Sys.Exec(ctx, "UPDATE crm_links SET people=$2 WHERE id=$1", l.ID, l.People); err != nil {
				return nil, err
			}
		}
		if _, err = s.DB.Sys.Exec(ctx, "UPDATE crm_links SET name=coalesce($2,name),enabled=coalesce($3,enabled),every_minutes=coalesce($4,every_minutes),acts=coalesce($5,acts),find_callers=coalesce($6,find_callers),wait_until=CASE WHEN $3 THEN NULL ELSE wait_until END,next_at=CASE WHEN $3 OR $4::int IS NOT NULL THEN now() ELSE next_at END WHERE id=$1", l.ID, in.Name, in.Enabled, in.Every, in.Acts, in.Find); err != nil {
			return nil, err
		}
		s.audit(r, id, "changed", "crm_links", l.ID, M{"name": l.Name})
		poke(s.crmWake)
		return nil, nil
	})
	h("DELETE /api/crm-links/{id}", "api.edit", func(r *http.Request, id *Ident) (any, error) {
		l, err := mine(r, id)
		if err != nil {
			return nil, err
		}
		if _, err = s.DB.Sys.Exec(r.Context(), "DELETE FROM crm_links WHERE id=$1", l.ID); err == nil {
			s.audit(r, id, "deleted", "crm_links", l.ID, M{"name": l.Name})
		}
		return nil, err
	})
	h("POST /api/crm-links/{id}/now", "api.edit", func(r *http.Request, id *Ident) (any, error) {
		l, err := mine(r, id)
		if err != nil {
			return nil, err
		}
		s.crmForget(l.ID)
		_, err = s.DB.Sys.Exec(r.Context(), "UPDATE crm_links SET next_at=now(),wait_until=NULL WHERE id=$1", l.ID)
		s.DB.Sys.Exec(r.Context(), "UPDATE crm_queue SET due_at=now() WHERE link_id=$1 AND entity<>'calls'", l.ID)
		poke(s.crmWake)
		return nil, err
	})
	h("GET /api/crm-links/{id}/objects", "api.edit", func(r *http.Request, id *Ident) (any, error) {
		l, err := mine(r, id)
		if err != nil {
			return nil, err
		}
		p, err := s.crmOpen(r.Context(), l)
		if err != nil {
			return nil, crmFail(err)
		}
		o, err := p.Objects(r.Context())
		if err != nil {
			return nil, crmFail(err)
		}
		us := []crmOption{}
		for _, e := range crmOrder[:4] {
			if allowed(id, e) {
				us = append(us, crmOption{e, resources[e].Label})
			}
		}
		return M{"theirs": o, "ours": us}, nil
	})
	h("POST /api/crm-links/{id}/maps", "api.edit", func(r *http.Request, id *Ident) (any, error) {
		l, err := mine(r, id)
		if err != nil {
			return nil, err
		}
		var in struct{ Entity, Object, Label string }
		if err = body(r, &in); err != nil {
			return nil, err
		}
		if !allowed(id, in.Entity) || in.Object == "" {
			return nil, badField("entity", "Choose both kinds of records.")
		}
		var there bool
		if s.DB.Sys.QueryRow(r.Context(), "SELECT exists(SELECT 1 FROM crm_maps WHERE link_id=$1 AND object=$2)", l.ID, in.Object).Scan(&there); there {
			return nil, badField("object", "This kind of record is connected already.")
		}
		p, err := s.crmOpen(r.Context(), l)
		if err != nil {
			return nil, crmFail(err)
		}
		n, err := s.crmAddMap(r.Context(), l, p, in.Entity, in.Object, cutRunes(first(in.Label, in.Object), 80))
		if err != nil {
			return nil, crmFail(err)
		}
		return M{"id": n}, nil
	})
	h("GET /api/crm-maps/{map}", "api.edit", func(r *http.Request, id *Ident) (any, error) {
		l, m, err := mapOf(r, id)
		if err != nil {
			return nil, err
		}
		p, err := s.crmOpen(r.Context(), l)
		if err != nil {
			return nil, crmFail(err)
		}
		th, err := s.crmTheirs(r.Context(), l, p, m.Object)
		if err != nil {
			return nil, crmFail(err)
		}
		us, err := s.crmOurs(r.Context(), l.Company, m.Entity)
		if err != nil {
			return nil, err
		}
		group := ""
		if m.Segment != nil {
			s.DB.Sys.QueryRow(r.Context(), "SELECT name FROM segments WHERE id=$1", *m.Segment).Scan(&group)
		}
		return M{"id": m.ID, "link": M{"id": l.ID, "name": l.Name, "provider": l.Provider}, "entity": m.Entity, "object": m.Object, "label": m.Label, "enabled": m.Enabled, "way": m.Way, "winner": m.Winner, "create_here": m.Here, "create_there": m.There, "match": m.Match, "fields": m.Ties, "only_in": m.Only, "segment_id": m.Segment, "segment_id_label": group, "first_done": m.First, "theirs": th, "ours": us}, nil
	})
	type mapIn struct {
		Way     string   `json:"way"`
		Winner  string   `json:"winner"`
		Here    bool     `json:"create_here"`
		There   bool     `json:"create_there"`
		Match   []string `json:"match"`
		Fields  []crmTie `json:"fields"`
		Only    crmOnly  `json:"only_in"`
		Segment *int64   `json:"segment_id"`
	}
	checked := func(r *http.Request, l *crmLink, m *crmMap, in *mapIn) (*crmRun, error) {
		if !slices.Contains([]string{"both", "in", "out"}, in.Way) || !slices.Contains([]string{"newest", "ours", "theirs"}, in.Winner) {
			return nil, bad("Choose the direction, and who is right.")
		}
		p, err := s.crmOpen(r.Context(), l)
		if err != nil {
			return nil, crmFail(err)
		}
		w := &crmRun{s: s, l: l, p: p, loc: zone(l.Zone), who: map[string]int64{}, whose: map[int64]string{}}
		for _, o := range l.People {
			if o.User != 0 {
				w.who[o.ID], w.whose[o.User] = o.User, o.ID
			}
		}
		n := len(in.Fields)
		m.Way, m.Winner, m.Here, m.There, m.Match, m.Ties, m.Only, m.Segment = in.Way, in.Winner, in.Here, in.There, in.Match, in.Fields, in.Only, in.Segment
		if m.Match == nil {
			m.Match = []string{}
		}
		if err = w.learn(r.Context(), m); err != nil {
			return nil, crmFail(err)
		}
		if len(m.Ties) != n {
			return nil, badField("fields", "One of the fields does not exist any more. Remove it from the list.")
		}
		ours, theirs := map[string]bool{}, map[string]bool{}
		for i := range m.Ties {
			t := &m.Ties[i]
			o, f := m.ours[t.Ours], m.theirs[t.Theirs]
			if ours[t.Ours] && t.Ours != "" || theirs[t.Theirs] {
				return nil, badField("fields", "“"+f.Label+"” or its partner is in the list twice.")
			}
			ours[t.Ours], theirs[t.Theirs] = true, true
			if o == nil && strings.TrimSpace(t.Fixed) == "" {
				return nil, badField("fields", "“"+f.Label+"” needs one of our fields or a fixed value.")
			}
			if o != nil && (o.Kind == "record") != (f.Kind == "record") {
				return nil, badField("fields", "“"+o.Label+"” and “"+f.Label+"” do not fit together.")
			}
			if o != nil && !slices.Contains([]string{"", "both", "in", "out"}, t.Way) {
				return nil, badField("fields", "Choose a direction for “"+f.Label+"”.")
			}
		}
		if len(ours) == 0 {
			return nil, badField("fields", "Connect at least one field.")
		}
		for _, k := range m.Match {
			if !ours[k] {
				return nil, badField("match", "Connect the field that finds the same record first.")
			}
		}
		if in.Segment != nil {
			var ok bool
			if s.DB.Sys.QueryRow(r.Context(), "SELECT exists(SELECT 1 FROM segments WHERE id=$1 AND company_id=$2)", *in.Segment, l.Company).Scan(&ok); !ok {
				return nil, badField("segment_id", "This customer group does not exist.")
			}
		}
		return w, nil
	}
	h("PUT /api/crm-maps/{map}", "api.edit", func(r *http.Request, id *Ident) (any, error) {
		l, m, err := mapOf(r, id)
		if err != nil {
			return nil, err
		}
		var in mapIn
		if err = body(r, &in); err != nil {
			return nil, err
		}
		if _, err = checked(r, l, m, &in); err != nil {
			return nil, err
		}
		_, err = s.DB.Sys.Exec(r.Context(), "UPDATE crm_maps SET way=$2,winner=$3,create_here=$4,create_there=$5,match=$6,fields=$7,only_in=$8,segment_id=$9 WHERE id=$1", m.ID, m.Way, m.Winner, m.Here, m.There, m.Match, in.Fields, m.Only, m.Segment)
		return nil, err
	})
	// The first records as they would be here, without saving anything.
	h("POST /api/crm-maps/{map}/try", "api.edit", func(r *http.Request, id *Ident) (any, error) {
		l, m, err := mapOf(r, id)
		if err != nil {
			return nil, err
		}
		var in mapIn
		if err = body(r, &in); err != nil {
			return nil, err
		}
		w, err := checked(r, l, m, &in)
		if err != nil {
			return nil, err
		}
		w.depth = 9 // no other records are taken in for the look
		list, _, err := w.p.Page(r.Context(), m.Object, m.keys, &crmCur{Since: time.Unix(0, 0)})
		if err != nil {
			return nil, crmFail(err)
		}
		out := []M{}
		for i := range list[:min(len(list), 6)] {
			x := M{"id": list[i].ID, "url": w.p.Link(m.Object, list[i].ID)}
			vals, lost := M{}, []string{}
			ours := map[string]string{}
			for j := range m.Ties {
				t := &m.Ties[j]
				if t.Ours == "" {
					continue
				}
				o, f := m.ours[t.Ours], m.theirs[t.Theirs]
				v, ok, err := w.toOurs(r.Context(), t, o, f, list[i].Vals[t.Theirs])
				if err != nil {
					return nil, crmFail(err)
				}
				if !ok {
					if f.Kind == "record" {
						vals[o.Label] = "new"
					} else {
						lost = append(lost, f.Label)
					}
					continue
				}
				ours[t.Ours] = v
				if o.Kind == "owner" && v != "" {
					for _, p := range l.People {
						if strconv.FormatInt(p.User, 10) == v {
							v = p.Name
						}
					}
				} else if c, found := option(o.Options, v); found {
					v = c.Label
				} else if o.Kind == "record" && v != "" {
					v = "found"
				}
				vals[o.Label] = strings.ReplaceAll(v, "\n", ", ")
			}
			row, taken, err := w.matchOurs(r.Context(), m, ours)
			if err != nil {
				return nil, err
			}
			p, err := w.pair(r.Context(), "object=$2 AND remote_id=$3", m.Object, list[i].ID)
			if err != nil {
				return nil, err
			}
			x["what"] = "new"
			switch {
			case p != nil:
				x["what"] = "connected"
			case !m.lets(&list[i]):
				x["what"] = "left_out"
			case taken:
				x["what"] = "taken"
			case row != 0:
				x["what"], x["row"] = "known", row
			}
			x["label"], x["values"], x["lost"] = first(w.labelOf(m, ours), list[i].ID), vals, lost
			out = append(out, x)
		}
		return out, nil
	})
	h("POST /api/crm-maps/{map}/start", "api.edit", func(r *http.Request, id *Ident) (any, error) {
		l, m, err := mapOf(r, id)
		if err != nil {
			return nil, err
		}
		var in struct{ Theirs, Ours bool } // bring all that is there already
		if err = body(r, &in); err != nil {
			return nil, err
		}
		cur := crmCur{Since: time.Now().UTC()}
		if in.Theirs {
			cur = crmCur{Since: time.Unix(0, 0).UTC()}
		}
		if _, err = s.DB.Sys.Exec(r.Context(), "UPDATE crm_maps SET enabled=true,cur=$2,first_done=NOT $3 WHERE id=$1", m.ID, cur, in.Theirs); err != nil {
			return nil, err
		}
		if in.Ours && m.Way != "in" {
			if _, err = s.DB.Sys.Exec(r.Context(), "INSERT INTO crm_queue(company_id,link_id,entity,row_id,due_at) SELECT company_id,$2,$3,id,now()+interval '3 seconds' FROM "+resources[m.Entity].Table+" WHERE company_id=$1 ON CONFLICT DO NOTHING", l.Company, l.ID, m.Entity); err != nil {
				return nil, err
			}
		}
		s.DB.Sys.Exec(r.Context(), "UPDATE crm_links SET next_at=now() WHERE id=$1", l.ID)
		s.audit(r, id, "started", "crm_maps", m.ID, M{"name": l.Name, "what": m.Label})
		poke(s.crmWake)
		return nil, nil
	})
	h("POST /api/crm-maps/{map}/stop", "api.edit", func(r *http.Request, id *Ident) (any, error) {
		l, m, err := mapOf(r, id)
		if err != nil {
			return nil, err
		}
		_, err = s.DB.Sys.Exec(r.Context(), "UPDATE crm_maps SET enabled=false WHERE id=$1", m.ID)
		s.DB.Sys.Exec(r.Context(), "DELETE FROM crm_queue q WHERE q.link_id=$1 AND q.entity=$2 AND NOT EXISTS (SELECT 1 FROM crm_maps m WHERE m.link_id=q.link_id AND m.entity=q.entity AND m.enabled)", l.ID, m.Entity)
		return nil, err
	})
	h("DELETE /api/crm-maps/{map}", "api.edit", func(r *http.Request, id *Ident) (any, error) {
		l, m, err := mapOf(r, id)
		if err != nil {
			return nil, err
		}
		_, err = s.DB.Sys.Exec(r.Context(), "WITH x AS (DELETE FROM crm_pairs WHERE link_id=$2 AND object=$3) DELETE FROM crm_maps WHERE id=$1", m.ID, l.ID, m.Object)
		return nil, err
	})
	h("POST /api/crm-log/{id}/again", "api.edit", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var link int64
		err = s.DB.Sys.QueryRow(r.Context(), `WITH g AS (SELECT * FROM crm_log WHERE id=$1 AND company_id=$2 AND row_id IS NOT NULL) INSERT INTO crm_queue(company_id,link_id,entity,row_id) SELECT company_id,link_id,entity,row_id FROM g
			ON CONFLICT (link_id,entity,row_id) DO UPDATE SET at=now(),due_at=now(),tries=0 RETURNING link_id`, n, id.Company).Scan(&link)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, bad("This record is not here. It comes again when it changes there.")
		}
		poke(s.crmWake)
		return nil, err
	})
	h("GET /api/crm-of/{entity}/{id}", "contacts.view|deals.view|tickets.view", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		e := r.PathValue("entity")
		if res := resources[e]; res == nil || !id.Can(res.View) {
			return nil, forbidden()
		}
		q, err := s.DB.Sys.Query(r.Context(), "SELECT p.link_id,p.object,p.remote_id,p.synced_at FROM crm_pairs p JOIN crm_links l ON l.id=p.link_id WHERE p.company_id=$1 AND p.entity=$2 AND p.row_id=$3 AND NOT p.gone ORDER BY p.id", id.Company, e, n)
		if err != nil {
			return nil, err
		}
		type pair struct {
			Link           int64
			Object, Remote string
			At             time.Time
		}
		l, err := pgx.CollectRows(q, pgx.RowToStructByPos[pair])
		out := []M{}
		for _, x := range l {
			if k, err := s.crmLinkBy(r.Context(), "l.id=$1", x.Link); err == nil {
				out = append(out, M{"name": k.Name, "provider": k.Provider, "url": s.crmURL(k, x.Object, x.Remote), "at": x.At})
			}
		}
		return out, err
	})
}

// crmURL is the page of a record there. It asks nobody.
func (s *Server) crmURL(l *crmLink, object, id string) string {
	switch l.Provider {
	case "hubspot":
		return (&hubspot{portal: l.Account}).Link(object, id)
	case "salesforce":
		return (&salesforce{link: l.Host}).Link(object, id)
	case "zoho":
		return (&zoho{page: "https://crm.zoho." + first(l.Address, "com")}).Link(object, id)
	case "pipedrive":
		b, _ := crmHost(l.Address, ".pipedrive.com")
		return (&pipedrive{link: b}).Link(object, id)
	}
	c := &customCRM{}
	json.Unmarshal(l.Recipe, &c.r)
	return c.Link(object, id)
}

func (s *Server) crmForget(link int64) {
	s.crmFields.Range(func(k, _ any) bool {
		if strings.HasPrefix(k.(string), itoa(link)+"/") {
			s.crmFields.Delete(k)
		}
		return true
	})
}

func poke(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

func crmResources() {
	define(&Resource{Name: "crm_log", Label: "What was sent and received", One: "entry", Table: "crm_log", View: "api.edit", Edit: "api.edit", NoCreate: true, Search: []string{"label", "problem"}, Order: "t.id DESC", Empty: "Records appear here as soon as a connection brings or sends them.",
		Extra: "t.row_id,t.object,t.remote_id,t.fields",
		Fields: []Field{f("at", "When", "ts").RO().L(), f("link_id", "Connection", "ref").To("crm_links").RO().L(), f("way", "Direction", "enum").E("in", "out").RO().L(), f("entity", "Kind", "enum").E("contacts", "organizations", "deals", "tickets", "calls", "notes", "tasks", "meetings").RO().L(), f("label", "Record", "text").RO().L(),
			f("what", "What happened", "enum").E("created", "changed", "matched", "skipped", "failed").RO().L(), f("problem", "Why", "text").RO().L()}})
	define(&Resource{Name: "crm_links", Label: "Connections to other CRMs", One: "connection", Table: "crm_links", View: "api.edit", Edit: "super", NoCreate: true, Order: "t.id", Fields: []Field{f("name", "Name", "text").RO().L()}})
}

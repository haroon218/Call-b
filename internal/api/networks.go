package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/secure"
)

// Networks besides Meta. Google Ads calls our address for every lead. TikTok, LinkedIn and others do it
// through a tool in between, so any names of fields are understood, and the rest is matched in the panel.

const netSee, netEdit = "ads.view|outreach.view", "ads.edit|outreach.edit"

// netFields are our fields, with the names that others give them.
var netFields = map[string][]string{
	"full_name": {"full_name", "name", "fullname", "contact_name", "customer_name", "lead_name", "your_name"}, "first_name": {"first_name", "firstname", "given_name"}, "last_name": {"last_name", "lastname", "surname", "family_name"},
	"phone_number": {"phone_number", "phone", "mobile", "mobile_number", "mobile_phone", "telephone", "tel", "work_phone", "work_phone_number", "whatsapp", "whatsapp_number"}, "email": {"email", "email_address", "e_mail", "mail", "work_email", "user_email"},
	"city": {"city", "town"}, "street_address": {"street_address", "address", "street"}, "company_name": {"company_name", "company", "organization", "organisation"},
	"lead_id": {"lead_id", "leadid", "leadgen_id", "lead_gen_id", "id", "response_id", "submission_id"}, "campaign": {"campaign_name", "campaign", "campaign_id"}, "form": {"form_name", "form", "form_id"}, "ad": {"ad_name", "ad", "ad_id", "creative_id"},
	"click": {"gcl_id", "gclid", "ttclid", "li_fat_id", "click_id"}, "at": {"created_time", "create_time", "created_at", "submitted_at", "submitted_time", "timestamp", "lead_submit_time"},
}

// netTargets is what a field can be matched with by hand.
var netTargets = []string{"full_name", "first_name", "last_name", "phone_number", "email", "city", "street_address", "company_name", "campaign", "form", "ad", "skip"}

var netBreak = regexp.MustCompile(`[^\p{L}\p{N}]+`)

func netWord(s string) string {
	return strings.Trim(netBreak.ReplaceAllString(strings.ToLower(s), "_"), "_")
}

type netPair struct{ Key, Label, Value string }

func netText(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(strings.ReplaceAll(x, "\x00", "")), true
	case json.Number:
		return x.String(), true
	case bool:
		return map[bool]string{true: "yes", false: "no"}[x], true
	case []any:
		l := []string{}
		for _, e := range x {
			t, ok := netText(e)
			if !ok {
				return "", false
			}
			if t != "" {
				l = append(l, t)
			}
		}
		return strings.Join(l, ", "), true
	}
	return "", false
}

// netRead turns what a network sends into pairs of name and value, however deep they are.
func netRead(v any, name string, deep int, out *[]netPair) {
	if deep > 5 || len(*out) > 200 {
		return
	}
	switch x := v.(type) {
	case map[string]any:
		pick := func(keys ...string) (string, bool) {
			for _, k := range keys {
				if t, ok := netText(x[k]); ok && t != "" {
					return t, true
				}
			}
			return "", false
		}
		key, ok := pick("column_id", "name", "field", "key", "question", "label", "column_name") // {"name": …, "value": …}
		if val, has := pick("string_value", "value", "values", "answer", "answers"); ok && has {
			label, _ := pick("column_name", "label", "question", "name")
			*out = append(*out, netPair{netWord(key), first(label, key), cutRunes(val, 2000)})
			return
		}
		keys := []string{}
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			netRead(x[k], k, deep+1, out)
		}
	case []any:
		if t, ok := netText(x); ok {
			if t != "" {
				*out = append(*out, netPair{netWord(name), name, cutRunes(t, 2000)})
			}
			return
		}
		for _, e := range x {
			netRead(e, name, deep+1, out)
		}
	default:
		if t, ok := netText(v); ok && t != "" {
			*out = append(*out, netPair{netWord(name), name, cutRunes(t, 2000)})
		}
	}
}

// netLead sorts the pairs into a lead. names is what was matched in the panel.
func netLead(pairs []netPair, names map[string]string, raw []byte) (v leadAdData) {
	got, rank := map[string]string{}, map[string]int{}
	add := func(name, value string) {
		v.Fields = append(v.Fields, struct {
			Name   string
			Values []string
		}{name, []string{value}})
	}
	for _, p := range pairs {
		field, n := names[p.Key], -1
		for f, l := range netFields {
			if i := slices.Index(l, p.Key); field == "" && i >= 0 {
				field, n = f, i
			}
		}
		switch {
		case field == "skip" || p.Key == "google_key" || p.Key == "key" || p.Key == "is_test" || p.Key == "api_version":
		case field == "":
			add(cutRunes(p.Label, 200), p.Value)
		default:
			if was, ok := rank[field]; !ok || n < was { // the better name wins: work_email only without email
				got[field], rank[field] = p.Value, n
			}
		}
	}
	for _, f := range []string{"full_name", "first_name", "last_name", "phone_number", "email", "city", "street_address", "company_name"} {
		if got[f] != "" {
			add(f, got[f])
		}
	}
	v.ID, v.Campaign, v.Form, v.Ad, v.Click = cutRunes(got["lead_id"], 200), cutRunes(got["campaign"], 200), cutRunes(got["form"], 200), cutRunes(got["ad"], 200), cutRunes(got["click"], 300)
	if v.ID == "" { // the same words once more are the same lead
		h := sha256.Sum256(raw)
		v.ID = "h" + hex.EncodeToString(h[:12])
	}
	if t := got["at"]; t != "" {
		if n, err := strconv.ParseInt(t, 10, 64); err == nil && n > 1e9 {
			if n > 1e12 {
				n /= 1000
			}
			v.Created = time.Unix(n, 0).UTC().Format(time.RFC3339)
		} else if at, err := time.Parse(time.RFC3339, t); err == nil {
			v.Created = at.Format(time.RFC3339)
		}
	}
	return v
}

func networkResources() {
	define(&Resource{Name: "networks", Module: mktMod, Label: "Other networks", One: "network", Table: "networks", View: netSee, Edit: netEdit, Search: []string{"name"}, Order: "t.id", Empty: "Leads from Google, TikTok and LinkedIn can arrive here at once.",
		Extra:  "t.public_id,t.names,t.last_at,t.tested_at,t.problem,t.problem_at,(SELECT count(*) FROM ad_leads l WHERE l.network_id=t.id) AS leads,(SELECT count(*) FROM ad_leads l WHERE l.network_id=t.id AND l.filled_at>now()-interval '30 days') AS month",
		Fields: []Field{f("kind", "Network", "enum").E("google", "tiktok", "linkedin", "other").D("google").O().L(), f("name", "Name", "text").R().L(), f("enabled", "On", "bool").D(true).L(), f("tags", "Tags for the contact", "tags").D([]string{}), f("owner_id", "Belongs to", "ref").To("users"), f("campaign_id", "Call them in", "ref").To("campaigns"), f("created_at", "Created", "ts").RO()},
		After: func(h *hook) error {
			if !h.New {
				return nil
			}
			_, err := h.Tx.Exec(h.R.Context(), "UPDATE networks SET key_enc=$2 WHERE id=$1", h.Row, h.S.Box.Seal(secure.Token(20)))
			return err
		}})
}

func (s *Server) networkRoutes() {
	h := s.handle
	// The address and the key that are typed in at the network.
	h("GET /api/networks/{id}/address", netEdit, func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var public, enc string
		if err = s.tenant(r, id, func(tx pgx.Tx) error {
			return tx.QueryRow(r.Context(), "SELECT public_id,key_enc FROM networks WHERE id=$1", n).Scan(&public, &enc)
		}); db.NotFound(err) {
			return nil, notFound()
		} else if err != nil {
			return nil, err
		}
		key := secure.Token(20)
		if enc == "" { // none was made yet
			if err = s.tenant(r, id, func(tx pgx.Tx) error {
				_, err := tx.Exec(r.Context(), "UPDATE networks SET key_enc=$2 WHERE id=$1", n, s.Box.Seal(key))
				return err
			}); err != nil {
				return nil, err
			}
		} else if key, err = s.Box.Open(enc); err != nil {
			return nil, bad("The key could not be read. Make a new one.")
		}
		return M{"url": s.site(id.Company) + "/hooks/leads/" + public, "key": key}, nil
	})
	h("POST /api/networks/{id}/key", netEdit, func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		if err = s.tenant(r, id, func(tx pgx.Tx) error {
			t, err := tx.Exec(r.Context(), "UPDATE networks SET key_enc=$2 WHERE id=$1", n, s.Box.Seal(secure.Token(20)))
			if err == nil && t.RowsAffected() == 0 {
				return notFound()
			}
			return err
		}); err != nil {
			return nil, err
		}
		s.audit(r, id, "changed", "networks", n, M{"key": "new"})
		return M{"ok": true}, nil
	})
	// What arrived under names that we do not know, and what they mean.
	h("GET /api/networks/{id}/names", netEdit, func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		out := M{"fields": netTargets}
		return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
			var names map[string]string
			if err = tx.QueryRow(r.Context(), "SELECT names FROM networks WHERE id=$1", n).Scan(&names); db.NotFound(err) {
				return notFound()
			} else if err != nil {
				return
			}
			out["names"] = names
			out["rows"], err = db.List(r.Context(), tx, "SELECT a.key AS name,count(*) AS n,(array_agg(left(a.value,80) ORDER BY l.id DESC))[1] AS example FROM (SELECT * FROM ad_leads WHERE network_id=$1 ORDER BY id DESC LIMIT 200) l CROSS JOIN jsonb_each_text(l.answers) a WHERE a.key<>'ad_campaign' GROUP BY a.key ORDER BY n DESC,a.key LIMIT 60", n)
			return
		})
	})
	h("PUT /api/networks/{id}/names", netEdit, func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Names map[string]string `json:"names"`
		}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		names := map[string]string{}
		for k, v := range in.Names {
			if v == "" {
				continue
			}
			if !slices.Contains(netTargets, v) || netWord(k) == "" || len(names) == 60 {
				return nil, badField("names", fmt.Sprintf("Choose what %q means.", cutRunes(k, 60)))
			}
			names[netWord(k)] = v
		}
		b, _ := json.Marshal(names)
		if err = s.tenant(r, id, func(tx pgx.Tx) error {
			t, err := tx.Exec(r.Context(), "UPDATE networks SET names=$2 WHERE id=$1", n, string(b))
			if err == nil && t.RowsAffected() == 0 {
				return notFound()
			}
			return err
		}); err != nil {
			return nil, err
		}
		s.audit(r, id, "changed", "networks", n, M{"names": names})
		return M{"ok": true}, nil
	})
	s.public("POST /hooks/leads/{public}", s.networkHook)
}

// networkHook takes a lead. The key comes in the lead (Google) or in a header.
func (s *Server) networkHook(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var id, company int64
	var kind, enc, name string
	var on bool
	var names map[string]string
	from := leadFrom{}
	err := s.DB.Sys.QueryRow(ctx, "SELECT n.id,n.company_id,n.kind,n.key_enc,n.name,n.names,n.tags,n.owner_id,n.campaign_id,n.enabled AND c.status<>'suspended' FROM networks n JOIN companies c ON c.id=n.company_id WHERE n.public_id=$1", r.PathValue("public")).
		Scan(&id, &company, &kind, &enc, &name, &names, &from.Tags, &from.Owner, &from.Campaign, &on)
	if db.NotFound(err) {
		return notFound()
	} else if err != nil {
		return err
	}
	if !s.limits.ok("netlead:"+itoa(id), 300, time.Minute) {
		return &Err{429, "slow_down", "Too many leads at once. Try again in a minute.", ""}
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
	if err != nil {
		return &Err{413, "too_large", "The request is too large.", ""}
	}
	var v any
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		q, err := url.ParseQuery(string(raw))
		if err != nil {
			return bad("The form could not be read.")
		}
		m := map[string]any{}
		for k, l := range q {
			m[k] = strings.Join(l, ", ")
		}
		v = m
	} else {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if d.Decode(&v) != nil {
			return bad("Send the lead as JSON.")
		}
	}
	top, _ := v.(map[string]any)
	if top == nil {
		return bad("Send one lead as a JSON object.")
	}
	// Google writes google_key in real leads and Google_key in its test data.
	text := func(k string) string {
		for n, x := range top {
			if strings.EqualFold(n, k) {
				t, _ := netText(x)
				return t
			}
		}
		return ""
	}
	key, err := s.Box.Open(enc)
	given := first(text("google_key"), r.Header.Get("X-Key"), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), text("key"))
	if err != nil || key == "" || subtle.ConstantTimeCompare([]byte(given), []byte(key)) != 1 {
		if s.limits.ok("netkey:"+itoa(id), 1, time.Minute) {
			s.networkSays(ctx, id, company, "A lead came with a wrong key. Copy the key again.")
		}
		return &Err{403, "wrong_key", "The key is wrong.", ""}
	}
	if !on {
		return &Err{403, "off", "This connection is switched off.", ""}
	}
	if test := text("is_test"); test == "yes" || test == "true" || test == "1" {
		s.DB.Sys.Exec(ctx, "UPDATE networks SET tested_at=now(),problem='' WHERE id=$1", id)
		s.changed("networks", company)
		writeJSON(w, 200, M{"ok": true, "note": "The test arrived. No contact was made."})
		return nil
	}
	pairs := []netPair{}
	netRead(v, "", 0, &pairs)
	lead := netLead(pairs, names, raw)
	from.Company, from.Network = company, &id
	from.Tags = append([]string{kind}, from.Tags...)
	if kind == "other" {
		from.Tags = from.Tags[1:]
	}
	fresh, err := s.storeLead(ctx, from, lead)
	if err != nil {
		slog.Error("lead of a network", "network", id, "err", err)
		return err
	}
	if fresh {
		s.DB.Sys.Exec(ctx, "UPDATE networks n SET last_at=now(),problem=coalesce((SELECT nullif(l.problem,'') FROM ad_leads l WHERE l.network_id=n.id AND l.external_id=$2),''),problem_at=now() WHERE id=$1", id, lead.ID)
		s.changed("networks", company)
	}
	writeJSON(w, 200, M{"ok": true, "new": fresh})
	return nil
}

func (s *Server) networkSays(ctx context.Context, id, company int64, what string) {
	s.DB.Sys.Exec(ctx, "UPDATE networks SET problem=$2,problem_at=now() WHERE id=$1", id, what)
	s.changed("networks", company)
}

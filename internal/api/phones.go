package api

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/haroon218/call-b/internal/safe"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/hours"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/haroon218/call-b/internal/provision"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// Desk phones, shared desks, paging, personal greetings, the switch for opening hours, and how long recordings stay.

const deskMods = "telephony|calls|dialer"

func phoneResources() {
	define(&Resource{Name: "phone_keysets", Module: deskMods, Label: "Phone keys", One: "set of keys", Table: "phone_keysets", View: "telephony.view", Edit: "telephony.edit", Search: []string{"name"}, Order: "t.name", Empty: "Decide once what the keys next to the display do, and give the set to many phones.",
		Extra:  "(SELECT count(*) FROM desk_phones d WHERE d.keyset_id=t.id) AS phones,jsonb_array_length(t.keys) AS count",
		Fields: []Field{f("name", "Name", "text").R().L(), f("keys", "Keys", "json").D([]any{})}, Before: checkKeys})
	define(&Resource{Name: "desk_phones", Module: deskMods, Label: "Desk phones", One: "desk phone", Table: "desk_phones", View: "telephony.view", Edit: "telephony.edit", Search: []string{"name", "mac", "model"}, Order: "t.name", Empty: "Add the phones on your desks. They read their settings from here, nobody types on the phone.",
		Extra: "t.endpoint_id,t.open_until>now() AS open,t.fetched_ip,t.fetched_agent,t.refused_ip,phone_online(t.endpoint_id) AS online",
		Fields: []Field{f("name", "Name", "text").R().L().H("The place or the person, for example Front desk."), f("mac", "Hardware address", "text").L().H("12 characters on the label under the phone, for example 80:5E:C0:12:34:56."), f("brand", "Maker", "enum").E("yealink", "grandstream", "fanvil", "snom", "poly", "other").D("other").L().H("other: you enter the settings on the phone or in an app yourself."), f("model", "Model", "text").L(),
			f("shared", "Shared desk", "bool").D(false).L().H("People sign in here with their extension and code, and their calls ring here."), f("extension_id", "Who sits here", "ref").To("extensions").L(), f("keyset_id", "Keys", "ref").To("phone_keysets").H("Empty: messages, two parking places and pick up."),
			f("keys", "Keys only for this phone", "json").D([]any{}).H("Used in place of the set."), f("secret", "SIP password", "secret").H("Empty: a long one is made."), f("enabled", "Enabled", "bool").D(true).L(), f("fetched_at", "Read its settings", "ts").RO().L(), f("refused_at", "Refused", "ts").RO(), f("signed_at", "Signed in since", "ts").RO()},
		Marks: map[string]string{"offline": "t.enabled AND NOT phone_online(t.endpoint_id)", "refused": "t.refused_at IS NOT NULL", "free": "t.shared AND t.extension_id IS NULL"},
		Flags: [][2]string{{"offline", "Not connected"}, {"refused", "Refused"}, {"free", "Free shared desks"}},
		Before: func(h *hook) error {
			if v, ok := h.Vals["mac"].(string); ok {
				if v = cleanMAC(v); v != "" && len(v) != 12 {
					return badField("mac", "Enter the 12 characters from the label, 0 to 9 and A to F.")
				}
				h.Vals["mac"] = v
				if v != "" {
					var used string
					if h.Tx.QueryRow(h.R.Context(), "SELECT name FROM desk_phones WHERE mac=$1 AND id<>$2", v, h.Row).Scan(&used) == nil {
						return badField("mac", "This is already the phone “"+used+"”.")
					}
					if b := makers[v[:6]]; b != "" && h.New && (h.str("brand") == "" || h.str("brand") == "other") {
						h.Vals["brand"] = b
					}
				}
			}
			h.together("desk_phones", "brand", "mac")
			if b := h.str("brand"); b != "" && b != "other" && h.str("mac") == "" {
				return badField("mac", "The phone is known by its hardware address. Enter it, or choose “other”.")
			}
			if p := h.str("secret"); p != "" && len(p) < 12 {
				return badField("secret", "Use at least 12 characters. Weak SIP passwords are attacked within hours.")
			} else if p == "" && h.New {
				h.Vals["secret"] = secure.Token(18)
			}
			if h.str("secret") != "" || h.Vals["enabled"] == false {
				h.S.DB.Sys.Exec(h.R.Context(), "DELETE FROM ps_contacts WHERE endpoint=(SELECT endpoint_id FROM desk_phones WHERE id=$1 AND company_id=$2)", h.Row, h.ID.Company)
			}
			return checkKeys(h)
		},
		Remove: func(h *hook) error {
			var ep *string
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT endpoint_id FROM desk_phones WHERE id=$1", h.Row).Scan(&ep); err != nil {
				return err
			}
			if ep != nil {
				return provision.Remove(h.R.Context(), h.S.DB.Sys, *ep)
			}
			return nil
		},
		Done: func(h *hook) error {
			if h.Vals == nil {
				return nil
			}
			return h.S.deskPhoneSaved(h.R.Context(), h.ID.Company, h.Row, h.New)
		}})
	define(&Resource{Name: "page_groups", Module: deskMods, Label: "Paging groups", One: "paging group", Table: "page_groups", View: "", Edit: "telephony.edit", Search: []string{"name", "number"}, Order: "t.name", Empty: "Speak through the loudspeakers of many phones at once: the warehouse, a floor, everybody.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("number", "Short number", "text").L().H("2 to 4 digits. With 20, dialing *7520 speaks to this group."), f("extensions", "People", "ints").To("extensions").L().H("All their connected phones speak, also the browser."), f("phones", "Desk phones", "ints").To("desk_phones").L().H("Phones in a hall, whoever sits there."),
			f("who", "Who may speak from a phone", "ints").To("users").H("Empty: everybody."), f("talk_back", "They can answer", "bool").D(false).H("Off: their microphones stay closed."), f("tone", "A tone first", "bool").D(true), f("max_seconds", "Longest (seconds)", "int").D(120).B(10, 3600), f("enabled", "Enabled", "bool").D(true).L()},
		Before: func(h *hook) error {
			if v := h.str("number"); v != "" {
				if !regexp.MustCompile(`^[0-9]{2,4}$`).MatchString(v) {
					return badField("number", "Use 2 to 4 digits.")
				}
				var used bool
				if h.Tx.QueryRow(h.R.Context(), "SELECT true FROM page_groups WHERE number=$1 AND id<>$2", v, h.Row).Scan(&used); used {
					return badField("number", "Another group has this number.")
				}
			}
			return nil
		}})
	define(&Resource{Name: "page_times", Module: deskMods, Label: "Timed announcements", One: "announcement", Table: "page_times", View: "telephony.view", Edit: "telephony.edit", Search: []string{"name"}, Order: "t.at,t.id", Empty: "A bell for the break, a reminder before closing: spoken by the phones at the same time every day.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("group_id", "Paging group", "ref").To("page_groups").R().L(), f("at", "At", "time").R().L(), f("days", "Days", "ints").D([]int{1, 2, 3, 4, 5}).L(), f("say", "Say this", "long").H("Spoken by the computer voice."), f("lang", "Language", "text").D("en"), f("audio_id", "Or play", "ref").To("audio_files"),
			f("schedule_id", "Only when open", "ref").To("schedules").H("Not on holidays, for example."), f("enabled", "On", "bool").D(true).L()},
		Before: func(h *hook) error {
			h.together("page_times", "say", "audio_id", "days")
			if strings.TrimSpace(h.str("say")) == "" && h.str("audio_id") == "" {
				return badField("say", "Write what to say or choose a recording.")
			}
			if h.str("at") != "" {
				h.Tx.Exec(h.R.Context(), "UPDATE page_times SET last_on=NULL WHERE id=$1", h.Row)
			}
			return nil
		}})

	x := resources["extensions"]
	x.Fields = append(x.Fields, f("intercom", "Colleagues may speak without ringing", "bool").D(true).H("They dial *74 and the extension."), f("pin", "Code for shared phones", "secret").H("4 to 10 digits. The person signs in at a shared phone with it."), f("message_seconds", "Longest message (seconds)", "int").D(180).B(0, 900).H("0: only a greeting, no messages."),
		f("greeting_text", "Greeting before the message", "long").H("Empty: the normal text."), f("greeting_lang", "Language of the greeting", "text"), f("greeting_audio_id", "Or a recording", "ref").To("audio_files"), f("greeting_until", "This greeting until", "ts").H("Then the normal text comes back, after a holiday for example."))
	x.Extra += ",(SELECT count(*) FROM desk_phones d WHERE d.extension_id=t.id) AS desks"
	before, done := x.Before, x.Done
	x.Before = func(h *hook) error {
		if p := h.str("pin"); p != "" && !pinRe.MatchString(p) {
			return badField("pin", "Use 4 to 10 digits.")
		}
		return before(h)
	}
	x.Done = func(h *hook) error {
		if h.Vals != nil && h.S.PBX != nil {
			h.S.PBX.ReloadLamps()
		}
		return done(h)
	}

	sch := resources["schedules"]
	sch.Extra = "t.forced<>'' AND (t.forced_until IS NULL OR t.forced_until>now()) AS switched,t.forced,t.forced_until"
	sch.Fields = append(sch.Fields, f("code", "Code for phones", "text").L().H("2 digits. With 10, *7110 on any phone closes or opens, and a key with a lamp shows it."))
	sch.Before = func(h *hook) error {
		if v, ok := h.Vals["holidays"].(string); ok {
			var days, out []string
			if json.Unmarshal([]byte(v), &days) != nil || len(days) > 400 {
				return badField("holidays", "Use at most 400 special days.")
			}
			for _, d := range days {
				if d = strings.TrimSpace(d); d == "" {
					continue
				}
				if _, ok := hours.Parse(d); !ok {
					return badField("holidays", "“"+cutRunes(d, 40)+"” is not a date. Use 2026-12-25, or 12-25 for every year.")
				}
				out = append(out, d)
			}
			if out == nil {
				out = []string{}
			}
			b, _ := json.Marshal(out)
			h.Vals["holidays"] = string(b)
		}
		if v := h.str("code"); v != "" {
			if !regexp.MustCompile(`^[0-9]{2}$`).MatchString(v) {
				return badField("code", "Use 2 digits.")
			}
			var used bool
			if h.Tx.QueryRow(h.R.Context(), "SELECT true FROM schedules WHERE code=$1 AND id<>$2", v, h.Row).Scan(&used); used {
				return badField("code", "Other opening hours have this code.")
			}
		}
		return validTZ(h)
	}

	q := resources["queues"]
	q.Fields = append(q.Fields, f("keep_days", "Keep recordings (days)", "int").B(0, 3650).H("Empty: as for all calls. 0: for ever."))
	resources["plans"].Fields = append(resources["plans"].Fields, f("keep_days", "Recordings stay at most (days)", "int").D(0).B(0, 3650).H("0: no limit. A company can choose less."))
}

var pinRe = regexp.MustCompile(`^[0-9]{4,10}$`)

func cleanMAC(v string) string {
	return regexp.MustCompile(`[^0-9a-z]`).ReplaceAllString(strings.ToLower(v), "")
}

// deskPhoneSaved gives the phone its account and lets it read its settings again.
func (s *Server) deskPhoneSaved(ctx context.Context, company, phone int64, fresh bool) error {
	if _, err := s.deskSetupRow(ctx, company); err != nil {
		return err
	}
	if err := provision.Desk(ctx, s.DB.Sys, s.Box, phone); err != nil {
		return err
	}
	if s.PBX != nil {
		s.PBX.ReloadLamps()
		s.PBX.Changed("extensions", company)
		if !fresh {
			go func() { defer safe.Catch(); s.PBX.Resync(provision.DeskEndpoint(company, phone), false) }()
		}
	}
	return nil
}

func (s *Server) deskSetupRow(ctx context.Context, company int64) (token string, err error) {
	if _, err = s.DB.Sys.Exec(ctx, "INSERT INTO desk_setup(company_id,token) VALUES($1,$2) ON CONFLICT DO NOTHING", company, secure.Token(20)); err == nil {
		err = s.DB.Sys.QueryRow(ctx, "SELECT token FROM desk_setup WHERE company_id=$1", company).Scan(&token)
	}
	return
}

func (s *Server) phoneRoutes(h func(string, string, handler)) {
	h("GET /api/desk-phones/{id}/setup", "telephony.edit", s.setupInfo)
	h("POST /api/desk-phones/{id}/{act}", "telephony.edit", s.deskPhoneAct)
	h("POST /api/desk-phones/bulk", "telephony.edit", s.deskPhonesBulk)
	h("GET /api/desk-setup", "telephony.view", s.deskSetupGet)
	h("PUT /api/desk-setup", "telephony.edit", s.deskSetupPut)
	h("GET /api/shared-desks", "agent.use|floor.view", s.sharedDesks)
	h("POST /api/shared-desks/{id}/{act}", "agent.use|floor.control", s.sharedDeskAct)
	h("GET /api/my-greeting", "agent.use", s.greetingGet)
	h("PUT /api/my-greeting", "agent.use", s.greetingPut)
	h("POST /api/my-greeting/audio", "agent.use", s.greetingAudio)
	h("POST /api/page-groups/{id}/say", "telephony.edit|floor.control", s.pageSay)
	h("GET /api/schedules/now", "", s.hoursState)
	h("POST /api/schedules/{id}/now", "telephony.edit|settings.edit|floor.control", s.hoursNow)
	h("GET /api/dial-codes", "", s.dialCodes)
	h("GET /api/storage", "telephony.view", s.storage)
	h("PUT /api/storage", "settings.edit", s.storagePut)
	h("POST /api/recordings/{id}/keep", "recordings.delete", s.recordingKeep)
}

func (s *Server) deskPhoneAct(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Extension int64 `json:"extension_id"`
	}
	if r.ContentLength > 0 {
		if err = body(r, &in); err != nil {
			return nil, err
		}
	}
	var ep *string
	var shared bool
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), "SELECT endpoint_id,shared FROM desk_phones WHERE id=$1", n).Scan(&ep, &shared)
	}); err != nil {
		return nil, notFound()
	}
	act := r.PathValue("act")
	switch act {
	case "sign-in", "sign-out":
		if act == "sign-out" {
			in.Extension = 0
		} else if in.Extension == 0 {
			return nil, badField("extension_id", "Choose who sits here.")
		}
		if !shared {
			return nil, conflict("This phone belongs to one person. Edit it to change who sits there.")
		}
		if err = s.PBX.Sit(id.Company, n, in.Extension); err != nil {
			return nil, conflict("This person could not be signed in here.")
		}
	case "reload", "restart":
		if ep == nil || s.PBX.Resync(*ep, act == "restart") != nil {
			return nil, conflict("The phone is not connected.")
		}
	case "allow":
		_, err = s.DB.Sys.Exec(r.Context(), "UPDATE desk_phones SET open_until=now()+interval '24 hours',refused_at=NULL,refused_ip='' WHERE id=$1 AND company_id=$2", n, id.Company)
	default:
		return nil, notFound()
	}
	if err == nil {
		s.audit(r, id, act, "desk_phones", n, M{"extension": in.Extension})
	}
	return nil, err
}

// deskPhonesBulk adds many phones at once: one line each with address, name and extension, in any order.
func (s *Server) deskPhonesBulk(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Text   string `json:"text"`
		Brand  string `json:"brand"`
		Keyset int64  `json:"keyset_id"`
		Shared bool   `json:"shared"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	type bad struct {
		Line int    `json:"line"`
		Text string `json:"text"`
		Why  string `json:"why"`
	}
	wrong, added := []bad{}, []int64{}
	if in.Brand != "" && makersKnown[in.Brand] == "" {
		return nil, badField("brand", "Choose the maker.")
	}
	lines := strings.Split(strings.ReplaceAll(in.Text, "\r", ""), "\n")
	if len(lines) > 1000 {
		return nil, badField("text", "Use at most 1000 lines.")
	}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		for i, l := range lines {
			if strings.TrimSpace(l) == "" {
				continue
			}
			mac, name, ext := "", "", ""
			for _, c := range regexp.MustCompile(`[,;\t]`).Split(l, -1) {
				c = strings.Trim(strings.TrimSpace(c), `"`)
				switch m := cleanMAC(c); {
				case mac == "" && len(m) == 12 && macRe.MatchString(m):
					mac = m
				case ext == "" && regexp.MustCompile(`^[0-9]{2,6}$`).MatchString(c):
					ext = c
				case name == "" && c != "":
					name = c
				}
			}
			skip := func(why string) { wrong = append(wrong, bad{i + 1, cutRunes(strings.TrimSpace(l), 80), why}) }
			if mac == "" {
				skip("No hardware address with 12 characters.")
				continue
			}
			var extID *int64
			if ext != "" {
				var n int64
				var who string
				if tx.QueryRow(r.Context(), "SELECT id,name FROM extensions WHERE number=$1", ext).Scan(&n, &who) != nil {
					skip("There is no extension " + ext + ".")
					continue
				}
				extID, name = &n, first(name, who)
			}
			brand := first(makers[mac[:6]], in.Brand)
			if brand == "" {
				skip("Unknown maker. Choose one above.")
				continue
			}
			sealed := s.Box.Seal(secure.Token(18))
			var n int64
			err := tx.QueryRow(r.Context(), "INSERT INTO desk_phones(company_id,name,mac,brand,shared,extension_id,keyset_id,secret_enc) VALUES($1,$2,$3,$4,$5,$6,nullif($7::bigint,0),$8) ON CONFLICT (company_id,mac) WHERE mac<>'' DO NOTHING RETURNING id",
				id.Company, first(name, "Phone "+strings.ToUpper(mac[6:])), mac, brand, in.Shared, extID, in.Keyset, sealed).Scan(&n)
			if db.NotFound(err) {
				skip("This phone is already there.")
				continue
			}
			if err != nil {
				return err
			}
			added = append(added, n)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, n := range added {
		if err = provision.Desk(r.Context(), s.DB.Sys, s.Box, n); err != nil {
			return nil, err
		}
	}
	if len(added) > 0 {
		s.deskSetupRow(r.Context(), id.Company)
		s.PBX.ReloadLamps()
		s.PBX.Changed("extensions", id.Company)
		s.audit(r, id, "imported", "desk_phones", nil, M{"count": len(added)})
	}
	return M{"added": len(added), "wrong": wrong}, nil
}

var makersKnown = map[string]string{"yealink": "Yealink", "grandstream": "Grandstream", "fanvil": "Fanvil", "snom": "Snom", "poly": "Poly"}

func (s *Server) deskSetupGet(r *http.Request, id *Ident) (any, error) {
	if _, err := s.deskSetupRow(r.Context(), id.Company); err != nil {
		return nil, err
	}
	var row json.RawMessage
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		row, err = db.One(r.Context(), tx, "SELECT server,transport,admin_pw_enc<>'' AS admin_set,ntp,book,to_char(sign_out_at,'HH24:MI') AS sign_out_at,nobody,always_numbers FROM desk_setup")
		return
	})
	if err != nil {
		return nil, err
	}
	out := M{}
	json.Unmarshal(row, &out)
	host, port := s.sipAddress("")
	out["normal_server"] = host + ":" + port
	if id.Can("telephony.edit") {
		var token string
		s.DB.Sys.QueryRow(r.Context(), "SELECT token FROM desk_setup WHERE company_id=$1", id.Company).Scan(&token)
		out["url"] = strings.TrimRight(s.Cfg.PublicURL, "/") + "/p/" + token + "/"
	}
	return out, nil
}

func (s *Server) deskSetupPut(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Server, Transport, NTP, Nobody string
		Admin                          string   `json:"admin_password"`
		Book                           bool     `json:"book"`
		SignOut                        string   `json:"sign_out_at"`
		Always                         []string `json:"always_numbers"`
		NewURL                         bool     `json:"new_url"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	in.Server = strings.TrimSpace(in.Server)
	if in.Server != "" && !provision.ValidHost(strings.SplitN(in.Server, ":", 2)[0]) || strings.Count(in.Server, ":") > 1 {
		return nil, badField("server", "Enter a host name or an IP address, with a port if it is not 5060.")
	}
	if in.NTP = strings.TrimSpace(in.NTP); !provision.ValidHost(in.NTP) {
		return nil, badField("ntp", "Enter a time server, for example pool.ntp.org.")
	}
	if in.Transport != "tcp" {
		in.Transport = "udp"
	}
	if in.Nobody != "none" {
		in.Nobody = "inside"
	}
	if in.Admin != "" && !regexp.MustCompile(`^[A-Za-z0-9._-]{8,32}$`).MatchString(in.Admin) {
		return nil, badField("admin_password", "Use 8 to 32 letters and digits.")
	}
	if in.SignOut != "" {
		if _, err := time.Parse("15:04", in.SignOut); err != nil {
			return nil, badField("sign_out_at", "Enter a time such as 20:00.")
		}
	}
	nums := []string{}
	for _, n := range in.Always {
		if n = cleanNumber(n); n == "" {
			continue
		} else if !regexp.MustCompile(`^\+?[0-9]{2,15}$`).MatchString(n) {
			return nil, badField("always_numbers", "Use numbers only, for example 1122.")
		}
		nums = append(nums, n)
	}
	if _, err := s.deskSetupRow(r.Context(), id.Company); err != nil {
		return nil, err
	}
	sealed := ""
	if in.Admin != "" {
		sealed = s.Box.Seal(in.Admin)
	}
	token := ""
	if in.NewURL {
		token = secure.Token(20)
	}
	if _, err := s.DB.Sys.Exec(r.Context(), "UPDATE desk_setup SET server=$2,transport=$3,ntp=$4,nobody=$5,admin_pw_enc=CASE WHEN $6<>'' THEN $6 ELSE admin_pw_enc END,book=$7,sign_out_at=nullif($8,'')::time,always_numbers=$9,old_token=CASE WHEN $10<>'' THEN token ELSE old_token END,old_until=CASE WHEN $10<>'' THEN now()+interval '30 days' ELSE old_until END,token=CASE WHEN $10<>'' THEN $10 ELSE token END WHERE company_id=$1",
		id.Company, in.Server, in.Transport, in.NTP, in.Nobody, sealed, in.Book, in.SignOut, nums, token); err != nil {
		return nil, err
	}
	s.audit(r, id, "changed", "desk_setup", nil, M{"server": in.Server, "new_url": in.NewURL})
	if s.PBX != nil {
		go func() { defer safe.Catch(); s.PBX.ResyncAll(id.Company) }()
	}
	return s.deskSetupGet(r, id)
}

func (s *Server) sharedDesks(r *http.Request, id *Ident) (any, error) {
	var rows, me json.RawMessage
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		if rows, err = db.List(r.Context(), tx, `SELECT d.id,d.name,d.model,d.signed_at,x.id AS extension_id,x.number,x.name AS person,x.user_id,phone_online(d.endpoint_id) AS online
			FROM desk_phones d LEFT JOIN extensions x ON x.id=d.extension_id WHERE d.shared AND d.enabled ORDER BY d.name`); err != nil {
			return
		}
		me, err = db.One(r.Context(), tx, "SELECT id,number,name,pin_enc<>'' AS pin FROM extensions WHERE user_id=$1 AND enabled", id.User)
		if db.NotFound(err) {
			me, err = json.RawMessage("null"), nil
		}
		return
	})
	return M{"desks": rows, "me": me}, err
}

func (s *Server) sharedDeskAct(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Extension int64 `json:"extension_id"`
	}
	if r.ContentLength > 0 {
		if err = body(r, &in); err != nil {
			return nil, err
		}
	}
	var mine, there, thereUser int64
	s.DB.Sys.QueryRow(r.Context(), "SELECT id FROM extensions WHERE user_id=$1 AND company_id=$2 AND enabled", id.User, id.Company).Scan(&mine)
	if s.DB.Sys.QueryRow(r.Context(), "SELECT coalesce(d.extension_id,0),coalesce(x.user_id,0) FROM desk_phones d LEFT JOIN extensions x ON x.id=d.extension_id WHERE d.id=$1 AND d.company_id=$2 AND d.shared", n, id.Company).Scan(&there, &thereUser) != nil {
		return nil, notFound()
	}
	lead := id.Can("floor.control")
	switch r.PathValue("act") {
	case "sit":
		if in.Extension == 0 {
			in.Extension = mine
		}
		if in.Extension == 0 {
			return nil, conflict("You have no extension yet. Ask an administrator to add one.")
		}
		if in.Extension != mine && !lead {
			return nil, forbidden()
		}
		if there != 0 && there != in.Extension && !lead {
			return nil, conflict("Someone sits here. They have to sign out first.")
		}
	case "leave":
		if there != mine && !lead {
			return nil, forbidden()
		}
		in.Extension = 0
	default:
		return nil, notFound()
	}
	if err = s.PBX.Sit(id.Company, n, in.Extension); err != nil {
		return nil, conflict("This did not work. Try again.")
	}
	s.audit(r, id, map[bool]string{true: "signed in", false: "signed out"}[in.Extension != 0], "desk_phones", n, M{"extension": in.Extension})
	return nil, nil
}

// ── my greeting ──

func (s *Server) myExt(r *http.Request, id *Ident) (n int64, err error) {
	if s.DB.Sys.QueryRow(r.Context(), "SELECT id FROM extensions WHERE user_id=$1 AND company_id=$2", id.User, id.Company).Scan(&n) != nil {
		return 0, &Err{404, "no_extension", "You have no extension yet. Ask an administrator to add one.", ""}
	}
	return
}

func (s *Server) greetingGet(r *http.Request, id *Ident) (any, error) {
	ext, err := s.myExt(r, id)
	if err != nil { // a page without content, not a mistake
		return M{"none": err.Error()}, nil
	}
	var row json.RawMessage
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		row, err = db.One(r.Context(), tx, "SELECT x.number,x.voicemail,x.greeting_text,x.greeting_lang,x.greeting_audio_id,a.seconds AS audio_seconds,x.greeting_until,x.message_seconds,x.pin_enc<>'' AS pin,x.intercom FROM extensions x LEFT JOIN audio_files a ON a.id=x.greeting_audio_id WHERE x.id=$1", ext)
		return
	})
	return row, err
}

func (s *Server) greetingPut(r *http.Request, id *Ident) (any, error) {
	ext, err := s.myExt(r, id)
	if err != nil {
		return nil, err
	}
	var in struct {
		Voicemail *bool   `json:"voicemail"`
		Intercom  *bool   `json:"intercom"`
		Text      *string `json:"greeting_text"`
		Lang      *string `json:"greeting_lang"`
		Audio     *int64  `json:"greeting_audio_id"` // only 0, to go back to the text
		Until     *string `json:"greeting_until"`
		Seconds   *int    `json:"message_seconds"`
		Pin       string  `json:"pin"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if in.Pin != "" && !pinRe.MatchString(in.Pin) {
		return nil, badField("pin", "Use 4 to 10 digits.")
	}
	if in.Seconds != nil && (*in.Seconds < 0 || *in.Seconds > 900) {
		return nil, badField("message_seconds", "Use 0 to 900 seconds.")
	}
	if in.Text != nil && len([]rune(*in.Text)) > 1000 {
		return nil, badField("greeting_text", "Use at most 1000 characters.")
	}
	var until *time.Time
	if in.Until != nil && *in.Until != "" {
		t, err := time.Parse(time.RFC3339, *in.Until)
		if err != nil || t.Before(time.Now()) {
			return nil, badField("greeting_until", "Choose a time that is still to come.")
		}
		until = &t
	}
	sealed := ""
	if in.Pin != "" {
		sealed = s.Box.Seal(in.Pin)
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		_, err := tx.Exec(r.Context(), `UPDATE extensions SET voicemail=coalesce($2,voicemail),intercom=coalesce($3,intercom),greeting_text=coalesce($4,greeting_text),greeting_lang=coalesce($5,greeting_lang),greeting_audio_id=CASE WHEN $6::bigint=0 THEN NULL ELSE greeting_audio_id END,
			greeting_until=CASE WHEN $7 THEN $8 ELSE greeting_until END,message_seconds=coalesce($9,message_seconds),pin_enc=CASE WHEN $10<>'' THEN $10 ELSE pin_enc END WHERE id=$1`, ext, in.Voicemail, in.Intercom, in.Text, in.Lang, in.Audio, in.Until != nil, until, in.Seconds, sealed)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "changed", "own greeting", ext, M{"pin": in.Pin != ""})
	return s.greetingGet(r, id)
}

// greetingAudio keeps what someone recorded in the browser.
func (s *Server) greetingAudio(r *http.Request, id *Ident) (any, error) {
	ext, err := s.myExt(r, id)
	if err != nil {
		return nil, err
	}
	r.Body = http.MaxBytesReader(nil, r.Body, 10<<20)
	if r.ParseMultipartForm(4<<20) != nil {
		return nil, bad("The recording is too long.")
	}
	defer r.MultipartForm.RemoveAll()
	fh, _, err := r.FormFile("file")
	if err != nil {
		return nil, badField("file", "Record something first.")
	}
	defer fh.Close()
	tmp, err := os.CreateTemp("", "greeting-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.ReadFrom(fh)
	tmp.Close()
	if err != nil {
		return nil, err
	}
	if err = s.keepGreeting(r.Context(), id.Company, ext, tmp.Name()); err != nil {
		return nil, badField("file", "This file could not be read as audio.")
	}
	s.audit(r, id, "recorded", "own greeting", ext, nil)
	return s.greetingGet(r, id)
}

// SetGreeting is for greetings that people record with their phone.
func (s *Server) SetGreeting(company, ext int64, file string) error {
	return s.keepGreeting(context.Background(), company, ext, file)
}

// keepGreeting keeps a recording as the greeting of an extension, in place of the last one.
func (s *Server) keepGreeting(ctx context.Context, company, ext int64, file string) error {
	rel := filepath.Join("c"+itoa(company), "greeting-"+secure.Token(12))
	out := filepath.Join(s.Cfg.SoundsDir, rel+".wav")
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	if err := s.Convert(ctx, file, out); err != nil {
		return err
	}
	secs := s.AudioSeconds(out)
	if secs < 0.5 {
		os.Remove(out)
		return bad("Nothing was recorded.")
	}
	var old string
	err := s.DB.Tenant(ctx, company, func(tx pgx.Tx) error {
		var n int64
		var number, name string
		if err := tx.QueryRow(ctx, "SELECT x.number,x.name,coalesce(a.id,0),coalesce(a.path,'') FROM extensions x LEFT JOIN audio_files a ON a.id=x.greeting_audio_id AND a.path LIKE '%/greeting-%' WHERE x.id=$1", ext).Scan(&number, &name, &n, &old); err != nil {
			return err
		}
		title := "Greeting of " + number + " " + name
		if n != 0 {
			_, err := tx.Exec(ctx, "UPDATE audio_files SET name=$2,path=$3,seconds=$4,created_at=now() WHERE id=$1", n, title, rel, secs)
			return err
		}
		if err := tx.QueryRow(ctx, "INSERT INTO audio_files(company_id,name,kind,path,seconds) VALUES($1,$2,'upload',$3,$4) RETURNING id", company, title, rel, secs).Scan(&n); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "UPDATE extensions SET greeting_audio_id=$2,greeting_until=NULL WHERE id=$1", ext, n)
		return err
	})
	if err != nil {
		os.Remove(out)
	} else if old != "" {
		os.Remove(filepath.Join(s.Cfg.SoundsDir, old+".wav"))
	}
	return err
}

// ── paging and opening hours ──

func (s *Server) pageSay(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Text, Lang string
		Audio      int64 `json:"audio_id"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if len([]rune(in.Text)) > 1000 {
		return nil, badField("text", "Use at most 1000 characters.")
	}
	if strings.TrimSpace(in.Text) == "" && in.Audio == 0 {
		return nil, badField("text", "Write what to say or choose a recording.")
	}
	if !s.limits.ok("page:"+itoa(id.Company), 20, time.Minute) {
		return nil, conflict("Too many announcements in one minute.")
	}
	var by string
	s.DB.Sys.QueryRow(r.Context(), "SELECT name FROM users WHERE id=$1", id.User).Scan(&by)
	s.audit(r, id, "paged", "page_groups", n, M{"text": cutRunes(in.Text, 200)})
	go func() { // it takes as long as the text
		defer safe.Catch()
		reached, err := s.PBX.PageSay(id.Company, n, id.User, by, in.Lang, in.Text, in.Audio)
		msg := fmt.Sprintf("%d phones played your announcement.", reached)
		if reached == 1 {
			msg = "One phone played your announcement."
		}
		if err != nil {
			msg = "The announcement was not played: " + err.Error() + "."
		}
		s.Hub.ToUser(id.User, "notice", M{"text": msg})
	}()
	return nil, nil
}

// hoursNow opens or closes by hand, until a time or until someone changes it back.
func (s *Server) hoursNow(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		State   string `json:"state"`
		Minutes int    `json:"minutes"` // 0: until changed. -1: until the end of the day
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if in.State != "" && in.State != "open" && in.State != "closed" || in.Minutes < -1 || in.Minutes > 60*24*60 {
		return nil, badField("state", "Choose open, closed or normal.")
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), "UPDATE schedules SET forced=$2,forced_until=CASE WHEN $2='' OR $3=0 THEN NULL WHEN $3=-1 THEN ((now() AT TIME ZONE timezone)::date+1)::timestamp AT TIME ZONE timezone ELSE now()+make_interval(mins=>$3::int) END WHERE id=$1", n, in.State, in.Minutes)
		if err == nil && tag.RowsAffected() == 0 {
			return notFound()
		}
		return err
	})
	if err == nil {
		s.audit(r, id, "switched_hours", "schedules", n, M{"to": first(in.State, "normal")})
		s.changed("schedules", id.Company)
	}
	return nil, err
}

// hoursState says for all opening hours whether it is open now, and when that changes.
func (s *Server) hoursState(r *http.Request, id *Ident) (any, error) {
	type state struct {
		ID     int64      `json:"id"`
		Open   bool       `json:"open"`
		Forced string     `json:"forced"`
		Next   *time.Time `json:"next"`
		Day    string     `json:"day"` // the name of a special day
	}
	out := []state{}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), "SELECT id,timezone,weekly,special_days(schedules),CASE WHEN forced_until IS NULL OR forced_until>now() THEN forced ELSE '' END,forced_until FROM schedules ORDER BY name")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x state
			var tz string
			var weekly map[string][][2]string
			var days []string
			var until *time.Time
			if err = rows.Scan(&x.ID, &tz, &weekly, &days, &x.Forced, &until); err != nil {
				return err
			}
			h, t := hours.New(tz, weekly, days), time.Now()
			x.Open = h.Open(t)
			if x.Forced != "" {
				x.Next = until
			} else if n := h.Next(t); !n.IsZero() {
				x.Next = &n
			}
			for _, d := range days {
				if y, ok := hours.Parse(d); ok && y.On(t.In(h.Loc)) {
					x.Day = first(y.Name, "Special day")
				}
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	return out, err
}

type dialCode struct {
	Code  string `json:"code"`
	What  string `json:"what"`
	Group string `json:"group"`
}

// dialCodes lists what this company can dial, with its own groups and hours.
func (s *Server) dialCodes(r *http.Request, id *Ident) (any, error) {
	out := []dialCode{
		{"*8", "Take a call that rings at someone in your queue or ring group", "Calls"}, {"*8 + extension", "Take the call that rings at this colleague", "Calls"}, {"*74 + extension", "Speak to a colleague without ringing", "Calls"},
		{"701 to 799", "Take a parked call from this place", "Calls"}, {"* + short code", "Call an entry of the phone book", "Calls"},
		{"## number #", "Transfer at once", "During a call, on a desk phone"}, {"*2 number #", "Ask a colleague first. Hang up to connect the two", "During a call, on a desk phone"}, {"*3", "Everybody together, after *2", "During a call, on a desk phone"}, {"*0", "Back to the caller, after *2", "During a call, on a desk phone"}, {"*7", "Park the call", "During a call, on a desk phone"}, {"*1", "Start or stop the recording", "During a call, on a desk phone"}, {"*9", "Pause the recording for card details, and go on", "During a call, on a desk phone"},
		{"*77", "Sign in at a shared phone with your extension and code", "Shared phones"}, {"*76", "Sign out of a shared phone", "Shared phones"},
		{"*45", "Sign in to all your queues", "Queues"}, {"*46", "Sign out of all your queues", "Queues"}, {"*45 + queue", "Sign in to one queue, *46 to sign out", "Queues"},
		{"*97", "Listen to your messages", "Messages"}, {"*97 + extension", "Listen from another phone, with your code", "Messages"}, {"*98", "Record your greeting", "Messages"},
		{"*78", "Do not disturb on", "Your calls"}, {"*79", "Do not disturb off", "Your calls"}, {"*72 + number", "Forward all your calls", "Your calls"}, {"*73", "Stop forwarding", "Your calls"},
	}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), "SELECT '*75'||number,'Speak to '||name,'Paging' FROM page_groups WHERE enabled AND number<>'' UNION ALL SELECT '*71'||code,'Close or open by hand: '||name,'Opening hours' FROM schedules WHERE code<>'' ORDER BY 3,1")
		if err != nil {
			return err
		}
		more, err := pgx.CollectRows(rows, pgx.RowToStructByPos[dialCode])
		out = append(out, more...)
		return err
	})
	return out, err
}

// ── how long recordings stay ──

// keepSQL is the number of days for one recording r, 0 for ever: the queue, then the company, and never more than the plan allows.
const keepSQL = `(SELECT CASE WHEN p.m>0 AND (d.n=0 OR d.n>p.m) THEN p.m ELSE d.n END FROM (SELECT coalesce((SELECT l.keep_days FROM companies c JOIN plans l ON l.id=c.plan_id WHERE c.id=r.company_id),0) AS m) p,
	(SELECT coalesce(CASE WHEN r.kind='call' THEN (SELECT q.keep_days FROM queues q WHERE q.id=r.queue_id) END,(SELECT CASE WHEN r.kind='call' THEN k.calls_days ELSE k.voicemail_days END FROM keep_rules k WHERE k.company_id=r.company_id),0) AS n) d)`

// sweepRecordings deletes what is older than the rules say. Marked recordings stay.
func (s *Server) sweepRecordings(ctx context.Context) {
	s.sizeRecordings(ctx, 0)
	for range 50 {
		rows, err := s.DB.Sys.Query(ctx, `SELECT x.id,x.company_id,x.path FROM (SELECT r.id,r.company_id,r.path,r.created_at,`+keepSQL+` AS days FROM recordings r WHERE NOT r.keep AND r.created_at<now()-interval '1 day'
			AND (EXISTS (SELECT 1 FROM keep_rules k WHERE k.company_id=r.company_id) OR EXISTS (SELECT 1 FROM queues q WHERE q.company_id=r.company_id AND q.keep_days>0) OR EXISTS (SELECT 1 FROM companies c JOIN plans l ON l.id=c.plan_id WHERE c.id=r.company_id AND l.keep_days>0))) x
			WHERE x.days>0 AND x.created_at<now()-make_interval(days=>x.days) ORDER BY x.id LIMIT 1000`)
		if err != nil {
			slog.Error("recordings", "err", err)
			return
		}
		type rec struct {
			id, company int64
			path        string
		}
		old, _ := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x rec, err error) { err = r.Scan(&x.id, &x.company, &x.path); return })
		if len(old) == 0 {
			return
		}
		ids, by := []int64{}, map[int64]int{}
		for _, x := range old {
			p := s.recordingPath(x.path)
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				slog.Error("recording not deleted", "id", x.id, "err", err)
				continue // the next night again
			}
			pbx.DropSides(p)
			ids = append(ids, x.id)
			by[x.company]++
		}
		if len(ids) == 0 {
			return
		}
		if _, err = s.DB.Sys.Exec(ctx, "DELETE FROM recordings WHERE id=ANY($1)", ids); err != nil {
			slog.Error("recordings", "err", err)
			return
		}
		for c, n := range by {
			s.DB.Sys.Exec(ctx, "INSERT INTO audit_logs(company_id,action,entity,detail) VALUES($1,'deleted by rule','recordings',jsonb_build_object('count',$2::int))", c, n)
		}
	}
}

func (s *Server) recordingPath(rel string) string {
	return filepath.Join(s.Cfg.RecordingsDir, filepath.Clean("/"+rel))
}

// sizeRecordings notes how large the files are, once each.
func (s *Server) sizeRecordings(ctx context.Context, company int64) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT id,path FROM recordings WHERE bytes IS NULL AND ($1=0 OR company_id=$1) AND created_at<now()-interval '10 seconds' ORDER BY id DESC LIMIT 20000", company)
	if err != nil {
		return
	}
	ids, sizes := []int64{}, []int64{}
	var id int64
	var path string
	pgx.ForEachRow(rows, []any{&id, &path}, func() error {
		n := int64(0)
		p := s.recordingPath(path)
		sides := pbx.SideFiles(p)
		for _, f := range append([]string{p}, sides[:]...) {
			if st, err := os.Stat(f); err == nil {
				n += st.Size()
			}
		}
		ids, sizes = append(ids, id), append(sizes, n)
		return nil
	})
	if len(ids) > 0 {
		s.DB.Sys.Exec(ctx, "UPDATE recordings r SET bytes=x.b FROM unnest($1::bigint[],$2::bigint[]) x(id,b) WHERE r.id=x.id", ids, sizes)
	}
}

func (s *Server) storage(r *http.Request, id *Ident) (any, error) {
	s.sizeRecordings(r.Context(), id.Company)
	var months, queues, sum json.RawMessage
	var plan int
	s.DB.Sys.QueryRow(r.Context(), "SELECT l.keep_days FROM companies c JOIN plans l ON l.id=c.plan_id WHERE c.id=$1", id.Company).Scan(&plan)
	err := s.DB.Sys.QueryRow(r.Context(), `SELECT json_build_object('calls_days',coalesce(k.calls_days,0),'voicemail_days',coalesce(k.voicemail_days,0),'files',(SELECT count(*) FROM recordings r WHERE r.company_id=$1),'bytes',(SELECT coalesce(sum(bytes),0) FROM recordings r WHERE r.company_id=$1),
		'seconds',(SELECT coalesce(sum(seconds),0) FROM recordings r WHERE r.company_id=$1),'kept',(SELECT count(*) FROM recordings r WHERE r.company_id=$1 AND r.keep),'oldest',(SELECT min(created_at) FROM recordings r WHERE r.company_id=$1),
		'going',(SELECT count(*) FROM (SELECT r.created_at,`+keepSQL+` AS days FROM recordings r WHERE r.company_id=$1 AND NOT r.keep) y WHERE y.days>0 AND y.created_at<now()-make_interval(days=>y.days)+interval '7 days')) FROM (SELECT 1) one LEFT JOIN keep_rules k ON k.company_id=$1`, id.Company).Scan(&sum)
	if err != nil {
		return nil, err
	}
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		if months, err = db.List(r.Context(), tx, "SELECT to_char(date_trunc('month',created_at),'YYYY-MM') AS month,count(*) AS files,coalesce(sum(bytes) FILTER (WHERE kind='call'),0) AS calls,coalesce(sum(bytes) FILTER (WHERE kind='voicemail'),0) AS voicemail FROM recordings WHERE created_at>date_trunc('month',now())-interval '11 months' GROUP BY 1 ORDER BY 1"); err != nil {
			return
		}
		queues, err = db.List(r.Context(), tx, "SELECT q.id,q.name,q.keep_days,count(r.id) AS files,coalesce(sum(r.bytes),0) AS bytes FROM queues q LEFT JOIN recordings r ON r.queue_id=q.id AND r.kind='call' GROUP BY q.id ORDER BY 5 DESC,q.name")
		return
	})
	return M{"now": sum, "plan_days": plan, "months": months, "queues": queues}, err
}

func (s *Server) storagePut(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Calls     int             `json:"calls_days"`
		Voicemail int             `json:"voicemail_days"`
		Queues    map[string]*int `json:"queues"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	okDays := func(n int) bool { return n >= 0 && n <= 3650 }
	if !okDays(in.Calls) || !okDays(in.Voicemail) {
		return nil, badField("calls_days", "Use 0 to 3650 days.")
	}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), "INSERT INTO keep_rules(company_id,calls_days,voicemail_days) VALUES($1,$2,$3) ON CONFLICT (company_id) DO UPDATE SET calls_days=$2,voicemail_days=$3", id.Company, in.Calls, in.Voicemail); err != nil {
			return err
		}
		for q, n := range in.Queues {
			if n != nil && !okDays(*n) {
				return badField("queues", "Use 0 to 3650 days.")
			}
			if _, err := tx.Exec(r.Context(), "UPDATE queues SET keep_days=$2 WHERE id=$1", atoi(q), n); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "changed", "keep_rules", nil, in)
	return s.storage(r, id)
}

func (s *Server) recordingKeep(r *http.Request, id *Ident) (any, error) {
	if _, err := s.recordingFile(r, id); err != nil {
		return nil, err
	}
	var in struct{ Keep bool }
	if err := body(r, &in); err != nil {
		return nil, err
	}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		_, err := tx.Exec(r.Context(), "UPDATE recordings SET keep=$2 WHERE id=$1::text::bigint", r.PathValue("id"), in.Keep)
		return err
	})
	if err == nil {
		s.audit(r, id, map[bool]string{true: "kept", false: "no longer kept"}[in.Keep], "recordings", r.PathValue("id"), nil)
	}
	return nil, err
}

package api

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/haroon218/call-b/internal/ai"
	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// Ads: a full ad from one screen, audiences made of customer groups, lead forms, rules that watch the money, and results sent back to Meta.

var (
	leadQuestions = []string{"FULL_NAME", "FIRST_NAME", "LAST_NAME", "PHONE", "EMAIL", "CITY", "STREET_ADDRESS", "POST_CODE", "COMPANY_NAME", "JOB_TITLE", "CUSTOM"}
	countryCode   = regexp.MustCompile(`^[A-Z]{2}$`)
	ruleLock      sync.Mutex
	graphID       = regexp.MustCompile(`^[0-9]{1,30}$`)
)

type leadQuestion struct {
	Type    string   `json:"type"`
	Label   string   `json:"label"`
	Options []string `json:"options"`
}

func httpsField(field, v string) error {
	if u, err := url.Parse(v); err != nil || u.Scheme != "https" || u.Host == "" || len(v) > 2000 {
		return badField(field, "Enter an address that starts with https://.")
	}
	return nil
}

func adsResources() {
	channel := func(h *hook, field, want, say string) error {
		v, ok := h.Vals[field]
		if !ok || v == nil {
			return nil
		}
		var ch string
		h.Tx.QueryRow(h.R.Context(), "SELECT channel FROM meta_accounts WHERE id=$1", v).Scan(&ch)
		if ch != want {
			return badField(field, say)
		}
		return nil
	}
	define(&Resource{Name: "ad_audiences", Module: "meta", Label: "Audiences", One: "audience", Table: "ad_audiences", View: "ads.view", Edit: "ads.edit", Search: []string{"name"}, Order: "t.name", Empty: "Turn a customer group into an audience for your ads.",
		Extra: "t.external_id,t.people,t.size_from,t.size_to,t.state,t.problem,t.sent_at",
		Fields: []Field{f("account_id", "Ad account", "ref").To("meta_accounts").R().O(), f("name", "Name", "text").R().L(), f("kind", "Kind", "enum").E("group", "similar", "other").D("group").O().L(), f("segment_id", "Customer group", "ref").To("segments").O().L(), f("origin_id", "Similar to", "ref").To("ad_audiences").O().L(),
			f("share", "Size in percent of the country", "int").D(1).B(1, 10).O(), f("daily", "Send changes every day", "bool").D(true), f("created_at", "Created", "ts").RO()},
		Before: func(h *hook) error {
			if !h.New {
				return nil
			}
			if err := channel(h, "account_id", "ads", "Choose an ad account."); err != nil {
				return err
			}
			switch h.str("kind") {
			case "group", "":
				if h.Vals["segment_id"] == nil {
					return badField("segment_id", "Choose a customer group.")
				}
			case "similar":
				var ok bool
				h.Tx.QueryRow(h.R.Context(), "SELECT external_id<>'' FROM ad_audiences WHERE id=$1 AND account_id=$2 AND kind<>'similar'", h.Vals["origin_id"], h.Vals["account_id"]).Scan(&ok)
				if !ok {
					return badField("origin_id", "Choose an audience of this ad account that is ready.")
				}
			default:
				return badField("kind", "Choose a customer group or a similar audience.")
			}
			return nil
		},
		Remove: func(h *hook) error {
			var ext string
			var acc int64
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT external_id,account_id FROM ad_audiences WHERE id=$1", h.Row).Scan(&ext, &acc); err != nil || ext == "" {
				return err
			}
			a, err := h.S.account(h.R.Context(), "a.id=$1", acc)
			if err != nil {
				return nil // the account is off, so there is nobody to ask
			}
			var g *graphErr
			if err = h.S.g(h.R.Context(), a.Token, "DELETE", ext, nil, nil, nil); errors.As(err, &g) && g.Code != 100 {
				return metaErr(err)
			}
			return nil
		}})
	define(&Resource{Name: "lead_forms", Module: "meta", Label: "Lead forms", One: "lead form", Table: "lead_forms", View: "ads.view", Edit: "ads.edit", Search: []string{"name"}, Order: "t.name", Empty: "A form that opens inside Facebook and Instagram. The answers become contacts at once.",
		Extra: "t.external_id,(SELECT count(*) FROM ad_leads l WHERE l.account_id=t.account_id AND l.form=t.external_id AND t.external_id<>'') AS leads",
		Fields: []Field{f("account_id", "Facebook page", "ref").To("meta_accounts").R().O().L(), f("name", "Name", "text").R().L(), f("intro_title", "Title", "text"), f("intro", "Introduction", "long"), f("questions", "Questions", "json").D([]any{}), f("privacy_url", "Privacy policy", "text").R(), f("thanks_title", "Title at the end", "text"), f("thanks", "Text at the end", "long"),
			f("website", "Your website", "text").R().H("The button at the end opens it."), f("check_phone", "Meta checks the phone number", "bool").D(false).H("People enter a code from an SMS before they send the form."), f("tags", "Tags for the contact", "tags").D([]string{}), f("owner_id", "Belongs to", "ref").To("users"), f("campaign_id", "Call them in", "ref").To("campaigns"), f("status", "Status", "text").RO().L(), f("created_at", "Created", "ts").RO()},
		Before: func(h *hook) error {
			if err := channel(h, "account_id", "facebook", "Choose a Facebook page."); err != nil {
				return err
			}
			if !h.New {
				var st string
				h.Tx.QueryRow(h.R.Context(), "SELECT status FROM lead_forms WHERE id=$1", h.Row).Scan(&st)
				if st != "DRAFT" { // Meta does not change a form that people may be filling in
					for _, k := range []string{"intro_title", "intro", "questions", "privacy_url", "thanks_title", "thanks", "website", "name", "check_phone"} {
						delete(h.Vals, k)
					}
				}
			}
			for _, k := range []string{"privacy_url", "website"} {
				if v, ok := h.Vals[k].(string); ok {
					if err := httpsField(k, v); err != nil {
						return err
					}
				}
			}
			if v, ok := h.Vals["questions"].(string); ok || h.New {
				var l []leadQuestion
				if json.Unmarshal([]byte(v), &l) != nil || len(l) == 0 || len(l) > 20 {
					return badField("questions", "Add between 1 and 20 questions.")
				}
				reach, seen := false, map[string]bool{}
				for i, q := range l {
					switch {
					case !slices.Contains(leadQuestions, q.Type):
						return badField("questions", fmt.Sprintf("Question %d has no kind.", i+1))
					case q.Type == "CUSTOM" && (strings.TrimSpace(q.Label) == "" || len([]rune(q.Label)) > 200 || len(q.Options) == 1 || len(q.Options) > 50 || slices.Contains(q.Options, "")):
						return badField("questions", fmt.Sprintf("Question %d needs a text, and at least two answers if people choose.", i+1))
					case q.Type != "CUSTOM" && seen[q.Type]:
						return badField("questions", "Ask each standard question once.")
					}
					seen[q.Type] = true
					reach = reach || q.Type == "PHONE" || q.Type == "EMAIL"
				}
				if !reach {
					return badField("questions", "Ask for a phone number or an email address, or you cannot reach the person.")
				}
			}
			return nil
		},
		Remove: func(h *hook) error {
			var st string
			h.Tx.QueryRow(h.R.Context(), "SELECT status FROM lead_forms WHERE id=$1", h.Row).Scan(&st)
			if st == "ACTIVE" {
				return conflict("Close the form first.")
			}
			return nil
		}})
	define(&Resource{Name: "ad_leads", Module: mktMod, Label: "Leads from ads", One: "lead", Table: "ad_leads", View: netSee, Edit: netEdit, NoCreate: true, NoDelete: true, Search: []string{"name", "phone", "email", "campaign"}, Order: "t.filled_at DESC", Empty: "People who fill in a lead form appear here.",
		Extra:  "t.answers,t.network_id,coalesce((SELECT n.kind FROM networks n WHERE n.id=t.network_id),'meta') AS network,(SELECT name FROM lead_forms x WHERE x.account_id=t.account_id AND x.external_id=t.form) AS form_name,(SELECT status FROM contacts k WHERE k.id=t.contact_id) AS stage,(SELECT min(at) FROM (SELECT started_at AS at FROM calls c WHERE c.contact_id=t.contact_id AND c.started_at>=t.filled_at UNION ALL SELECT m.created_at FROM messages m JOIN conversations v ON v.id=m.conversation_id WHERE v.contact_id=t.contact_id AND m.direction='out' AND m.created_at>=t.filled_at) z) AS answered_at",
		Fields: []Field{f("filled_at", "When", "ts").RO().L(), f("name", "Name", "text").RO().L(), f("phone", "Phone", "phone").RO().L(), f("email", "Email", "email").RO(), f("campaign", "Campaign", "text").RO().L(), f("origin", "From", "text").RO().L().X("coalesce((SELECT n.name FROM networks n WHERE n.id=t.network_id),(SELECT a.name FROM meta_accounts a WHERE a.id=t.account_id))"), f("contact_id", "Contact", "ref").To("contacts").RO(), f("form", "Form", "text").RO(), f("problem", "Problem", "text").RO()}})
	define(&Resource{Name: "ad_rules", Module: "meta", Label: "Ad rules", One: "rule", Table: "ad_rules", View: "ads.view", Edit: "ads.edit", Search: []string{"name"}, Order: "t.name", Empty: "Rules look at your campaigns every hour and act when a number gets too high or too low.",
		Extra: "(SELECT json_agg(x) FROM (SELECT r.text,r.ok,r.at,c.name AS campaign FROM ad_rule_runs r JOIN ad_campaigns c ON c.id=r.ad_campaign_id WHERE r.rule_id=t.id ORDER BY r.at DESC LIMIT 10) x) AS runs",
		Fields: []Field{f("name", "Name", "text").R().L(), f("enabled", "On", "bool").D(true).L(), f("ad_campaign_id", "Campaign", "ref").To("ad_campaigns").L(), f("metric", "When", "enum").E("cost", "spend", "results", "ctr").R(), f("op", "is", "enum").E("more", "less").R(), f("value", "Value", "num").R().B(0, 1e10), f("days", "Days", "int").D(3).B(1, 30), f("min_spend", "Only after spending", "num").D(0).B(0, 1e10),
			f("action", "Then", "enum").E("notify", "pause", "raise", "lower").R().L(), f("percent", "Percent", "int").D(20).B(1, 100), f("budget_limit", "Daily budget limit", "num").B(0, 1e10), f("created_at", "Created", "ts").RO()},
		After: func(h *hook) error {
			var bad_ bool
			h.Tx.QueryRow(h.R.Context(), "SELECT action IN ('raise','lower') AND coalesce(budget_limit,0)<=0 FROM ad_rules WHERE id=$1", h.Row).Scan(&bad_)
			if bad_ {
				return badField("budget_limit", "Set a limit for the budget, so that a rule can never go past it.")
			}
			return nil
		}})
	define(&Resource{Name: "ad_results", Module: mktMod, Label: "Results sent to ad networks", One: "result", Table: "ad_results", View: netSee, Edit: netEdit, NoCreate: true, NoDelete: true, Order: "t.at DESC", Empty: "Nothing was sent yet.",
		Fields: []Field{f("at", "When", "ts").RO().L(), f("event", "Result", "text").RO().L().X("CASE t.event WHEN 'sale' THEN 'Sale' WHEN 'lead' THEN 'Good lead' ELSE t.event END"), f("contact_id", "Contact", "ref").To("contacts").RO().L(), f("amount", "Amount", "num").RO().L(), f("currency", "Currency", "text").RO(), f("origin", "Sent to", "text").X("coalesce((SELECT a.name FROM meta_accounts a WHERE a.id=t.account_id),(SELECT n.name FROM networks n WHERE n.id=t.network_id))").L(), f("status", "Status", "enum").E("waiting", "sent", "failed").RO().L(), f("problem", "Problem", "text").RO().L()}})
}

func (s *Server) adsRoutes() {
	h := s.handle
	h("POST /api/ads/accounts/{id}/ads", "ads.edit", s.adBuild)
	h("GET /api/ads/accounts/{id}/search", "ads.edit", s.adSearch)
	h("POST /api/ads/accounts/{id}/estimate", "ads.edit", s.adEstimate)
	h("POST /api/ads/accounts/{id}/audiences", "ads.edit", s.audienceSync)
	h("POST /api/ads/audiences/{id}/send", "ads.edit", s.audienceSend)
	h("POST /api/ads/campaigns/{id}/items/{item}", "ads.edit", s.adItemSet)
	h("POST /api/ads/write", "ads.edit|meta.edit|outreach.edit", s.adWrite)
	h("POST /api/ads/forms/{id}/publish", "ads.edit", s.leadFormPublish)
	h("POST /api/ads/forms/{id}/close", "ads.edit", s.leadFormClose)
	h("POST /api/ads/pages/{id}/forms", "ads.edit", s.leadFormSync)
	h("GET /api/ads/results", "ads.view", s.resultState)
	h("POST /api/ads/results/{id}", "ads.edit", s.resultSwitch)
}

// ── a full ad ──

type adPlace struct {
	Key    string `json:"key"`
	Name   string `json:"name"`
	Radius int    `json:"radius"`
}

type adAudience struct {
	Countries []string  `json:"countries"`
	Cities    []adPlace `json:"cities"`
	From      int       `json:"age_from"`
	To        int       `json:"age_to"`
	Gender    string    `json:"gender"`
	Interests []adPlace `json:"interests"`
	Include   []int64   `json:"include"`
	Exclude   []int64   `json:"exclude"`
	Wider     bool      `json:"wider"` // Meta may look outside when that works better
}

var euCountries = strings.Fields("AT BE BG HR CY CZ DK EE FI FR DE GR HU IE IT LV LT LU MT NL PL PT RO SK SI ES SE IS LI NO")

// targeting turns the audience into what Meta takes. eu says whether the law asks for the name of the advertiser.
func (s *Server) targeting(ctx context.Context, a *metaAccount, in *adAudience) (t M, eu bool, err error) {
	if in.From == 0 {
		in.From = 18
	}
	if in.To == 0 {
		in.To = 65
	}
	if in.From < 18 || in.To > 65 || in.From > in.To {
		return nil, false, badField("age_from", "Choose ages from 18 to 65.")
	}
	geo := M{}
	if len(in.Countries) > 0 {
		for _, c := range in.Countries {
			if !countryCode.MatchString(c) {
				return nil, false, badField("countries", "Enter countries with two capital letters, for example PK.")
			}
			eu = eu || slices.Contains(euCountries, c)
		}
		geo["countries"] = in.Countries
	}
	cities := []M{}
	for _, c := range in.Cities {
		if !graphID.MatchString(c.Key) {
			return nil, false, badField("cities", "Choose the city from the list.")
		}
		m := M{"key": c.Key}
		if c.Radius > 0 { // Meta takes 17 to 80 kilometres around a city
			m["radius"], m["distance_unit"] = min(max(c.Radius, 17), 80), "kilometer"
		}
		cities = append(cities, m)
	}
	if len(cities) > 0 {
		geo["cities"] = cities
	}
	if len(geo) == 0 {
		return nil, false, badField("countries", "Choose at least one country or city.")
	}
	t = M{"geo_locations": geo, "age_min": in.From, "age_max": in.To, "targeting_automation": M{"advantage_audience": 0}}
	if in.Wider { // with this on, Meta takes the ages as a wish and wants wide limits
		t["age_min"], t["age_max"], t["age_range"], t["targeting_automation"] = 18, 65, []int{in.From, in.To}, M{"advantage_audience": 1}
	}
	if in.Gender == "men" {
		t["genders"] = []int{1}
	} else if in.Gender == "women" {
		t["genders"] = []int{2}
	}
	if len(in.Interests) > 0 {
		l := []M{}
		for _, x := range in.Interests {
			if !graphID.MatchString(x.Key) {
				return nil, false, badField("interests", "Choose the interest from the list.")
			}
			l = append(l, M{"id": x.Key, "name": x.Name})
		}
		t["flexible_spec"] = []M{{"interests": l}}
	}
	for k, ids := range map[string][]int64{"custom_audiences": in.Include, "excluded_custom_audiences": in.Exclude} {
		if len(ids) == 0 {
			continue
		}
		rows, err := s.DB.Sys.Query(ctx, "SELECT external_id FROM ad_audiences WHERE id=ANY($1) AND account_id=$2 AND external_id<>''", ids, a.ID)
		if err != nil {
			return nil, false, err
		}
		ext, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return nil, false, err
		}
		if len(ext) != len(ids) {
			return nil, false, badField("include", "One of these audiences is not ready yet.")
		}
		l := []M{}
		for _, e := range ext {
			l = append(l, M{"id": e})
		}
		t[k] = l
	}
	return t, eu, nil
}

type adGoal struct{ objective, optimize, dest, button string }

var adGoals = map[string]adGoal{
	"whatsapp":  {"OUTCOME_ENGAGEMENT", "CONVERSATIONS", "WHATSAPP", "WHATSAPP_MESSAGE"},
	"messenger": {"OUTCOME_ENGAGEMENT", "CONVERSATIONS", "MESSENGER", "MESSAGE_PAGE"},
	"instagram": {"OUTCOME_ENGAGEMENT", "CONVERSATIONS", "INSTAGRAM_DIRECT", "INSTAGRAM_MESSAGE"},
	"leads":     {"OUTCOME_LEADS", "LEAD_GENERATION", "ON_AD", "SIGN_UP"},
	"traffic":   {"OUTCOME_TRAFFIC", "LINK_CLICKS", "WEBSITE", "LEARN_MORE"},
}
var adButtons = []string{"SIGN_UP", "LEARN_MORE", "GET_QUOTE", "SHOP_NOW", "ORDER_NOW", "BOOK_TRAVEL", "CONTACT_US", "SUBSCRIBE", "APPLY_NOW", "GET_OFFER", "DOWNLOAD"}

type adIn struct {
	Name      string     `json:"name"`
	Goal      string     `json:"goal"`
	Page      int64      `json:"page_id"`
	WhatsApp  int64      `json:"whatsapp_id"`
	Instagram int64      `json:"instagram_id"`
	Form      int64      `json:"form_id"`
	Link      string     `json:"link"`
	Budget    float64    `json:"daily_budget"`
	Ends      *time.Time `json:"ends_at"`
	Special   string     `json:"special"`
	Payer     string     `json:"payer"`
	Audience  adAudience `json:"audience"`
	Text      string     `json:"text"`
	Title     string     `json:"title"`
	About     string     `json:"about"`
	Button    string     `json:"button"`
	Hello     string     `json:"hello"`      // the greeting in the chat
	FirstWord string     `json:"first_word"` // what the customer's first message already says
	Files     []int64    `json:"files"`
	Start     bool       `json:"start"`
}

// adBuild makes a campaign, an ad set, the picture or video and the ad. If a step fails, the campaign is deleted at Meta, so nothing half-finished stays.
func (s *Server) adBuild(r *http.Request, id *Ident) (any, error) {
	a, err := s.ownAccount(r, id, "id")
	if err != nil {
		return nil, err
	}
	if a.Channel != "ads" {
		return nil, bad("This is not an ad account.")
	}
	var in adIn
	if err = body(r, &in); err != nil {
		return nil, err
	}
	ctx := r.Context()
	in.Name, in.Text = strings.TrimSpace(in.Name), strings.TrimSpace(in.Text)
	goal, ok := adGoals[in.Goal]
	switch {
	case !ok:
		return nil, badField("goal", "Choose what the ad is for.")
	case in.Name == "" || len(in.Name) > 200:
		return nil, badField("name", "Name is required.")
	case in.Text == "" || len([]rune(in.Text)) > 2000:
		return nil, badField("text", "Write the text of the ad, at most 2,000 characters.")
	case len([]rune(in.Title)) > 255 || len([]rune(in.About)) > 255:
		return nil, badField("title", "At most 255 characters.")
	case in.Budget <= 0 || in.Budget > 1e9:
		return nil, badField("daily_budget", "Enter an amount above 0.")
	case in.Ends != nil && time.Until(*in.Ends) < 24*time.Hour:
		return nil, badField("ends_at", "The ad must run for at least a day.")
	case len(in.Files) == 0 || len(in.Files) > 10:
		return nil, badField("files", "Add 1 to 10 pictures, or one video and a cover picture.")
	case in.Special != "" && !slices.Contains([]string{"FINANCIAL_PRODUCTS_SERVICES", "EMPLOYMENT", "HOUSING", "ISSUES_ELECTIONS_POLITICS"}, in.Special):
		return nil, badField("special", "Choose one from the list.")
	}
	own := func(n int64, channel, field, say string) (*metaAccount, error) {
		x, err := s.account(ctx, "a.id=$1 AND a.company_id=$2 AND a.channel=$3 AND a.enabled", n, id.Company, channel)
		if db.NotFound(err) {
			return nil, badField(field, say)
		}
		return x, err
	}
	page, err := own(in.Page, "facebook", "page_id", "Choose the Facebook page that shows the ad.")
	if err != nil {
		return nil, err
	}
	promoted, value, link := M{"page_id": page.External}, M{}, ""
	switch in.Goal {
	case "whatsapp":
		w, err := own(in.WhatsApp, "whatsapp", "whatsapp_id", "Choose the WhatsApp number that gets the messages.")
		if err != nil {
			return nil, err
		}
		var p struct {
			Phone string `json:"display_phone_number"`
		}
		if err = s.g(ctx, w.Token, "GET", w.External, url.Values{"fields": {"display_phone_number"}}, nil, &p); err != nil {
			return nil, metaErr(err)
		}
		promoted["whatsapp_phone_number"] = digitsOnly.ReplaceAllString(p.Phone, "")
		value["app_destination"], link = "WHATSAPP", "https://api.whatsapp.com/send"
	case "messenger":
		value["app_destination"], link = "MESSENGER", "https://m.me/"+page.External
	case "instagram":
		if in.Instagram == 0 {
			return nil, badField("instagram_id", "Choose the Instagram account that gets the messages.")
		}
		value["app_destination"], link = "INSTAGRAM_DIRECT", "https://www.instagram.com/"
	case "leads":
		var form string
		if err = s.DB.Sys.QueryRow(ctx, "SELECT external_id FROM lead_forms WHERE id=$1 AND account_id=$2 AND status='ACTIVE' AND external_id<>''", in.Form, page.ID).Scan(&form); err != nil {
			return nil, badField("form_id", "Choose a published lead form of this page.")
		}
		value["lead_gen_form_id"], link = form, "https://fb.me/"
	case "traffic":
		if err = httpsField("link", in.Link); err != nil {
			return nil, err
		}
		link, value["link"], promoted = in.Link, in.Link, nil
	}
	button := goal.button
	if in.Goal == "leads" || in.Goal == "traffic" {
		if in.Button != "" {
			if !slices.Contains(adButtons, in.Button) {
				return nil, badField("button", "Choose a button.")
			}
			button = in.Button
		}
	}
	target, eu, err := s.targeting(ctx, a, &in.Audience)
	if err != nil {
		return nil, err
	}
	var pics []*mediaFile
	var film *mediaFile
	for _, n := range in.Files {
		m, err := s.fileOf(ctx, id.Company, n)
		if err != nil {
			return nil, badField("files", "This file is gone. Upload it again.")
		}
		switch {
		case m.Mime == "image/jpeg" || m.Mime == "image/png":
			pics = append(pics, m)
		case m.kind() == "video" && film == nil:
			film = m
		default:
			return nil, badField("files", "Use JPG or PNG pictures, or one MP4 video.")
		}
	}
	if film != nil && len(pics) != 1 {
		return nil, badField("files", "A video needs exactly one cover picture.")
	}
	story := M{"page_id": page.External}
	if in.Instagram != 0 {
		x, err := own(in.Instagram, "instagram", "instagram_id", "Choose an Instagram account.")
		if err != nil {
			return nil, err
		}
		story["instagram_user_id"] = x.External
	}
	var acc struct{ Currency string }
	act := "act_" + a.External
	if err = s.g(ctx, a.Token, "GET", act, url.Values{"fields": {"currency"}}, nil, &acc); err != nil {
		return nil, metaErr(err)
	}

	// Pictures and video first: they cost nothing and stay in the library of the ad account.
	hashes := []string{}
	for _, m := range pics {
		b, err := os.ReadFile(s.mediaPath(m.Token))
		if err != nil {
			return nil, badField("files", "This file is gone. Upload it again.")
		}
		var out struct {
			Images map[string]struct{ Hash string }
		}
		if err = s.g(ctx, a.Token, "POST", act+"/adimages", nil, M{"bytes": base64.StdEncoding.EncodeToString(b)}, &out); err != nil {
			return nil, metaErr(err)
		}
		for _, x := range out.Images {
			hashes = append(hashes, x.Hash)
		}
	}
	if len(hashes) != len(pics) {
		return nil, bad("Meta did not take the picture. Try another one.")
	}
	call := M{"type": button, "value": value}
	hello := ""
	if (in.Goal == "whatsapp" || in.Goal == "messenger") && (in.Hello != "" || in.FirstWord != "") {
		b, _ := json.Marshal(M{"type": "VISUAL_EDITOR", "version": 2, "landing_screen_type": "welcome_message", "media_type": "text",
			"text_format": M{"customer_action_type": "autofill_message", "message": M{"text": cutRunes(first(in.Hello, "Hi! How can we help?"), 300), "autofill_message": M{"content": cutRunes(first(in.FirstWord, "Hello, I saw your ad."), 80)}}}})
		hello = string(b)
	}
	if film != nil {
		var v struct{ ID string }
		if err = s.g(ctx, a.Token, "POST", act+"/advideos", nil, M{"file_url": film.URL, "name": film.Name}, &v); err != nil {
			return nil, metaErr(err)
		}
		d := M{"video_id": v.ID, "image_hash": hashes[0], "message": in.Text, "title": in.Title, "link_description": in.About, "call_to_action": call}
		if in.Goal != "traffic" {
			value["link"] = link
		}
		if hello != "" {
			d["page_welcome_message"] = hello
		}
		story["video_data"] = d
	} else {
		d := M{"link": link, "message": in.Text, "call_to_action": call}
		if len(hashes) == 1 {
			d["image_hash"], d["name"], d["description"] = hashes[0], in.Title, in.About
		} else {
			cards := []M{}
			for _, h := range hashes {
				cards = append(cards, M{"link": link, "image_hash": h, "name": in.Title, "description": in.About, "call_to_action": call})
			}
			d["child_attachments"], d["multi_share_optimized"] = cards, true
		}
		if hello != "" {
			d["page_welcome_message"] = hello
		}
		story["link_data"] = d
	}

	made := ""
	post := func(path string, m M) (string, error) {
		var out struct{ ID string }
		err := s.g(ctx, a.Token, "POST", path, nil, m, &out)
		if err == nil && out.ID == "" {
			err = bad("Meta did not answer with a number for the new ad.")
		}
		return out.ID, err
	}
	fail := func(err error) (any, error) {
		if made != "" {
			s.g(context.WithoutCancel(ctx), a.Token, "DELETE", made, nil, nil, nil)
		}
		return nil, metaErr(err)
	}
	special := []string{}
	camp := M{"name": in.Name, "objective": goal.objective, "status": "PAUSED", "special_ad_categories": special, "daily_budget": int64(math.Round(in.Budget * minor(acc.Currency))), "bid_strategy": "LOWEST_COST_WITHOUT_CAP"}
	if in.Special != "" {
		camp["special_ad_categories"], camp["special_ad_category_country"] = []string{in.Special}, in.Audience.Countries
	}
	if made, err = post(act+"/campaigns", camp); err != nil {
		return fail(err)
	}
	set := M{"name": in.Name, "campaign_id": made, "status": "ACTIVE", "billing_event": "IMPRESSIONS", "optimization_goal": goal.optimize, "destination_type": goal.dest, "targeting": target}
	if promoted != nil {
		set["promoted_object"] = promoted
	}
	if in.Ends != nil {
		set["end_time"] = in.Ends.UTC().Format(time.RFC3339)
	}
	if eu {
		var name string
		s.DB.Sys.QueryRow(ctx, "SELECT name FROM companies WHERE id=$1", id.Company).Scan(&name)
		set["dsa_beneficiary"], set["dsa_payor"] = first(in.Payer, name), first(in.Payer, name)
	}
	setID, err := post(act+"/adsets", set)
	if err != nil {
		return fail(err)
	}
	art, err := post(act+"/adcreatives", M{"name": in.Name, "object_story_spec": story, "degrees_of_freedom_spec": noExtras})
	if err != nil {
		return fail(err)
	}
	if _, err = post(act+"/ads", M{"name": in.Name, "adset_id": setID, "creative": M{"creative_id": art}, "status": "ACTIVE"}); err != nil {
		return fail(err)
	}
	warn := ""
	if in.Start { // the ad set and the ad are ready; only the campaign holds them back
		if err = s.g(ctx, a.Token, "POST", made, nil, M{"status": "ACTIVE"}, nil); err != nil {
			warn = "The ad is ready, but it did not start. " + err.Error()
		}
	}
	s.audit(r, id, "created", "ad_campaigns", in.Name, M{"goal": in.Goal, "daily_budget": in.Budget, "started": in.Start && warn == ""})
	if _, err = s.syncAds(ctx, a); err != nil {
		return nil, metaErr(err)
	}
	var n int64
	s.DB.Sys.QueryRow(ctx, "SELECT id FROM ad_campaigns WHERE account_id=$1 AND external_id=$2", a.ID, made).Scan(&n)
	return M{"id": n, "warning": warn}, nil
}

// adSearch finds cities, countries and interests as Meta knows them.
func (s *Server) adSearch(r *http.Request, id *Ident) (any, error) {
	a, err := s.ownAccount(r, id, "id")
	if err != nil {
		return nil, err
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len([]rune(q)) < 2 {
		return M{"rows": []any{}}, nil
	}
	v := url.Values{"q": {cutRunes(q, 100)}, "limit": {"12"}}
	switch r.URL.Query().Get("kind") {
	case "city":
		v.Set("type", "adgeolocation")
		v.Set("location_types", `["city"]`)
	case "country":
		v.Set("type", "adgeolocation")
		v.Set("location_types", `["country"]`)
	default:
		v.Set("type", "adinterest")
	}
	var out struct{ Data []M }
	if err = s.g(r.Context(), a.Token, "GET", "search", v, nil, &out); err != nil {
		return nil, metaErr(err)
	}
	rows := []M{}
	for _, x := range out.Data {
		t := func(k string) string { v, _ := x[k].(string); return v }
		m := M{"key": first(t("key"), t("id"), t("country_code")), "name": t("name"), "about": strings.Trim(t("region")+", "+t("country_name"), ", ")}
		if n, ok := x["audience_size_upper_bound"].(float64); ok {
			m["people"] = n
		}
		if p, ok := x["path"].([]any); ok && len(p) > 1 {
			m["about"] = fmt.Sprint(p[len(p)-2])
		}
		rows = append(rows, m)
	}
	return M{"rows": rows}, nil
}

func (s *Server) adEstimate(r *http.Request, id *Ident) (any, error) {
	a, err := s.ownAccount(r, id, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Goal     string     `json:"goal"`
		Audience adAudience `json:"audience"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	g, ok := adGoals[in.Goal]
	if !ok {
		return nil, badField("goal", "Choose what the ad is for.")
	}
	t, _, err := s.targeting(r.Context(), a, &in.Audience)
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(t)
	var out struct {
		Data []struct {
			Ready bool  `json:"estimate_ready"`
			From  int64 `json:"estimate_mau_lower_bound"`
			To    int64 `json:"estimate_mau_upper_bound"`
		}
	}
	if err = s.g(r.Context(), a.Token, "GET", "act_"+a.External+"/delivery_estimate", url.Values{"targeting_spec": {string(b)}, "optimization_goal": {g.optimize}}, nil, &out); err != nil {
		return nil, metaErr(err)
	}
	if len(out.Data) == 0 || !out.Data[0].Ready {
		return M{"ready": false}, nil
	}
	return M{"ready": true, "from": out.Data[0].From, "to": out.Data[0].To}, nil
}

// adItemSet starts or pauses one ad set or ad of a campaign.
func (s *Server) adItemSet(r *http.Request, id *Ident) (any, error) {
	n, ext, _, a, err := s.ownAd(r, id)
	if err != nil {
		return nil, err
	}
	var in struct {
		Status string `json:"status"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	item := r.PathValue("item")
	if !graphID.MatchString(item) {
		return nil, notFound()
	}
	if in.Status != "ACTIVE" && in.Status != "PAUSED" {
		return nil, badField("status", "Choose ACTIVE or PAUSED.")
	}
	var x struct {
		Campaign string `json:"campaign_id"`
	}
	if err = s.g(r.Context(), a.Token, "GET", item, url.Values{"fields": {"campaign_id"}}, nil, &x); err != nil {
		return nil, metaErr(err)
	}
	if x.Campaign != ext { // the token may reach more than this company does
		return nil, notFound()
	}
	if err = s.g(r.Context(), a.Token, "POST", item, nil, M{"status": in.Status}, nil); err != nil {
		return nil, metaErr(err)
	}
	s.audit(r, id, "changed", "ad_campaigns", n, M{"item": item, "status": in.Status})
	return nil, nil
}

// adWrite lets the AI write three versions of an ad or a post.
func (s *Server) adWrite(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Kind     string `json:"kind"`
		About    string `json:"about"`
		Tone     string `json:"tone"`
		Language string `json:"language"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.About) == "" || len(in.About) > 4000 {
		return nil, badField("about", "Say in a few words what it is about.")
	}
	if !s.limits.ok("write:"+itoa(id.User), 30, time.Hour) {
		return nil, &Err{429, "slow_down", "Too many requests. Try again in a few minutes.", ""}
	}
	what, long := "ads for Facebook and Instagram", "The text above the picture, at most 300 characters."
	if in.Kind == "post" {
		what, long = "posts for the Facebook page and Instagram account of a company", "The post, at most 600 characters, with at most three hashtags at the end."
	}
	str := func(d string) M { return M{"type": "string", "description": d} }
	res, err := s.aiRun(r.Context(), aiJob{company: id.Company, user: id.User, purpose: "write"}, ai.Request{
		System: "You write " + what + ". Write three versions that differ in their idea, not only in their words. Use only facts from the briefing: no invented prices, numbers, dates, guarantees or reviews. Do not say or suggest things about the reader's health, money, religion, origin or age, because Meta refuses such ads. Plain words, no capitals for emphasis.",
		Turns:  []ai.Turn{{User: true, Parts: text("Briefing:\n" + in.About + "\n\nTone: " + first(cutRunes(in.Tone, 60), "friendly") + "\nLanguage: " + first(cutRunes(in.Language, 60), "the language of the briefing"))}},
		Schema: M{"type": "object", "additionalProperties": false, "required": []string{"versions"}, "properties": M{"versions": M{"type": "array", "items": M{"type": "object", "additionalProperties": false, "required": []string{"title", "text", "about"},
			"properties": M{"title": str("Headline, at most 40 characters."), "text": str(long), "about": str("One line under the headline, at most 30 characters.")}}}}}})
	if err != nil {
		return nil, aiErr(err)
	}
	var out M
	if json.Unmarshal([]byte(res.Text), &out) != nil {
		return nil, aiOff("ai_failed", "The AI gave no usable answer. Try again.")
	}
	return out, nil
}

// ── audiences ──

func hashed(s string) string {
	if s == "" {
		return ""
	}
	return hex.EncodeToString(secure.SHA(s))
}

// audienceSync loads the audiences that exist at Meta, with their size.
func (s *Server) audienceSync(r *http.Request, id *Ident) (any, error) {
	a, err := s.ownAccount(r, id, "id")
	if err != nil {
		return nil, err
	}
	if a.Channel != "ads" {
		return nil, bad("This is not an ad account.")
	}
	n, err := s.syncAudiences(r.Context(), a)
	return M{"audiences": n}, metaErr(err)
}

func (s *Server) syncAudiences(ctx context.Context, a *metaAccount) (n int, err error) {
	err = s.pages(ctx, a.Token, "act_"+a.External+"/customaudiences", url.Values{"limit": {"200"}, "fields": {"id,name,subtype,approximate_count_lower_bound,approximate_count_upper_bound,delivery_status,operation_status"}}, func(raw json.RawMessage) error {
		type state struct {
			Code int    `json:"code"`
			Text string `json:"description"`
		}
		var x struct {
			ID, Name, Subtype string
			From              int64 `json:"approximate_count_lower_bound"`
			To                int64 `json:"approximate_count_upper_bound"`
			Delivery          state `json:"delivery_status"`
			Operation         state `json:"operation_status"`
		}
		if json.Unmarshal(raw, &x) != nil {
			return nil
		}
		st, why := "ready", ""
		if x.Delivery.Code != 200 && x.Delivery.Code != 0 { // Meta: 200 is ready, 300 too small or not usable
			st, why = "small", x.Delivery.Text
		}
		if x.Operation.Code == 300 || x.Operation.Code == 441 {
			st, why = "filling", x.Operation.Text
		}
		if st == "ready" && x.Operation.Code >= 400 { // it can be used, but Meta has something to say, for example 411 few matches or 471 flagged
			why = x.Operation.Text
		}
		kind := "other"
		if x.Subtype == "LOOKALIKE" {
			kind = "similar"
		}
		n++
		_, err := s.DB.Sys.Exec(ctx, `INSERT INTO ad_audiences(company_id,account_id,external_id,name,kind,size_from,size_to,state,problem,daily) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,false)
			ON CONFLICT (account_id,external_id) WHERE external_id<>'' DO UPDATE SET name=excluded.name,size_from=excluded.size_from,size_to=excluded.size_to,state=CASE WHEN ad_audiences.state IN ('waiting','failed') THEN ad_audiences.state ELSE excluded.state END,problem=CASE WHEN ad_audiences.state='failed' THEN ad_audiences.problem ELSE excluded.problem END`,
			a.Company, a.ID, x.ID, x.Name, kind, nonNeg(x.From), nonNeg(x.To), st, why)
		return err
	})
	return
}

// noExtras: what the person sees in the preview is what runs. Since v27.0 Meta otherwise adds products of the catalogue by itself.
var noExtras = M{"creative_features_spec": M{"product_extensions": M{"enroll_status": "OPT_OUT", "action_metadata": M{"type": "MANUAL"}}}}

func nonNeg(n int64) any {
	if n <= 0 {
		return nil
	}
	return n
}

func (s *Server) audienceSend(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	return nil, s.tenant(r, id, func(tx pgx.Tx) error {
		t, err := tx.Exec(r.Context(), "UPDATE ad_audiences SET state='waiting',problem='' WHERE id=$1 AND kind<>'other'", n)
		if err == nil && t.RowsAffected() == 0 {
			err = notFound()
		}
		return err
	})
}

// audienceTick sends new audiences, and once a day the changes of the groups behind them.
func (s *Server) audienceTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "UPDATE ad_audiences SET state='sending' WHERE id = ANY(ARRAY(SELECT id FROM ad_audiences WHERE state IN ('new','waiting') OR (kind='group' AND daily AND state IN ('ready','small','filling') AND sent_at<now()-interval '1 day') ORDER BY id LIMIT 5 FOR UPDATE SKIP LOCKED)) RETURNING id")
	if err != nil {
		return
	}
	ids, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
	for _, id := range ids {
		if err := s.fillAudience(ctx, id); err != nil {
			s.DB.Sys.Exec(context.WithoutCancel(ctx), "UPDATE ad_audiences SET state='failed',problem=$2 WHERE id=$1", id, cutRunes(err.Error(), 300))
		}
	}
}

func (s *Server) fillAudience(ctx context.Context, id int64) error {
	var acc int64
	var ext, name, kind string
	var seg, origin *int64
	var share int
	if err := s.DB.Sys.QueryRow(ctx, "SELECT account_id,external_id,name,kind,segment_id,origin_id,share FROM ad_audiences WHERE id=$1", id).Scan(&acc, &ext, &name, &kind, &seg, &origin, &share); err != nil {
		return err
	}
	a, err := s.account(ctx, "a.id=$1 AND a.enabled", acc)
	if err != nil {
		return errors.New("The ad account is off.")
	}
	var out struct{ ID string }
	if kind == "similar" {
		if ext == "" {
			var from string
			if origin == nil || s.DB.Sys.QueryRow(ctx, "SELECT external_id FROM ad_audiences WHERE id=$1", *origin).Scan(&from) != nil || from == "" {
				return errors.New("The audience it should be similar to is gone.")
			}
			spec, _ := json.Marshal(M{"ratio": float64(share) / 100})
			if err = s.g(ctx, a.Token, "POST", "act_"+a.External+"/customaudiences", nil, M{"name": name, "subtype": "LOOKALIKE", "origin_audience_id": from, "lookalike_spec": string(spec)}, &out); err != nil {
				return err
			}
			ext = out.ID
		}
		_, err = s.DB.Sys.Exec(ctx, "UPDATE ad_audiences SET external_id=$2,state='filling',sent_at=now() WHERE id=$1", id, ext)
		return err
	}
	if seg == nil {
		return errors.New("The customer group is gone.")
	}
	var match string
	var rb []byte
	if err = s.DB.Sys.QueryRow(ctx, "SELECT match,rules FROM segments WHERE id=$1", *seg).Scan(&match, &rb); err != nil {
		return err
	}
	var rules []segRule
	json.Unmarshal(rb, &rules)
	where, args, err := segmentWhere(match, rules, 1)
	if err != nil {
		return err
	}
	// People who want no offers from us are not shown ads because of our list either.
	data := [][]string{}
	if err = s.DB.Tenant(ctx, a.Company, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "SELECT k.phone_norm,lower(trim(k.email)) FROM contacts k WHERE k.marketing_off_at IS NULL AND (k.phone_norm<>'' OR k.email<>'') AND ("+where+") ORDER BY k.id", args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p, e string
			if err = rows.Scan(&p, &e); err != nil {
				return err
			}
			data = append(data, []string{hashed(p), hashed(e)})
		}
		return rows.Err()
	}); err != nil {
		return err
	}
	if len(data) == 0 {
		return errors.New("Nobody is in this group.")
	}
	path := "/usersreplace" // takes out who left the group
	if ext == "" {
		if err = s.g(ctx, a.Token, "POST", "act_"+a.External+"/customaudiences", nil, M{"name": name, "subtype": "CUSTOM", "customer_file_source": "USER_PROVIDED_ONLY"}, &out); err != nil {
			return err
		}
		ext, path = out.ID, "/users"
		if _, err = s.DB.Sys.Exec(ctx, "UPDATE ad_audiences SET external_id=$2 WHERE id=$1", id, ext); err != nil {
			return err
		}
	}
	const size = 5000
	session := time.Now().UnixMilli()
	for i, n := 0, 1; i < len(data); i, n = i+size, n+1 {
		part := data[i:min(i+size, len(data))]
		if err = s.g(ctx, a.Token, "POST", ext+path, nil, M{"session": M{"session_id": session, "batch_seq": n, "last_batch_flag": i+size >= len(data), "estimated_num_total": len(data)}, "payload": M{"schema": []string{"PHONE_SHA256", "EMAIL_SHA256"}, "data": part}}, nil); err != nil {
			return err
		}
	}
	_, err = s.DB.Sys.Exec(ctx, "UPDATE ad_audiences SET state='filling',problem='',people=$2,sent_at=now() WHERE id=$1", id, len(data))
	return err
}

// ── lead forms ──

func (s *Server) ownForm(r *http.Request, id *Ident) (n int64, ext string, a *metaAccount, err error) {
	if n, err = pathID(r, "id"); err != nil {
		return
	}
	var acc int64
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), "SELECT external_id,account_id FROM lead_forms WHERE id=$1", n).Scan(&ext, &acc)
	}); err == nil {
		a, err = s.account(r.Context(), "a.id=$1", acc)
	}
	return
}

func (s *Server) leadFormPublish(r *http.Request, id *Ident) (any, error) {
	n, ext, a, err := s.ownForm(r, id)
	if err != nil {
		return nil, err
	}
	if ext != "" {
		return nil, conflict("This form is at Meta already.")
	}
	var name, it, intro, privacy, tt, thanks, site string
	var qb []byte
	var sms bool
	if err = s.DB.Sys.QueryRow(r.Context(), "SELECT name,intro_title,intro,privacy_url,thanks_title,thanks,website,questions,check_phone FROM lead_forms WHERE id=$1", n).Scan(&name, &it, &intro, &privacy, &tt, &thanks, &site, &qb, &sms); err != nil {
		return nil, err
	}
	var l []leadQuestion
	json.Unmarshal(qb, &l)
	qs := []M{}
	for i, q := range l {
		m := M{"type": q.Type, "key": strings.ToLower(q.Type)}
		if q.Type == "CUSTOM" {
			m["label"], m["key"] = q.Label, fmt.Sprintf("q%d", i+1)
			if len(q.Options) > 0 {
				o := []M{}
				for j, x := range q.Options {
					o = append(o, M{"key": fmt.Sprintf("a%d", j+1), "value": x})
				}
				m["options"] = o
			}
		}
		qs = append(qs, m)
	}
	m := M{"name": name, "questions": qs, "privacy_policy": M{"url": privacy, "link_text": "Privacy policy"}, "follow_up_action_url": site,
		"thank_you_page": M{"title": first(tt, "Thank you"), "body": first(thanks, "We will contact you soon."), "button_type": "VIEW_WEBSITE", "button_text": "Visit our website", "website_url": site}}
	if sms && slices.ContainsFunc(l, func(q leadQuestion) bool { return q.Type == "PHONE" }) {
		m["phone_otp_verification_type"] = "OTP_REQUIRED"
	}
	if intro != "" || it != "" {
		c := M{"title": first(it, name), "style": "PARAGRAPH_STYLE"}
		if intro != "" {
			c["content"] = []string{intro}
		}
		m["context_card"] = c
	}
	var out struct{ ID string }
	if err = s.g(r.Context(), a.Token, "POST", a.External+"/leadgen_forms", nil, m, &out); err != nil {
		return nil, metaErr(err)
	}
	_, err = s.DB.Sys.Exec(r.Context(), "UPDATE lead_forms SET external_id=$2,status='ACTIVE' WHERE id=$1", n, out.ID)
	s.audit(r, id, "published", "lead_forms", n, nil)
	return nil, err
}

func (s *Server) leadFormClose(r *http.Request, id *Ident) (any, error) {
	n, ext, a, err := s.ownForm(r, id)
	if err != nil {
		return nil, err
	}
	if ext != "" {
		if err = s.g(r.Context(), a.Token, "POST", ext, nil, M{"status": "ARCHIVED"}, nil); err != nil {
			return nil, metaErr(err)
		}
	}
	_, err = s.DB.Sys.Exec(r.Context(), "UPDATE lead_forms SET status='ARCHIVED' WHERE id=$1", n)
	s.audit(r, id, "closed", "lead_forms", n, nil)
	return nil, err
}

// leadFormSync loads the forms of a page, and leads that did not reach us, for example because the connection was made later.
func (s *Server) leadFormSync(r *http.Request, id *Ident) (any, error) {
	a, err := s.ownAccount(r, id, "id")
	if err != nil {
		return nil, err
	}
	if a.Channel != "facebook" {
		return nil, bad("Only Facebook pages have lead forms.")
	}
	ctx := r.Context()
	forms := []string{}
	if err = s.pages(ctx, a.Token, a.External+"/leadgen_forms", url.Values{"limit": {"100"}, "fields": {"id,name,status,questions,privacy_policy_url"}}, func(raw json.RawMessage) error {
		var x struct {
			ID, Name, Status string
			Privacy          string `json:"privacy_policy_url"`
			Questions        []struct {
				Type, Label string
				Options     []struct{ Value string }
			}
		}
		if json.Unmarshal(raw, &x) != nil || x.ID == "" {
			return nil
		}
		l := []leadQuestion{}
		for _, q := range x.Questions {
			o := []string{}
			for _, v := range q.Options {
				o = append(o, v.Value)
			}
			l = append(l, leadQuestion{q.Type, q.Label, o})
		}
		b, _ := json.Marshal(l)
		forms = append(forms, x.ID)
		_, err := s.DB.Sys.Exec(ctx, "INSERT INTO lead_forms(company_id,account_id,external_id,name,status,questions,privacy_url) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (account_id,external_id) WHERE external_id<>'' DO UPDATE SET status=excluded.status,name=excluded.name", a.Company, a.ID, x.ID, x.Name, x.Status, b, x.Privacy)
		return err
	}); err != nil {
		return nil, metaErr(err)
	}
	got := 0
	for _, f := range forms {
		if err = s.pages(ctx, a.Token, f+"/leads", url.Values{"limit": {"100"}, "fields": {leadFields}}, func(raw json.RawMessage) error {
			var v leadAdData
			if json.Unmarshal(raw, &v) != nil || v.ID == "" {
				return nil
			}
			fresh, err := s.keepLead(ctx, a, v)
			if fresh {
				got++
			}
			return err
		}); err != nil {
			return nil, metaErr(err)
		}
	}
	return M{"forms": len(forms), "leads": got}, nil
}

const leadFields = "id,field_data,campaign_name,form_id,ad_id,created_time"

type leadAdData struct {
	ID     string
	Fields []struct {
		Name   string
		Values []string
	} `json:"field_data"`
	Campaign string `json:"campaign_name"`
	Form     string `json:"form_id"`
	Ad       string `json:"ad_id"`
	Created  string `json:"created_time"`
	Click    string `json:"-"`
}

// leadFrom is where a lead comes from: an account of Meta, or another network.
type leadFrom struct {
	Company          int64
	Account, Network *int64
	Tags             []string
	Owner, Campaign  *int64
}

func (s *Server) leadAd(ctx context.Context, a *metaAccount, lead string) error {
	var v leadAdData
	if err := s.g(ctx, a.Token, "GET", lead, url.Values{"fields": {leadFields}}, nil, &v); err != nil {
		return err
	}
	v.ID = lead
	_, err := s.keepLead(ctx, a, v)
	return err
}

func (s *Server) keepLead(ctx context.Context, a *metaAccount, v leadAdData) (bool, error) {
	return s.storeLead(ctx, leadFrom{Company: a.Company, Account: &a.ID, Campaign: a.LeadCampaign}, v)
}

// storeLead makes a contact out of a lead, once.
func (s *Server) storeLead(ctx context.Context, a leadFrom, v leadAdData) (bool, error) {
	at := time.Now()
	for _, l := range []string{"2006-01-02T15:04:05-0700", time.RFC3339} {
		if t, err := time.Parse(l, v.Created); err == nil {
			at = t
		}
	}
	var row int64
	if err := s.DB.Sys.QueryRow(ctx, "INSERT INTO ad_leads(company_id,account_id,external_id,form,ad,campaign,filled_at,network_id,click) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT DO NOTHING RETURNING id", a.Company, a.Account, v.ID, v.Form, v.Ad, v.Campaign, at, a.Network, v.Click).Scan(&row); err != nil {
		if db.NotFound(err) {
			return false, nil // the networks tell us more than once
		}
		return false, err
	}
	in := leadIn{Tags: append([]string{"lead-ad"}, a.Tags...), Custom: map[string]any{}, Campaign: a.Campaign, Owner: a.Owner}
	var tags []string
	var owner, camp *int64
	var qb []byte
	if a.Account != nil && s.DB.Sys.QueryRow(ctx, "SELECT tags,owner_id,campaign_id,questions FROM lead_forms WHERE account_id=$1 AND external_id=$2 AND external_id<>''", a.Account, v.Form).Scan(&tags, &owner, &camp, &qb) == nil {
		in.Tags, in.Owner = append(in.Tags, tags...), owner
		if camp != nil {
			in.Campaign = camp
		}
	}
	var qs []leadQuestion
	json.Unmarshal(qb, &qs)
	fn, ln := "", ""
	for _, f := range v.Fields {
		if len(f.Values) == 0 {
			continue
		}
		x, k := strings.Join(f.Values, ", "), strings.ToLower(f.Name)
		switch k {
		case "full_name", "name":
			in.Name = x
		case "first_name":
			fn = x
		case "last_name":
			ln = x
		case "phone_number", "phone":
			in.Phone = x
		case "email":
			in.Email = x
		case "city":
			in.City = x
		case "street_address":
			in.Address = x
		case "company_name":
			in.Organization = x
		default:
			if n, err := strconv.Atoi(strings.TrimPrefix(k, "q")); err == nil && n > 0 && n <= len(qs) && qs[n-1].Label != "" {
				f.Name = qs[n-1].Label // our own forms number the questions
			}
			in.Custom[f.Name] = x
		}
	}
	answers, _ := json.Marshal(in.Custom)
	in.Name = first(in.Name, strings.TrimSpace(fn+" "+ln))
	if v.Campaign != "" {
		in.Custom["ad_campaign"] = v.Campaign
	}
	id, _, err := s.lead(ctx, a.Company, "leadads", in)
	why := ""
	var e *Err
	if errors.As(err, &e) {
		slog.Warn("lead skipped", "lead", v.ID, "why", e.Message)
		why, err = e.Message, nil
	}
	if err != nil { // the network tries again, so the next try must not find this row
		s.DB.Sys.Exec(context.WithoutCancel(ctx), "DELETE FROM ad_leads WHERE id=$1", row)
		return false, err
	}
	if _, err = s.DB.Sys.Exec(ctx, "UPDATE ad_leads SET contact_id=$2,name=$3,phone=$4,email=$5,answers=$6,problem=$7 WHERE id=$1", row, null(id), in.Name, in.Phone, in.Email, answers, why); err != nil {
		return false, err
	}
	if id != 0 {
		s.Emit(a.Company, "lead.received", M{"contact_id": id, "name": in.Name, "phone": in.Phone, "email": in.Email, "campaign": v.Campaign, "form_id": v.Form, "answers": in.Custom})
		s.Hub.ToPerm(a.Company, "contacts.view", "notice", M{"text": "New lead: " + in.Name, "contact_id": id})
		s.Hub.ToPerm(a.Company, "ads.view", "lead", M{"id": row})
		s.Hub.ToPerm(a.Company, "outreach.view", "lead", M{"id": row})
	}
	return true, nil
}

// ── rules ──

// ruleTick looks at every campaign that runs. It acts at most once a day on the same campaign.
func (s *Server) ruleTick(ctx context.Context) {
	ruleLock.Lock() // the hourly look and someone who presses Sync must not both act
	defer ruleLock.Unlock()
	type hit struct {
		Rule, Camp, Company, Account               int64
		Name, Campaign, Ext, Currency, Metric, Act string
		Days, Percent                              int
		Value                                      float64
		Budget, Limit                              *float64
	}
	rows, err := s.DB.Sys.Query(ctx, `SELECT r.id,c.id,c.company_id,c.account_id,r.name,c.name,c.external_id,c.currency,r.metric,r.action,r.days,r.percent,x.v::float8,c.daily_budget::float8,r.budget_limit::float8
		FROM ad_rules r JOIN ad_campaigns c ON c.company_id=r.company_id AND (r.ad_campaign_id IS NULL OR r.ad_campaign_id=c.id) AND c.status='ACTIVE' AND c.synced_at>now()-interval '6 hours'
		JOIN LATERAL (SELECT coalesce(sum(spend),0) AS spend,coalesce(sum(leads+messages+purchases),0) AS n,coalesce(sum(clicks),0) AS clicks,coalesce(sum(impressions),0) AS seen FROM ad_insights i WHERE i.ad_campaign_id=c.id AND i.day>current_date-r.days) y ON true
		JOIN LATERAL (SELECT CASE r.metric WHEN 'spend' THEN y.spend WHEN 'results' THEN y.n WHEN 'ctr' THEN CASE WHEN y.seen>0 THEN y.clicks*100.0/y.seen END ELSE CASE WHEN y.n>0 THEN y.spend/y.n ELSE y.spend END END AS v) x ON true
		WHERE r.enabled AND y.spend>=r.min_spend AND CASE r.op WHEN 'more' THEN x.v>r.value ELSE x.v<r.value END
			AND NOT EXISTS (SELECT 1 FROM ad_rule_runs z WHERE z.rule_id=r.id AND z.ad_campaign_id=c.id AND z.at>now()-interval '1 day') ORDER BY r.id,c.id LIMIT 500`)
	if err != nil {
		slog.Error("ad rules", "err", err)
		return
	}
	hits, err := pgx.CollectRows(rows, pgx.RowToStructByPos[hit])
	if err != nil {
		slog.Error("ad rules", "err", err)
		return
	}
	for _, h := range hits {
		num := func(v float64) string { return strings.TrimSuffix(strconv.FormatFloat(v, 'f', 2, 64), ".00") }
		what := map[string]string{"cost": "One result costs " + num(h.Value) + " " + h.Currency, "spend": "It spent " + num(h.Value) + " " + h.Currency, "results": "It brought " + num(h.Value) + " results", "ctr": num(h.Value) + "% of the views became a click"}[h.Metric] + fmt.Sprintf(" in %d days.", h.Days)
		if h.Days == 1 {
			what = strings.TrimSuffix(what, "in 1 days.") + "today."
		}
		var m M
		var budget *float64
		switch h.Act {
		case "pause":
			m, what = M{"status": "PAUSED"}, what+" The campaign was paused."
		case "raise", "lower":
			if h.Budget == nil || h.Limit == nil {
				what += " The campaign has no daily budget of its own, so nothing was changed."
				break
			}
			b := *h.Budget * (1 + float64(h.Percent)/100)
			if h.Act == "raise" {
				b = math.Min(b, *h.Limit)
			} else {
				b = math.Max(*h.Budget*(1-float64(h.Percent)/100), *h.Limit)
			}
			b = math.Round(b*100) / 100
			if h.Act == "raise" && b <= *h.Budget || h.Act == "lower" && b >= *h.Budget {
				continue // at the limit already
			}
			m, budget = M{"daily_budget": int64(math.Round(b * minor(h.Currency)))}, &b
			what += " The daily budget went from " + num(*h.Budget) + " to " + num(b) + " " + h.Currency + "."
		}
		ok := true
		if m != nil {
			a, err := s.account(ctx, "a.id=$1 AND a.enabled", h.Account)
			if err != nil {
				continue
			}
			if err = s.g(ctx, a.Token, "POST", h.Ext, nil, m, nil); err != nil {
				ok, what = false, "It did not work: "+err.Error()
			} else {
				s.DB.Sys.Exec(ctx, "UPDATE ad_campaigns SET status=CASE WHEN $2 THEN 'PAUSED' ELSE status END,effective_status=CASE WHEN $2 THEN 'PAUSED' ELSE effective_status END,daily_budget=coalesce($3,daily_budget) WHERE id=$1", h.Camp, h.Act == "pause", budget)
			}
		}
		s.DB.Sys.Exec(ctx, "INSERT INTO ad_rule_runs(company_id,rule_id,ad_campaign_id,text,ok) VALUES($1,$2,$3,$4,$5)", h.Company, h.Rule, h.Camp, what, ok)
		s.Hub.ToPerm(h.Company, "ads.edit", "notice", M{"text": h.Campaign + ": " + what})
		s.Emit(h.Company, "ads.rule", M{"rule": h.Name, "campaign": h.Campaign, "campaign_id": h.Camp, "text": what, "ok": ok})
	}
}

// ── results sent back to Meta ──

func (s *Server) resultState(r *http.Request, id *Ident) (any, error) {
	out := M{}
	return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
		out["rows"], err = db.List(r.Context(), tx, `SELECT a.id,a.name,a.channel,a.dataset_id,a.results_since,count(x.id) AS total,count(x.id) FILTER (WHERE x.status='sent') AS sent,count(x.id) FILTER (WHERE x.status='failed') AS failed,coalesce(sum(x.amount) FILTER (WHERE x.status='sent'),0) AS amount,max(x.currency) AS currency
			FROM meta_accounts a LEFT JOIN ad_results x ON x.account_id=a.id AND x.at>now()-interval '30 days' WHERE a.channel IN ('whatsapp','facebook') GROUP BY a.id ORDER BY a.channel DESC,a.name`)
		return
	})
}

// resultSwitch turns the feedback on. Meta keeps the events in a dataset that belongs to the WhatsApp account or the page.
func (s *Server) resultSwitch(r *http.Request, id *Ident) (any, error) {
	a, err := s.ownAccount(r, id, "id")
	if err != nil {
		return nil, err
	}
	if a.Channel != "whatsapp" && a.Channel != "facebook" {
		return nil, bad("Only WhatsApp numbers and Facebook pages can send results.")
	}
	var in struct {
		On bool `json:"on"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if !in.On {
		_, err = s.DB.Sys.Exec(r.Context(), "UPDATE meta_accounts SET results_since=NULL WHERE id=$1", a.ID)
		s.audit(r, id, "changed", "meta_accounts", a.ID, M{"results": false})
		return nil, err
	}
	of := a.External
	if a.Channel == "whatsapp" {
		of = a.WABA
	}
	var out struct{ ID string }
	if err = s.g(r.Context(), a.Token, "POST", of+"/dataset", nil, M{}, &out); err != nil {
		return nil, metaErr(err)
	}
	if !graphID.MatchString(out.ID) {
		return nil, bad("Meta did not answer with a dataset.")
	}
	_, err = s.DB.Sys.Exec(r.Context(), "UPDATE meta_accounts SET dataset_id=$2,results_since=coalesce(results_since,now()) WHERE id=$1", a.ID, out.ID)
	s.audit(r, id, "changed", "meta_accounts", a.ID, M{"results": true})
	return M{"dataset_id": out.ID}, err
}

// resultTick collects what became of people who came from an ad, and tells Meta. Only people from an ad are reported, each result once.
func (s *Server) resultTick(ctx context.Context) {
	for _, q := range []string{
		// a chat that began with an ad: the person became a good lead
		`INSERT INTO ad_results(company_id,account_id,contact_id,key,event,who,at) SELECT v.company_id,v.account_id,v.contact_id,'lead:'||v.id,'LeadSubmitted',` + resultWho + `,now() FROM conversations v JOIN meta_accounts a ON a.id=v.account_id JOIN contacts k ON k.id=v.contact_id
			WHERE a.enabled AND a.results_since IS NOT NULL AND v.ad_at>=a.results_since-interval '7 days' AND v.kind='dm' AND k.status IN ('qualified','customer') AND ` + resultKnown + ` ON CONFLICT DO NOTHING`,
		// and bought something
		`INSERT INTO ad_results(company_id,account_id,contact_id,key,event,who,amount,currency,at) SELECT v.company_id,v.account_id,v.contact_id,'sale:'||v.id||':'||extract(epoch FROM y.at)::bigint||':'||y.amount,'Purchase',` + resultWho + `,y.amount,y.currency,y.at FROM conversations v JOIN meta_accounts a ON a.id=v.account_id JOIN ` + salesSQL + ` y ON y.company_id=v.company_id AND y.contact_id=v.contact_id AND y.at>=v.ad_at AND y.at<v.ad_at+interval '28 days'
			WHERE a.enabled AND a.results_since IS NOT NULL AND y.at>=a.results_since AND y.at>now()-interval '6 days' AND y.amount>0 AND y.currency<>'' AND v.kind='dm' AND ` + resultKnown + ` ON CONFLICT DO NOTHING`,
		// a lead form: each step in our sales process
		`INSERT INTO ad_results(company_id,account_id,contact_id,key,event,who,at) SELECT l.company_id,l.account_id,l.contact_id,'crm:'||l.id||':'||k.status,k.status,json_build_object('lead_id',l.external_id),greatest(l.filled_at,now()-interval '1 minute') FROM ad_leads l JOIN meta_accounts a ON a.id=l.account_id JOIN contacts k ON k.id=l.contact_id
			WHERE a.enabled AND a.results_since IS NOT NULL AND l.filled_at>=a.results_since-interval '7 days' AND l.external_id ~ '^[0-9]+$' ON CONFLICT DO NOTHING`,
	} {
		if _, err := s.DB.Sys.Exec(ctx, q); err != nil {
			slog.Error("ad results", "err", err)
			return
		}
	}
	type item struct {
		ID, Account   int64
		Event         string
		Who           []byte
		Amount        *float64
		Currency, Key string
		At            time.Time
	}
	rows, err := s.DB.Sys.Query(ctx, "SELECT id,account_id,event,who,amount::float8,currency,key,at FROM ad_results WHERE status='waiting' AND account_id IS NOT NULL AND next_at<=now() ORDER BY account_id,id LIMIT 200")
	if err != nil {
		return
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[item])
	if err != nil {
		slog.Error("ad results", "err", err)
		return
	}
	for len(l) > 0 {
		n := slices.IndexFunc(l, func(x item) bool { return x.Account != l[0].Account })
		if n < 0 {
			n = len(l)
		}
		part := l[:n]
		l = l[n:]
		ids, data := []int64{}, []M{}
		for _, x := range part {
			who := M{}
			json.Unmarshal(x.Who, &who)
			e := M{"event_name": x.Event, "event_time": x.At.Unix(), "event_id": "sy-" + itoa(x.ID)}
			if ch, ok := who["channel"]; ok {
				delete(who, "channel")
				e["action_source"], e["messaging_channel"] = "business_messaging", ch
			} else {
				e["action_source"], e["custom_data"] = "system_generated", M{"event_source": "crm", "lead_event_source": "Switchyard"}
			}
			e["user_data"] = who
			if x.Amount != nil {
				e["custom_data"] = M{"currency": x.Currency, "value": *x.Amount}
			}
			ids, data = append(ids, x.ID), append(data, e)
		}
		var set string
		a, err := s.account(ctx, "a.id=$1 AND a.enabled", part[0].Account)
		if err == nil {
			err = s.DB.Sys.QueryRow(ctx, "SELECT dataset_id FROM meta_accounts WHERE id=$1 AND dataset_id<>''", a.ID).Scan(&set)
		}
		if err == nil {
			err = s.g(ctx, a.Token, "POST", set+"/events", nil, M{"data": data}, nil)
		}
		if err != nil {
			s.DB.Sys.Exec(ctx, "UPDATE ad_results SET tries=tries+1,problem=$2,status=CASE WHEN tries>=5 THEN 'failed' ELSE 'waiting' END,next_at=now()+make_interval(mins=>5*(tries+1)*(tries+1)) WHERE id=ANY($1)", ids, cutRunes(err.Error(), 300))
			continue
		}
		s.DB.Sys.Exec(ctx, "UPDATE ad_results SET status='sent',sent_at=now(),problem='' WHERE id=ANY($1)", ids)
	}
}

const (
	resultWho   = "CASE a.channel WHEN 'whatsapp' THEN json_build_object('channel','whatsapp','whatsapp_business_account_id',a.waba_id,'ctwa_clid',v.context->'ad'->>'ctwa_clid') ELSE json_build_object('channel','messenger','page_id',a.external_id,'page_scoped_user_id',v.peer_id) END"
	resultKnown = "(a.channel='facebook' OR coalesce(v.context->'ad'->>'ctwa_clid','')<>'')"
)

// ── report ──

// adsReport puts what Meta charged next to what those people bought.
func adsReport(sp span, one, list query, grid func(cols, table, at, where string) string) {
	const day = "i.day>=($1::timestamptz AT TIME ZONE $3)::date AND i.day<=(($2::timestamptz-interval '1 second') AT TIME ZONE $3)::date"
	// A chat knows the number of the ad, a lead form too. The ad belongs to a campaign.
	came := `came AS (SELECT DISTINCT ON (contact_id,camp) contact_id,camp,at FROM (SELECT v.contact_id,t.ad_campaign_id AS camp,v.ad_at AS at FROM conversations v JOIN ad_items t ON t.external_id=v.context->'ad'->>'source_id' WHERE v.ad_at IS NOT NULL
			UNION ALL SELECT l.contact_id,t.ad_campaign_id,l.filled_at FROM ad_leads l JOIN ad_items t ON t.external_id=l.ad WHERE l.ad<>'') z WHERE contact_id IS NOT NULL AND at<$2 ORDER BY contact_id,camp,at DESC),
		sold AS (SELECT c.camp,count(*) AS orders,coalesce(sum(y.amount) FILTER (WHERE y.currency IN ($4,'')),0)::float8 AS amount FROM ` + salesSQL + ` y JOIN LATERAL (SELECT camp FROM came WHERE came.contact_id=y.contact_id AND came.at<=y.at AND came.at>y.at-interval '28 days' ORDER BY came.at DESC LIMIT 1) c ON true WHERE y.at>=$1 AND y.at<$2 GROUP BY 1),
		cost AS (SELECT i.ad_campaign_id AS camp,sum(i.spend)::float8 AS spend,sum(i.impressions) AS seen,sum(i.clicks) AS clicks,sum(i.leads+i.messages) AS results FROM ad_insights i WHERE ` + day + ` GROUP BY 1),
		met AS (SELECT camp,count(*) AS people,count(*) FILTER (WHERE k.status IN ('qualified','customer')) AS good FROM came JOIN contacts k ON k.id=came.contact_id WHERE came.at>=$1 GROUP BY 1),
		rows AS (SELECT c.name,c.currency,coalesce(cost.spend,0) AS spend,coalesce(seen,0) AS seen,coalesce(clicks,0) AS clicks,coalesce(results,0) AS results,coalesce(people,0) AS people,coalesce(good,0) AS good,coalesce(orders,0) AS orders,coalesce(amount,0) AS amount FROM ad_campaigns c LEFT JOIN cost ON cost.camp=c.id LEFT JOIN sold ON sold.camp=c.id LEFT JOIN met ON met.camp=c.id WHERE cost.camp IS NOT NULL OR sold.camp IS NOT NULL OR met.camp IS NOT NULL)`
	one("totals", "WITH "+came+" SELECT coalesce(sum(spend),0) AS spend,coalesce(sum(seen),0) AS seen,coalesce(sum(clicks),0) AS clicks,coalesce(sum(results),0) AS results,coalesce(sum(people),0) AS people,coalesce(sum(good),0) AS good,coalesce(sum(orders),0) AS orders,coalesce(sum(amount),0) AS amount,coalesce(max(currency),$4) AS currency,count(DISTINCT currency)>1 AS mixed,$4::text AS own FROM rows", sp.from, sp.to, sp.tz, sp.cur)
	list("rows", "WITH "+came+" SELECT * FROM rows ORDER BY spend DESC LIMIT 200", sp.from, sp.to, sp.tz, sp.cur)
	list("series", "SELECT to_char(d,'YYYY-MM-DD') AS t,coalesce(sum(i.spend),0)::float8 AS spend,coalesce(sum(i.leads+i.messages),0) AS results FROM generate_series(($1::timestamptz AT TIME ZONE $3)::date,(($2::timestamptz-interval '1 second') AT TIME ZONE $3)::date,interval '1 day') d LEFT JOIN ad_insights i ON i.day=d::date GROUP BY d ORDER BY d", sp.from, sp.to, sp.tz)
	list("speed", `SELECT CASE WHEN m IS NULL THEN 'Not yet' WHEN m<=5 THEN 'In 5 minutes' WHEN m<=60 THEN 'In an hour' WHEN m<=1440 THEN 'In a day' ELSE 'Later' END AS name,count(*) AS n FROM (SELECT extract(epoch FROM (SELECT min(at) FROM (SELECT started_at AS at FROM calls c WHERE c.contact_id=l.contact_id AND c.started_at>=l.filled_at UNION ALL SELECT m.created_at FROM messages m JOIN conversations v ON v.id=m.conversation_id WHERE v.contact_id=l.contact_id AND m.direction='out' AND m.created_at>=l.filled_at) z)-l.filled_at)/60 AS m FROM ad_leads l WHERE l.filled_at>=$1 AND l.filled_at<$2) q GROUP BY 1 ORDER BY min(coalesce(m,1e12))`, sp.from, sp.to)
}

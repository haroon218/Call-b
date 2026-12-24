package api

import (
	"encoding/json"
	"regexp"
	"strings"
)

func metaResources() {
	define(&Resource{Name: "meta_accounts", Label: "Meta accounts", One: "account", Table: "meta_accounts", View: "inbox.view", Edit: "meta.edit", Order: "t.channel,t.name", Empty: "Connect a WhatsApp number, Facebook page, Instagram account or ad account.",
		Extra: "t.public_id, t.last_event_at, CASE WHEN current_setting('app.show_verify',true)='1' THEN t.verify_token END AS verify_token",
		Fields: []Field{f("channel", "Channel", "enum").E("whatsapp", "facebook", "instagram", "ads").R().O().L(), f("name", "Name", "text").R().L(),
			f("external_id", "Account ID", "text").R().L().H("WhatsApp: phone number ID. Facebook: page ID. Instagram: professional account ID. Ads: ad account ID without act_."), f("waba_id", "WhatsApp Business account ID", "text").When("channel=whatsapp"),
			f("token", "Access token", "secret").H("A system user token does not expire. Page and Instagram accounts need a page token."), f("app_secret", "App secret", "secret").H("From your Meta app settings. Used to check that messages really come from Meta."),
			f("lead_campaign_id", "Call new leads in", "ref").To("campaigns").When("channel=facebook").H("Leads from forms join this dialer campaign at once."), f("enabled", "Enabled", "bool").D(true).L()},
		Before: func(h *hook) error {
			if v, ok := h.Vals["external_id"].(string); ok {
				v = strings.TrimPrefix(v, "act_")
				if !regexp.MustCompile(`^[0-9]{3,30}$`).MatchString(v) {
					return badField("external_id", "The ID has digits only.")
				}
				h.Vals["external_id"] = v
			}
			if v := h.str("waba_id"); v != "" && !regexp.MustCompile(`^[0-9]{3,30}$`).MatchString(v) {
				return badField("waba_id", "The ID has digits only.")
			}
			if h.New && h.str("channel") == "whatsapp" && h.str("waba_id") == "" {
				return badField("waba_id", "Templates need the WhatsApp Business account ID.")
			}
			return nil
		}})
	define(&Resource{Name: "wa_templates", Label: "WhatsApp templates", One: "template", Table: "wa_templates", View: "inbox.view", Edit: "meta.edit", Search: []string{"name", "body"}, Order: "t.name", Empty: "Write a template, or sync the ones you already have in Meta.",
		Extra: "t.external_id",
		Fields: []Field{f("account_id", "WhatsApp account", "ref").To("meta_accounts").R().O().L(), f("name", "Name", "text").R().O().L().H("Small letters, digits and _ only."), f("language", "Language", "text").D("en_US").O().L(), f("category", "Category", "enum").E("UTILITY", "MARKETING", "AUTHENTICATION").D("UTILITY").L(),
			f("header", "Header", "text"), f("body", "Message", "long").R().H("Use {{1}}, {{2}} for values that change."), f("footer", "Footer", "text"), f("buttons", "Buttons", "json").D([]any{}), f("examples", "Example values", "tags").D([]string{}).H("One for each {{number}}. Meta needs them for review."), f("status", "Status", "text").RO().L(), f("reject_reason", "Reason", "text").RO()},
		Before: func(h *hook) error {
			if v, ok := h.Vals["name"].(string); ok && !regexp.MustCompile(`^[a-z0-9_]{1,512}$`).MatchString(v) {
				return badField("name", "Use small letters, digits and _ only.")
			}
			if b, ok := h.Vals["body"].(string); ok {
				if len([]rune(b)) > 1024 {
					return badField("body", "Meta allows at most 1024 characters.")
				}
				n := TemplateVars(b)
				var ex []string
				json.Unmarshal([]byte(h.str("examples")), &ex)
				if n < 0 {
					return badField("body", "Number the values in order: {{1}}, {{2}}, {{3}}.")
				}
				if len(ex) != n {
					return badField("examples", "Add one example for each {{number}} in the message.")
				}
			}
			if !h.New {
				var st string
				h.Tx.QueryRow(h.R.Context(), "SELECT status FROM wa_templates WHERE id=$1", h.Row).Scan(&st)
				if st == "PENDING" {
					return conflict("Meta is reviewing this template. You can change it after the review.")
				}
			}
			return nil
		}})
	define(&Resource{Name: "wa_broadcasts", Label: "Broadcasts", One: "broadcast", Table: "wa_broadcasts", View: "meta.edit", Edit: "meta.edit", Search: []string{"name"}, Empty: "Send an approved template to many contacts at once.",
		Extra:  `(SELECT json_build_object('total',count(*),'pending',count(*) FILTER (WHERE status='pending'),'sent',count(*) FILTER (WHERE status<>'pending' AND status<>'failed'),'delivered',count(*) FILTER (WHERE status IN ('delivered','read','replied')),'read',count(*) FILTER (WHERE status IN ('read','replied')),'replied',count(*) FILTER (WHERE status='replied'),'failed',count(*) FILTER (WHERE status='failed')) FROM wa_recipients x WHERE x.broadcast_id=t.id) AS stats`,
		Fields: []Field{f("name", "Name", "text").R().L(), f("account_id", "WhatsApp account", "ref").To("meta_accounts").R().O().L(), f("template_id", "Template", "ref").To("wa_templates").R().O().L(), f("variables", "Values", "json").D([]any{}).H("One for each {{number}}. You can use {{name}}, {{phone}}, {{city}} or {{organization}}."), f("send_at", "Send at", "ts"), f("status", "Status", "enum").E("draft", "scheduled", "sending", "paused", "finished").RO().L(), f("created_at", "Created", "ts").RO().L()}})
	define(&Resource{Name: "wa_recipients", Label: "Recipients", One: "recipient", Table: "wa_recipients", View: "meta.edit", Edit: "meta.edit", NoCreate: true, Search: []string{"name", "phone"}, Order: "t.id", Empty: "Add recipients from your contacts.",
		Fields: []Field{f("broadcast_id", "Broadcast", "ref").To("wa_broadcasts").RO(), f("name", "Name", "text").RO().L(), f("phone", "Phone", "phone").RO().L(), f("status", "Status", "enum").E("pending", "sent", "delivered", "read", "replied", "failed").RO().L(), f("error", "Problem", "text").RO().L()}})
	define(&Resource{Name: "ad_campaigns", Label: "Ad campaigns", One: "ad campaign", Table: "ad_campaigns", View: "ads.view", Edit: "ads.edit", NoCreate: true, NoDelete: true, Search: []string{"name"}, Order: "t.effective_status, t.name", Empty: "Connect an ad account and sync it.",
		Extra:  `t.external_id,(SELECT json_build_object('spend',coalesce(sum(spend),0),'impressions',coalesce(sum(impressions),0),'reach',coalesce(sum(reach),0),'clicks',coalesce(sum(clicks),0),'leads',coalesce(sum(leads),0),'messages',coalesce(sum(messages),0)) FROM ad_insights i WHERE i.ad_campaign_id=t.id AND day>current_date-30) AS last30`,
		Fields: []Field{f("name", "Name", "text").RO().L(), f("account_id", "Ad account", "ref").To("meta_accounts").RO(), f("objective", "Goal", "text").RO().L(), f("status", "Status", "text").RO().L(), f("effective_status", "Delivery", "text").RO().L(), f("daily_budget", "Daily budget", "num").RO().L(), f("lifetime_budget", "Lifetime budget", "num").RO(), f("currency", "Currency", "text").RO(), f("synced_at", "Synced", "ts").RO()}})
}

var tplVar = regexp.MustCompile(`\{\{\s*([^{}]*?)\s*\}\}`)

// TemplateVars counts {{1}}..{{n}} in a WhatsApp template, or returns -1 when they are not numbered in order.
func TemplateVars(s string) int {
	seen := map[string]bool{}
	for _, m := range tplVar.FindAllStringSubmatch(s, -1) {
		seen[m[1]] = true
	}
	for i := 1; i <= len(seen); i++ {
		if !seen[itoa(int64(i))] {
			return -1
		}
	}
	return len(seen)
}

package api

import (
	"net/http"
	"slices"
	"strings"
)

// Getting started: what a new company still has to do, in the order in which one thing needs the other.
// Each step belongs to a page of the sidebar, so a company sees only the steps of its modules, and a person those of their pages.

type startStep struct {
	Key  string // also when several steps lead to the same page
	Menu string
	Part string
	Name string
	Why  string
	Must bool   // nothing works without it
	Done string // a condition on $1, the company; empty: somebody ticks it
}

func some(table, more string) string {
	if more != "" {
		more = " AND " + more
	}
	return "EXISTS (SELECT 1 FROM " + table + " x WHERE x.company_id=$1" + more + ")"
}

var startSteps = []startStep{
	{"company", "settings", "Your company", "Check name, time zone, country and currency", "Opening hours, phone numbers and prices follow them.", true, ""},
	{"people", "people", "Your company", "Add your colleagues", "Each person gets an own sign-in and a role that says what they see.", true, "(SELECT count(*)>1 FROM users x WHERE x.company_id=$1 AND x.status='active' AND x.client_id IS NULL)"},
	{"mail", "mail", "Your company", "Connect your mail server", "Quotes, invoices, tickets and campaigns then come from your own address.", true, some("mail_accounts", "x.user_id IS NULL AND x.enabled")},
	{"signin", "signin-rules", "Your company", "Ask for a second step at sign-in", "A stolen password is then not enough.", false, some("signin_rules", "x.two_step<>'off'")},
	{"brand", "your-brand", "Your company", "Add your logo and colour", "Customers see them on quotes, invoices and support pages.", false, some("brands", "")},

	{"line", "trunks", "Phone lines", "Connect a phone line", "A trunk from your carrier, or one that the platform gives you.", true, "(" + some("trunks", "x.enabled") + " OR " + some("trunk_companies", "") + " OR EXISTS (SELECT 1 FROM trunks x WHERE x.company_id IS NULL AND x.everyone AND x.enabled))"},
	{"fax-line", "fax-lines", "Fax", "Add a fax line", "It says from which number you send, and who gets the faxes that arrive.", true, some("fax_lines", "")},
	{"fax-number", "numbers", "Fax", "Choose the number for faxes", "A number only for faxes, or one that people call too.", true, some("numbers", "(x.dest_type='fax' OR x.fax_line_id IS NOT NULL)")},
	{"number", "numbers", "Phone lines", "Add your phone numbers and say where they ring", "A number can lead to a queue, a call flow, a person or an AI agent.", true, some("numbers", "x.dest_type<>''")},
	{"extension", "extensions", "Phone lines", "Give your agents an extension", "With it, people call in the browser or on a desk phone.", true, some("extensions", "x.enabled")},
	{"route", "routes", "Phone lines", "Add an outbound route", "It decides which line a call out takes.", true, some("outbound_routes", "")},

	{"hours", "hours", "Call centre", "Set your opening hours", "Outside of them callers hear a message, leave a voicemail or go somewhere else.", false, some("schedules", "")},
	{"queue", "queues", "Call centre", "Make a queue and put agents into it", "Callers wait there until somebody is free.", true, some("queues", "EXISTS (SELECT 1 FROM queue_members m WHERE m.queue_id=x.id)")},
	{"flow", "flows", "Call centre", "Publish a call flow", "The welcome, the menu and what happens after each key. There are ready examples.", false, some("flows", "x.published IS NOT NULL")},
	{"webcall", "web-lines", "Call centre", "Put a call button on your website", "Visitors talk to your team through the browser. It needs no phone number and costs no minutes.", false, some("web_lines", "x.seen_at IS NOT NULL")},
	{"outcomes", "outcomes", "Call centre", "Check the call outcomes", "Agents choose one after each call, and the reports count them.", false, ""},
	{"call", "calls", "Call centre", "Make a test call", "Call your own number from a mobile and look at it in the call history.", true, some("calls", "x.connected_at IS NOT NULL")},

	{"leads", "dial-lists", "Auto dialer", "Bring in a list of people to call", "From a spreadsheet, with their time zone and own fields.", true, some("dial_lists", "")},
	{"dial-rules", "dial-rules", "Auto dialer", "Set the calling rules", "At which hours and how often a person may be called. Ask what the law in your country says.", true, some("dial_rules", "")},
	{"campaign", "campaigns", "Auto dialer", "Start a campaign", "Begin with one line for each agent, then go faster.", true, some("campaigns", "x.status<>'draft'")},

	{"client", "clients", "Orders", "Add a customer whose orders you confirm", "Only if you confirm orders for other shops.", false, some("clients", "")},
	{"store", "stores", "Orders", "Connect a shop", "New orders arrive by themselves. Any other system can send them with the API.", true, "(" + some("stores", "x.enabled") + " OR " + some("orders", "") + ")"},
	{"script", "scripts", "Orders", "Write what the call says", "The greeting and what the keys 1, 2 and 3 do, in the language of your customers.", true, some("robocall_templates", "")},
	{"pay", "pay-methods", "Orders", "Add a way to pay", "Customers then pay orders, quotes and invoices online.", false, some("pay_methods", "x.enabled")},
	{"courier", "couriers", "Orders", "Connect a courier", "Customers and agents see where a parcel is.", false, some("couriers", "x.enabled")},

	{"contacts", "contacts", "Sales", "Bring in your contacts", "From a spreadsheet or another CRM. Every call, message and order then finds its person.", true, some("contacts", "")},
	{"stages", "stages", "Sales", "Check the stages of your pipeline", "They should be the steps that a sale really takes at your company.", false, ""},
	{"products", "products", "Sales", "Add products or services", "Quotes, deals and invoices use them.", false, some("products", "")},
	{"quotes", "quote-settings", "Sales", "Fill in name, address and tax number for quotes and invoices", "They stand on the paper that customers get.", true, some("quote_setup", "x.seller_name<>''")},
	{"booking", "booking", "Sales", "Let customers book a time", "A page with the free hours of your team.", false, some("booking_pages", "")},

	{"box", "ticket-boxes", "Support", "Connect your support address", "Each email becomes a ticket, and nobody answers twice.", true, some("ticket_boxes", "x.enabled")},
	{"team", "ticket-teams", "Support", "Make a support team", "New tickets are then shared out by themselves.", false, some("ticket_teams", "")},
	{"times", "ticket-targets", "Support", "Say how fast customers get an answer", "Tickets that are nearly late come to the top.", false, some("ticket_targets", "")},
	{"help", "help-articles", "Support", "Write your first help article", "Customers help themselves, and the AI answers from it.", false, some("help_articles", "x.state='live'")},

	{"channel", "accounts", "Messages", "Connect WhatsApp, Instagram or Facebook", "All messages come into one inbox.", true, some("meta_accounts", "x.channel IN ('whatsapp','instagram','facebook','messenger')")},
	{"webchat", "web-chats", "Messages", "Put the chat on your website", "One line of code. Visitors write, your team answers in the inbox.", false, some("web_chats", "x.seen_at IS NOT NULL")},
	{"telegram", "telegram-bots", "Messages", "Connect your Telegram bot", "Make one with BotFather in two minutes, and paste its token.", false, some("chat_apps", "x.kind='telegram' AND x.state='on'")},
	{"line", "line-accounts", "Messages", "Connect your LINE account", "Paste the token and the secret of your channel, and LINE messages land in the Inbox.", false, some("chat_apps", "x.kind='line' AND x.state='on'")},
	{"viber", "viber-bots", "Messages", "Connect your Viber bot", "Paste its token from the Viber Admin Panel.", false, some("chat_apps", "x.kind='viber' AND x.state='on'")},
	{"template", "templates", "Messages", "Get a WhatsApp template approved", "Without one you may only answer, not write first.", false, some("wa_templates", "x.status='APPROVED'")},
	{"saved", "saved", "Messages", "Save the answers you give most", "Two clicks instead of typing.", false, some("saved_replies", "")},

	{"know", "ai-knowledge", "AI", "Give the AI something to read", "Your website, price lists or your own words. It answers only from that.", true, some("kb_sources", "x.enabled")},
	{"agent", "ai-agents", "AI", "Make an AI agent and switch it on", "Say what it does, what it never says and when a person takes over.", true, some("ai_agents", "x.enabled")},
	{"try", "ai-try", "AI", "Test it before customers do", "Ask the ten questions that you hear every day.", true, ""},

	{"domain", "mail-domains", "Marketing", "Prove that the sending domain is yours", "Without it, many campaign emails land in spam.", true, some("mail_domains", "x.state='ok'")},
	{"website", "websites", "Marketing", "Put the script on your website", "You then see which campaign brings visitors, leads and orders.", false, some("sites", "x.last_event_at IS NOT NULL")},
	{"group", "segments", "Marketing", "Make your first customer group", "For example everybody who bought in the last 90 days.", false, some("segments", "")},
	{"send", "email-campaigns", "Marketing", "Send your first campaign", "Send it to yourself first.", false, some("outreach", "x.status NOT IN ('draft')")},
	{"adnet", "networks", "Marketing", "Connect your ad accounts", "Costs and results of all networks stand side by side.", false, "(" + some("net_channels", "x.enabled") + " OR " + some("ad_campaigns", "") + ")"},

	{"reports", "report-mails", "Look back", "Get a report by email every Monday", "So nobody has to remember to look.", false, some("report_mails", "x.active")},
	{"rules", "alert-rules", "Look back", "Decide what you want to be told at once", "For example too many people waiting, or a line that is down.", false, some("alert_rules", "")},
}

func (s *Server) startRoutes() {
	h := s.handle
	h("GET /api/start", "settings.edit", s.startPage)
	h("POST /api/start/tick", "settings.edit", func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			Key  string `json:"key"`
			Done bool   `json:"done"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(startSteps, func(x startStep) bool { return x.Key == in.Key }) {
			return nil, notFound()
		}
		q := "UPDATE companies SET start_done=array_remove(start_done,$2) WHERE id=$1"
		if in.Done {
			q = "UPDATE companies SET start_done=array_append(array_remove(start_done,$2),$2) WHERE id=$1"
		}
		if _, err := s.DB.Sys.Exec(r.Context(), q, id.Company, in.Key); err != nil {
			return nil, err
		}
		return s.startPage(r, id)
	})
	h("PUT /api/start", "settings.edit", func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			Show bool `json:"show"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		_, err := s.DB.Sys.Exec(r.Context(), "UPDATE companies SET start_off=CASE WHEN $2 THEN NULL ELSE now() END WHERE id=$1", id.Company, in.Show)
		return M{"ok": true}, err
	})
}

func (s *Server) startPage(r *http.Request, id *Ident) (any, error) {
	ctx, menu := r.Context(), map[string]MenuItem{}
	for _, m := range s.ownMenu(ctx, id) {
		if id.Can(m.Perm) {
			menu[m.Key] = m
		}
	}
	steps, conds := []startStep{}, []string{}
	for _, x := range startSteps {
		if _, ok := menu[x.Menu]; ok {
			steps = append(steps, x)
			conds = append(conds, first(x.Done, "false"))
		}
	}
	var done []bool
	var ticked []string
	var off bool
	if err := s.DB.Sys.QueryRow(ctx, "SELECT ARRAY["+strings.Join(append(conds, "true"), ",")+"]::bool[],start_done,start_off IS NOT NULL FROM companies WHERE id=$1", id.Company).Scan(&done, &ticked, &off); err != nil {
		return nil, err
	}
	out := []M{}
	for i, x := range steps {
		m := menu[x.Menu]
		if m.Group == "Settings" && x.Part == "Call centre" { // a company without phones has it there
			x.Part = "Your company"
		}
		out = append(out, M{"key": x.Key, "menu": x.Menu, "page": m.Label, "path": m.Path, "icon": m.Icon, "part": x.Part, "name": x.Name, "why": x.Why, "must": x.Must, "seen": done[i], "done": done[i] || slices.Contains(ticked, x.Key)})
	}
	return M{"steps": out, "off": off}, nil
}

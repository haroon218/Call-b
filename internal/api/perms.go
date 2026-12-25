package api

// The catalog is the single list of modules, permissions and sidebar items.
// The super admin switches modules on per company; company admins hand out permissions per role.

type Perm struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	On    string `json:"on"` // the modules that need it, separated by |
}
type Module struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Hint  string `json:"hint"`
	Perms []Perm `json:"perms"`
}
type MenuItem struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Icon   string `json:"icon"`
	Path   string `json:"path"`
	Group  string `json:"group"`
	Module string `json:"module"` // one is enough, separated by |
	Perm   string `json:"perm"`
}

const Core = "core"

// speechMod: calls are written down by the AI, for companies that keep a call history.
const speechMod = "ai+reports"

var Catalog = []Module{
	{Core, "Company", "Users, roles and settings. Always on.", []Perm{
		{Key: "users.view", Label: "See users"}, {Key: "users.edit", Label: "Add and change users"}, {Key: "roles.edit", Label: "Change roles and the sidebar"},
		{Key: "settings.edit", Label: "Change company settings"}, {Key: "audit.view", Label: "See the audit log"}, {Key: "api.edit", Label: "Manage API keys and webhooks"}, {Key: "billing.view", Label: "See the balance and call charges"}, {Key: "invoices.view", Label: "See the plan and the invoices"}, {Key: "invoices.edit", Label: "Choose the plan, pay invoices and add balance"}, {Key: "plan.edit", Label: "Plan shifts and decide about leave"}}},
	{"crm", "CRM", "Contacts, deals, tasks and tickets.", []Perm{
		{Key: "contacts.view", Label: "See contacts"}, {Key: "contacts.edit", Label: "Add and change contacts"}, {Key: "contacts.export", Label: "Export contacts"},
		{Key: "deals.view", Label: "See deals"}, {Key: "deals.edit", Label: "Add and move deals"}, {Key: "tickets.view", Label: "See tickets"}, {Key: "tickets.edit", Label: "Work on tickets"}}},
	{"calls", "Call centre", "Softphone, queues and live floor.", []Perm{
		{Key: "agent.use", Label: "Take and make calls"}, {Key: "floor.view", Label: "See the live floor"}, {Key: "floor.monitor", Label: "Listen, whisper and barge"}, {Key: "floor.control", Label: "Move calls and change agent state"},
		{Key: "queues.view", Label: "See queues"}, {Key: "queues.edit", Label: "Change queues"}, {Key: "callbacks.view", Label: "See and plan callbacks, see missed calls"}, {Key: "callcentre.edit", Label: "Change ring groups, blocked callers and the phone book"}}},
	{"telephony", "Phone system", "Numbers, extensions, trunks and routes.", []Perm{
		{Key: "telephony.view", Label: "See the phone system"}, {Key: "telephony.edit", Label: "Change the phone system"}}},
	{"flows", "Call flows", "Visual builder for inbound calls.", []Perm{{Key: "flows.view", Label: "See call flows"}, {Key: "flows.edit", Label: "Build and publish call flows"}}},
	{"dialer", "Auto dialer", "Outbound campaigns.", []Perm{{Key: "campaigns.view", Label: "See campaigns"}, {Key: "campaigns.edit", Label: "Run campaigns"}}},
	{"robocall", "Order confirmation", "Calls customers to confirm online orders.", []Perm{{Key: "orders.view", Label: "See orders"}, {Key: "orders.edit", Label: "Change orders, stores and scripts"}, {Key: "clients.edit", Label: "Add customers, their connections and balance"}}},
	{"meta", "Meta channels", "WhatsApp, Messenger, Instagram and ads.", []Perm{
		{Key: "inbox.view", Label: "See the inbox"}, {Key: "inbox.reply", Label: "Reply to messages"}, {Key: "meta.edit", Label: "Manage accounts, templates and broadcasts"}, {Key: "ads.view", Label: "See ad campaigns"}, {Key: "ads.edit", Label: "Change ad campaigns"},
		{Key: "payments.view", Label: "See payments and ask for one"}, {Key: "payments.check", Label: "Confirm money that arrived"}, {Key: "payments.edit", Label: "Change how customers pay"},
		{Key: "parcels.view", Label: "See parcels and add them"}, {Key: "parcels.edit", Label: "Change couriers and parcel messages"}}},
	{"ai", "AI assistant", "Answers customers from your knowledge base: in Meta channels, on the phone and through the API.", []Perm{{Key: "ai.use", Label: "Use AI help in the inbox"}, {Key: "ai.edit", Label: "Set up AI agents and the knowledge base"}, {Key: "aicalls.view", Label: "See and read the calls of the AI"}}},
	{"reports", "Call history and quality", "Call history, recordings and quality scores.", []Perm{
		{Key: "reports.view", Label: "See reports"}, {Key: "reports.build", Label: "Build reports and dashboards"}, {Key: "reports.mail", Label: "Send reports by email"}, {Key: "calls.view", Label: "See all calls"}, {Key: "recordings.listen", Label: "Play recordings"}, {Key: "recordings.delete", Label: "Delete recordings"}}},
}

// shared lists what several modules need. Agents, their phones and the queues belong to the call centre and to the dialer alike,
// numbers also to call flows, and every module has its own reports.
var shared = map[string]string{
	"agent.use": "calls|dialer", "floor.view": "calls|dialer", "floor.monitor": "calls|dialer", "floor.control": "calls|dialer", "queues.view": "calls|dialer", "queues.edit": "calls|dialer", "callbacks.view": "calls|dialer",
	"aicalls.view": phoneMod, "inbox.view": "meta|" + phoneMod, "inbox.reply": "meta|" + phoneMod, "meta.edit": "meta|" + phoneMod, // an AI on the phone sells with the same services and shops
	"payments.view": "meta|crm|robocall", "payments.check": "meta|crm|robocall", "payments.edit": "meta|crm|robocall",
	"parcels.view": "meta|crm|robocall", "parcels.edit": "meta|crm|robocall",
	"telephony.view": "telephony|calls|dialer|flows", "telephony.edit": "telephony|calls|dialer|flows",
	"calls.view": "reports|calls|dialer|robocall", "recordings.listen": "reports|calls|dialer|robocall", "recordings.delete": "reports|calls|dialer|robocall",
	"reports.build": "reports|crm|calls|telephony|flows|dialer|robocall|meta|ai", "reports.mail": "reports|crm|calls|telephony|flows|dialer|robocall|meta|ai",
	"reports.view": "reports|crm|calls|telephony|flows|dialer|robocall|meta|ai",
}

// Menu is the sidebar: one entry for every page, grouped by module. Each module ends with its own reports.
var Menu = []MenuItem{
	{"home", "Overview", "home", "/home", "Work", Core, ""},
	{"desk", "Agent desk", "headset", "/desk", "Work", "calls|dialer", "agent.use"},
	{"tasks", "Tasks", "check", "/tasks", "Work", "crm", "contacts.view"},
	{"calendar", "Calendar", "calendar", "/calendar", "Work", "crm", "contacts.view"},
	{"my-plan", "My schedule", "clock", "/my-schedule", "Work", Core, ""},
	{"boards", "Leaderboards", "star", "/leaderboards", "Work", Core, ""},
	{"alerts", "Alerts", "bell", "/alerts", "Work", "calls|dialer|meta", "floor.view|meta.edit"},

	{"floor", "Live floor", "activity", "/floor", "Call centre", "calls|dialer", "floor.view"},
	{"switchboard", "Switchboard", "swap", "/switchboard", "Call centre", "calls", "floor.view"},
	{"control", "Queue control", "queue", "/queue-control", "Call centre", "calls", "floor.view"},
	{"queue_agents", "Queue agents", "users", "/queue-agents", "Call centre", "calls|dialer", "queues.view"},
	{"queues", "Queues", "gear", "/queues", "Call centre", "calls|dialer", "queues.view"},
	{"ring_groups", "Ring groups", "phone", "/ring-groups", "Call centre", "calls", "queues.view"},
	{"rooms", "Conference rooms", "users", "/conference-rooms", "Call centre", "calls", "queues.view"},
	{"callbacks", "Callbacks", "callback", "/callbacks", "Call centre", "calls|dialer", "callbacks.view"},
	{"missed", "Missed calls", "missed", "/missed", "Call centre", "calls", "callbacks.view"},
	{"voicemail", "Voicemail", "voicemail", "/voicemail", "Call centre", "calls", "agent.use"},
	{"my-greeting", "My greeting", "mic", "/my-greeting", "Call centre", "calls|dialer", "agent.use"},
	{"shared-desks", "Shared desks", "users", "/shared-desks", "Call centre", "calls|dialer", "agent.use|floor.view"},
	{"calls", "Call history", "history", "/calls", "Call centre", "reports|calls|dialer|robocall", "calls.view"},
	{"phonebook", "Phone book", "book", "/phone-book", "Call centre", "calls", "agent.use"},
	{"blocked", "Blocked callers", "ban", "/blocked", "Call centre", "calls", "queues.view"},
	{"outcomes", "Call outcomes", "flag", "/outcomes", "Call centre", "calls|dialer", "settings.edit"},
	{"call_search", "Search in calls", "search", "/call-search", "Call centre", speechMod, "calls.view"},
	{"call_words", "Words in calls", "tag", "/call-words", "Call centre", speechMod, "calls.view"},
	{"call_text", "Written calls", "edit", "/written-calls", "Call centre", speechMod, "settings.edit"},
	{"my_scores", "My scores", "star", "/my-scores", "Call centre", "reports", "agent.use"},
	{"reviews", "Quality scores", "star", "/quality", "Call centre", "reports", "reports.view"},
	{"scorecards", "Scorecards", "list", "/scorecards", "Call centre", "reports", "reports.view"},
	{"r-speech", "Conversation report", "chart", "/reports/speech", "Call centre", speechMod, "reports.view"},
	{"r-calls", "Call report", "chart", "/reports/calls", "Call centre", "calls", "reports.view"},
	{"r-queues", "Queue report", "chart", "/reports/queues", "Call centre", "calls", "reports.view"},
	{"r-agents", "Agent report", "chart", "/reports/agents", "Call centre", "calls", "reports.view"},

	{"campaigns", "Campaigns", "broadcast", "/campaigns", "Auto dialer", "dialer", "campaigns.view"},
	{"dial-lists", "Lead lists", "list", "/lead-lists", "Auto dialer", "dialer", "campaigns.view"},
	{"leads-people", "People to call", "users", "/people-to-call", "Auto dialer", "dialer", "campaigns.view"},
	{"dial-rules", "Calling rules", "clock", "/calling-rules", "Auto dialer", "dialer", "campaigns.view"},
	{"dnc", "Do not call", "ban", "/do-not-call", "Auto dialer", "dialer", "campaigns.view"},
	{"r-dialer", "Dialer report", "chart", "/reports/dialer", "Auto dialer", "dialer", "reports.view"},
	{"r-lists", "Lead list report", "chart", "/reports/lists", "Auto dialer", "dialer", "reports.view"},
	{"r-callers", "Caller ID report", "chart", "/reports/callers", "Auto dialer", "dialer", "reports.view"},

	{"orders", "Orders", "bag", "/orders", "Order confirmation", "robocall", "orders.view"},
	{"buyers", "Buyers", "users", "/buyers", "Order confirmation", "robocall", "orders.view"},
	{"clients", "Customers", "building", "/customers", "Order confirmation", "robocall", "clients.edit"},
	{"scripts", "Call scripts", "speaker", "/call-scripts", "Order confirmation", "robocall", "orders.edit"},
	{"order-paths", "Order paths", "route", "/order-paths", "Order confirmation", "robocall", "orders.view"},
	{"risk-signs", "Risk signs", "alert", "/risk-signs", "Order confirmation", "robocall", "orders.view"},
	{"order-offers", "Offers", "tag", "/order-offers", "Order confirmation", "robocall", "orders.view"},
	{"order-codes", "One-time codes", "key", "/order-codes", "Order confirmation", "robocall", "orders.view"},
	{"stores", "Online shops", "store", "/shops", "Order confirmation", "robocall", "orders.edit"},
	{"order-settings", "Order settings", "gear", "/order-settings", "Order confirmation", "robocall", "orders.edit"},
	{"r-orders", "Order report", "chart", "/reports/orders", "Order confirmation", "robocall", "reports.view"},
	{"r-risk", "Returns report", "chart", "/reports/risk", "Order confirmation", "robocall", "reports.view"},
	{"r-offers", "Offer report", "chart", "/reports/offers", "Order confirmation", "robocall", "reports.view"},
	{"r-clients", "Customer report", "chart", "/reports/customers", "Order confirmation", "robocall", "reports.view"},

	{"contacts", "Contacts", "users", "/contacts", "Sales", "crm", "contacts.view"},
	{"orgs", "Companies", "building", "/companies", "Sales", "crm", "contacts.view"},
	{"deals", "Deals", "columns", "/deals", "Sales", "crm", "deals.view"},
	{"quotes", "Quotes", "file", "/quotes", "Sales", "crm", "deals.view"},
	{"products", "Products", "tag", "/products", "Sales", "crm", "deals.view"},
	{"booking", "Booking pages", "globe", "/booking-pages", "Sales", "crm", "settings.edit"},
	{"targets", "Targets", "target", "/targets", "Sales", "crm", "users.view"},
	{"lead-rules", "Lead rules", "branch", "/lead-rules", "Sales", "crm", "settings.edit"},
	{"email-texts", "Email texts", "mail", "/email-texts", "Sales", "crm", "contacts.edit"},
	{"stages", "Pipelines", "list", "/pipelines", "Sales", "crm", "settings.edit"},
	{"lost-reasons", "Lost reasons", "flag", "/lost-reasons", "Sales", "crm", "settings.edit"},
	{"own-fields", "Own fields", "form", "/own-fields", "Sales", "crm", "settings.edit"},
	{"r-sales", "Sales report", "chart", "/reports/sales", "Sales", "crm", "reports.view"},
	{"r-leads", "Lead report", "chart", "/reports/leads", "Sales", "crm", "reports.view"},
	{"r-meetings", "Meeting report", "chart", "/reports/meetings", "Sales", "crm", "reports.view"},

	{"tickets", "Tickets", "ticket", "/tickets", "Support", "crm", "tickets.view"},
	{"ticket-teams", "Teams", "users", "/ticket-teams", "Support", "crm", "settings.edit"},
	{"ticket-kinds", "Categories", "list", "/ticket-categories", "Support", "crm", "settings.edit"},
	{"ticket-targets", "Answer times", "clock", "/answer-times", "Support", "crm", "settings.edit"},
	{"ticket-rules", "Ticket rules", "branch", "/ticket-rules", "Support", "crm", "settings.edit"},
	{"ticket-boxes", "Support mailboxes", "mail", "/support-mailboxes", "Support", "crm", "settings.edit"},
	{"ticket-page", "Support page", "globe", "/support-page", "Support", "crm", "settings.edit"},
	{"ticket-setup", "Ticket settings", "gear", "/ticket-settings", "Support", "crm", "settings.edit"},
	{"r-tickets", "Ticket report", "chart", "/reports/tickets", "Support", "crm", "reports.view"},

	{"inbox", "Inbox", "inbox", "/inbox", "Messages", "meta", "inbox.view"},
	{"rules", "Automatic answers", "bolt", "/automatic-answers", "Messages", "meta", "meta.edit"},
	{"chat-setup", "Chat setup", "gear", "/chat-setup", "Messages", "meta", "meta.edit"},
	{"saved", "Saved replies", "book", "/saved-replies", "Messages", "meta", "inbox.reply"},
	{"labels", "Labels", "tag", "/labels", "Messages", "meta", "meta.edit"},
	{"accounts", "Connected accounts", "plug", "/accounts", "Messages", "meta", "meta.edit"},
	{"r-messages", "Message report", "chart", "/reports/messages", "Messages", "meta", "reports.view"},

	{"ai-setup", "Start here", "bolt", "/ai/setup", "AI assistant", "ai", "ai.edit"},
	{"ai-agents", "AI agents", "chat", "/ai/agents", "AI assistant", "ai", "ai.edit"},
	{"ai-try", "Test chat", "form", "/ai/test", "AI assistant", "ai", "ai.edit"},
	{"ai-knowledge", "Knowledge base", "book", "/ai/knowledge", "AI assistant", "ai", "ai.edit"},
	{"ai-questions", "Open questions", "info", "/ai/questions", "AI assistant", "ai", "ai.edit"},
	{"ai-routes", "Who answers what", "branch", "/ai/routing", "AI assistant", "ai", "ai.edit"},
	{"ai-actions", "AI actions", "bolt", "/ai/actions", "AI assistant", "ai", "ai.edit"},
	{"ai-voice", "Voice", "mic", "/ai/voice", "AI assistant", "ai", "ai.edit"},
	{"ai-own", "Own AI accounts", "key", "/ai/accounts", "AI assistant", "ai", "ai.edit"},
	{"r-ai", "AI report", "chart", "/reports/ai", "AI assistant", "ai", "reports.view"},

	{"phone-agents", "Phone agents", "headset", "/ai/phone-agents", "AI calls", phoneMod, "ai.edit"},
	{"ai-calls", "Calls", "history", "/ai/calls", "AI calls", phoneMod, "aicalls.view"},
	{"ai-calls-live", "Live calls", "activity", "/ai/calls-live", "AI calls", phoneMod, "aicalls.view"},
	{"r-ai-calls", "AI call report", "chart", "/reports/ai-calls", "AI calls", phoneMod, "reports.view"},

	{"chat-services", "Services", "list", "/chat-services", "AI and chat sales", sellMod, "meta.edit"},
	{"chat-shops", "Shops", "store", "/chat-shops", "AI and chat sales", sellMod, "meta.edit"},
	{"shop-items", "Shop products", "tag", "/shop-products", "AI and chat sales", sellMod, "inbox.view"},
	{"chat-orders", "Orders", "bag", "/chat-orders", "AI and chat sales", sellMod, "inbox.view"},
	{"chat-requests", "Bookings and requests", "calendar", "/chat-requests", "AI and chat sales", sellMod, "inbox.view"},
	{"chat-drafts", "Unfinished", "clock", "/unfinished", "AI and chat sales", sellMod, "inbox.view"},
	{"r-chat-sales", "Sales report", "chart", "/reports/chat-sales", "AI and chat sales", sellMod, "reports.view"},

	{"payments", "Payments", "card", "/payments", "Payments", "meta|crm|robocall", "payments.view"},
	{"pay-methods", "Ways to pay", "gear", "/ways-to-pay", "Payments", "meta|crm|robocall", "payments.edit"},
	{"r-payments", "Payment report", "chart", "/reports/payments", "Payments", "meta|crm|robocall", "reports.view"},

	{"parcels", "Parcels", "truck", "/parcels", "Parcels", "meta|crm|robocall", "parcels.view"},
	{"couriers", "Couriers", "gear", "/couriers", "Parcels", "meta|crm|robocall", "parcels.edit"},
	{"parcel-texts", "Parcel messages", "chat", "/parcel-messages", "Parcels", "meta", "parcels.edit"},
	{"r-parcels", "Parcel report", "chart", "/reports/parcels", "Parcels", "meta|crm|robocall", "reports.view"},

	{"wa-numbers", "Numbers", "phone", "/whatsapp-numbers", "WhatsApp", "meta", "meta.edit"},
	{"chat-links", "Chat links", "globe", "/chat-links", "WhatsApp", "meta", "meta.edit"},
	{"chat-forms", "Customer forms", "form", "/customer-forms", "WhatsApp", "meta", "meta.edit"},
	{"form-answers", "Form answers", "list", "/form-answers", "WhatsApp", "meta", "inbox.view"},
	{"chat-products", "Meta catalogue", "tag", "/chat-products", "WhatsApp", "meta", "inbox.view"},
	{"r-whatsapp", "WhatsApp report", "chart", "/reports/whatsapp", "WhatsApp", "meta", "reports.view"},

	{"wa-calls", "Call numbers", "phone", "/whatsapp-calls", "WhatsApp calls", "meta+calls", "meta.edit"},
	{"call-permissions", "Call permissions", "shield", "/call-permissions", "WhatsApp calls", "meta+calls", "inbox.view"},
	{"r-wa-calls", "WhatsApp call report", "chart", "/reports/whatsapp-calls", "WhatsApp calls", "meta+calls", "reports.view"},

	{"broadcasts", "Broadcasts", "send", "/broadcasts", "Marketing", "meta", "meta.edit"},
	{"sequences", "Message series", "list", "/message-series", "Marketing", "meta", "meta.edit"},
	{"segments", "Customer groups", "users", "/customer-groups", "Marketing", "meta", "meta.edit"},
	{"templates", "Templates", "file", "/templates", "Marketing", "meta", "meta.edit"},
	{"opt-outs", "Opt-outs", "bell", "/opt-outs", "Marketing", "meta", "meta.edit"},
	{"r-marketing", "Marketing report", "chart", "/reports/marketing", "Marketing", "meta", "reports.view"},

	{"posts", "Post calendar", "calendar", "/posts", "Social media", "meta", "meta.edit"},
	{"post-list", "Published posts", "image", "/published-posts", "Social media", "meta", "meta.edit"},
	{"comments", "Comments", "chat", "/comments", "Social media", "meta", "inbox.view"},
	{"r-posts", "Posts report", "chart", "/reports/posts", "Social media", "meta", "reports.view"},

	{"ads", "Ad campaigns", "target", "/ads", "Ads", "meta", "ads.view"},
	{"ad-leads", "Leads from ads", "inbox", "/ad-leads", "Ads", "meta", "ads.view"},
	{"lead-forms", "Lead forms", "form", "/lead-forms", "Ads", "meta", "ads.view"},
	{"audiences", "Audiences", "users", "/audiences", "Ads", "meta", "ads.view"},
	{"ad-rules", "Ad rules", "bolt", "/ad-rules", "Ads", "meta", "ads.view"},
	{"ad-results", "Results for Meta", "send", "/ad-results", "Ads", "meta", "ads.view"},
	{"r-ads", "Ads report", "chart", "/reports/ads", "Ads", "meta", "reports.view"},

	{"flows", "Call flows", "flow", "/flows", "Phone system", "flows", "flows.view"},
	{"flow-values", "Shared values", "edit", "/shared-values", "Phone system", "flows", "flows.view"},
	{"numbers", "Numbers", "keypad", "/numbers", "Phone system", "telephony|calls|flows", "telephony.view"},
	{"extensions", "Extensions", "phone", "/extensions", "Phone system", "telephony|calls|dialer", "telephony.view"},
	{"desk-phones", "Desk phones", "phone", "/desk-phones", "Phone system", "telephony|calls|dialer", "telephony.view"},
	{"phone-keys", "Phone keys", "keypad", "/phone-keys", "Phone system", "telephony|calls|dialer", "telephony.view"},
	{"phone-setup", "Desk phone settings", "gear", "/desk-phone-settings", "Phone system", "telephony|calls|dialer", "telephony.edit"},
	{"paging", "Paging", "speaker", "/paging", "Phone system", "telephony|calls|dialer", "telephony.edit|floor.control"},
	{"page-times", "Timed announcements", "clock", "/timed-announcements", "Phone system", "telephony|calls|dialer", "telephony.view"},
	{"dial-codes", "Dial codes", "list", "/dial-codes", "Phone system", "telephony|calls|dialer", "telephony.view|agent.use"},
	{"storage", "Recording storage", "database", "/recording-storage", "Phone system", "telephony|calls|dialer", "telephony.view"},
	{"trunks", "Trunks", "database", "/trunks", "Phone system", "telephony", "telephony.view"},
	{"routes", "Outbound routes", "outgoing", "/outbound-routes", "Phone system", "telephony", "telephony.view"},
	{"hours", "Opening hours", "clock", "/opening-hours", "Company", "telephony|calls|flows|meta|crm", "telephony.view|settings.edit"},
	{"audio", "Audio", "speaker", "/audio", "Phone system", "telephony|calls|dialer|flows", "telephony.view"},
	{"health", "Phone health", "activity", "/phone-health", "Phone system", "telephony", "telephony.view"},
	{"r-flows", "Call flow report", "chart", "/reports/flows", "Phone system", "flows", "reports.view"},
	{"r-lines", "Line report", "chart", "/reports/lines", "Phone system", "telephony", "reports.view"},

	{"people", "People", "users", "/people", "Team", Core, "users.view"},
	{"roles", "Roles", "shield", "/roles", "Team", Core, "roles.edit"},
	{"shifts", "Week plan", "calendar", "/shifts", "Team", Core, "users.view"},
	{"forecast", "Staff forecast", "activity", "/staff-forecast", "Team", "calls", "plan.edit"},
	{"leave", "Leave and swaps", "check", "/leave", "Team", Core, "plan.edit"},
	{"shift-kinds", "Shift types", "clock", "/shift-types", "Team", Core, "plan.edit"},
	{"leave-kinds", "Leave types", "list", "/leave-types", "Team", Core, "plan.edit"},
	{"plan-days", "Special days", "flag", "/special-days", "Team", "calls", "plan.edit"},
	{"plan-setup", "Planning settings", "gear", "/planning-settings", "Team", Core, "plan.edit"},
	{"board-setup", "Leaderboard setup", "star", "/leaderboard-setup", "Team", Core, "settings.edit"},
	{"breaks", "Breaks", "pause", "/breaks", "Team", "calls|dialer", "settings.edit"},
	{"r-attendance", "Attendance report", "chart", "/reports/attendance", "Team", "calls|dialer", "reports.view"},

	{"report-boards", "Dashboards", "grid", "/dashboards", "Reports", "reports|crm|calls|telephony|flows|dialer|robocall|meta|ai", "reports.view"},
	{"own-reports", "Own reports", "chart", "/own-reports", "Reports", "reports|crm|calls|telephony|flows|dialer|robocall|meta|ai", "reports.view"},
	{"report-mails", "Reports by email", "mail", "/reports-by-email", "Reports", "reports|crm|calls|telephony|flows|dialer|robocall|meta|ai", "reports.mail"},

	{"automations", "Automations", "bolt", "/automations", "Integrations", Core, "api.edit"},
	{"forms", "Website forms", "form", "/website-forms", "Integrations", "crm", "api.edit"},
	{"sdk", "Dialer for your site", "code", "/dialer-sdk", "Integrations", "calls|dialer", "api.edit"},
	{"connect", "Connect other tools", "branch", "/connect", "Integrations", Core, "api.edit"},
	{"feeds", "Live data", "columns", "/live-data", "Integrations", Core, "api.edit"},
	{"keys", "API keys", "key", "/api-keys", "Integrations", Core, "api.edit"},
	{"webhooks", "Webhooks", "plug", "/webhooks", "Integrations", Core, "api.edit"},
	{"api-guide", "API guide", "book", "/api-guide", "Integrations", Core, "api.edit"},

	{"settings", "Company settings", "gear", "/settings", "Company", Core, "settings.edit"},
	{"alert-rules", "Alert rules", "bell", "/alert-rules", "Company", "calls|dialer|meta|telephony", "settings.edit"},
	{"mail", "Mail server", "mail", "/mail-server", "Company", Core, "settings.edit"},
	{"emails", "Sent emails", "send", "/sent-emails", "Company", Core, "settings.edit"},
	{"billing", "Balance and usage", "card", "/billing", "Company", Core, "billing.view"},
	{"your-plan", "Your plan", "box", "/your-plan", "Company", Core, "invoices.view"},
	{"invoices", "Invoices", "file", "/invoices", "Company", Core, "invoices.view"},
	{"your-brand", "Your brand", "star", "/your-brand", "Company", Core, "settings.edit"},
	{"audit", "Audit log", "shield", "/audit", "Company", Core, "audit.view"},
}

var permModule = func() map[string]string {
	m := map[string]string{}
	for _, mod := range Catalog {
		for i, p := range mod.Perms {
			m[p.Key] = mod.Key
			if on := shared[p.Key]; on != "" {
				m[p.Key] = on
			}
			mod.Perms[i].On = m[p.Key]
		}
	}
	return m
}()

func AllPerms() []string {
	out := []string{}
	for _, m := range Catalog {
		for _, p := range m.Perms {
			out = append(out, p.Key)
		}
	}
	return out
}

func AllModules() []string {
	out := []string{}
	for _, m := range Catalog {
		if m.Key != Core {
			out = append(out, m.Key)
		}
	}
	return out
}

// Default roles created with every company.
var roleSeeds = []struct {
	Name, Desc string
	Perms      []string
}{
	{"Administrator", "Everything in the company.", AllPerms()},
	{"Supervisor", "Runs the floor and campaigns.", []string{"users.view", "plan.edit", "contacts.view", "contacts.edit", "deals.view", "deals.edit", "tickets.view", "tickets.edit", "agent.use", "floor.view", "floor.monitor", "floor.control", "queues.view", "callbacks.view", "callcentre.edit", "campaigns.view", "campaigns.edit", "orders.view", "inbox.view", "inbox.reply", "payments.view", "payments.check", "parcels.view", "parcels.edit", "ai.use", "aicalls.view", "reports.view", "reports.build", "reports.mail", "calls.view", "recordings.listen", "flows.view"}},
	{"Agent", "Takes calls and works contacts.", []string{"contacts.view", "contacts.edit", "deals.view", "deals.edit", "tickets.view", "tickets.edit", "agent.use", "callbacks.view", "orders.view", "inbox.view", "inbox.reply", "payments.view", "parcels.view", "ai.use"}},
}

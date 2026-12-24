package api

// The catalog is the single list of modules, permissions and sidebar items.
// The super admin switches modules on per company; company admins hand out permissions per role.

type Perm struct {
	Key   string `json:"key"`
	Label string `json:"label"`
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
	Module string `json:"module"`
	Perm   string `json:"perm"`
}

const Core = "core"

var Catalog = []Module{
	{Core, "Company", "Users, roles and settings. Always on.", []Perm{
		{"users.view", "See users"}, {"users.edit", "Add and change users"}, {"roles.edit", "Change roles and the sidebar"},
		{"settings.edit", "Change company settings"}, {"audit.view", "See the audit log"}, {"api.edit", "Manage API keys and webhooks"}, {"billing.view", "See the balance and call charges"}}},
	{"crm", "CRM", "Contacts, deals, tasks and tickets.", []Perm{
		{"contacts.view", "See contacts"}, {"contacts.edit", "Add and change contacts"}, {"contacts.export", "Export contacts"},
		{"deals.view", "See deals"}, {"deals.edit", "Add and move deals"}, {"tickets.view", "See tickets"}, {"tickets.edit", "Work on tickets"}}},
	{"calls", "Call centre", "Softphone, queues and live floor.", []Perm{
		{"agent.use", "Take and make calls"}, {"floor.view", "See the live floor"}, {"floor.monitor", "Listen, whisper and barge"}, {"floor.control", "Move calls and change agent state"},
		{"queues.view", "See queues"}, {"queues.edit", "Change queues"}, {"callbacks.view", "See and plan callbacks, see missed calls"}, {"callcentre.edit", "Change ring groups, blocked callers and the phone book"}}},
	{"telephony", "Phone system", "Numbers, extensions, trunks and routes.", []Perm{
		{"telephony.view", "See the phone system"}, {"telephony.edit", "Change the phone system"}}},
	{"flows", "Call flows", "Visual builder for inbound calls.", []Perm{{"flows.view", "See call flows"}, {"flows.edit", "Build and publish call flows"}}},
	{"dialer", "Auto dialer", "Outbound campaigns.", []Perm{{"campaigns.view", "See campaigns"}, {"campaigns.edit", "Run campaigns"}}},
	{"robocall", "Order confirmation", "Calls customers to confirm online orders.", []Perm{{"orders.view", "See orders"}, {"orders.edit", "Change orders, stores and scripts"}, {"clients.edit", "Add customers, their connections and balance"}}},
	{"meta", "Meta channels", "WhatsApp, Messenger, Instagram and ads.", []Perm{
		{"inbox.view", "See the inbox"}, {"inbox.reply", "Reply to messages"}, {"meta.edit", "Manage accounts, templates and broadcasts"}, {"ads.view", "See ad campaigns"}, {"ads.edit", "Change ad campaigns"}}},
	{"reports", "Reports", "Call history, recordings and performance.", []Perm{
		{"reports.view", "See reports"}, {"calls.view", "See all calls"}, {"recordings.listen", "Play recordings"}, {"recordings.delete", "Delete recordings"}}},
}

// Menu is the sidebar: one entry for every page, grouped by module. Each module ends with its own reports.
var Menu = []MenuItem{
	{"home", "Overview", "home", "/home", "Work", Core, ""},
	{"desk", "Agent desk", "headset", "/desk", "Work", "calls", "agent.use"},
	{"tasks", "Tasks", "check", "/tasks", "Work", "crm", "contacts.view"},

	{"floor", "Live floor", "activity", "/floor", "Call centre", "calls", "floor.view"},
	{"control", "Queue control", "queue", "/queue-control", "Call centre", "calls", "floor.view"},
	{"queue_agents", "Queue agents", "users", "/queue-agents", "Call centre", "calls", "queues.view"},
	{"queues", "Queues", "gear", "/queues", "Call centre", "calls", "queues.view"},
	{"ring_groups", "Ring groups", "phone", "/ring-groups", "Call centre", "calls", "queues.view"},
	{"callbacks", "Callbacks", "callback", "/callbacks", "Call centre", "calls", "callbacks.view"},
	{"missed", "Missed calls", "missed", "/missed", "Call centre", "calls", "callbacks.view"},
	{"voicemail", "Voicemail", "voicemail", "/voicemail", "Call centre", "calls", "agent.use"},
	{"calls", "Call history", "history", "/calls", "Call centre", "reports", "calls.view"},
	{"phonebook", "Phone book", "book", "/phone-book", "Call centre", "calls", "agent.use"},
	{"blocked", "Blocked callers", "ban", "/blocked", "Call centre", "calls", "queues.view"},
	{"outcomes", "Call outcomes", "flag", "/outcomes", "Call centre", "calls", "settings.edit"},
	{"reviews", "Quality scores", "star", "/quality", "Call centre", "reports", "reports.view"},
	{"scorecards", "Scorecards", "list", "/scorecards", "Call centre", "reports", "reports.view"},
	{"r-calls", "Call report", "chart", "/reports/calls", "Call centre", "calls", "reports.view"},
	{"r-queues", "Queue report", "chart", "/reports/queues", "Call centre", "calls", "reports.view"},
	{"r-agents", "Agent report", "chart", "/reports/agents", "Call centre", "calls", "reports.view"},

	{"campaigns", "Campaigns", "broadcast", "/campaigns", "Auto dialer", "dialer", "campaigns.view"},
	{"dnc", "Do not call", "ban", "/do-not-call", "Auto dialer", "dialer", "campaigns.view"},
	{"r-dialer", "Dialer report", "chart", "/reports/dialer", "Auto dialer", "dialer", "reports.view"},

	{"orders", "Orders", "bag", "/orders", "Order confirmation", "robocall", "orders.view"},
	{"clients", "Customers", "building", "/customers", "Order confirmation", "robocall", "orders.view"},
	{"scripts", "Call scripts", "speaker", "/call-scripts", "Order confirmation", "robocall", "orders.view"},
	{"stores", "Online shops", "store", "/shops", "Order confirmation", "robocall", "orders.view"},
	{"r-orders", "Order report", "chart", "/reports/orders", "Order confirmation", "robocall", "reports.view"},
	{"r-clients", "Customer report", "chart", "/reports/customers", "Order confirmation", "robocall", "reports.view"},

	{"contacts", "Contacts", "users", "/contacts", "Sales", "crm", "contacts.view"},
	{"deals", "Deals", "columns", "/deals", "Sales", "crm", "deals.view"},
	{"quotes", "Quotes", "file", "/quotes", "Sales", "crm", "deals.view"},
	{"products", "Products", "tag", "/products", "Sales", "crm", "deals.view"},
	{"tickets", "Tickets", "ticket", "/tickets", "Sales", "crm", "tickets.view"},
	{"stages", "Deal stages", "list", "/deal-stages", "Sales", "crm", "settings.edit"},
	{"targets", "Targets", "target", "/targets", "Sales", "crm", "users.view"},
	{"r-sales", "Sales report", "chart", "/reports/sales", "Sales", "crm", "reports.view"},
	{"r-tickets", "Ticket report", "chart", "/reports/tickets", "Sales", "crm", "reports.view"},

	{"inbox", "Inbox", "inbox", "/inbox", "Messages and ads", "meta", "inbox.view"},
	{"broadcasts", "Broadcasts", "send", "/broadcasts", "Messages and ads", "meta", "meta.edit"},
	{"templates", "Templates", "file", "/templates", "Messages and ads", "meta", "meta.edit"},
	{"posts", "Posts", "image", "/posts", "Messages and ads", "meta", "meta.edit"},
	{"ads", "Ad campaigns", "target", "/ads", "Messages and ads", "meta", "ads.view"},
	{"accounts", "Connected accounts", "plug", "/accounts", "Messages and ads", "meta", "meta.edit"},
	{"r-messages", "Message report", "chart", "/reports/messages", "Messages and ads", "meta", "reports.view"},

	{"flows", "Call flows", "flow", "/flows", "Phone system", "flows", "flows.view"},
	{"numbers", "Numbers", "keypad", "/numbers", "Phone system", "telephony", "telephony.view"},
	{"extensions", "Extensions", "phone", "/extensions", "Phone system", "telephony", "telephony.view"},
	{"trunks", "Trunks", "database", "/trunks", "Phone system", "telephony", "telephony.view"},
	{"routes", "Outbound routes", "outgoing", "/outbound-routes", "Phone system", "telephony", "telephony.view"},
	{"hours", "Opening hours", "clock", "/opening-hours", "Phone system", "telephony", "telephony.view"},
	{"audio", "Audio", "speaker", "/audio", "Phone system", "telephony", "telephony.view"},
	{"health", "Phone health", "activity", "/phone-health", "Phone system", "telephony", "telephony.view"},
	{"r-lines", "Line report", "chart", "/reports/lines", "Phone system", "telephony", "reports.view"},

	{"people", "People", "users", "/people", "Team", Core, "users.view"},
	{"roles", "Roles", "shield", "/roles", "Team", Core, "roles.edit"},
	{"shifts", "Shifts", "calendar", "/shifts", "Team", Core, "users.view"},
	{"breaks", "Breaks", "pause", "/breaks", "Team", "calls", "settings.edit"},
	{"r-attendance", "Attendance report", "chart", "/reports/attendance", "Team", "calls", "reports.view"},

	{"automations", "Automations", "bolt", "/automations", "Integrations", Core, "api.edit"},
	{"forms", "Website forms", "form", "/website-forms", "Integrations", Core, "api.edit"},
	{"sdk", "Dialer for your site", "code", "/dialer-sdk", "Integrations", "calls", "api.edit"},
	{"keys", "API keys", "key", "/api-keys", "Integrations", Core, "api.edit"},
	{"webhooks", "Webhooks", "plug", "/webhooks", "Integrations", Core, "api.edit"},

	{"settings", "Company settings", "gear", "/settings", "Company", Core, "settings.edit"},
	{"billing", "Balance and usage", "card", "/billing", "Company", Core, "billing.view"},
	{"audit", "Audit log", "shield", "/audit", "Company", Core, "audit.view"},
}

var permModule = func() map[string]string {
	m := map[string]string{}
	for _, mod := range Catalog {
		for _, p := range mod.Perms {
			m[p.Key] = mod.Key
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
	{"Supervisor", "Runs the floor and campaigns.", []string{"users.view", "contacts.view", "contacts.edit", "deals.view", "deals.edit", "tickets.view", "tickets.edit", "agent.use", "floor.view", "floor.monitor", "floor.control", "queues.view", "callbacks.view", "callcentre.edit", "campaigns.view", "campaigns.edit", "orders.view", "inbox.view", "inbox.reply", "reports.view", "calls.view", "recordings.listen", "flows.view"}},
	{"Agent", "Takes calls and works contacts.", []string{"contacts.view", "contacts.edit", "deals.view", "deals.edit", "tickets.view", "tickets.edit", "agent.use", "callbacks.view", "inbox.view", "inbox.reply"}},
}

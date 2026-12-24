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
	Module string `json:"-"`
	Perm   string `json:"perm"`
}

const Core = "core"

var Catalog = []Module{
	{Core, "Company", "Users, roles and settings. Always on.", []Perm{
		{"users.view", "See users"}, {"users.edit", "Add and change users"}, {"roles.edit", "Change roles and the sidebar"},
		{"settings.edit", "Change company settings"}, {"audit.view", "See the audit log"}, {"api.edit", "Manage API keys and webhooks"}}},
	{"crm", "CRM", "Contacts, deals, tasks and tickets.", []Perm{
		{"contacts.view", "See contacts"}, {"contacts.edit", "Add and change contacts"}, {"contacts.export", "Export contacts"},
		{"deals.view", "See deals"}, {"deals.edit", "Add and move deals"}, {"tickets.view", "See tickets"}, {"tickets.edit", "Work on tickets"}}},
	{"calls", "Call centre", "Softphone, queues and live floor.", []Perm{
		{"agent.use", "Take and make calls"}, {"floor.view", "See the live floor"}, {"floor.monitor", "Listen, whisper and barge"}, {"floor.control", "Move calls and change agent state"},
		{"queues.view", "See queues"}, {"queues.edit", "Change queues"}, {"callbacks.view", "See callbacks"}}},
	{"telephony", "Phone system", "Numbers, extensions, trunks and routes.", []Perm{
		{"telephony.view", "See the phone system"}, {"telephony.edit", "Change the phone system"}}},
	{"flows", "Call flows", "Visual builder for inbound calls.", []Perm{{"flows.view", "See call flows"}, {"flows.edit", "Build and publish call flows"}}},
	{"dialer", "Auto dialer", "Outbound campaigns.", []Perm{{"campaigns.view", "See campaigns"}, {"campaigns.edit", "Run campaigns"}}},
	{"robocall", "Order confirmation", "Calls customers to confirm online orders.", []Perm{{"orders.view", "See orders"}, {"orders.edit", "Change orders, stores and scripts"}}},
	{"meta", "Meta channels", "WhatsApp, Messenger, Instagram and ads.", []Perm{
		{"inbox.view", "See the inbox"}, {"inbox.reply", "Reply to messages"}, {"meta.edit", "Manage accounts, templates and broadcasts"}, {"ads.view", "See ad campaigns"}, {"ads.edit", "Change ad campaigns"}}},
	{"reports", "Reports", "Call history, recordings and performance.", []Perm{
		{"reports.view", "See reports"}, {"calls.view", "See all calls"}, {"recordings.listen", "Play recordings"}, {"recordings.delete", "Delete recordings"}}},
}

var Menu = []MenuItem{
	{"home", "Overview", "home", "/home", "Work", Core, ""},
	{"desk", "Agent desk", "headset", "/desk", "Work", "calls", "agent.use"},
	{"inbox", "Inbox", "inbox", "/inbox", "Work", "meta", "inbox.view"},
	{"floor", "Live floor", "activity", "/floor", "Work", "calls", "floor.view"},
	{"contacts", "Contacts", "users", "/contacts", "Sales", "crm", "contacts.view"},
	{"deals", "Deals", "columns", "/deals", "Sales", "crm", "deals.view"},
	{"tasks", "Tasks", "check", "/tasks", "Sales", "crm", "contacts.view"},
	{"tickets", "Tickets", "ticket", "/tickets", "Sales", "crm", "tickets.view"},
	{"campaigns", "Dialer campaigns", "broadcast", "/campaigns", "Outreach", "dialer", "campaigns.view"},
	{"orders", "Order confirmation", "bag", "/orders", "Outreach", "robocall", "orders.view"},
	{"broadcasts", "WhatsApp broadcasts", "send", "/broadcasts", "Outreach", "meta", "meta.edit"},
	{"ads", "Ad campaigns", "target", "/ads", "Outreach", "meta", "ads.view"},
	{"calls", "Call history", "history", "/calls", "Insight", "reports", "calls.view"},
	{"reports", "Reports", "chart", "/reports", "Insight", "reports", "reports.view"},
	{"flows", "Call flows", "flow", "/flows", "Setup", "flows", "flows.view"},
	{"queues", "Queues", "queue", "/queues", "Setup", "calls", "queues.view"},
	{"telephony", "Phone system", "phone", "/telephony", "Setup", "telephony", "telephony.view"},
	{"integrations", "Integrations", "plug", "/integrations", "Setup", Core, "api.edit"},
	{"team", "Team and roles", "shield", "/team", "Setup", Core, "users.view"},
	{"settings", "Settings", "gear", "/settings", "Setup", Core, "settings.edit"},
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
	{"Supervisor", "Runs the floor and campaigns.", []string{"users.view", "contacts.view", "contacts.edit", "deals.view", "deals.edit", "tickets.view", "tickets.edit", "agent.use", "floor.view", "floor.monitor", "floor.control", "queues.view", "callbacks.view", "campaigns.view", "campaigns.edit", "orders.view", "inbox.view", "inbox.reply", "reports.view", "calls.view", "recordings.listen", "flows.view"}},
	{"Agent", "Takes calls and works contacts.", []string{"contacts.view", "contacts.edit", "deals.view", "deals.edit", "tickets.view", "tickets.edit", "agent.use", "callbacks.view", "inbox.view", "inbox.reply"}},
}

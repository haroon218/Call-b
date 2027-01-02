package api

import (
	"slices"
	"sort"
)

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
	Part   string `json:"part"`   // the heading above it inside the group
	Module string `json:"module"` // one is enough, separated by |
	Perm   string `json:"perm"`
}

const Core = "core"

// lineMods need lines to the outside: a call centre and a phone system, a dialer and calls that confirm orders.
const lineMods = "telephony|dialer|robocall|outreach|fax"

// brings lists the modules that come with another one: a call centre cannot work without lines, phones and call flows.
// The function with_modules in the database adds them, so every place that reads the modules of a company agrees.
var brings = map[string][]string{"calls": {"telephony", "flows"}, "telephony": {"flows"}}

// speechMod: calls are written down by the AI, for companies that keep a call history.
const speechMod = "ai+reports"

// parcelMod: who sells sends parcels.
const parcelMod = talkMod + "|crm|robocall"

var Catalog = []Module{
	{Core, "Company", "Users, roles and settings. Always on.", []Perm{
		{Key: "talk.use", Label: "Chat with colleagues"}, {Key: "talk.manage", Label: "Make and change open rooms in the team chat"}, {Key: "practice.use", Label: "Practise with an AI customer"}, {Key: "practice.edit", Label: "Write practice cases, give tasks and see the results"}, {Key: "users.view", Label: "See users"}, {Key: "users.edit", Label: "Add and change users"}, {Key: "commissions.view", Label: "See the commissions of everybody"}, {Key: "commissions.edit", Label: "Set up commissions, approve and pay them"}, {Key: "time.edit", Label: "See who is at work, correct and approve working hours"}, {Key: "time.setup", Label: "Set the rules of the time clock and the pay per hour"}, {Key: "roles.edit", Label: "Change roles and the sidebar"},
		{Key: "lists.export", Label: "Save lists as a file"}, {Key: "company.copy", Label: "Take a copy of all data of the company"}, {Key: "settings.edit", Label: "Change company settings"}, {Key: helpPerm, Label: "Ask the provider for help"}, {Key: accessPerm, Label: "Let the provider into the account, and end it"}, {Key: "security.edit", Label: "Decide how people sign in, sign devices out"}, {Key: "privacy.edit", Label: "Answer data requests, delete a person, decide how long data stays"}, {Key: "bin.use", Label: "See the recycle bin and bring things back"}, {Key: "audit.view", Label: "See the audit log"}, {Key: "api.edit", Label: "Manage API keys and webhooks"}, {Key: "billing.view", Label: "See the balance and call charges"}, {Key: "invoices.view", Label: "See the plan and the invoices"}, {Key: "invoices.edit", Label: "Choose the plan, pay invoices and add balance"}, {Key: "plan.edit", Label: "Plan shifts and decide about leave"}}},
	{"crm", "CRM", "Contacts, deals, tasks and tickets.", []Perm{
		{Key: "contacts.view", Label: "See contacts"}, {Key: "contacts.edit", Label: "Add and change contacts"}, {Key: "contacts.export", Label: "Export contacts"},
		{Key: projSee, Label: "See projects, work on tasks and write down hours"}, {Key: projEdit, Label: "Start and change projects, steps and templates"}, {Key: roadSee, Label: "Make visits, and plan the own route"}, {Key: roadEdit, Label: "Plan visits of others, set up areas and regular visits"}, {Key: "deals.view", Label: "See deals"}, {Key: "deals.edit", Label: "Add and move deals, write quotes"}, {Key: "quotes.approve", Label: "Approve large discounts in quotes"}, {Key: "prices.edit", Label: "Change price lists, see costs and margins"}, {Key: "papers.view", Label: "See documents to sign"}, {Key: "papers.edit", Label: "Write and send documents"}, {Key: "bills.view", Label: "See invoices to customers"}, {Key: "bills.edit", Label: "Write and send invoices, write down payments"}, {Key: "tickets.view", Label: "See tickets"}, {Key: "tickets.edit", Label: "Work on tickets"}, {Key: "help.edit", Label: "Write help pages"}, {Key: "portal.edit", Label: "Set up customer accounts, invite and block customers"}}},
	{"calls", "Call centre", "Queues, live floor and softphone. Brings lines, phones and call flows.", []Perm{
		{Key: "agent.use", Label: "Take and make calls"}, {Key: "floor.view", Label: "See the live floor"}, {Key: "floor.monitor", Label: "Listen, whisper and barge"}, {Key: "floor.control", Label: "Move calls and change agent state"},
		{Key: "queues.view", Label: "See queues"}, {Key: "queues.edit", Label: "Change queues"}, {Key: "callbacks.view", Label: "See and plan callbacks, see missed calls"}, {Key: "callcentre.edit", Label: "Change ring groups, blocked callers and the phone book"}}},
	{"telephony", "Phone system", "Lines, phones and call flows, without queues.", []Perm{
		{Key: "telephony.view", Label: "See the phone system"}, {Key: "telephony.edit", Label: "Change the phone system"}, {Key: buyPerm, Label: "Take numbers from the shop, and give them back"}}},
	{"flows", "Call flows", "Visual builder for inbound calls, without lines and phones.", []Perm{{Key: "flows.view", Label: "See call flows"}, {Key: "flows.edit", Label: "Build and publish call flows"}}},
	{"dialer", "Auto dialer", "Outbound campaigns, with queues, lines and phones.", []Perm{{Key: "campaigns.view", Label: "See campaigns"}, {Key: "campaigns.edit", Label: "Run campaigns"}}},
	{"robocall", "Order confirmation", "Calls customers to confirm online orders, with its own lines.", []Perm{{Key: "orders.view", Label: "See orders"}, {Key: "orders.edit", Label: "Change orders, stores and scripts"}, {Key: "clients.edit", Label: "Add customers, their connections and balance"}}},
	{"meta", "Meta channels", "WhatsApp, Messenger, Instagram and ads.", []Perm{
		{Key: "inbox.view", Label: "See the inbox"}, {Key: "inbox.reply", Label: "Reply to messages"}, {Key: "meta.edit", Label: "Manage accounts, templates and broadcasts"}, {Key: "ads.view", Label: "See ad campaigns"}, {Key: "ads.edit", Label: "Change ad campaigns"},
		{Key: "payments.view", Label: "See payments and ask for one"}, {Key: "payments.check", Label: "Confirm money that arrived"}, {Key: "payments.edit", Label: "Change how customers pay"},
		{Key: "parcels.view", Label: "See parcels and add them"}, {Key: "parcels.edit", Label: "Change couriers and parcel messages"},
		{Key: "returns.view", Label: "See returns and ask for one"}, {Key: "returns.edit", Label: "Decide about returns and change their rules"}}},
	{webMod, "Website chat", "A chat window for your website, answered in the Inbox by your team or the AI.", []Perm{{Key: "webchat.edit", Label: "Set up website chats and invitations"}}},
	{appsMod, "Other chat apps", "Telegram, LINE, Viber and any other app, answered in the Inbox by your team or the AI.", []Perm{{Key: "chatapps.edit", Label: "Set up Telegram, LINE, Viber and own channels"}}},
	{"outreach", "Email, SMS and robo calls", "Campaigns, reminders and landing pages, with its own lines.", []Perm{{Key: "outreach.view", Label: "See campaigns by email, SMS and robo call"}, {Key: "outreach.edit", Label: "Send campaigns, set up SMS services and landing pages"}, {Key: "marketing.approve", Label: "Approve campaigns, broadcasts and posts"}, {Key: "rewards.give", Label: "Give points and gifts to customers"}, {Key: "events.door", Label: "Check people in at events"}}},
	{faxMod, "Fax", "Send and receive faxes without a machine, with its own lines.", []Perm{{Key: "fax.view", Label: "See faxes"}, {Key: "fax.send", Label: "Send faxes"}, {Key: "fax.edit", Label: "Set up fax lines and delete faxes"}}},
	{videoMod, "Video meetings", "Meet customers and colleagues in the browser: rooms with a link, screen sharing, recordings and minutes.", []Perm{{Key: "video.view", Label: "See video meetings and rooms"}, {Key: "video.host", Label: "Start and lead video meetings"}, {Key: "video.edit", Label: "Change video rooms, delete recordings"}}},
	{"ai", "AI assistant", "Answers customers from your knowledge base: in Meta channels, on the phone and through the API.", []Perm{{Key: "ai.use", Label: "Use AI help in the inbox"}, {Key: "ai.edit", Label: "Set up AI agents and the knowledge base"}, {Key: "aicalls.view", Label: "See and read the calls of the AI"}}},
	{sellerMod, "Reseller", "Sells this platform to companies of its own, with own prices, invoices and help.", []Perm{{Key: sellPerm, Label: "Look after the companies that we sell to"}}},
	{"reports", "Call history and quality", "Call history, recordings and quality scores.", []Perm{
		{Key: "reports.view", Label: "See reports"}, {Key: "reports.build", Label: "Build reports and dashboards"}, {Key: "reports.ask", Label: "Ask questions about the data"}, {Key: "reports.mail", Label: "Send reports by email"}, {Key: "calls.view", Label: "See all calls"}, {Key: "recordings.listen", Label: "Play recordings"}, {Key: "recordings.delete", Label: "Delete recordings"}}},
}

// shared lists what several modules need. Agents, their phones and the queues belong to the call centre and to the dialer alike,
// numbers also to call flows, and every module has its own reports.
var shared = map[string]string{
	"commissions.view": commMods, "commissions.edit": commMods,
	"practice.use": drillMod, "practice.edit": drillMod,
	"help.edit": helpMod, "portal.edit": portalMod,
	"marketing.approve": mktMod, "rewards.give": mktMod, "events.door": mktMod, "contacts.view": "crm|outreach", "contacts.edit": "crm|outreach", "contacts.export": "crm|outreach",
	"agent.use": "calls|dialer", "floor.view": "calls|dialer", "floor.monitor": "calls|dialer", "floor.control": "calls|dialer", "queues.view": "calls|dialer", "queues.edit": "calls|dialer", "callbacks.view": "calls|dialer",
	"aicalls.view": phoneMod, "inbox.view": chatMod + "|" + phoneMod, "inbox.reply": chatMod + "|" + phoneMod, "meta.edit": chatMod + "|" + phoneMod, // an AI on the phone sells with the same services and shops
	"payments.view": payMod, "payments.check": payMod, "payments.edit": payMod,
	"parcels.view": parcelMod, "parcels.edit": parcelMod, "returns.view": parcelMod, "returns.edit": parcelMod,
	"telephony.view": "telephony|dialer|robocall|flows|outreach|fax", "telephony.edit": "telephony|dialer|robocall|flows|outreach|fax", buyPerm: "telephony|dialer|robocall|flows|outreach|fax",
	"calls.view": "reports|calls|dialer|robocall|outreach", "recordings.listen": "reports|calls|dialer|robocall|outreach", "recordings.delete": "reports|calls|dialer|robocall|outreach",
	"reports.ask":   askMod,
	"reports.build": "reports|crm|calls|telephony|flows|dialer|robocall|meta|webchat|chatapps|outreach|ai|fax|video", "reports.mail": "reports|crm|calls|telephony|flows|dialer|robocall|meta|webchat|chatapps|outreach|ai|fax|video",
	"reports.view": "reports|crm|calls|telephony|flows|dialer|robocall|meta|webchat|chatapps|outreach|ai|fax|video",
}

// Menu is the sidebar: one entry for every page, by group and part. A page is there once. Each group ends with its own reports.
// menuFor moves the pages of a group that a company does not have, such as the lines of a company that only confirms orders.
var Menu = []MenuItem{
	{"home", "Overview", "home", "/home", "Work", "", Core, ""},
	{"start", "Getting started", "check", "/getting-started", "Work", "", Core, "settings.edit"},
	{"desk", "Agent desk", "headset", "/desk", "Work", "", "calls|dialer", "agent.use"},
	{"talk", "Team chat", "talk", "/team-chat", "Work", "", Core, "talk.use"},
	{"tasks", "Tasks", "check", "/tasks", "Work", "", "crm", "contacts.view"},
	{"calendar", "Calendar", "calendar", "/calendar", "Work", "", "crm", "contacts.view"},
	{"my-route", "My route", "route", "/my-route", "Work", "", "crm", roadSee},
	{"my-plan", "My schedule", "clock", "/my-schedule", "Work", "", Core, ""},
	{"my-commission", "My commission", "coins", "/my-commission", "Work", "", commMods, ""},
	{"my-hours", "My hours", "clock", "/my-hours", "Work", "", Core, ""},
	{"boards", "Leaderboards", "star", "/leaderboards", "Work", "", Core, ""},
	{"notices", "Notices", "bell", "/notices", "Work", "", Core, ""},
	{"app", "App and devices", "sms", "/app-and-devices", "Work", "", Core, ""},
	{"alerts", "Alerts", "bell", "/alerts", "Work", "", alertMods, alertSee},

	{"partner", "Overview", "activity", "/partner", "Partner", "Companies", sellerMod, sellPerm},
	{"partner-companies", "Companies", "building", "/partner/companies", "Partner", "Companies", sellerMod, sellPerm},
	{"partner-invoices", "Invoices", "file", "/partner/invoices", "Partner", "Companies", sellerMod, sellPerm},
	{"partner-help", "Help requests", "chat", "/partner/help-requests", "Partner", "Companies", sellerMod, sellPerm},
	{"partner-prices", "Prices", "coins", "/partner/prices", "Partner", "Setup", sellerMod, sellPerm},
	{"partner-settings", "Partner settings", "gear", "/partner/settings", "Partner", "Setup", sellerMod, sellPerm},
	{"partner-report", "Sales and costs", "chart", "/partner/report", "Partner", "Reports", sellerMod, sellPerm},

	{"floor", "Live floor", "activity", "/floor", "Call centre", "Live", "calls|dialer", "floor.view"},
	{"switchboard", "Switchboard", "swap", "/switchboard", "Call centre", "Live", "calls", "floor.view"},
	{"control", "Queue control", "queue", "/queue-control", "Call centre", "Live", "calls", "floor.view"},
	{"calls", "Call history", "history", "/calls", "Call centre", "Live", "reports|calls|dialer|robocall|outreach", "calls.view"},
	{"missed", "Missed calls", "missed", "/missed", "Call centre", "Live", "calls", "callbacks.view"},
	{"callbacks", "Callbacks", "callback", "/callbacks", "Call centre", "Live", "calls|dialer", "callbacks.view"},
	{"voicemail", "Voicemail", "voicemail", "/voicemail", "Call centre", "Live", "calls", "agent.use|recordings.listen"},
	{"queues", "Queues", "gear", "/queues", "Call centre", "Queues", "calls|dialer", "queues.view"},
	{"queue_agents", "Queue agents", "users", "/queue-agents", "Call centre", "Queues", "calls|dialer", "queues.view"},
	{"queue-log", "Queue log", "history", "/queue-log", "Call centre", "Queues", "calls|dialer", "floor.view"},
	{"outcomes", "Call outcomes", "flag", "/outcomes", "Call centre", "Queues", "calls|dialer", "settings.edit"},
	{"call-links", "Links at a call", "link", "/call-links", "Call centre", "Queues", "calls|dialer", "settings.edit"},
	{"blocked", "Blocked callers", "ban", "/blocked", "Call centre", "Queues", "calls", "queues.view"},
	{"flows", "Call flows", "flow", "/flows", "Call centre", "Call flows", "flows", "flows.view"},
	{"flow-values", "Shared values", "edit", "/shared-values", "Call centre", "Call flows", "flows", "flows.view"},
	{"hours", "Opening hours", "clock", "/opening-hours", "Call centre", "Call flows", "telephony|flows|meta|crm", "telephony.view|settings.edit"},
	{"audio", "Audio", "speaker", "/audio", "Call centre", "Call flows", "telephony|dialer|robocall|flows|outreach|fax", "telephony.view"},
	{"hold-music", "Hold music", "speaker", "/hold-music", "Call centre", "Call flows", "calls|telephony|dialer", "telephony.view"},
	{"trunks", "Trunks", "database", "/trunks", "Call centre", "Lines", lineMods, "telephony.view"},
	{"web-lines", "Website calls", "globe", "/website-calls", "Call centre", "Lines", "calls", "telephony.view"},
	{"numbers", "Numbers", "keypad", "/numbers", "Call centre", "Lines", "telephony|dialer|robocall|flows|outreach|fax", "telephony.view"},
	{"number-shop", "Get a number", "plus", "/number-shop", "Call centre", "Lines", "telephony|dialer|robocall|flows|outreach|fax", "telephony.view"},
	{"caller-numbers", "Numbers that call", "outgoing", "/caller-numbers", "Call centre", "Lines", callersMod, callersSee},
	{"caller-rules", "When numbers rest", "clock", "/caller-rules", "Call centre", "Lines", callersMod, callersSee},
	{"routes", "Outbound routes", "outgoing", "/outbound-routes", "Call centre", "Lines", lineMods, "telephony.view"},
	{"dial-codes", "Dial codes", "list", "/dial-codes", "Call centre", "Lines", "telephony|dialer", "telephony.view|agent.use"},
	{"storage", "Recording storage", "database", "/recording-storage", "Call centre", "Lines", lineMods, "telephony.view"},
	{"health", "Phone health", "activity", "/phone-health", "Call centre", "Lines", lineMods, "telephony.view"},
	{"faxes-in", "Received faxes", "incoming", "/faxes", "Fax", "", faxMod, "fax.view"},
	{"faxes-out", "Sent faxes", "outgoing", "/sent-faxes", "Fax", "", faxMod, "fax.view"},
	{"fax-new", "Send a fax", "plus", "/new-fax", "Fax", "", faxMod, "fax.send"},
	{"fax-lines", "Fax lines", "printer", "/fax-lines", "Fax", "Setup", faxMod, "fax.view"},
	{"r-faxes", "Fax report", "chart", "/reports/faxes", "Fax", "Reports", faxMod, "reports.view"},
	{"video-rooms", "Video rooms", "video", "/video-rooms", "Video", "", videoMod, "video.view"},
	{"video-meetings", "Past meetings", "history", "/video-meetings", "Video", "", videoMod, "video.view"},
	{"r-video", "Video report", "chart", "/reports/video", "Video", "Reports", videoMod, "reports.view"},
	{"extensions", "Extensions", "phone", "/extensions", "Call centre", "Phones", "telephony|dialer", "telephony.view"},
	{"ring_groups", "Ring groups", "phone", "/ring-groups", "Call centre", "Phones", "calls", "queues.view"},
	{"shared-desks", "Shared desks", "users", "/shared-desks", "Call centre", "Phones", "calls|dialer", "agent.use|floor.view"},
	{"rooms", "Conference rooms", "users", "/conference-rooms", "Call centre", "Phones", "calls", "queues.view"},
	{"phonebook", "Phone book", "book", "/phone-book", "Call centre", "Phones", "calls", "agent.use"},
	{"my-greeting", "My greeting", "mic", "/my-greeting", "Call centre", "Phones", "calls|dialer", "agent.use"},
	{"desk-phones", "Desk phones", "phone", "/desk-phones", "Call centre", "Phones", "telephony|dialer", "telephony.view"},
	{"phone-keys", "Phone keys", "keypad", "/phone-keys", "Call centre", "Phones", "telephony|dialer", "telephony.view"},
	{"phone-setup", "Desk phone settings", "gear", "/desk-phone-settings", "Call centre", "Phones", "telephony|dialer", "telephony.edit"},
	{"paging", "Paging", "speaker", "/paging", "Call centre", "Phones", "telephony|dialer", "telephony.edit|floor.control"},
	{"page-times", "Timed announcements", "clock", "/timed-announcements", "Call centre", "Phones", "telephony|dialer", "telephony.view"},
	{"reviews", "Quality scores", "star", "/quality", "Call centre", "Quality", "reports", "reports.view"},
	{"scorecards", "Scorecards", "list", "/scorecards", "Call centre", "Quality", "reports", "reports.view"},
	{"my_scores", "My scores", "star", "/my-scores", "Call centre", "Quality", "reports", "agent.use"},
	{"call_search", "Search in calls", "search", "/call-search", "Call centre", "Quality", speechMod, "calls.view"},
	{"call_words", "Words in calls", "tag", "/call-words", "Call centre", "Quality", speechMod, "calls.view"},
	{"rec-rules", "Recording rules", "record", "/recording-rules", "Call centre", "Quality", "calls|dialer", "telephony.view"},
	{"voicemail-setup", "Voicemail settings", "gear", "/voicemail-settings", "Call centre", "Quality", "calls", "settings.edit"},
	{"rec-pauses", "Recording pauses", "pause", "/recording-pauses", "Call centre", "Quality", "calls|dialer", "calls.view"},
	{"call_text", "Written calls", "edit", "/written-calls", "Call centre", "Quality", speechMod, "settings.edit"},
	{"r-callers", "Caller ID report", "chart", "/reports/callers", "Call centre", "Reports", callersMod, "reports.view"},
	{"r-calls", "Call report", "chart", "/reports/calls", "Call centre", "Reports", "calls", "reports.view"},
	{"r-webcalls", "Website call report", "chart", "/reports/web-calls", "Call centre", "Reports", "calls", "reports.view"},
	{"r-queues", "Queue report", "chart", "/reports/queues", "Call centre", "Reports", "calls", "reports.view"},
	{"r-agents", "Agent report", "chart", "/reports/agents", "Call centre", "Reports", "calls", "reports.view"},
	{"r-flows", "Call flow report", "chart", "/reports/flows", "Call centre", "Reports", "flows", "reports.view"},
	{"r-lines", "Line report", "chart", "/reports/lines", "Call centre", "Reports", lineMods, "reports.view"},
	{"r-speech", "Conversation report", "chart", "/reports/speech", "Call centre", "Reports", speechMod, "reports.view"},

	{"campaigns", "Campaigns", "broadcast", "/campaigns", "Auto dialer", "", "dialer", "campaigns.view"},
	{"dial-lists", "Lead lists", "list", "/lead-lists", "Auto dialer", "", "dialer", "campaigns.view"},
	{"leads-people", "People to call", "users", "/people-to-call", "Auto dialer", "", "dialer", "campaigns.view"},
	{"dial-rules", "Calling rules", "clock", "/calling-rules", "Auto dialer", "", "dialer", "campaigns.view"},
	{"dnc", "Do not call", "ban", "/do-not-call", "Auto dialer", "", "dialer|outreach", "campaigns.view|outreach.view"},
	{"r-dialer", "Dialer report", "chart", "/reports/dialer", "Auto dialer", "Reports", "dialer", "reports.view"},
	{"r-ai-campaigns", "AI campaign report", "chart", "/reports/ai-campaigns", "Auto dialer", "Reports", "ai+dialer", "reports.view"},
	{"r-lists", "Lead list report", "chart", "/reports/lists", "Auto dialer", "Reports", "dialer", "reports.view"},

	{"orders", "Orders", "bag", "/orders", "Orders", "Order confirmation", "robocall", "orders.view"},
	{"buyers", "Buyers", "users", "/buyers", "Orders", "Order confirmation", "robocall", "orders.view"},
	{"clients", "Client shops", "building", "/customers", "Orders", "Order confirmation", "robocall", "clients.edit"},
	{"stores", "Online shops", "store", "/shops", "Orders", "Order confirmation", "robocall", "orders.edit"},
	{"scripts", "Call scripts", "speaker", "/call-scripts", "Orders", "Setup", "robocall", "orders.edit"},
	{"order-paths", "Order paths", "route", "/order-paths", "Orders", "Setup", "robocall", "orders.view"},
	{"risk-signs", "Risk signs", "alert", "/risk-signs", "Orders", "Setup", "robocall", "orders.view"},
	{"order-offers", "Extra offers", "tag", "/order-offers", "Orders", "Setup", "robocall", "orders.view"},
	{"order-codes", "One-time codes", "key", "/order-codes", "Orders", "Setup", "robocall", "orders.view"},
	{"order-settings", "Order settings", "gear", "/order-settings", "Orders", "Setup", "robocall", "orders.edit"},
	{"payments", "Payments", "card", "/payments", "Orders", "Payments", payMod, "payments.view"},
	{"pay-methods", "Ways to pay", "gear", "/ways-to-pay", "Orders", "Payments", payMod, "payments.edit"},
	{"parcels", "Parcels", "truck", "/parcels", "Orders", "Parcels", parcelMod, "parcels.view"},
	{"couriers", "Couriers", "gear", "/couriers", "Orders", "Parcels", parcelMod, "parcels.edit"},
	{"parcel-cases", "Delivery problems", "alert", "/delivery-problems", "Orders", "Parcels", parcelMod, "parcels.view"},
	{"parcel-texts", "Parcel messages", "chat", "/parcel-messages", "Orders", "Parcels", "meta", "parcels.edit"},
	{"case-settings", "Delivery settings", "gear", "/delivery-problem-settings", "Orders", "Parcels", parcelMod, "parcels.edit"},
	{"returns", "Returns", "undo", "/returns", "Orders", "Returns", parcelMod, "returns.view"},
	{"return-rules", "Return rules", "route", "/return-rules", "Orders", "Returns", parcelMod, "returns.view"},
	{"return-reasons", "Return reasons", "list", "/return-reasons", "Orders", "Returns", parcelMod, "returns.view"},
	{"return-texts", "Return messages", "chat", "/return-messages", "Orders", "Returns", parcelMod, "returns.edit"},
	{"return-settings", "Return settings", "gear", "/return-settings", "Orders", "Returns", parcelMod, "returns.edit"},
	{"r-orders", "Order report", "chart", "/reports/orders", "Orders", "Reports", "robocall", "reports.view"},
	{"r-risk", "Returns report", "chart", "/reports/risk", "Orders", "Reports", "robocall", "reports.view"},
	{"r-offers", "Offer report", "chart", "/reports/offers", "Orders", "Reports", "robocall", "reports.view"},
	{"r-clients", "Client report", "chart", "/reports/customers", "Orders", "Reports", "robocall", "reports.view"},
	{"r-payments", "Payment report", "chart", "/reports/payments", "Orders", "Reports", payMod, "reports.view"},
	{"r-parcels", "Parcel report", "chart", "/reports/parcels", "Orders", "Reports", parcelMod, "reports.view"},
	{"r-cases", "Delivery problems", "chart", "/reports/delivery-problems", "Orders", "Reports", parcelMod, "reports.view"},
	{"r-returns", "Customer returns", "chart", "/reports/customer-returns", "Orders", "Reports", parcelMod, "reports.view"},

	{"contacts", "Contacts", "users", "/contacts", "Sales", "", "crm|outreach", "contacts.view"},
	{"orgs", "Companies", "building", "/companies", "Sales", "", "crm", "contacts.view"},
	{"mails", "Emails", "mail", "/emails", "Sales", "", "crm", "contacts.view"},
	{"files", "Files", "file", "/files", "Sales", "", "crm", "contacts.view|deals.view"},
	{"deals", "Deals", "columns", "/deals", "Sales", "", "crm", "deals.view"},
	{"quotes", "Quotes", "file", "/quotes", "Sales", "", "crm", "deals.view"},
	{"quote-templates", "Quote templates", "list", "/quote-templates", "Sales", "Setup", "crm", "deals.edit"},
	{"quote-settings", "Quote settings", "gear", "/quote-settings", "Sales", "Setup", "crm", "settings.edit"},
	{"papers", "Documents", "clipboard", "/documents", "Sales", "", "crm", "papers.view"},
	{"paper-templates", "Document templates", "list", "/document-templates", "Sales", "Setup", "crm", "papers.edit"},
	{"bills", "Customer invoices", "file", "/customer-invoices", "Sales", "", "crm", "bills.view"},
	{"bill-plans", "Repeating invoices", "refresh", "/repeating-invoices", "Sales", "", "crm", "bills.view"},
	{"bill-settings", "Invoice settings", "gear", "/invoice-settings", "Sales", "Setup", "crm", "settings.edit"},
	{"products", "Products", "tag", "/products", "Sales", "", "crm", "deals.view"},
	{"price-lists", "Price lists", "coins", "/price-lists", "Sales", "", "crm", "deals.view"},
	{"forms", "Website forms", "form", "/website-forms", "Sales", "", "crm|outreach", "api.edit"},
	{"projects", "Projects", "clipboard", "/projects", "Sales", "Projects", "crm", projSee},
	{"project-plan", "Project plan", "calendar", "/project-plan", "Sales", "Projects", "crm", projSee},
	{"project-hours", "Hours in projects", "clock", "/project-hours", "Sales", "Projects", "crm", projSee},
	{"project-templates", "Project templates", "list", "/project-templates", "Sales", "Projects", "crm", projEdit},
	{"visits", "Visits", "list", "/visits", "Sales", "On the road", "crm", roadSee},
	{"road", "Who is where", "eye", "/on-the-road", "Sales", "On the road", "crm", roadEdit},
	{"rhythms", "Regular visits", "refresh", "/regular-visits", "Sales", "On the road", "crm", roadEdit},
	{"areas", "Areas", "globe", "/areas", "Sales", "On the road", "crm", roadSee},
	{"visit-kinds", "Kinds of visits", "check", "/visit-kinds", "Sales", "On the road", "crm", roadEdit},
	{"visit-settings", "Visit settings", "gear", "/visit-settings", "Sales", "On the road", "crm", roadEdit},
	{"booking", "Booking pages", "globe", "/booking-pages", "Sales", "", "crm", "settings.edit"},
	{"lead-rules", "Lead rules", "branch", "/lead-rules", "Sales", "Setup", "crm", "settings.edit"},
	{"targets", "Targets", "target", "/targets", "Sales", "Setup", "crm", "users.view"},
	{"stages", "Pipelines", "list", "/pipelines", "Sales", "Setup", "crm", "settings.edit"},
	{"lost-reasons", "Lost reasons", "flag", "/lost-reasons", "Sales", "Setup", "crm", "settings.edit"},
	{"own-fields", "Own fields", "form", "/own-fields", "Sales", "Setup", "crm|outreach", "settings.edit"},
	{"email-texts", "Email texts", "mail", "/email-texts", "Sales", "Setup", "crm", "contacts.edit"},
	{"r-sales", "Sales report", "chart", "/reports/sales", "Sales", "Reports", "crm", "reports.view"},
	{"r-leads", "Lead report", "chart", "/reports/leads", "Sales", "Reports", "crm", "reports.view"},
	{"r-quotes", "Quote report", "chart", "/reports/quotes", "Sales", "Reports", "crm", "reports.view"},
	{"r-papers", "Document report", "chart", "/reports/documents", "Sales", "Reports", "crm", "reports.view"},
	{"r-bills", "Invoice report", "chart", "/reports/invoices", "Sales", "Reports", "crm", "reports.view"},
	{"r-products", "Products and prices", "chart", "/reports/products", "Sales", "Reports", "crm", "reports.view"},
	{"r-projects", "Project report", "chart", "/reports/projects", "Sales", "Reports", "crm", "reports.view"},
	{"r-visits", "Visit report", "chart", "/reports/visits", "Sales", "Reports", "crm", "reports.view"},
	{"r-meetings", "Meeting report", "chart", "/reports/meetings", "Sales", "Reports", "crm", "reports.view"},

	{"tickets", "Tickets", "ticket", "/tickets", "Support", "", "crm", "tickets.view"},
	{"help-articles", "Help articles", "book", "/help-articles", "Support", "Help pages", helpMod, helpSee},
	{"help-topics", "Help topics", "tag", "/help-topics", "Support", "Help pages", helpMod, helpEdit},
	{"help-asked", "What people look for", "search", "/help-searches", "Support", "Help pages", helpMod, helpEdit},
	{"help-notes", "What readers say", "chat", "/help-feedback", "Support", "Help pages", helpMod, helpEdit},
	{"help-setup", "Help page settings", "globe", "/help-settings", "Support", "Help pages", helpMod, helpEdit},
	{"customer-accounts", "Customer accounts", "user", "/customer-accounts", "Support", "", portalMod, portalEdit},
	{"account-page", "Account page settings", "globe", "/account-page-settings", "Support", "Setup", portalMod, portalEdit},
	{"ticket-teams", "Support teams", "users", "/ticket-teams", "Support", "Setup", "crm", "settings.edit"},
	{"ticket-kinds", "Categories", "list", "/ticket-categories", "Support", "Setup", "crm", "settings.edit"},
	{"ticket-targets", "Answer times", "clock", "/answer-times", "Support", "Setup", "crm", "settings.edit"},
	{"ticket-rules", "Ticket rules", "branch", "/ticket-rules", "Support", "Setup", "crm", "settings.edit"},
	{"ticket-boxes", "Support mailboxes", "mail", "/support-mailboxes", "Support", "Setup", "crm", "settings.edit"},
	{"ticket-page", "Support page", "globe", "/support-page", "Support", "Setup", "crm", "settings.edit"},
	{"ticket-setup", "Ticket settings", "gear", "/ticket-settings", "Support", "Setup", "crm", "settings.edit"},
	{"r-help", "Help page report", "chart", "/reports/help", "Support", "Reports", helpMod, "reports.view"},
	{"r-tickets", "Ticket report", "chart", "/reports/tickets", "Support", "Reports", "crm", "reports.view"},

	{"inbox", "Inbox", "inbox", "/inbox", "Messages", "", chatMod, "inbox.view"},
	{"rules", "Automatic answers", "bolt", "/automatic-answers", "Messages", "", chatMod, "meta.edit"},
	{"chat-flows", "Chat flows", "flow", "/chat-flows", "Messages", "", chatMod, "api.edit"},
	{"saved", "Saved replies", "book", "/saved-replies", "Messages", "", chatMod, "inbox.reply"},
	{"labels", "Labels", "tag", "/labels", "Messages", "", chatMod, "meta.edit"},
	{"chat-setup", "Chat setup", "gear", "/chat-setup", "Messages", "", chatMod, "meta.edit"},
	{"accounts", "Connected accounts", "plug", "/accounts", "Messages", "", "meta", "meta.edit"},
	{"web-chats", "Website chats", "globe", "/website-chats", "Messages", "Website", webMod, "webchat.edit"},
	{"web-invites", "Chat invitations", "chat", "/chat-invitations", "Messages", "Website", webMod, "webchat.edit"},
	{"telegram-bots", "Telegram bots", "telegram", "/telegram-bots", "Messages", "Other apps", appsMod, "chatapps.edit"},
	{"line-accounts", "LINE accounts", "line", "/line-accounts", "Messages", "Other apps", appsMod, "chatapps.edit"},
	{"viber-bots", "Viber bots", "viber", "/viber-bots", "Messages", "Other apps", appsMod, "chatapps.edit"},
	{"own-channels", "Own channels", "plug", "/own-channels", "Messages", "Other apps", appsMod, "chatapps.edit"},
	{"wa-numbers", "WhatsApp numbers", "phone", "/whatsapp-numbers", "Messages", "WhatsApp", "meta", "meta.edit"},
	{"chat-links", "Chat links", "globe", "/chat-links", "Messages", "", "meta|" + appsMod, "meta.edit"},
	{"chat-forms", "Customer forms", "form", "/customer-forms", "Messages", "WhatsApp", "meta", "meta.edit"},
	{"form-answers", "Form answers", "list", "/form-answers", "Messages", "WhatsApp", "meta", "inbox.view"},
	{"chat-products", "Meta catalogue", "tag", "/chat-products", "Messages", "WhatsApp", "meta", "inbox.view"},
	{"wa-calls", "Call numbers", "phone", "/whatsapp-calls", "Messages", "WhatsApp calls", "meta+calls", "meta.edit"},
	{"call-permissions", "Call permissions", "shield", "/call-permissions", "Messages", "WhatsApp calls", "meta+calls", "inbox.view"},
	{"r-messages", "Message report", "chart", "/reports/messages", "Messages", "Reports", chatMod, "reports.view"},
	{"r-chat-flows", "Chat flow report", "chart", "/reports/chat-flows", "Messages", "Reports", chatMod, "reports.view"},
	{"r-webchat", "Website chat report", "chart", "/reports/website-chat", "Messages", "Reports", webMod, "reports.view"},
	{"r-chat-apps", "Chat app report", "chart", "/reports/chat-apps", "Messages", "Reports", appsMod, "reports.view"},
	{"r-whatsapp", "WhatsApp report", "chart", "/reports/whatsapp", "Messages", "Reports", "meta", "reports.view"},
	{"r-wa-calls", "WhatsApp call report", "chart", "/reports/whatsapp-calls", "Messages", "Reports", "meta+calls", "reports.view"},

	{"marketing-plans", "Marketing plans", "target", "/marketing-plans", "Marketing", "Plan", mktMod, mktView},
	{"marketing-calendar", "Marketing calendar", "calendar", "/marketing-calendar", "Marketing", "Plan", mktMod, mktView},
	{"approvals", "Approvals", "check", "/approvals", "Marketing", "Plan", mktMod, mktView + "|marketing.approve"},
	{"marketing-costs", "Marketing costs", "coins", "/marketing-costs", "Marketing", "Plan", mktMod, mktView},
	{"comparisons", "Comparison groups", "split", "/comparison-groups", "Marketing", "Plan", mktMod, mktView},
	{"marketing-days", "Sales days", "star", "/marketing-days", "Marketing", "Plan", mktMod, mktView},
	{"email-campaigns", "Email campaigns", "mail", "/email-campaigns", "Marketing", "Campaigns", smsMod, "outreach.view"},
	{"email-designs", "Email designs", "image", "/email-designs", "Marketing", "Campaigns", smsMod, "outreach.view"},
	{"sms-campaigns", "SMS campaigns", "chat", "/sms-campaigns", "Marketing", "Campaigns", smsMod, "outreach.view"},
	{"push-campaigns", "Notification campaigns", "bell", "/push-campaigns", "Marketing", "Notifications", smsMod, "outreach.view"},
	{"push-people", "Subscribers", "users", "/push-subscribers", "Marketing", "Notifications", smsMod, "outreach.view"},
	{"push-log", "Sent notifications", "list", "/sent-notifications", "Marketing", "Notifications", smsMod, "outreach.view"},
	{"push-setup", "Notification setup", "settings", "/notification-setup", "Marketing", "Notifications", smsMod, "outreach.edit"},
	{"telegram-campaigns", "Chat app campaigns", "chat", "/telegram-campaigns", "Marketing", "Campaigns", smsMod + "+" + appsMod, "outreach.view"},
	{"robo-calls", "Robo calls", "phone", "/robo-calls", "Marketing", "Campaigns", smsMod, "outreach.view"},
	{"reminders", "Reminders", "bell", "/reminders", "Marketing", "Campaigns", smsMod, "outreach.view"},
	{"landing-pages", "Landing pages", "globe", "/landing-pages", "Marketing", "Campaigns", smsMod, "outreach.view"},
	{"websites", "Websites", "globe", "/websites", "Marketing", "Website", smsMod, "outreach.view"},
	{"pop-ups", "Pop-ups", "image", "/pop-ups", "Marketing", "Website", smsMod, "outreach.view"},
	{"visitors", "Visitors", "users", "/visitors", "Marketing", "Website", smsMod, "outreach.view"},
	{"carts", "Carts", "bag", "/carts", "Marketing", "Website", smsMod, "outreach.view"},
	{"coupons", "Coupons", "tag", "/coupons", "Marketing", "Shop", smsMod, "outreach.view"},
	{"product-waits", "Waiting for products", "bell", "/waiting-for-products", "Marketing", "Shop", smsMod, "outreach.view"},
	{"marketing-shops", "Shops", "store", "/marketing-shops", "Marketing", "Shop", smsMod, "outreach.edit"},
	{"marketing-products", "Shop products", "tag", "/marketing-products", "Marketing", "Shop", smsMod, "outreach.view"},
	{"sms-log", "SMS messages", "list", "/sms-messages", "Marketing", "SMS", smsMod, "outreach.view"},
	{"sms-services", "SMS services", "plug", "/sms-services", "Marketing", "SMS", smsMod, "outreach.edit"},
	{"rcs-senders", "RCS senders", "image", "/rcs-senders", "Marketing", "SMS", smsMod, "outreach.edit"},
	{"segments", "Customer groups", "users", "/customer-groups", "Marketing", "People", "meta|outreach", "meta.edit|outreach.edit"},
	{"customer-value", "Customer value", "star", "/customer-value", "Marketing", "People", pointMod + "|robocall", "outreach.view|meta.edit|settings.edit|reports.view"},
	{"points", "Points", "target", "/points", "Marketing", "People", pointMod, pointView},
	{"broadcasts", "Broadcasts", "send", "/broadcasts", "Marketing", "Broadcasts", "meta", "meta.edit"},
	{"sequences", "Message series", "list", "/message-series", "Marketing", "Broadcasts", "meta|outreach", "meta.edit|outreach.edit"},
	{"templates", "Templates", "file", "/templates", "Marketing", "Broadcasts", "meta", "meta.edit"},
	{"surveys", "Surveys", "form", "/surveys", "Marketing", "What customers say", mktMod, "outreach.view|meta.edit"},
	{"survey-answers", "Survey answers", "list", "/survey-answers", "Marketing", "What customers say", mktMod, "outreach.view|meta.edit"},
	{"shop-reviews", "Reviews", "star", "/reviews", "Marketing", "What customers say", mktMod, "outreach.view|meta.edit"},
	{"mentions", "Mentions", "chat", "/mentions", "Marketing", "What customers say", "meta", "inbox.view"},
	{"rewards", "Rewards program", "coins", "/rewards-program", "Marketing", "Loyalty", mktMod, "outreach.view|meta.edit"},
	{"reward-gifts", "Gifts", "bag", "/reward-gifts", "Marketing", "Loyalty", mktMod, "outreach.view|meta.edit|rewards.give"},
	{"reward-levels", "Levels", "chart", "/reward-levels", "Marketing", "Loyalty", mktMod, "outreach.view|meta.edit"},
	{"reward-members", "Members", "users", "/reward-members", "Marketing", "Loyalty", mktMod, "outreach.view|meta.edit|rewards.give"},
	{"reward-history", "Points history", "list", "/reward-history", "Marketing", "Loyalty", mktMod, "outreach.view|meta.edit|rewards.give"},
	{"reward-friends", "Friends", "heart", "/reward-friends", "Marketing", "Loyalty", mktMod, "outreach.view|meta.edit"},
	{"articles", "Articles", "file", "/articles", "Marketing", "Blog", mktMod, blogSee},
	{"blog-topics", "Blog topics", "tag", "/blog-topics", "Marketing", "Blog", mktMod, blogSee},
	{"blog-authors", "Authors", "users", "/blog-authors", "Marketing", "Blog", mktMod, blogSee},
	{"blog-moves", "Old addresses", "refresh", "/old-addresses", "Marketing", "Blog", mktMod, blogSee},
	{"blog-import", "Bring in articles", "download", "/bring-in-articles", "Marketing", "Blog", mktMod, blogEdit},
	{"blog-setup", "Blog setup", "gear", "/blog-setup", "Marketing", "Blog", mktMod, blogEdit},
	{"search", "Google search", "search", "/google-search", "Marketing", "Being found", mktMod, blogSee},
	{"search-words", "Search words", "tag", "/search-words", "Marketing", "Being found", mktMod, blogSee},
	{"search-pages", "Pages at Google", "file", "/search-pages", "Marketing", "Being found", mktMod, blogSee},
	{"ai-answers", "Answers of AI", "star", "/ai-answers", "Marketing", "Being found", mktMod, blogSee},
	{"site-check", "Website check", "check", "/website-check", "Marketing", "Being found", mktMod, blogSee},
	{"search-setup", "Search setup", "gear", "/search-setup", "Marketing", "Being found", mktMod, blogEdit},
	{"events", "Events", "calendar", "/events", "Marketing", "Events", mktMod, evSee},
	{"event-people", "Registrations", "ticket", "/event-people", "Marketing", "Events", mktMod, evSee + "|events.door"},
	{"event-door", "Check-in", "check", "/event-door", "Marketing", "Events", mktMod, evDoor},
	{"event-page", "Page of all events", "globe", "/event-page", "Marketing", "Events", mktMod, evSee},
	{"topics", "Topics", "tag", "/topics", "Marketing", "Consent", "meta|outreach", "meta.edit|outreach.view"},
	{"choice-page", "Choice page", "users", "/choice-page", "Marketing", "Consent", "meta|outreach", "meta.edit|outreach.view"},
	{"consent-record", "Consent record", "file", "/consent-record", "Marketing", "Consent", "meta|outreach", "meta.edit|outreach.view"},
	{"sending-rules", "Sending rules", "shield", "/sending-rules", "Marketing", "Consent", "meta|outreach", "meta.edit|outreach.view"},
	{"unsubscribed", "Unsubscribed", "ban", "/unsubscribed", "Marketing", "Consent", smsMod, "outreach.view"},
	{"opt-outs", "Opt-outs", "bell", "/opt-outs", "Marketing", "Consent", "meta", "meta.edit"},
	{"posts", "Post calendar", "calendar", "/posts", "Marketing", "Social media", mktMod, postEdit},
	{"channels", "Channels", "plug", "/channels", "Marketing", "Social media", mktMod, postEdit},
	{"post-list", "Published posts", "image", "/published-posts", "Marketing", "Social media", "meta", "meta.edit"},
	{"comments", "Comments", "chat", "/comments", "Marketing", "Social media", "meta", "inbox.view"},
	{"ads", "Ad campaigns", "target", "/ads", "Marketing", "Ads", "meta", "ads.view"},
	{"ad-leads", "Leads from ads", "inbox", "/ad-leads", "Marketing", "Ads", mktMod, netSee},
	{"networks", "Other networks", "plug", "/networks", "Marketing", "Ads", mktMod, netSee},
	{"lead-forms", "Lead forms", "form", "/lead-forms", "Marketing", "Ads", "meta", "ads.view"},
	{"audiences", "Audiences", "users", "/audiences", "Marketing", "Ads", "meta", "ads.view"},
	{"ad-rules", "Ad rules", "bolt", "/ad-rules", "Marketing", "Ads", "meta", "ads.view"},
	{"ad-results", "Results for networks", "send", "/ad-results", "Marketing", "Ads", mktMod, netSee},
	{"r-credit", "What marketing brings", "chart", "/reports/credit", "Marketing", "Reports", mktMod, "reports.view"},
	{"r-rewards", "Rewards and friends", "chart", "/reports/rewards", "Marketing", "Reports", mktMod, "reports.view"},
	{"r-feedback", "What customers say", "chart", "/reports/feedback", "Marketing", "Reports", mktMod, "reports.view"},
	{"r-search", "Search report", "chart", "/reports/search", "Marketing", "Reports", mktMod, "reports.view"},
	{"r-blog", "Blog report", "chart", "/reports/blog", "Marketing", "Reports", mktMod, "reports.view"},
	{"r-events", "Event report", "chart", "/reports/events", "Marketing", "Reports", mktMod, "reports.view"},
	{"r-website", "Website report", "chart", "/reports/website", "Marketing", "Reports", smsMod, "reports.view"},
	{"r-customer-value", "Customer value report", "chart", "/reports/customer-value", "Marketing", "Reports", pointMod + "|robocall", "reports.view"},
	{"r-email", "Email report", "chart", "/reports/email", "Marketing", "Reports", smsMod, "reports.view"},
	{"r-sms", "SMS report", "chart", "/reports/sms", "Marketing", "Reports", smsMod, "reports.view"},
	{"r-telegram", "Chat app campaign report", "chart", "/reports/telegram", "Marketing", "Reports", smsMod + "+" + appsMod, "reports.view"},
	{"r-push", "Notification report", "chart", "/reports/push", "Marketing", "Reports", smsMod, "reports.view"},
	{"r-robo", "Robo call report", "chart", "/reports/robo", "Marketing", "Reports", smsMod, "reports.view"},
	{"r-marketing", "Marketing report", "chart", "/reports/marketing", "Marketing", "Reports", "meta", "reports.view"},
	{"r-posts", "Posts report", "chart", "/reports/posts", "Marketing", "Reports", "meta", "reports.view"},
	{"r-ads", "Ads report", "chart", "/reports/ads", "Marketing", "Reports", "meta", "reports.view"},

	{"ai-setup", "Start here", "bolt", "/ai/setup", "AI", "Assistant", "ai", "ai.edit"},
	{"ai-agents", "AI agents", "chat", "/ai/agents", "AI", "Assistant", "ai", "ai.edit"},
	{"ai-try", "Test chat", "form", "/ai/test", "AI", "Assistant", "ai", "ai.edit"},
	{"ai-knowledge", "Knowledge base", "book", "/ai/knowledge", "AI", "Assistant", "ai", "ai.edit"},
	{"ai-questions", "Open questions", "info", "/ai/questions", "AI", "Assistant", "ai", "ai.edit"},
	{"ai-routes", "Who answers what", "branch", "/ai/routing", "AI", "Assistant", "ai", "ai.edit"},
	{"ai-actions", "AI actions", "bolt", "/ai/actions", "AI", "Assistant", "ai", "ai.edit"},
	{"ai-voice", "Voice", "mic", "/ai/voice", "AI", "Assistant", "ai", "ai.edit"},
	{"ai-own", "Own AI accounts", "key", "/ai/accounts", "AI", "Assistant", "ai", "ai.edit"},
	{"phone-agents", "Phone agents", "headset", "/ai/phone-agents", "AI", "Phone calls", phoneMod, "ai.edit"},
	{"ai-calls", "AI calls", "history", "/ai/calls", "AI", "Phone calls", phoneMod, "aicalls.view"},
	{"ai-calls-live", "Live calls", "activity", "/ai/calls-live", "AI", "Phone calls", phoneMod, "aicalls.view"},
	{"chat-services", "Chat services", "list", "/chat-services", "AI", "Selling in chats", sellMod, "meta.edit"},
	{"chat-shops", "Chat shops", "store", "/chat-shops", "AI", "Selling in chats", sellMod, "meta.edit"},
	{"shop-items", "Shop products", "tag", "/shop-products", "AI", "Selling in chats", sellMod, "inbox.view"},
	{"chat-orders", "Chat orders", "bag", "/chat-orders", "AI", "Selling in chats", sellMod, "inbox.view"},
	{"chat-requests", "Bookings and requests", "calendar", "/chat-requests", "AI", "Selling in chats", sellMod, "inbox.view"},
	{"chat-drafts", "Unfinished", "clock", "/unfinished", "AI", "Selling in chats", sellMod, "inbox.view"},
	{"r-ai", "AI report", "chart", "/reports/ai", "AI", "Reports", "ai", "reports.view"},
	{"r-ai-calls", "AI call report", "chart", "/reports/ai-calls", "AI", "Reports", phoneMod, "reports.view"},
	{"r-chat-sales", "Chat sales report", "chart", "/reports/chat-sales", "AI", "Reports", sellMod, "reports.view"},

	{"people", "People", "users", "/people", "Team", "", Core, "users.view"},
	{"teams", "Teams", "users", "/teams", "Team", "", Core, "users.view"},
	{"roles", "Roles", "shield", "/roles", "Team", "", Core, "roles.edit"},
	{"role-pages", "Sidebar of roles", "list", "/role-sidebars", "Team", "", Core, "roles.edit"},
	{"who-is-here", "Who is here", "activity", "/who-is-here", "Team", "Working hours", Core, "time.edit"},
	{"time-sheets", "Time sheets", "columns", "/time-sheets", "Team", "Working hours", Core, "time.edit"},
	{"time-fixes", "Corrections", "edit", "/time-corrections", "Team", "Working hours", Core, "time.edit"},
	{"time-people", "Contracts and pay", "users", "/contracts", "Team", "Working hours", Core, "time.setup"},
	{"time-setup", "Time clock settings", "gear", "/time-clock-settings", "Team", "Working hours", Core, "time.setup"},
	{"commissions", "All commissions", "coins", "/commissions", "Team", "Commission", commMods, "commissions.view"},
	{"comm-plans", "Commission plans", "gear", "/commission-plans", "Team", "Commission", commMods, "commissions.edit"},
	{"shifts", "Week plan", "calendar", "/shifts", "Team", "Planning", Core, "users.view"},
	{"forecast", "Staff forecast", "activity", "/staff-forecast", "Team", "Planning", "calls", "plan.edit"},
	{"leave", "Leave and swaps", "check", "/leave", "Team", "Planning", Core, "plan.edit"},
	{"shift-kinds", "Shift types", "clock", "/shift-types", "Team", "Planning", Core, "plan.edit"},
	{"leave-kinds", "Leave types", "list", "/leave-types", "Team", "Planning", Core, "plan.edit"},
	{"plan-days", "Special days", "flag", "/special-days", "Team", "Planning", Core, "plan.edit"},
	{"plan-setup", "Planning settings", "gear", "/planning-settings", "Team", "Planning", Core, "plan.edit"},
	{"practice", "Practise", "headset", "/practice", "Team", "Practice", drillMod, "practice.use"},
	{"practice_cases", "Practice cases", "file", "/practice-cases", "Team", "Practice", drillMod, "practice.edit"},
	{"practice_plans", "Practice tasks", "check", "/practice-tasks", "Team", "Practice", drillMod, "practice.edit"},
	{"practice-results", "Practice results", "star", "/practice-results", "Team", "Practice", drillMod, "practice.edit"},
	{"breaks", "Breaks", "pause", "/breaks", "Team", "Planning", Core, "settings.edit"},
	{"board-setup", "Leaderboard setup", "star", "/leaderboard-setup", "Team", "Planning", Core, "settings.edit"},
	{"r-hours", "Hours report", "chart", "/reports/hours", "Team", "Reports", Core, "time.edit"},
	{"r-commissions", "Commission report", "chart", "/reports/commissions", "Team", "Reports", commMods, "commissions.view"},
	{"r-practice", "Practice report", "chart", "/reports/practice", "Team", "Reports", drillMod, "reports.view"},
	{"r-attendance", "Attendance report", "chart", "/reports/attendance", "Team", "Reports", "calls|dialer", "reports.view"},

	{"ask", "Ask your data", "chat", "/ask", "Reports", "", askMod, "reports.ask"},
	{"journeys", "Customer journeys", "flow", "/journeys", "Reports", "", journeyMods, "reports.view"},
	{"customer-paths", "Ways to the sale", "route", "/customer-paths", "Reports", "", journeyMods, "reports.view"},
	{"r-journeys", "Journey report", "chart", "/reports/journeys", "Reports", "", journeyMods, "reports.view"},
	{"report-boards", "Dashboards", "grid", "/dashboards", "Reports", "", "reports|crm|calls|telephony|flows|dialer|robocall|meta|webchat|chatapps|outreach|ai|fax|video", "reports.view"},
	{"own-reports", "Own reports", "chart", "/own-reports", "Reports", "", "reports|crm|calls|telephony|flows|dialer|robocall|meta|webchat|chatapps|outreach|ai|fax|video", "reports.view"},
	{"report-mails", "Reports by email", "mail", "/reports-by-email", "Reports", "", "reports|crm|calls|telephony|flows|dialer|robocall|meta|webchat|chatapps|outreach|ai|fax|video", "reports.mail"},
	{"data_words", "Words of your company", "tag", "/data-words", "Reports", "", askMod, "reports.ask"},

	{"settings", "Company settings", "gear", "/settings", "Settings", "Company", Core, "settings.edit"},
	{"talk-setup", "Team chat settings", "talk", "/team-chat-settings", "Settings", "Company", Core, "settings.edit"},
	{"alert-rules", "Alert rules", "bell", "/alert-rules", "Settings", "Company", "calls|dialer|meta|telephony|robocall|outreach", "settings.edit"},
	{"your-brand", "Your brand", "star", "/your-brand", "Settings", "Company", Core, "settings.edit"},
	{"mail", "Mail server", "mail", "/mail-server", "Settings", "Company", Core, "settings.edit"},
	{"mail-domains", "Sending domains", "check", "/sending-domains", "Settings", "Company", Core, "settings.edit|outreach.edit"},
	{"emails", "Sent emails", "send", "/sent-emails", "Settings", "Company", Core, "settings.edit"},
	{"mail-blocked", "Blocked addresses", "ban", "/blocked-addresses", "Settings", "Company", Core, "settings.edit|outreach.view"},
	{"provider-help", "Help from provider", "chat", "/provider-help", "Settings", "Provider", Core, helpPerm},
	{"provider-access", "Provider access", "key", "/provider-access", "Settings", "Provider", Core, accessPerm},
	{"signin-rules", "Sign-in rules", "shield", "/sign-in-rules", "Settings", "Security", Core, "security.edit"},
	{"signin-ways", "Company sign-in", "key", "/company-sign-in", "Settings", "Security", Core, "security.edit"},
	{"devices", "People and devices", "users", "/people-and-devices", "Settings", "Security", Core, "security.edit"},
	{"audit", "Audit log", "list", "/audit", "Settings", "Security", Core, "audit.view"},
	{"bin", "Recycle bin", "trash", "/recycle-bin", "Settings", "Data of customers", Core, "bin.use"},
	{"imports", "Imports", "upload", "/imports", "Settings", "Data of customers", Core, importSee},
	{"company-copy", "Copy of all data", "download", "/copy-of-all-data", "Settings", "Data of customers", Core, copyPerm},
	{"data-requests", "Data requests", "clipboard", "/data-requests", "Settings", "Data of customers", Core, privacyEdit},
	{"privacy-page", "Rules and page", "file", "/data-request-rules", "Settings", "Data of customers", Core, privacyEdit},
	{"data-keep", "How long data stays", "clock", "/how-long-data-stays", "Settings", "Data of customers", Core, privacyEdit},
	{"erasures", "Proof of deletion", "check", "/proof-of-deletion", "Settings", "Data of customers", Core, privacyEdit},
	{"currencies", "Currencies", "coins", "/currencies", "Settings", "Money", Core, "settings.edit"},
	{"billing", "Balance and usage", "card", "/billing", "Settings", "Money", Core, "billing.view"},
	{"your-plan", "Your plan", "box", "/your-plan", "Settings", "Money", Core, "invoices.view"},
	{"invoices", "Invoices", "file", "/invoices", "Settings", "Money", Core, "invoices.view"},
	{"record-types", "Record types", "box", "/record-types", "Settings", "Build your own", Core, "settings.edit"},
	{"workflows", "All workflows", "route", "/workflows", "Settings", "Build your own", Core, "api.edit|flows.view|outreach.view|campaigns.view"},
	{"automations", "Automations", "bolt", "/automations", "Settings", "Build your own", Core, "api.edit"},
	{"automation-log", "Automation log", "history", "/automation-log", "Settings", "Build your own", Core, "api.edit"},
	{"connect", "Connect other tools", "branch", "/connect", "Settings", "Connections", Core, "api.edit"},
	{"crm-links", "Other CRMs", "refresh", "/crm-connections", "Settings", "Connections", Core, "api.edit"},
	{"crm-log", "Sync log", "list", "/sync-log", "Settings", "Connections", Core, "api.edit"},
	{"sdk", "Dialer for your site", "code", "/dialer-sdk", "Settings", "Connections", "calls|dialer", "api.edit"},
	{"webhooks", "Webhooks", "plug", "/webhooks", "Settings", "Connections", Core, "api.edit"},
	{"keys", "API keys", "key", "/api-keys", "Settings", "Connections", Core, "api.edit"},
	{"feeds", "Live data", "columns", "/live-data", "Settings", "Connections", Core, "api.edit"},
	{"api-guide", "API guide", "book", "/api-guide", "Settings", "Connections", Core, "api.edit"},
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

// menuFor is the sidebar of a company, before the rights of a person. The pages of a group that the company does not have move to
// the module that brings them: the lines of a company that only dials are part of its auto dialer.
func (id *Ident) menuFor() []MenuItem {
	first := func(l ...string) string { // module, group, module, group...
		for i := 0; i+1 < len(l); i += 2 {
			if id.moduleOn(l[i]) {
				return l[i+1]
			}
		}
		return l[len(l)-1]
	}
	calls := first("calls", "Call centre", "telephony", "Phone system", "dialer", "Auto dialer", "robocall", "Orders", "flows", "Phone system", smsMod, "Marketing", "reports", "Call centre", "Settings")
	out, late := []MenuItem{}, []MenuItem{}
	for _, m := range Menu {
		if !id.moduleOn(m.Module) {
			continue
		}
		switch {
		case m.Key == "hours" && !id.moduleOn("telephony|flows"):
			m.Group, m.Part = "Settings", "Company"
			late = append(late, m)
			continue
		case m.Group == "Call centre" && calls != "Call centre":
			if m.Group = calls; m.Part == "Live" && !id.moduleOn("dialer") {
				m.Part = "Calls"
			}
		case m.Group == "Sales" && !id.moduleOn("crm"), m.Key == "dnc" && !id.moduleOn("dialer"):
			m.Group, m.Part = "Marketing", "People"
		case m.Group == "Marketing" && !id.moduleOn("meta|outreach") && slices.Contains([]string{"customer-value", "points", "r-customer-value"}, m.Key): // without marketing they belong to selling, or to the orders
			m.Group = map[bool]string{true: "Sales", false: "Orders"}[id.moduleOn("crm")]
			if m.Key != "r-customer-value" {
				m.Part = map[bool]string{true: "Setup", false: "Customers"}[m.Key == "points"]
			}
		case m.Part == "Selling in chats" && !id.moduleOn("ai"):
			m.Group = "Messages"
		}
		out = append(out, m)
	}
	out = append(out, late...)
	// Pages that moved join the group they belong to now, and its reports stay last. The groups keep their usual order.
	at, part := map[string]int{}, map[string]int{}
	for i, m := range Menu {
		if _, ok := at[m.Group]; !ok {
			at[m.Group] = i
		}
	}
	at["Phone system"] = at["Call centre"]
	for i, m := range out {
		if _, ok := at[m.Group]; !ok {
			at[m.Group] = i
		}
		if k := m.Group + "/" + m.Part; m.Part == "Reports" {
			part[k] = len(out)
		} else if _, ok := part[k]; !ok {
			part[k] = i
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Group != b.Group {
			return at[a.Group] < at[b.Group]
		}
		return part[a.Group+"/"+a.Part] < part[b.Group+"/"+b.Part]
	})
	return out
}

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
		if m.Key != Core && m.Key != sellerMod { // a reseller is made under Resellers, no plan brings it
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
	{"Supervisor", "Runs the floor and campaigns.", []string{helpPerm, "talk.use", "talk.manage", "bin.use", "users.view", "plan.edit", "time.edit", "practice.use", "practice.edit", "contacts.view", "contacts.edit", roadSee, roadEdit, projSee, projEdit, "deals.view", "deals.edit", "papers.view", "papers.edit", "bills.view", "bills.edit", "tickets.view", "tickets.edit", "agent.use", "floor.view", "floor.monitor", "floor.control", "queues.view", "callbacks.view", "callcentre.edit", "campaigns.view", "campaigns.edit", "orders.view", "inbox.view", "inbox.reply", "payments.view", "payments.check", "parcels.view", "parcels.edit", "returns.view", "returns.edit", "fax.view", "fax.send", "video.view", "video.host", "video.edit", "ai.use", "aicalls.view", "reports.view", "reports.build", "reports.ask", "reports.mail", "calls.view", "recordings.listen", "flows.view"}},
	{"Agent", "Takes calls and works contacts.", []string{"talk.use", "practice.use", "contacts.view", "contacts.edit", roadSee, projSee, "deals.view", "deals.edit", "papers.view", "papers.edit", "bills.view", "tickets.view", "tickets.edit", "agent.use", "callbacks.view", "orders.view", "inbox.view", "inbox.reply", "payments.view", "parcels.view", "returns.view", "fax.view", "fax.send", "video.view", "video.host", "ai.use"}},
}

// arrange puts the pages into the order that a role chose. Only the order inside a part is theirs, so that groups stay together.
func arrange(l []MenuItem, order []string, keep func(MenuItem) bool) []MenuItem {
	at, spot := map[string]int{}, map[string]int{}
	for i, k := range order {
		at[k] = i + 1
	}
	out := []MenuItem{}
	for i, m := range l {
		if keep(m) {
			out = append(out, m)
		}
		if k := m.Group + "/" + m.Part; spot[k] == 0 {
			spot[k] = i + 1
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if x, y := spot[a.Group+"/"+a.Part], spot[b.Group+"/"+b.Part]; x != y {
			return x < y
		}
		x, y := at[a.Key], at[b.Key] // a page that the role does not know yet comes after the others
		return x != 0 && (y == 0 || x < y)
	})
	return out
}

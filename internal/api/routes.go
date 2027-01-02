package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/tts"
)

func (s *Server) changed(resource string, company int64) {
	if s.PBX != nil {
		s.PBX.Changed(resource, company)
	}
	if resource == "plan" || resource == "leaves" || resource == "shifts" { // everybody has a schedule
		s.Hub.ToPerm(company, "", "changed", M{"res": "plan"})
		return
	}
	if resource == "outreach" && s.Hub != nil { // the same event as for robo calls
		s.Hub.ToPerm(company, "outreach.view", "outreach", M{})
		return
	}
	if (isOwnType(resource) || resource == "record_files" || resource == "clock" || resource == "comm_lines") && s.Hub != nil { // no more than its name
		s.Hub.ToPerm(company, "", "changed", M{"res": resource})
		return
	}
	// Lists are open while customers, shops and the AI change them. The page gets the name and loads again.
	perm := openLists[resource]
	if res := resources[resource]; res != nil && !res.Platform && !noisy[resource] {
		perm = res.View
	}
	if perm != "" && s.Hub != nil {
		s.Hub.ToPerm(company, perm, "changed", M{"res": resource})
	}
}

// openLists are lists without a resource of their own, and who sees them.
var openLists = map[string]string{"bin": binSee, "mail_in": "contacts.view", "portal_people": "contacts.view", "devices": "security.edit", "seo": blogSee, "mkt_checks": "outreach.view|meta.edit|marketing.approve", "posts": postEdit}

// noisy lists change all the time, or have an event of their own.
var noisy = map[string]bool{"calls": true, "carts": true, "visitors": true}

func (s *Server) Convert(ctx context.Context, in, out string) error { return tts.Convert(ctx, in, out) }
func (s *Server) AudioSeconds(path string) float64                  { return tts.Seconds(path) }

func (s *Server) health(w http.ResponseWriter, r *http.Request) error {
	if err := s.DB.Sys.Ping(r.Context()); err != nil {
		writeJSON(w, 503, M{"ok": false})
		return nil
	}
	writeJSON(w, 200, M{"ok": true, "asterisk": s.PBX != nil && s.PBX.Online()})
	return nil
}

// schema describes every screen that is a list with a form.
// stepNeeds are the lists that a step of a call flow points to. Without them, the step is not offered.
var stepNeeds = map[string]string{"queue": "queues", "load": "queues", "callback": "queues", "extension": "extensions", "directory": "extensions", "group": "ring_groups", "hours": "schedules", "contact": "contacts", "save_contact": "contacts", "tag": "contacts", "ai": "phone_agents", "whatsapp": "wa_templates", "ticket": "tickets", "order": "orders"}

func (id *Ident) stepOn(typ string) bool {
	res := resources[stepNeeds[typ]]
	if res == nil || res.View == "" {
		return res == nil || id.hasRes(res)
	}
	on := false
	for _, perm := range strings.Split(res.View, "|") { // one of them is enough
		on = on || id.moduleOn(permModule[perm])
	}
	return on && id.hasRes(res)
}

func (s *Server) schema(r *http.Request, id *Ident) (any, error) {
	out := M{}
	for n, res := range resources {
		if res.Platform && id.Super || !res.Platform && id.Company != 0 && id.Can(res.View) && id.hasRes(res) {
			out[n] = M{"def": id.fields(res), "can_edit": res.Platform || id.Can(res.Edit)}
		}
	}
	mods, events, scopes := id.mods(), []string{}, []string{}
	for _, e := range WebhookEvents {
		if allows(mods, eventInfo[e].module) {
			events = append(events, e)
		}
	}
	for _, x := range scopeNames {
		if allows(mods, scopeModule[x]) {
			scopes = append(scopes, x)
		}
	}
	nodes := []M{}
	for _, n := range flow.Specs {
		nodes = append(nodes, M{"type": n.Type, "label": n.Label, "group": n.Group, "hint": n.Hint, "ports": n.Ports, "off": n.Needs != "" && !id.moduleOn(n.Needs) || !id.stepOn(n.Type)})
	}
	own := []customField{}
	if id.Company != 0 {
		types, _ := s.recordTypes(r.Context(), id.Company)
		for i := range types {
			if see, edit := types[i].may(id); see {
				out[types[i].Key] = M{"def": types[i].resource(id), "can_edit": edit, "type": types[i]}
			}
		}
		if res := s.withTypes(id, resources["custom_fields"], types); id.Can(res.View) && id.hasRes(res) {
			out["custom_fields"] = M{"def": res, "can_edit": id.Can(res.Edit)}
		}
		if l, err := s.customFields(r.Context(), s.DB.Sys, id.Company); err == nil && l != nil {
			own = l
		}
	}
	return M{"own": own, "resources": out, "flow_nodes": nodes, "flow_fields": FlowFields, "events": events, "loud": loud, "bin": binKinds, "scopes": scopes, "actions": automationActions}, nil
}

func (s *Server) routes() {
	h := s.handle
	s.public("GET /healthz", s.health)
	s.public("POST /api/auth/login", s.login)
	s.public("POST /api/auth/refresh", s.refresh)
	s.public("POST /api/auth/logout", s.logout)
	s.signinRoutes()
	s.mailRoutes()
	s.mailboxRoutes()
	s.safeRoutes()
	s.consentRoutes()
	s.privacyRoutes()
	s.quoteRoutes()
	s.paperRoutes()
	s.faxRoutes()
	s.videoRoutes()
	s.priceRoutes()
	s.exchangeRoutes()
	s.customerBillRoutes()
	s.siteRoutes()
	s.webRoutes()
	s.appRoutes()
	s.lineRoutes()
	s.brandRoutes()
	s.billRoutes()
	s.signupRoutes()
	s.crmRoutes()
	s.newsRoutes()
	s.leadRoutes()
	s.writeRoutes()
	s.meetingRoutes()
	s.bookingRoutes()
	s.ticketRoutes()
	s.ticketTimeRoutes()
	s.startRoutes()
	s.callLinkRoutes()
	s.reportRoutes()
	s.askRoutes()
	s.drillRoutes()
	s.journeyRoutes()
	s.callerRoutes()
	s.visitRoutes()
	s.projectRoutes()
	s.callTextRoutes()
	s.planRoutes()
	s.boardRoutes()
	s.alertRoutes()
	s.viewRoutes()
	s.recordRoutes()
	s.autoRoutes()
	h("GET /api/deals/{id}/moves", "deals.view", s.dealMoves)
	h("GET /api/organizations/{id}/view", "contacts.view", s.organization)
	s.public("GET /api/ws", s.ws)
	s.public("GET /sip-ws", s.sipWS)

	h("GET /api/me", "self", s.me)
	h("POST /api/me/password", "self", s.changePassword)
	h("POST /api/me/totp", "self", s.totpStart)
	h("PUT /api/me/totp", "self", s.totpSet)
	h("PUT /api/me/prefs", "self", s.savePrefs)
	h("GET /api/schema", "self", s.schema)

	// platform
	h("GET /api/platform/stats", "super", s.platformStats)
	h("GET /api/platform/catalog", "self", func(r *http.Request, id *Ident) (any, error) {
		menu := Menu
		if id.Company != 0 { // the pages this company has, for the sidebar of its roles
			menu = s.ownMenu(r.Context(), id)
		}
		return M{"modules": Catalog, "menu": menu, "brings": brings}, nil
	})
	h("POST /api/platform/companies", "super", s.createCompany)
	h("POST /api/platform/companies/{id}/open", "super", s.actAs)
	h("GET /api/platform/companies/{id}", "super", s.companyPage)
	h("POST /api/platform/companies/{id}/people", "super", s.companyPerson)
	h("GET /api/platform/asterisk", "super", s.astList)
	h("GET /api/platform/asterisk/{table}", "super", s.astRows)
	h("POST /api/platform/asterisk/{table}", "super", s.astSave)
	h("DELETE /api/platform/asterisk/{table}", "super", s.astDelete)
	h("POST /api/platform/asterisk/{table}/reload", "super", s.astReload)
	h("GET /api/platform/live-queues", "super", s.liveQueues)
	h("POST /api/platform/live-queues", "super", s.queueAction)
	h("GET /api/platform/health", "super", s.phoneHealth)
	h("POST /api/platform/health/route", "super", s.healthRoute)
	h("POST /api/platform/health/call", "super", s.healthCall)
	h("POST /api/platform/health/end-lines", "super", s.healthEndLines)
	h("GET /api/platform/numbers", "super", s.platformNumbers)
	h("POST /api/platform/numbers", "super", s.platformNumberSave)
	h("DELETE /api/platform/numbers/{id}", "super", s.platformNumberDelete)
	h("POST /api/platform/numbers/add", "super", s.numbersAdd)
	h("POST /api/platform/numbers/assign", "super", s.numbersAssign)
	h("GET /api/platform/carriers/{id}", "super", s.carrier)
	h("PUT /api/platform/carriers/{id}/companies", "super", s.carrierCompanies)

	// generic lists and forms
	h("GET /api/r/{res}", "self", s.list)
	h("POST /api/r/{res}", "self", s.save)
	h("GET /api/r/{res}/{id}", "self", s.get)
	h("PATCH /api/r/{res}/{id}", "self", s.save)
	h("DELETE /api/r/{res}/{id}", "self", s.remove)
	h("GET /api/lookup/{res}", "self", s.lookup)
	h("GET /api/search", "", s.search)

	// agent desk and calls
	h("GET /api/desk", "agent.use", s.desk)
	h("POST /api/desk/phone", "agent.use", s.phone)
	h("POST /api/desk/state", "agent.use", s.setState)
	h("POST /api/desk/dial", "agent.use", s.dial)
	h("PUT /api/desk/forwarding", "agent.use", s.forwarding)
	h("GET /api/missed", "callbacks.view", s.missed)
	h("GET /api/desk/directory", "agent.use", s.directory)
	h("POST /api/desk/preview/{id}", "agent.use", s.previewNext)
	h("DELETE /api/desk/preview/{entry}", "agent.use", s.previewSkip)
	h("GET /api/floor", "floor.view", func(r *http.Request, id *Ident) (any, error) { return s.PBX.Floor(r.Context(), id.Company) })
	h("POST /api/floor/agents/{user}/state", "floor.control", s.setState)
	h("POST /api/queue/calls/{id}", "floor.control", s.queueCall)
	h("POST /api/rooms/{id}/act", "floor.control", s.roomAct)
	h("GET /api/queue/{id}/today", "floor.view", s.queueToday)
	h("GET /api/queue-agents", "queues.view", s.queueAgents)
	h("PUT /api/queue-agents", "", s.queueAgentSet)
	h("PUT /api/desk/queues", "agent.use", s.deskQueue)
	h("GET /api/calls", "", s.callList)
	h("GET /api/calls/{id}", "", s.callGet)
	h("POST /api/calls/{id}/act", "", s.act)
	h("POST /api/calls/{id}/monitor", "floor.monitor", s.monitor)
	h("POST /api/calls/{id}/wrapup", "agent.use", s.wrapup)
	h("GET /api/recordings/{id}/audio", "", s.recordingAudio)
	h("GET /api/recording-rules", "telephony.view", s.recRules)
	h("PUT /api/recording-rules", "telephony.edit", s.recRulesSet)
	h("GET /api/recording-pauses", "calls.view", s.recPauses)
	h("POST /api/trunks/{id}/tls", "telephony.edit", s.trunkTLS)
	h("POST /api/platform/trunks/{id}/tls", "super", s.trunkTLS)
	h("DELETE /api/recordings/{id}", "recordings.delete", s.recordingDelete)
	h("GET /api/telephony/status", "telephony.view", s.telephonyStatus)
	h("GET /api/telephony/health", "telephony.view", s.phoneHealth)
	h("POST /api/telephony/health/route", "telephony.view", s.healthRoute)
	h("POST /api/telephony/health/call", "telephony.edit", s.healthCall)
	s.phoneRoutes(h)
	s.public("GET /p/{token}/{file...}", s.setupFile)
	h("POST /api/audio/upload", "telephony.edit", s.audioUpload)
	h("POST /api/audio/tts", "telephony.edit", s.audioTTS)
	h("GET /api/audio/{id}/play", "", s.audioPlay)

	// call flows
	h("POST /api/flows/check", "flows.edit", s.flowCheck)
	h("POST /api/flows/simulate", "flows.view", s.flowSimulate)
	h("POST /api/flows/{id}/publish", "flows.edit", s.flowPublish)
	h("GET /api/flows/{id}/versions", "flows.view", s.flowVersions)
	h("GET /api/flows/{id}/tests", "flows.view", s.flowTestList)
	h("POST /api/flows/{id}/tests", "flows.edit", s.flowTestSave)
	h("POST /api/flows/{id}/tests/run", "flows.view", s.flowTestRun)
	h("DELETE /api/flow-tests/{id}", "flows.edit", s.flowTestDrop)
	h("GET /api/flows/{id}/traffic", "flows.view", s.flowTraffic)
	h("GET /api/flows/{id}/uses", "flows.view", s.flowUses)

	// CRM and campaigns
	h("GET /api/contacts/{id}/timeline", "contacts.view", s.timeline)
	h("GET /api/contacts/duplicates", "contacts.edit", s.duplicates)
	h("POST /api/contacts/merge", "contacts.edit", s.merge)
	h("POST /api/contacts/import", "contacts.edit", s.importContacts)
	h("GET /api/contacts/export", "contacts.export", s.exportContacts)
	h("GET /api/lists/{res}/export", "lists.export|contacts.export", s.listExport)
	h("GET /api/lists/{res}/import", "", s.listForm)
	h("POST /api/lists/{res}/import", "", s.fileImport)
	h("POST /api/sheet", importSee, s.sheetRead)
	h("GET /api/list-imports", importSee, s.listImports)
	h("GET /api/list-imports/{id}", importSee, func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.oneImport(r.Context(), id, n)
	})
	h("GET /api/list-imports/{id}/rest", importSee, s.importRest)
	h("POST /api/list-imports/{id}/undo", importSee, s.importUndo)
	h("GET /api/company-copies", copyPerm, s.companyCopies)
	h("POST /api/company-copies", copyPerm, s.copyStart)
	h("PUT /api/company-copies/setup", copyPerm, s.copySetup)
	h("POST /api/company-copies/{id}/open", copyPerm, s.copyOpen)
	h("DELETE /api/company-copies/{id}", copyPerm, s.copyStop)
	s.public("GET /api/company-copy/{key}", s.copyGet)
	h("POST /api/campaigns/{id}/act/{act}", "campaigns.edit", s.campaignAct)
	h("GET /api/campaigns/{id}/stats", "campaigns.view", s.campaignStats)

	// insight and settings
	h("GET /api/home", "", s.home)
	h("GET /api/reports/{kind}", "reports.view", s.reportData)
	h("PUT /api/company", "settings.edit", s.settingsSave)
	h("GET /api/integrations/callback-secret", "api.edit", s.callbackSecretGet)
	h("POST /api/webhooks/{id}/test", "api.edit", s.webhookTest)
	h("POST /api/deliveries/{id}/retry", "api.edit", s.deliveryRetry)
	h("POST /api/orders/test", "orders.edit", s.orderTest)
	h("POST /api/orders/{id}/retry", "orders.edit", s.orderRetry)

	// money
	h("POST /api/platform/decks/{id}/import", "super", s.ratesImport)
	h("POST /api/platform/rates/try", "super", s.rateTry)
	h("GET /api/platform/margin", "super", s.margin)
	s.both("GET /companies/{id}/ledger", s.companyLedger)
	s.both("POST /companies/{id}/money", s.companyMoney)
	h("GET /api/billing", "billing.view", s.billing)
	h("GET /api/billing/charges", "billing.view", s.charges)

	s.clientRoutes()
	s.metaRoutes()
	s.chatRoutes()
	s.whatsappRoutes()
	s.waCallRoutes()
	s.richRoutes()
	s.shopRoutes()
	s.moreShopRoutes()
	s.clockRoutes()
	s.commRoutes()
	s.serviceRoutes()
	s.paymentRoutes()
	s.parcelRoutes()
	s.caseRoutes()
	s.casePageRoutes()
	s.returnRoutes()
	s.smsRoutes()
	s.outreachRoutes()
	s.marketingRoutes()
	s.pushRoutes()
	s.surveyRoutes()
	s.eventRoutes()
	s.blogRoutes()
	s.helpRoutes()
	s.fileRoutes()
	s.entryRoutes()
	s.resellerRoutes()
	s.provHelpRoutes()
	s.numberShop()
	s.portalRoutes()
	s.talkRoutes()
	s.binRoutes()
	s.seesRoutes()
	s.noticeRoutes()
	s.voicemailRoutes()
	s.searchRoutes()
	s.rewardRoutes()
	s.landingRoutes()
	s.setupRoutes()
	s.growthRoutes()
	s.dialerRoutes()
	s.orderRoutes()
	s.adsRoutes()
	s.socialRoutes()
	s.aiRoutes()
	s.publicRoutes()
	s.openRoutes()
}

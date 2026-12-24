# Progress (resume point)

Repos: backend `/home/user/call-b` (haroon218/Call-b), frontend + SDK `/home/user/call-f` (haroon218/Call-f). Both push to `main`.

Rules: one item at a time, test for real, tick, commit and push. Send the user screenshots when screens land. Dev stack: `scripts/dev-up.sh`, rebuild + restart: `scripts/restart.sh`, reset data: `scripts/reset-dev.sh`.
Tests: `go test ./...`, `tests/live.py` (real SIP calls), `python3 tests/metamock.py &` then `tests/meta.py`, `tests/hooks.py`.

- [x] 1 Schema, RLS, seed, Asterisk realtime from DB
- [x] 2 Go API core: auth, roles, permissions, modules, generic resources, audit, WS hub
- [x] 3 ARI client + call engine: inbound, internal, outbound, hold, transfers, conference, park, monitor/whisper/barge, recording
- [x] 4 Flow engine + simulator
- [x] 5 Queues + agent states + callbacks
- [x] 6 Auto dialer campaigns
- [x] 7 Order confirmation robo calls + Shopify/Woo/API + webhooks
- [x] 8 Meta: WhatsApp (templates, broadcasts, inbox), Messenger, Instagram (DM + comments), Ads campaigns + insights, Lead Ads
- [x] 8b Added after research (see FEATURES.md): products, quotes, targets, web forms, automations, QA scorecards, shifts, lead score, merge, recycling, voicemail drop, local presence, WhatsApp fallback
- [ ] 9 Angular shell, design system, auth, super admin, roles
- [ ] 10 Angular: agent desktop + softphone, floor, wallboard
- [ ] 11 Angular: flow builder
- [ ] 12 Angular: CRM, telephony, campaigns, robo calls, Meta, reports
- [ ] 13 Dialer SDK + demo page
- [ ] 14 End-to-end tests (live calls, browser), security pass, deployment files, docs

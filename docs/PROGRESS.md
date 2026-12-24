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
- [x] 9 Angular shell, design system, auth, super admin, roles
- [x] 10 Angular: agent desktop + softphone, floor, wallboard
- [x] 11 Angular: flow builder
- [x] 12 Angular: CRM, telephony, campaigns, robo calls, Meta, reports
- [x] 13 Dialer SDK + demo page
- [x] 14 End-to-end tests (live calls, browser), security pass, load test, deployment files, docs

Second round:

- [x] 15 One page for each sidebar entry, grouped by module; no tabs inside pages. The menu is `Menu` in `internal/api/perms.go`, the routes are in `call-f/src/app/app.routes.ts`.
- [x] 16 A report for each module: calls, queues, agents, attendance, dialer, orders, customers, sales, tickets, messages, lines
- [x] 17 Billing: price lists of providers and of the platform, charging by blocks, profit, balances, top-ups; at zero, outgoing calls, the dialer and order confirmation stop
- [x] 18 Order confirmation for customers of a company: own connection, script, prices, balance, sign-in and portal
- [x] 19 Call forwarding, ring groups, personal callbacks, missed calls, phone book, blocked callers, call pickup, do not disturb
- [x] 20 New dialer, call card and agent desk

## What was tested, and how

- Real SIP calls between two Asterisk servers (`tests/live.py`, 20 scenarios) and real WebRTC calls in Chromium (`call-f/tests/calls.cjs`, `sdk.cjs`).
- Every page of the sidebar for five kinds of sign-in, on a desktop and a phone (`call-f/tests/pages.cjs`); customers, portal, prices, top-ups and forwarding (`money.cjs`).
- Load on 4 cores, everything on one machine: 60 callers at once while 24 clients made 1,255 requests a second; no errors, 95% answered within 40 ms.
- Security: every route without sign-in, without rights and from another company; hostile input (`tests/security.py`, `go test ./internal/api`).
- The Docker installation was started from nothing, took a browser call over HTTPS, and was restored from its backup.

## Not tested, because no accounts were available

- Meta, Shopify and WooCommerce ran only against stand-ins that follow the public documentation.
- Predictive pace was tested as a calculation; on real calls the power mode, which shares its code, was used.
- No real carrier, no real desk phone, and no TURN server.
- Go packages were not checked against the vulnerability database (`govulncheck` could not reach it).

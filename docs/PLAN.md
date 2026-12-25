# Switchyard: plan

Multi-tenant (SaaS) sales CRM + call centre + robo-call + auto-dialer + Meta messaging.
"Switchyard" is a working name (frontend: `src/app/core/brand.ts`, backend: `BRAND`).

## 1. Architecture

```
 Angular app ──HTTPS/JSON──▶ Go API ──────────────▶ PostgreSQL ◀──ODBC realtime── Asterisk 20
     │  ▲                      │  ▲                  (RLS per company)                 │ ▲
     │  └──── WS live events ──┘  └── ARI REST + WebSocket (call control) ─────────────┘ │
     └────────── WebRTC softphone: SIP over WS (/sip-ws, proxied by Go) ─────────────────┘
 Customer's shop / site ──API key / signed webhook──▶ Go API ──signed webhook──▶ customer's shop
 Meta (WhatsApp, Messenger, Instagram, Lead Ads) ◀──Graph API / webhooks──▶ Go API
```

**All call logic is in Go, through ARI.** The dialplan only hands channels to Stasis. Queues are Asterisk's own
(`app_queue`, read live from the database) and are steered over AMI; the conversation itself stays with ARI, so
transfer, listening in, recording and parking are the same everywhere. How the two meet: [ASTERISK.md](ASTERISK.md#queues).

**Asterisk is configured from the database.** Only what is needed to *reach* the database stays in files
(`asterisk.conf`, `modules.conf`, `extconfig.conf`, `sorcery.conf`, `res_odbc.conf`, `logger.conf`).

| Object | Table |
|---|---|
| endpoints / auths / AORs / contacts | `ps_endpoints`, `ps_auths`, `ps_aors`, `ps_contacts` |
| trunk registration, IP identification | `ps_registrations`, `ps_endpoint_id_ips` |
| domain aliases, global/system | `ps_domain_aliases`, `ps_globals`, `ps_systems` |
| transports | `ps_transports` (served through the `ast_config` view, see below) |
| dialplan, ARI user, CEL/CDR/RTP settings | `ast_config_static` → `ast_config` view (static realtime) |
| music on hold | `musiconhold`, `musiconhold_entry` |
| CDR and CEL | `cdr`, `cel` |

## 2. Security
- Row-level security on every tenant table. API uses role `sy_app` (RLS enforced); the engine uses `sy_sys`; Asterisk uses `sy_asterisk` (telephony tables only).
- Argon2id passwords, lockout, TOTP 2FA, 10-minute access JWT, rotating refresh cookie (httpOnly) with reuse detection.
- Permission check on every route; company modules (set by super admin) gate both API and sidebar.
- API keys stored hashed; provider secrets AES-256-GCM encrypted; SIP password rotated at each softphone login.
- Outgoing HTTP (flow nodes, webhooks) blocks private addresses (SSRF). Incoming webhooks verified by HMAC over raw body.
- Audit log for changes, logins and super-admin "act as company".

## 3. Modules
1. **Platform** (super admin): companies, plans, modules, limits, users, telephony tables, audit.
2. **Company admin**: users, roles, permission matrix, sidebar order/visibility, API keys, webhooks.
3. **CRM**: contacts/leads, deals board, tasks, tickets, notes, timeline with calls and messages.
4. **Telephony**: extensions, trunks, numbers, outbound routes, audio, hours.
5. **Call flows**: node canvas (n8n style), versions, publish, simulator, run trace.
6. **Queues**: ring all, longest idle, round robin, fewest calls, random, linear, skill based. Priority, wrap-up, SLA, overflow, callback.
7. **Agent desktop**: softphone, hold, mute, blind/attended transfer, conference, park, dispositions, screen pop, scripts.
8. **Supervisor floor**: live queues, agents, calls; listen, whisper, barge, take over, force state. Wallboard.
9. **Dialer**: preview, progressive, power, predictive (abandon cap), voice broadcast; CSV lists, DNC, windows, retries, AMD.
10. **Order confirmation robo calls**: Shopify, WooCommerce, REST API; press-key actions, retries, talk to agent, write-back.
11. **Meta**
    - WhatsApp: numbers, templates (create, submit, sync status), broadcasts with delivery/read counts, 24-hour window handling, buttons and replies.
    - Messenger and Instagram: direct messages, comments (reply, private reply) in the same shared inbox.
    - Ads (Marketing API): ad accounts, Facebook/Instagram campaigns, status and budget changes, daily results (spend, reach, clicks, leads).
    - Lead Ads: form lead → contact → optional automatic call through a dialer campaign.
12. **Reports**: calls, queues, agents, campaigns, orders, CEL viewer, recordings, voicemail.
13. **Dialer SDK**: TypeScript package + embeddable widget: click-to-call, softphone, events.

## 4. Test strategy
- Go unit tests: pacing, strategies, flow engine (simulated call), signatures, permissions, RLS isolation (real Postgres).
- Live telephony: SIPp and a second Asterisk "carrier" dial in through a real trunk; assertions on DB, CEL and recordings.
- Browser: Chromium with a fake microphone registers the softphone over WebRTC and takes real calls.
- Meta/Shopify/Woo: local mock servers (no live accounts available here).

## 5. Build order
See `PROGRESS.md`.

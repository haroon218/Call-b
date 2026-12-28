# Switchyard server

The Go server of Switchyard: a sales CRM and call centre for many companies on one installation. It controls Asterisk through ARI, keeps every Asterisk setting in PostgreSQL, and serves the web app from [call-f](https://github.com/haroon218/Call-f).

| | |
|---|---|
| [docs/DEPLOY.md](docs/DEPLOY.md) | Put it on a server |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | How the parts work together |
| [docs/ASTERISK.md](docs/ASTERISK.md) | Which Asterisk tables exist and what fills them |
| [docs/FEATURES.md](docs/FEATURES.md) | Features, and the products they were compared with |
| [docs/PLAN.md](docs/PLAN.md) | The plan |
| [docs/PROGRESS.md](docs/PROGRESS.md) | What is done and how it was tested |

## Run it on your computer

Ubuntu 24.04, Go 1.27, Node 24 and PostgreSQL 16. Clone both repositories next to each other as `call-b` and `call-f`.

```sh
(cd ../call-f && npm ci && npm run build)
scripts/dev-up.sh --seed     # installs Asterisk, creates the database with two sample companies
scripts/restart.sh           # builds and starts the server on http://localhost:8080
```

`run/dev.env` holds the generated passwords. All sample people share `SEED_PASSWORD`:
`super@switchyard.test` owns the platform, `admin@northwind.test` runs a company, `bilal@northwind.test` is a supervisor and `ayesha@northwind.test` an agent.

## Tests

| Command | Checks |
|---|---|
| `go test ./...` | Rights, separation of companies, sign-in, flow engine, queue order, dialer pace |
| `tests/world/up.sh`, `tests/live.py` | Real SIP calls from a second Asterisk that plays the outside world |
| `tests/signin.py` | Second step, services, networks, devices, and every way to cheat them |
| `tests/secure.py` | Encrypted carrier lines (TLS and SRTP, wrong certificates), silent recordings for card details |
| `tests/privacy.py` | Data of one person: request, copy, deletion with proof, how long data stays |
| `tests/security.py` | Every route without sign-in, without rights and from another company; hostile input |
| `tests/metamock.py &`, `tests/meta.py`, `tests/hooks.py` | WhatsApp, Messenger, Instagram, ads, web forms, webhooks, against a stand-in for Meta |
| `tests/mailmock.py &`, `tests/mail.py` | Mail servers, invitations, forgotten passwords, voicemail and reminders by email, against a small mail server |
| `tests/crmmock.py &`, `tests/crmlinks.py` | Connections to HubSpot, Salesforce, Zoho, Pipedrive and an own system, against a stand-in |
| `tests/netmock.py &`, `tests/networks.py`, `tests/netsales.py` | Leads from and results for Google, LinkedIn and TikTok, against a stand-in |
| `tests/channels.py` | Posts on LinkedIn, TikTok, YouTube and Google Business, and Google reviews, against the same stand-in |
| `tests/blog.py` | Articles, versions, approval, the public pages, the own address, forms, emails, import, AI, API |
| `tests/search.py` | Google Search Console, IndexNow and the website check, against stand-ins in `tests/searchmock.py` (part of netmock) |
| `tests/push.py` | Notifications in the browser. The stand-in `tests/pushbox.py` (part of netmock) opens every message as the browser makers do |
| `tests/events.py` | Events: page, tickets, places when many register at once, waiting list, paid places and late money, the door, reminders, changes, series, API, rights |
| `tests/smsmock.py &`, `tests/outreach.py` | Email, SMS and robo call campaigns, reminders, landing pages, with real calls |
| `tests/nocode.py` | Own record types and automations. Needs `tests/aimock.py` |
| `tests/native.py` | The native queues, their actions and the hold music |
| `tests/load.py` | Many callers while the panel is in use |
| `call-f/tests/*.cjs` | The web app and the dialer SDK in Chromium, with real calls |

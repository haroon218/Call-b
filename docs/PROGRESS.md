# Progress (resume point)

Repos: backend `/home/user/call-b` (haroon218/Call-b), frontend + SDK `/home/user/call-f` (haroon218/Call-f). Both push to `main`.

Rules: one item at a time, test for real, tick, commit and push. Send the user screenshots when screens land. Dev stack: `scripts/dev-up.sh`, rebuild + restart: `scripts/restart.sh`, reset data: `scripts/reset-dev.sh`.
Tests: `go test ./...`, `tests/live.py` (real SIP calls), `python3 tests/metamock.py &` (also `aimock.py` and `shopmock.py` for AI and shops) then `tests/meta.py`, `tests/hooks.py`.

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

Third round (rules from the user: a page for each sidebar entry, no tabs inside pages, modules stay separate, no green anywhere, screenshots of every new screen):

- [x] 21 Queue control: page with every waiting caller, change priority, move, give to an agent; what each agent does; warnings
- [x] 22 Queue sign-in: agents sign in and out of single queues (desk and phone code); page that assigns queues to agents
- [x] 23 Phone health for the platform owner (and for a company): diagnosis with cause and fix, history of warnings, call quality
- [x] 24 Carriers: carrier, its numbers, and platform-wide dialing prefixes, all from the screen
- [x] 25 Click to call everywhere in the CRM, only where calling is allowed; CRM without any calling
- [x] 26 Switchboard and conference rooms (from 3CX and RingCentral)
- [x] 27 New look without green, new sign-in page
- [x] 28 Every module alone: platform owner creates the company, admin creates an agent, both sign in, every page and the main job of the module; with real calls

Fourth round: the Meta side (research, gaps and design in `META.md`):

- [x] 29 Knowledge base, AI settings and limits for the platform owner, usage and cost
- [x] 30 AI agents that answer customers, use sources and tools, and hand over to people; trying them out; open questions
- [x] 31 Inbox: AI draft, summary, translation, notes, labels, shared saved replies, buttons and lists, reply clock
- [x] 32 Automatic answers: welcome, away, keywords, comment to message, chat menus
- [x] 33 WhatsApp: opt-outs, usernames, number quality and limits, business profile, chat links with QR code, blocking
- [x] 34 Rich templates, customer forms, catalog and orders in chat
- [x] 35 Segments, sequences, better broadcasts
- [x] 36 Ads: full ads, audiences, lead forms, rules, sending results back to Meta
- [x] 37 Posts: calendar, video, reels, stories, carousels, results, comments, AI text
- [x] 38 API, events and live data for other systems, with a guide in the panel
- [x] 39 A report for each part
- [x] 40 Meta alone: from platform owner to end customer

Fifth round: selling in chat, for every kind of company, by configuration:

- [x] 41 Shops: Shopify, WooCommerce, any site (`SHOP_API.md`) or a list in the panel; live price and stock
- [x] 42 Chat services: orders, bookings, leads and requests with your own questions, also questions that depend on an answer; summary with buttons; each order reaches the shop once
- [x] 43 Several brands on one number: rules by words, ad or link; agents pass chats to each other; actions for each agent
- [x] 44 After the order: state from the shop, messages to the customer, cancelling in the chat, confirmation by a call, reminders for unfinished orders
- [x] 45 Ready setups with a check of what is missing; `tests/kinds.py` makes each kind of company from the platform owner to the customer

## Round 6: any AI service, voice, payments, parcels, WhatsApp calls, AI on the phone

- [x] 46 Any AI service: Claude, OpenAI, Gemini, Groq, DeepSeek, Mistral, OpenRouter, Azure and every server with the same format; prices for each model, a backup that takes over, a model for each agent, own accounts of companies
- [x] 47 Voice messages: the AI listens, answers what was said and can answer by voice; languages and difficult words, written words in the inbox, price for each minute
- [x] 48 Payments from a link: Stripe, Razorpay, Paystack, every other service that is described in the panel, and bank transfer with a receipt that the team confirms; orders that wait for the money, a part in advance, reminders, late and double payments, shops are told, own report
- [x] 49 Parcels: every courier described in the panel (how its numbers look, its page, the request, what its words mean); numbers from orders, by hand, many at once or through the API; the AI answers “where is my parcel”, customers get messages, the order goes along, failed deliveries reach the team, own report
- [x] 50 WhatsApp calls in the queues: customers press the call button in WhatsApp and wait in the same queues, flows, transfers and recordings as phone calls; the call and a missed call are in the chat; permission to call back, call buttons, templates and links; opening hours at Meta; own report; one encrypted line for the platform with a certificate that renews by itself
- [x] 51 AI on phone calls: agents that answer a number, a step of a call flow, a queue where nobody is free, a WhatsApp call or an internal number, and that call customers to confirm orders; they answer from the knowledge base, take orders and bookings after a clear yes, stop when the caller speaks, and connect a person with a short note; live transcript with listening and taking over, own prices, own report

## What was tested, and how

- Real SIP calls between two Asterisk servers (`tests/live.py`, 20 scenarios) and real WebRTC calls in Chromium (`call-f/tests/calls.cjs`, `sdk.cjs`).
- Every page of the sidebar for five kinds of sign-in, on a desktop and a phone (`call-f/tests/pages.cjs`); customers, portal, prices, top-ups and forwarding (`money.cjs`).
- The Meta side: each part through the API (`meta`, `chat`, `ai`, `whatsapp`, `growth`, `ads`, `social`, `open` in `tests/`) and in the browser (same names in `call-f/tests`).
- Selling in chat: `tests/shops.py` (lost answers of the shop, refused orders, many presses at once, the last free time, real confirmation calls), `tests/kinds.py`, and `call-f/tests/chatsales.cjs` in the browser.
- One company with only messages, from the platform owner to the customer who writes (`call-f/tests/social-only.cjs`).
- AI services and voice: `tests/providers.py`, `tests/voice.py` (real sound through ffmpeg) and `call-f/tests/ai.cjs`, `voice.cjs`.
- Payments: `tests/pay.py` (nothing counts as paid before the service says so: false webhooks, too little money, two payments, money after the end) and `call-f/tests/pay.cjs`; the requests to Stripe, Razorpay and Paystack in `payways_test.go`.
- Parcels: `tests/parcels.py` (new words of a courier, false news, breaks, a number of somebody else, each message once) and `call-f/tests/parcels.cjs`.
- WhatsApp calls: `tests/wacalls.py` and `call-f/tests/wacalls.cjs` with real calls over TLS, SRTP and Opus from a second Asterisk that behaves as Meta describes it (sign-in of each number, refused strangers, busy, permission, calls back).
- AI on the phone: `tests/phoneai.py` with real calls and spoken sound (interrupting, silence, key 0, an order, a booking, a confirmation call, a caller who must prove who they are, a full queue, a WhatsApp call, a model that fails in the middle of a call, no balance) and `call-f/tests/phoneai.cjs`, where a supervisor reads along and takes the call over.
- Load on 4 cores, everything on one machine: 60 callers at once while 24 clients made 1,255 requests a second; no errors, 95% answered within 40 ms.
- Daily work in the CRM: `tests/work.py` (turns and shares, office hours, a lead that nobody touched, mail to many with a stop link, reminders, two guests who want the same time, other calendars) and `call-f/tests/work.cjs`, where a guest books and moves a meeting on a phone.
- Desk phones: `tests/phones.py` (settings files and who may read them, lamps, message light, transfers with keys and with the transfer button, shared desks and wrong codes, intercom, paging, opening hours, greetings, old recordings, another company) and `call-f/tests/phones.cjs`.
- Security: every route without sign-in, without rights and from another company; hostile input (`tests/security.py`, `go test ./internal/api`).
- The Docker installation was started from nothing, took a browser call over HTTPS, and was restored from its backup. Repeated on 1 January 2027 with everything up to item 106, including a browser call before and after the restore.

## Round 7: the other modules

Gaps found by comparing each module with public pages of Pipedrive, HubSpot, Zoho, VICIdial, 3CX, CloudTalk, Talkdesk, Twilio Studio and Shopify apps, and then checked in this code.

- [x] 52 Email: mail server of the platform and of a company, invitations, forgotten password, alerts, log
- [x] 53 CRM: companies, several pipelines, own fields, lost reasons, stuck deals, saved views
- [x] 54 CRM: lead rules, change many lines at once, email from the contact, calendar, booking pages, two reports
- [x] 55 Tickets: from emails (IMAP or forwarded), the support page, calls, chats and the API; one page with the whole conversation; teams, categories, rules, answer times with escalation, joining, ratings, report
- [x] 56 Calls: recorded calls written down by speaker, summed up, searched, marked by words and scored by the AI; agents see their scores and can disagree; conversation report
- [x] 57 Planning: forecast of calls and people for each half hour, week plan with drafts and suggestions, shift types with breaks, leave with days per year, swaps and free shifts, own schedule, leaderboards with own points, alert rules with a live page and emails
- [x] 58 Phone system: desk phones that set themselves up (five makers), keys with lamps, transfers from the phone, shared desks, intercom, paging, timed announcements, special days and closing by hand, own greetings, how long recordings stay
- [x] 59 Call flows: 13 new steps, test calls that are kept and guard publishing, traffic on the canvas, report, shared values, 19 examples, files
- [x] 60 Dialer: lead lists with shares, conditions, up to three numbers, the time where each person lives, calling rules by country, daily limits, call again, test call, a page for each campaign and list, two reports
- [x] 61 Order confirmation: risk signs with points, order paths that decide what happens, buyers with their history and blocking, address check and correction in the call, offers after the confirmation, one-time codes, a page for each order with payment before delivery, parcels that could not be handed over, two reports
- [x] 62 Reports: a report builder over all lists of the system, 36 ready reports and 7 ready dashboards, sharing by role, the records behind each number, Excel and CSV for own reports and for the report of every module, more periods everywhere, reports and dashboards by email
- [x] 63 Super admin: monthly invoices, sign-up and trial, branding, announcements

## Round 8: lines in the call centre, native queues, connections, no code

- [x] 64 Sidebar: 12 groups; lines, call flows, phones and queues belong to Call centre, in parts that fold; Call centre brings the phone system and call flows with it; a company with one module sees its lines inside that module; the sidebar of roles is its own page
- [x] 65 Native Asterisk queues (app_queue) from the database, controlled over AMI
- [x] 66 Call centre: hold music lists for the company and each queue, checked with real calls; a deeper queue report; live Asterisk queues for the platform owner
- [x] 67 Marketing: email, SMS and robo call campaigns, reminders, campaigns on demand, landing pages, SMS services for companies and the platform, three reports; a module that works alone
- [x] 68 Connections to other CRMs: HubSpot, Salesforce, Zoho CRM, Pipedrive and any system described in the panel; fields both ways, history, unknown callers, sync log
- [x] 69 Own record types (fields, steps, board, rights, links, sums, reports, API) and automations with branches, waiting, dates, schedules, buttons and web addresses, a test without changes and a log
- [x] 70 Final check

Round 9: marketing without gaps (research and reasons in [MARKETING.md](MARKETING.md))
- [x] 71 Safe sending: domain check, signature, emails that came back, blocked addresses, a limit for each person, people who never open
- [x] 72 Consent: topics, a page for the choice, confirming the address, a record of every yes and no
- [x] 73 Website visitors: pages, products, carts, where they came from
- [x] 74 Pop-ups, bars and slide-ins with rules, forms, codes, countdown, free delivery and two versions
- [x] 75 Shop journeys and coupons: own codes made in the shop, back in stock, cheaper, looked but not bought, ready examples
- [x] 76 Better emails: products, columns, parts for some, designs, AI, check, best hour, once more, where people clicked
- [x] 77 Points and value of customers: rules that fade, reasons, hot and warm, seven customer groups, second orders, report
- [x] 78 Marketing plan: budget that can stop messages and ads, costs, profit, four ways to share the credit, calendar, approval, people left out to compare, report
- [x] 79 Surveys, reviews and mentions: asked by itself after an order, ticket, call or meeting; one tap in the email; unhappy customers become a task; product reviews with pictures on the website; mentions on Instagram and Facebook; report
- [x] 80 Rewards and friends: points that wait until an order stays, gifts, levels, own page of each customer, friends with protection against cheating, points by hand with reason and limit, API, report
- [x] 81 Google, TikTok, LinkedIn and others: leads, sales told back, posts on LinkedIn, TikTok, YouTube and Google Business, Google reviews with answers
- [x] 82 Tests of landing pages, notifications in the browser, events with tickets, waiting list, payment and check-in
- [x] 83 Final check of round 9: all suites, every module alone with real calls, marketing alone. Found and fixed: a coupon that was over or used stopped the whole server (now every worker is caught, and a test reads the source for ones that are not); a post with a problem was hidden on a full day of the calendar. New: QR codes for events, surveys, landing pages and booking pages

Round 10: being found
- [x] 84 Blog: an editor with pictures, tables, questions, products, forms and films; a check while writing; planning, approval, earlier versions, changes that wait; topics, authors, 12 languages; own address, feed, site map, data for search engines; forms and visits; emails about new articles; import from WordPress and feeds; AI; API; report
- [x] 85 Being found: Google Search Console with words, places, pages and answers of Google’s AI; which pages Google leaves out and why; site maps; Bing and others told at once; a check of any website; a card in the editor; notices, report, API
- [x] 86 Final check of round 10: all 116 test files, every module alone, live calls. Found and fixed: when the customer hung up, the queue log of Asterisk could say that the agent did, because both halves were closed at the same moment. Five tests were wrong, not the product: they depended on the time of day, on phones left signed in, on fast typing, on an old number of reports, or took a new page for one of the AI module

Round 11: closing gaps
- [x] 87 Signing in: second step for everybody with codes for a lost phone; Google, Microsoft and any service with OpenID Connect; own domains; only from the office; how long a sign-in lasts; devices; the same for the platform
- [x] 88 Encrypted carrier lines (TLS, SRTP, own authorities, a check in plain words) and silent recordings for card details: button, *9, API, by itself in the dialer for websites, time limit, list of pauses, card numbers cut out of stored recordings. Also repaired: trunks over TCP were stored in a form that Asterisk cut off, and two entries of the audit log went to a table that does not exist. A test now finds such names
- [x] 89 Data of customers: requests on a public page, by the team or the API, a copy as a ZIP file, deletion from every table and the disk with a proof, people on hold, years for orders, nobody comes back with an old list, how long each kind of data stays
- [x] 90 Website chat: window in five languages, own page with QR code, talk with team or AI, live page of the visitor, signed customers, missed answers by email, invitations, hours, report; SMS in the Inbox. Also repaired: times in the Inbox now follow the time zone of the company, like the days
- [x] 91 Quotes: written with a live preview, templates, approval for high discounts, sending by email, SMS or chat, own page where the customer chooses, asks, signs, declines and pays, versions, signed PDF, reminders, end date, deal won by itself, report, API, events, automation
- [x] 92 Help pages with search, languages, opinions, what nobody found, answers in the chat window and in the form for tickets, AI, report and API; files on contacts, companies, deals and own records with a last day, limits and API; voicemail as text with what the caller wants
- [x] 93 Magento and Daraz (orders, products, stock, coupons of Magento) and the time clock (coming and going, breaks with the phone, corrections, weeks to approve, overtime, contracts, payroll file, report, API). Also repaired: upgrades while the old version is at work try again after a deadlock; notices lead only to pages that exist. Live hints in calls and other languages of the panel were taken off the list by the owner

Round 12: the whole platform from start to end
- [x] 94 Every test suite from a fresh start, back and front, and what they found repaired. Last complete run: 146 suites, 134 right at once, 12 repaired and run again until right (2 mistakes of the product: minutes of the time clock in own reports, an empty address at “Forgot your password?”; 10 of the tests)
- [x] 95 Journeys through many modules at once (`tests/whole.py`, `tests/wholecalls.py`, `tests/calllinks.cjs`, `tests/fromchat.cjs`): from the shop order to the call, the parcel, the points and the survey; from the chat to the ticket; from the call to the ticket; a person deleted out of every module
- [x] 96 Compared with the leading products again; closed: team chat, invoices for customers, recycle bin, time spent on tickets, other systems at a call, getting started, a ticket straight from a chat or a call, a warning before somebody on the do-not-call list is called, parcels that find their order by its number
- [x] 97 The handbook as a PDF: every page, role and process with pictures from the running panel. Made by `call-f/tests/handbook`, so it can be made again after a change

Round 13: gaps found by a second look from start to end
- [x] 98 Teams, and which customers and records a role sees: everything, its teams or its own; customers nobody has, customers one is helping, sharing one record until a day. The database itself keeps the limits, so lists, reports, search, files, live messages and exports cannot differ
- [x] 99 Notices that stay, and the panel as an app: notices on phones and computers while it is closed, calls that ring there and are answered or declined from the lock screen, queues with the app closed, quiet hours, private lock screen
- [x] 100 Customer accounts: one page with a code instead of a password, where customers see requests, quotes, invoices, orders, appointments and files, send files, and change their details; whole companies, invitations, blocking, links from a shop
- [x] 101 Calls from the website: a button, link or QR code that calls a queue through the browser; topics, opening hours, callbacks, stars; proved and typed callers kept apart; button in the website chat and the customer account; report
- [x] 102 AI agents call people in dialer campaigns: goal, first words, own questions with answers into the contact, outcomes, another call at the time the person wants, hand-over to a queue, voicemail, answers as numbers and as a file, report
- [x] 103 Commissions: plans for won deals, invoices, payments, orders, chat sales, calls and meetings; percent or fixed, higher rates, goals, limits, team leads, waiting days; shared deals; own page with the way to the next step and questions; approve, pay, corrections in the next month; payroll file, report, API and events
- [x] 104 Currencies and price lists: exchange rates by hand, from two public services or an own address, large changes wait for a person; own rates of a company; lists for customers, companies, groups or everybody, with rules, quantities, rounding, dates and lists on lists; costs and what is left; quotes, invoices, the customer's page and the API take the right price; import, file, report
- [x] 105 Documents to sign and to follow: templates, own text with a live page, own PDFs with places, several signers in order, code, reminders, signed PDF with a log page and a public check, reading time per page, link for everybody, automations, portal, API and events, report. The search at the top now also finds companies, quotes, invoices and documents
- [x] 106 Lists from Excel and CSV files, and back: companies, deals, tickets, tasks, products, extensions, phone book, team, saved replies, contacts and own records, with old dates, names instead of numbers, a check that changes nothing, a history with the way back; every list as Excel or CSV; a copy of all data of the company as one ZIP file, now or every week or month
- [x] 107 Help from the provider with files, notes, a report and a mailbox; the platform opens a company only with its permission, for a limited time, for looking only or for changing, ended at any moment; emergencies with password and reason; every visit with the number of changes
- [x] 108 Number shop (price groups, papers, rent, giving back) and resellers: terms, own prices, invoices and help, costs by the day and from the balance, moving companies, reports
- [x] 109 Telegram bots in the Inbox (both ways of connecting, files, reactions, buttons, the confirmed phone number, invitations for a contact, Telegram Business), campaigns, steps in automations and series, customer groups; own channels for every other app through the API with signed answers; two reports
- [x] 110 Fax: lines, receiving on a fax number, on a number for calls and in a call flow, sending with a preview, T.38 and sound, tries and continuing at the missing page, email, contact history, automations, API, report. Tried between two Asterisk servers, in both directions.
- [x] 110b Own mailboxes in both directions: answers of contacts come in by themselves, private emails are never fetched, emails from the phone too, connecting with Google or Microsoft without a password (also the mail server and support mailboxes), the page Emails with AI draft and summary, reminders that an answer finishes, the event `email.received`, `GET /v1/emails`. Reading was also tried against a real Dovecot server.


Round 14, from the market research in [MARKET.md](MARKET.md), one after the other:

- [x] 113 Video calls and meeting rooms: links without an app, waiting room, screen sharing, chat, recording, minutes by the AI, people on a normal phone in the same meeting
- [x] 114 One canvas for every workflow
- [x] 115 Chat flows: conversations without an AI that ask, book, sell and hand over, with a chat window to try them, order, report and ready ones
- [x] 116 Failed deliveries and returns: the customer chooses by link, chat, AI or phone call, the courier hears it by request, email or list; returns with rules, photos, money, credit and exchange; two reports, API, events
- [x] 117 Ask your data: questions in plain words with charts, how each was counted, keeping them as reports, words of the company, remarks on answers, from the search, in emails and through the API
- [x] 118 Practice with an AI customer: calls and chats, cases by hand, ready, from a sentence or a real call, tasks with reminders, points with reasons, remarks, results, report
- [x] 119 The whole way of a customer: own and ready journeys over ads, website, chats, calls, deals and orders; who stopped where, customer groups and automations from it, advice by the AI, ways to the sale, report
- [x] 120 Numbers that rest: three signs of a tired number, rests that get longer, another number steps in for campaigns, order calls and robo calls, daily limits, a slow start, one click to use another number everywhere, alerts, automations, report, API
- [x] 121a Areas, routes and visits (tests/visits.py, call-f tests/visits.cjs)
- [x] 121b Projects, hours and their invoices (tests/projects.py, call-f tests/projects.cjs)
- [ ] 122 RCS, LINE and Viber
- [ ] 123 Search words, competitors, profile page, partners
- [ ] 124 Looking at the same page together
- [ ] 125 SCIM, test company, page about disturbances

## Not tested, because no accounts were available

- Notices on devices went to a stand-in for the services of Google, Mozilla, Apple and Microsoft that checks signature and sealing as the standards say. How fast a sleeping phone wakes for a call must be tried on real phones.
- Video ran with Chromium on one machine, not with Safari or Firefox and not over mobile networks. Each video room holds as many cameras as the connection of its guests carries.
- Fax ran between two Asterisk servers on one machine, not with a real fax machine or a real carrier. Send one page to a real machine first, and ask the carrier whether it offers T.38.
- Connecting mailboxes with Google and Microsoft ran against a stand-in that hands out and renews rights like they do. Google checks an app that asks for emails and is open to everybody (restricted scope), which takes weeks; an app inside your own Workspace needs no check.
- Telegram ran only against a stand-in that follows the types of the Bot API. Try one real bot first.
- Meta, Shopify and WooCommerce ran only against stand-ins that follow the public documentation. The Meta calls were compared with the full pages of Meta, version v27.0.
- Stripe, Razorpay and Paystack: the requests follow their public documentation, but no real account was used. Start with a test key and the button “Test” under Ways to pay.
- Encrypted lines were tried with a second Asterisk that plays the carrier. No real carrier was used.
- Sign-in with Google, Microsoft and others ran against a stand-in that follows OpenID Connect and signs its answers. No real account was used.
- Google Search Console and IndexNow ran only against stand-ins that follow the public documentation. Google has to approve the app for the right `webmasters` before customers can sign in.
- SMS services (Twilio, Vonage, Plivo, Telnyx, MessageBird): the requests follow their public documentation, but no real account was used. The page SMS services has a test for each.
- Couriers: no real courier was asked. The form for the request was tried with a stand-in for JSON over GET and POST.
- WhatsApp calls were not tried with Meta itself. That needs a public domain, port 5061 and a number that Meta allows to take calls.
- A company with AI and calls but without Meta is tested on its own: everything about Meta itself is closed there, also in the API.
- Deepgram and ElevenLabs: the requests follow their official Python libraries (7.24 and 2.86), no real account was used. Press “Test” next to a model after the key is saved.
- The AI ran only against stand-ins for the Claude API and for services in the format of OpenAI. How well a model hears Urdu or a dialect must be tried with real customers. Zapier, Make, n8n, Slack, Discord, Teams, Google Sheets, Excel and Power BI were not connected for real.
- AI on the phone: how natural it sounds, how fast real services answer (the stand-ins answer at once) and how well they hear people on a bad line must be tried with real accounts and callers.
- Time zones by number were compared with the list of libphonenumber, not with real numbers. A mobile number that moved to another country or state keeps the zone of its first digits.
- Predictive pace was tested as a calculation; on real calls the power mode, which shares its code, was used.
- No real carrier, no real desk phone, and no TURN server. The settings files follow the public templates and guides of Yealink, Grandstream, Fanvil, Snom and Poly; the calls, lamps, keys and transfers were tried with a small SIP phone written for the test (`tests/deskphone.py`). Try one phone of each maker before you set up many.
- Go packages were not checked against the vulnerability database (`govulncheck` could not reach it).
- Magento and Daraz ran only against a stand-in for their services. The addresses and field names of Daraz follow public libraries, because its own documentation could not be opened here: try them with a real seller account first.
- The hours of the time clock were compared with sums worked out by hand, not with the labour law of any country.

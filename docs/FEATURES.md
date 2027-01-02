# Feature matrix

Built from public feature pages and listings of VICIdial, CloudTalk, Five9, Talkdesk, Genesys, HubSpot, Pipedrive, Zoho and Shopify
order-confirmation apps (sources at the end). Everything below is built (✅). [PROGRESS.md](PROGRESS.md) says how it was tested and what could not be tested.

## Call centre
| Feature | Seen in | Status |
|---|---|---|
| Visual call flow designer, key menus, text to speech | CloudTalk, Talkdesk | ✅ |
| Queues: 7 ring orders, skills, priority, overflow, position, callback | Five9, Genesys, CloudTalk | ✅ |
| Blended inbound and outbound agents | VICIdial | ✅ |
| Browser softphone, hold, warm and blind transfer, conference, park | CloudTalk | ✅ |
| Listen, whisper, barge | CloudTalk, VICIdial | ✅ |
| Live floor and wallboard | all | ✅ |
| Outcomes, call tags, notes, scripts, screen pop, hotkeys for answer, mute, hold, transfer and hang up | VICIdial, CloudTalk | ✅ |
| Recording, voicemail | all | ✅ |
| QA scorecards and coaching notes | Five9, Genesys | ✅ |
| Shifts and adherence | Genesys | ✅ |
| Caller survey after the call (steps after a queue or extension run when the agent hangs up) | Talkdesk | ✅ |

Added in the second round: call forwarding (always, busy, no answer, phone not connected; from the dialer or with *72 and *73), ring my mobile as well, do not disturb (*78, *79), ring groups (all together or one after the other), call pickup (*8), personal callbacks with reminder, missed calls that nobody called back, phone book, blocked callers.

Added in the third round:

| Feature | Seen in | Status |
|---|---|---|
| Queue control: who waits, serve next, move up and down, priority, give to one agent, move to another queue | Five9, own idea | ✅ |
| Asterisk's own queues: eight ring orders, levels that open after a time, what happens when nobody is there, place and waiting time, repeated message, the agent they know first, break after missed calls, the agent hears the queue name | app_queue, FreePBX, QueueMetrics | ✅ |
| Queue log of the company; live queues of Asterisk with differences to the server for the platform owner | QueueMetrics | ✅ |
| Assign queues to agents with levels; agents sign in and out of each queue in the browser or with *45 and *46 | 3CX, VICIdial | ✅ |
| Switchboard: every person and call on one screen, drag a call to a person, queue or room, take over, listen, whisper, join | 3CX, RingCentral | ✅ |
| Conference rooms: number, code, invite, mute, lock, record, remove, end | 3CX, RingCentral | ✅ |
| Phone health: automatic checks with what to do, test call, which way a call goes | own idea, Asterisk documentation | ✅ |
| Carriers, numbers and prefixes from the panel, with the next carrier when one fails | carrier platforms | ✅ |
| Click to call wherever a number is shown, only if the company and the person may call | HubSpot, Zoho | ✅ |
| Each module works alone, for example a company that only wants the CRM | own idea | ✅ |

### Hold music and queue report
Lists of music with several files in order, one main list, an own list or the ringing tone for each queue. The queue report shows for each queue and hour who waited how long, who gave up at which place, answers within each time step, and transfers.

## Billing

- A price list for each provider (cost) and for companies (price), by the first digits of the number, incoming and outgoing. CSV import.
- Each price has a first block and next blocks (60/60, 30/6, 1/1) and a fee for each answered call.
- A company can have different prices for calls, order confirmation and the dialer, and for calls over its own trunk.
- Balance, top-up, refund and correction by the platform owner, with a history nobody can change. Credit limit and low-balance warning.
- When the balance is used up, running calls end, outgoing calls, dialer and order confirmation stop. Waiting orders are called after a top-up.
- Profit by company, provider, destination and module, in US dollars.

## Dialer
| Feature | Seen in | Status |
|---|---|---|
| Preview, progressive, power, predictive, broadcast | VICIdial, Five9 | ✅ |
| Lead recycling: wait time per result | VICIdial | ✅ |
| Calling hours and days per campaign time zone, do-not-call | VICIdial | ✅ |
| Answering machine detection, voicemail drop | CloudTalk | ✅ |
| Local presence (caller ID by area) | CloudTalk | ✅ |
| Abandon limit and message when no agent is free (limit applies to predictive; the wait is a setting, 10 seconds at first. The US rule is 3% and 2 seconds) | FTC rule | ✅ |

### Lead lists and calling rules

| Feature | Where |
|---|---|
| A campaign has any number of lead lists; each list has a share of the calls, its own script, a last day and a switch | Campaign, Lead lists |
| Add people from a file or from the contacts by any condition; people who are in the campaign, in any campaign or were called lately stay out | Add people |
| Conditions with the columns of the file or the fields of the contact, with a count of who fits before saving | Campaign, Conditions |
| Up to three numbers for a person; the next one is tried at once or the next time | Campaign settings |
| The time where each person lives, found from the first digits of the number; a number that may be in several zones is called only when all of them allow it | Campaign settings |
| Rules for all campaigns by country code: hours, days, most calls a day and in some days | Calling rules |
| Most calls to one person a day, wait and most calls by result, a wait that an outcome sets | Campaign settings, Outcomes |
| Who comes first, and a fixed part of the calls for people who were never called | Campaign settings |
| A campaign that stays on and calls new people as they arrive, such as from a form | Campaign settings |
| Call people with chosen results once more | Campaign, Lead list |
| A test call to your own phone | Campaign |
| The page says why nobody is called: hours, limits, conditions, lists that are off, no free agent | Campaign |
| What the file says about the person, before and during the call; a button for each number | Agent desk |
| A file into the do-not-call list | Do not call |
| Success and cost of each list, whether one more try is worth it; answers for each caller ID and a warning when they fall | Lead list report, Caller ID report |

Tests: `tests/dialer.py` with real calls, `internal/pbx/leads_test.go`, `internal/zones/zones_test.go`, and `tests/dialer.cjs` in the frontend. The laws about sales calls differ by country; the platform sets no rule by itself.

### Campaigns in which the AI talks

Mode "AI agent" of a campaign. It needs the modules Auto dialer and AI, and a phone agent (AI, Phone agents).

| Feature | Where |
|---|---|
| The AI calls the people of a list, says who it is, talks about what you want to reach, and answers questions from your knowledge base | Campaign settings: AI agent, What the AI should reach, First words |
| Your own questions: words, number, yes or no, one of several choices, date. Needed or only if it fits. An answer that does not fit is asked again | Campaign settings, Questions |
| An answer can fill a field of the contact, also your own fields. What a person wrote there before is not replaced in the standard fields | Questions, Save into the contact |
| Each talk ends with one of your outcomes. "Call me tomorrow at 11" plans the next call for that time; "do not call me" counts everywhere | Outcomes |
| Who wants a person goes to the queue of the campaign. Nobody free: a colleague calls back at the time they choose | Campaign settings, Queue |
| It notices a voicemail and leaves your words; who hangs up without a word is called again after your waiting time | Campaign settings |
| Never more calls at once than the agent has lines. Rules for hours, days, numbers and "do not call" are the same as in every campaign | Campaign, Calling rules |
| What people said: each question as numbers, the last talks, a file with a column for each question | Campaign |
| Talks, successes, hand-overs, price for one success, best hour | AI campaign report |

For other systems: `ai_call.ended` has `campaign_id`, `result`, `note` and `answers`. In many countries automated calls need the consent of the person: use lists of people who agreed.

## Sales CRM
| Feature | Seen in | Status |
|---|---|---|
| Contacts with timeline, import, export, custom fields, tags | all | ✅ |
| Duplicate detection and merge | HubSpot, Zoho | ✅ |
| Lead score | HubSpot, Zoho | ✅ |
| Deal board, forecast | Pipedrive, Zoho | ✅ |
| Products and quotes that customers open, sign and pay | HubSpot, Zoho, PandaDoc | ✅ |
| Sales targets | Pipedrive | ✅ |
| Web forms that create leads and can start a call | HubSpot, Pipedrive | ✅ |
| Automations with branches, waiting, dates, buttons and web addresses | HubSpot, Pipedrive, Zoho | ✅ |
| Tasks, tickets, notes | all | ✅ |

## Order confirmation
| Feature | Seen in | Status |
|---|---|---|
| Automatic call for new cash-on-delivery orders, press to confirm or cancel | ScaleIVR, Moose, IVRSolutions | ✅ |
| Retries, calling hours, call result log | ScaleIVR | ✅ |
| Tag or status written back to the shop | IVRSolutions, Cashify, Confirmify | ✅ |
| WhatsApp message with buttons when nobody answers | CODPilot, Konfirm | ✅ |
| Talk to an agent, change request | not found in the listings: our difference | ✅ |
| Risk of each order from signs with points, with the reasons | [TrueCOD](https://apps.shopify.com/truecod-cod-fraud-protection), [COD Shield](https://apps.shopify.com/cod-shield-1), [CodShield](https://apps.shopify.com/codshield-1) | ✅ |
| Buyers with what they bought and what came back, blocking by hand or after parcels came back | TrueCOD, COD Shield | ✅ |
| Paths: call, confirm at once, let a person decide or cancel, by any detail of the order; try-out without an order | [Shiprocket](https://shiprocket.in/blog/strategies-for-reducing-return-to-origin-in-cod-orders) | ✅ |
| Address check, and the customer says the right address in the call or writes it on the order page; the shop gets it | Shiprocket | ✅ |
| One-time code by phone call or WhatsApp, for any checkout through the API | [COD Verifier](https://apps.shopify.com/cod-verifier-1), [COD Verify](https://apps.shopify.com/cod-verify), [KwikCheckout](https://apps.shopify.com/kwikcheckout) | ✅ |
| One more product offered after the confirmation, added to the order in the shop | [Releasit](https://apps.shopify.com/releasit-cod-order-form), [COD form upsells](https://apps.shopify.com/cod-form-upsells) | ✅ |
| Pay before the delivery with a discount, on the page of the order | [Razorpay](https://razorpay.com/docs/payments/magic-checkout/order-settings/prepay-cod), [DelightChat](https://www.delightchat.io/help-center/automatically-convert-cod-orders-to-prepaid), [Zoko](https://www.zoko.io/learning-article/convert-cod-orders-to-prepaid-flow) | ✅ |
| A call when a parcel could not be handed over; results from couriers, a file or the API | Shiprocket | ✅ |
| Returns report (is the risk right?) and offer report | our difference | ✅ |

Changes to orders in Shopify follow the public documentation of [orderEditBegin](https://shopify.dev/docs/api/admin-graphql/latest/mutations/orderEditBegin), [orderEditAddCustomItem](https://shopify.dev/docs/api/admin-graphql/latest/mutations/orderEditAddCustomItem), [orderEditCommit](https://shopify.dev/docs/api/admin-graphql/latest/mutations/orderEditCommit) and [orderUpdate](https://shopify.dev/docs/api/admin-graphql/latest/mutations/orderUpdate).

Companies can confirm orders for customers of their own. Each customer has shops, API keys, result addresses, a call script, a price, a balance, a report and sign-ins to a small portal.

## Meta
Research and sources are in [META.md](META.md). Built on the public documentation and tested against a stand-in for Meta; see [PROGRESS.md](PROGRESS.md).

| Part | Feature | Status |
|---|---|---|
| Inbox | Shared inbox for WhatsApp, Messenger, Instagram and comments; labels, notes, saved replies, buttons, lists, reactions, quotes, later, sharing out, rating | ✅ |
| Inbox | Automatic answers: welcome, away, words, comment to message; menus and first questions | ✅ |
| AI | Knowledge base from texts, questions, files and websites; AI agents that answer, write drafts, hand over, look up orders and call your own systems | ✅ |
| AI | Any AI service: Claude, OpenAI, Gemini, Groq, DeepSeek, Mistral, OpenRouter, Azure or your own server; a backup model, a model for each agent, own accounts of a company | ✅ |
| AI | Voice messages: understood, written out in the inbox, and answered by voice when you want it | ✅ |
| AI | Test chat, open questions, sources of each answer, summary, translation, limits and prices for each company | ✅ |
| Payments | Links to pay in the chat, from the CRM or the API: card services, any other service without new code, bank transfer with receipt; orders can wait for the money | ✅ |
| Parcels | Where every parcel is, from any courier without new code; the AI tells customers, messages on the way, quick help when a delivery failed, a report for each courier | ✅ |
| WhatsApp calls | Customers call from WhatsApp into the same queues as phone calls; call back with permission, call buttons and links, missed calls in the chat, opening hours, a report | ✅ |
| AI | Deepgram and ElevenLabs for listening and speaking, with their voices in a list; every other service with speech in the format of OpenAI | ✅ |
| AI calls | AI agents answer the phone in the language of the caller, take orders and bookings, confirm orders, and connect a person with a note about the call | ✅ |
| AI calls | Live transcript, listening and taking over; every call with its words, recording, result, mood and orders; hours, limits, prices for a minute and a report | ✅ |
| WhatsApp | Numbers with quality and limits, public profile, chat links with QR code, opt-outs, blocking, what each message costs | ✅ |
| WhatsApp | Templates with pictures, cards, links, coupons and forms; customer forms; catalogue and orders in the chat | ✅ |
| AI and chat sales | Shops: Shopify, WooCommerce, Magento, Daraz, own site or a list in the panel; products with live price, stock and options; delivery prices by place | ✅ |
| AI and chat sales | Orders, bookings, leads and requests that the AI or an agent takes in the chat; own questions, summary, confirmation by button or call, limits, cancelling, reminders, messages for each state | ✅ |
| AI and chat sales | Several brands or topics on one number; ready setups for eight kinds of companies | ✅ |
| Marketing | Customer groups by rules, broadcasts with a test of two templates, follow-ups, message series, sales for each message | ✅ |
| Ads | New ad on one screen, audiences, lead forms, rules, daily results, orders sent back to Meta | ✅ |
| Social | Post calendar, pictures, carousels, reels, stories, first comment, published posts, comments with automatic hiding, AI text | ✅ |
| Reports | Messages, WhatsApp, AI, marketing, ads and posts, each with its own page and CSV | ✅ |
| Other systems | API for messages, contacts, posts, knowledge, AI answers and 13 lists; subscriptions to events; live addresses for Google Sheets, Excel and Power BI; Slack, Discord and Teams; guide and OpenAPI file | ✅ |
| Alone | A plan with only messages, AI and CRM; no page about calls is shown | ✅ |
| Social | Mentions and tags on Instagram, reviews on Facebook | built (page Reviews and mentions) |

### Website chat and SMS in the Inbox

| Part | What it does |
|---|---|
| The window | One line on any website. Own title, words, colour, side, dark look, five languages (English, Urdu, Arabic, Spanish, French, also from right to left). It lives in its own box, works with a strict content policy, with the keyboard, a screen reader and a phone. A live preview shows every change before it is saved |
| Without a website | The same chat as a page of its own, with a link and a QR code |
| Who answers | The team in the Inbox, with the assignment, labels, saved replies, notes and buttons of every other channel; automatic answers; or an AI agent with its own tasks, products and orders |
| Live | Both sides see that somebody writes and what was read. The agent sees the page of the visitor, the pages before, where they came from, device, language and local time |
| Who writes | Asked before the first message, only when nobody is there, or never. A name, address or number that was typed is only a hint for the team: the AI says nothing about orders on it. Your server can sign who is there (HMAC-SHA256), then it is proved and the talk follows the customer to other devices |
| Left the page | An answer that was not read goes out by email, with a private link back into the talk |
| Invitations | A word at the right moment: on some pages, after seconds or a part of the page, for new or returning people, on phones or computers, only while somebody is there. Shown, opened and answered are counted |
| Hours | Outside the hours it takes messages or hides. An AI agent that answers by itself is always there |
| Report | Chats, chats without an answer, time to the first answer, AI and people, ratings, orders, pages where chats begin, hours, devices, team and invitations |
| SMS | Answers to texts come to the Inbox too, from any connected SMS service. Buttons become numbers, the parts of a text are counted while writing, stop words are respected. One switch turns it off |

It is a module of its own: a company can have only the website chat. Tests: `tests/webchat.py`, and in call-f `tests/webchat.cjs` with a small shop in a real browser.

## Calls from the website

A button on the website, a link or a QR code. The visitor talks through the browser, the call rings in the same queues as every other call.

| Part | What it does |
|---|---|
| Button | One line of code. Colour, words, side, pages, phones on or off. Own links and buttons can start a call too, and can say what it is about |
| Where it goes | A queue, call flow, ring group, one person, a conference room or a phone agent of the AI. Each topic can have its own queue |
| Before the call | Name, number and email: no, may or must. Clear words when the microphone is blocked or missing |
| During the call | Place in the line, name of the agent, time, mute, keypad, a warning for a weak connection. The window gets small while the visitor reads on |
| After the call | One to five stars, call again |
| Closed or busy | Take the number and call back (a person or the queue), only say so, or hide. It is due when you open again |
| For the agent | Page, topic, device, and whether name and number are proved or only typed. "This may be ..." joins the call with the right contact in one click |
| Who it is | A signature from your own website, the customer account, or the website chat. A number that was only typed never opens orders or data in call flows or for the AI |
| Safety | One sign-in for one call, only from your own websites, limits for each address, number and button, a longest call |
| Linked with | Website chat (button in the chat, the call is written into it), customer account, contacts, call history, recordings, summaries, missed calls, callbacks, call flows, webhooks, privacy export |
| Report | Calls, talked, not answered, waiting time, rating, topics, pages, hours, devices |

Tests: `tests/webcall.py`, and in call-f `tests/webcall.cjs` with a small shop, real sound and real queues.

## Commissions

What people earn with their sales, worked out by the system and checked by both sides.

| Part | What it does |
|---|---|
| Plans | What counts: won deals, invoices sent or paid, orders confirmed or delivered, orders in chats, successful calls, meetings. A company sees only what its modules have |
| How much | A percentage or a fixed amount, higher rates from an amount, a number or a part of the goal on, for the part above or for everything. Month, quarter or year |
| Who | Everybody, teams or people; own goals for some; the team lead gets a part on top |
| Limits | Smallest sale, one pipeline, without tax, the most for one person, days to wait in case the customer sends it back |
| Try it | What a plan would have brought in the last three months, before anybody sees it |
| Shared sales | A deal or an invoice shared by percent |
| My commission | Every line with its sale, the way to the next step, what open deals would bring, twelve months, own file. A question at any line |
| All commissions | Everybody in one month, extra amounts and deductions, answers, approval, payment with a reference, file for the payroll |
| Later changes | An approved month stays. A lost deal, a credit note or a return becomes a correction in the next open month |
| Other currencies | Changed into the money of the company with the rate of that day |
| Linked with | Deals, invoices, payments, orders, chats, calls, meetings, teams, notices, reports by email, privacy export, API and events |

Nobody approves their own month, unless there is nobody else who may. Tests: `tests/commission.py`, and in call-f `tests/commission.cjs`.

## Quotes

| Part | What it does |
|---|---|
| Writing | Products, own lines, headings, discounts per line and in all, tax on top or inside, amounts paid once, monthly or yearly. Beside it stands the page as the customer will see it |
| Choice | A line can be optional, its quantity can be changed by the customer, or it is one of several to choose from. The sums follow at once, and the server works them out again |
| Templates and settings | Whole quotes to start from; number, days valid, tax, words at the top, terms, language and reminders for every new quote |
| Approval | From a discount you set, somebody with the right has to approve before it can go out. A change of the quote asks again |
| Sending | Email, SMS, the chat of the customer, or a link to copy |
| The page of the customer | In the language of the quote, also from right to left, on a phone, and without scripts. Ask, sign with a finger or a name, decline with a reason, download the PDF |
| The proof | What was agreed is kept as it was, with name, signature, time, address, device and a fingerprint (SHA-256) of the content |
| Paying | All at once, a part, or later, with the ways to pay of the company |
| After it | The deal gets the value and is won, people are told, an automation can begin. Without an answer the customer is reminded, and after the last day the quote ends |
| Changes | A quote that was sent is changed as a new version; the old ones stay readable, and the old link shows the new one |
| Report | Sent, opened, accepted, value, time to the answer, why customers decline, by person and by template |
| For others | Lists and actions in the API, events for web addresses, a box on the page of the contact and in the deal |

Tests: `tests/quotes.py`, and in call-f `tests/quotes.cjs`.

## Email, SMS and robo calls
A module of its own, called `outreach`. It works without the CRM, without Meta and without the call centre; robo calls then use its own lines.

| Part | Feature |
|---|---|
| Email campaigns | Editor with parts and live preview, values of the contact, test of two subjects, opened, clicked, unsubscribed, orders within 7 days, unsubscribe with one click |
| SMS campaigns | Short links that count, parts and price before sending, reports of arrival, answers of customers in the contact, STOP and START |
| Robo calls | A text, a recording or a call flow; keys for yes, no, agent, text, again and never again; answering machines; more tries; a queue for people who want to talk |
| For all of them | Customer group or everybody, planned, every day, week or month, hours, days, at most so many in an hour, nobody twice within some days, a test to yourself, pause, change, copy |
| Reminders | Before or after a meeting, booking, payment, quote, deal, or any own date of the contact, also every year; by email, SMS or call. Nothing goes out for a meeting that has begun |
| On demand | An automation, a message series, a call flow or your own system starts a campaign for one person: `POST /v1/campaigns/{id}/people`; `POST /v1/sms` sends one text. Whoever said no is refused |
| Landing pages | Big start, reasons, questions, pictures, customer voices and a website form; visits, entries and the campaign they came from |
| SMS services | Twilio, Vonage, Plivo, Telnyx and MessageBird need only their keys; any other service is described in the panel. The platform can offer its own service and charge each part from the balance |
| Reports | Email, SMS and robo calls, each with its own page, Excel, CSV and by email |

SMS services were tried with a stand-in that answers like them, not with real accounts.

## Connections and platform
| Feature | Status |
|---|---|
| Dialer SDK: the phone inside any website, click to call, events | ✅ |
| API and signed webhooks for orders, calls and contacts | ✅ |
| Shopify, WooCommerce, Magento and own shops; Daraz with orders to confirm, products and stock | ✅ |
| Companies, plans, modules, roles, sidebar for each role | ✅ |
| Every Asterisk table in the database and editable in the panel | ✅ |

## Other CRMs
A company that stays with its CRM can use only the parts it needs here. Settings → Connections → Other CRMs.

- HubSpot (private app token), Salesforce (client credentials), Zoho CRM (self client), Pipedrive (API token), and any other system with a REST interface that is described in the panel: addresses, fields, search, history.
- Contacts, companies, deals and tickets are kept the same. Every pair remembers the values both sides had last time, so changes to different fields on both sides both stay. When the same field changed, the newest counts, or always one side.
- Field by field: direction, partner of each value (stages, choices), own fields, a fixed value for new records. "Try with real records" shows what would happen before anything is saved.
- The same people are found by email and phone, companies by name. Only some records: by a field there, by a customer group here. Owners are found by email or chosen.
- Calls (who, how long, result, notes, summary, link to the recording), notes, tasks and meetings go into the history there.
- A caller nobody knows here is looked up there while the phone rings, and the agent sees the name.
- Changes from here go out within seconds, whatever made them: panel, imports, automations, AI, calls. Changes from there are read every 1 minute to 1 day.
- Busy or missing systems are tried again later, one wrong record does not stop the others, and the Sync log says what happened to each record and why. Records deleted on one side stay on the other and do not come back.

The requests follow the public documentation and were tested against `tests/crmmock.py`, a stand-in that checks them the same way. No real account was used: try a new connection with a test account of that system first.

## Your own records and automations
What a company needs beside contacts and deals is made in the panel. Settings → Build your own. It works in every company, with every module, and costs nothing extra.

| Record types | |
|---|---|
| A kind of your own (properties, cars, contracts, repairs, policies, applicants, anything) with name, icon and a place in the sidebar; six ready examples | ✅ |
| Fields: text, number, date, yes or no, choice, several choices, web address, a person of the team, a link to any other record, and numbers that are worked out from other fields (`{price} * {months}`) | ✅ |
| Steps with colours, a board to drag cards (or with the keyboard), a list with filters, saved views, own columns, bulk changes, import and export | ✅ |
| A page for each record with notes, the full history of changes, and everything that belongs to it. Contacts, companies, deals and tickets show their own records too | ✅ |
| Who sees and who changes each kind, or people see only their own ones | ✅ |
| In the search, in the report builder and dashboards, in webhooks, and in the API: `/v1/record-types`, `/v1/records/{type}` | ✅ |

| Automations | |
|---|---|
| Start: something happens (67 events), a record is added, changed or deleted, a field gets a certain value, days before or after a date, every hour, day, week or month, a button on the record, or a call from another system to an own address | ✅ |
| Conditions on the record, its contact, what the start brought and what earlier steps found out | ✅ |
| Branches inside branches; wait for a time or until a date; wait until something happens, and do something else if it does not happen in time | ✅ |
| Steps: change fields, create any record, give it to somebody in turns or by the least work, notes, tasks, notify, email, SMS, WhatsApp, message series, robo call, dialer campaign, ask the AI, send to another system and use its answer, start another automation | ✅ |
| Test with a real record: every step says what it would do, and nothing is changed or sent | ✅ |
| Log of every run with each step; stop it, go on at once, or try a failed step again | ✅ |

Runs are kept in the database, so waiting goes on after a restart. An automation that would start itself again and again is stopped, web requests cannot reach the inner network, and a mistake in one step is written down where it happened.

Tests: `tests/nocode.py` (engine, rights, API, reports, safety) and `tests/nocode.cjs` in the frontend, which builds a record type and an automation as a person does.


### Workflows on a canvas
An automation can be a list of steps or a drawing of boxes and lines. A list becomes a drawing with one click. Call flows use the same canvas.

| Canvas | |
|---|---|
| Drag steps from the left or press the plus of a way; lines by dragging; arrange, zoom, copy, undo, keyboard | ✅ |
| Ask the customer in a chat with buttons, by SMS with numbers, or by phone with keys. Every answer is a way of its own, also "no answer in time", "something else" and "could not ask". The AI can say which answer is meant | ✅ |
| Decide: a condition, many ways with conditions, a split by chance (the same customer always goes the same way), wait, wait until something happens, wait for opening hours | ✅ |
| Work: find records, go through a list one by one, do several things at the same time and wait for all, work out numbers, days and codes, make an order in the shop, answer the system that asked | ✅ |
| The team: into the queue as a callback, ring somebody and call the customer, hand the chat to a person, the team or the AI | ✅ |
| Workflows inside workflows, with their results; a call flow runs a workflow while the caller waits and uses its answer | ✅ |
| What is missing is said at each step while you draw. A workflow that is off may be unfinished | ✅ |
| Test with a real record: the way lights up, nothing is sent | ✅ |
| Traffic: how many went each way, where runs wait and where they failed, for 1 to 60 days | ✅ |
| Every run on the canvas with the values of each step; run again from the start or from any step | ✅ |
| Versions: the last 100, with who and when. Runs that wait go on with theirs | ✅ |
| Save as a file and take it in again, also in another company. Keys are left out | ✅ |
| 11 ready workflows that join modules: left cart, new lead, order in a chat, parcel not handed over, missed call, sleeping customers, late invoice, bad rating, new article, waiting tickets, an answer for a call flow. Only what the company has is offered | ✅ |
| "All workflows": automations, call flows, message series and campaigns in one list by what starts them, with starts, what goes on now and failures | ✅ |

### Chat flows
Conversations that a company draws itself. They run on WhatsApp, Messenger, Instagram, Telegram, the website chat, own channels and SMS, and need no AI.

| Chat flows | |
|---|---|
| Begin with the first message of somebody new, after a pause, with certain words, or with everything that nothing else answers; for chosen channels, only while open or closed | ✅ |
| Words that begin again and words for a person work at every question. When a colleague writes, the flow stops | ✅ |
| Ask with buttons, one from a list, or a number, day, email, phone number or file, each checked | ✅ |
| Book a time: free days and times from the calendars behind a booking page, with a chosen person if wanted | ✅ |
| Choose products: search, categories, variants, number and basket, with live price and stock of the shop | ✅ |
| Ask for the details: every question of a chat service (order, booking, lead, any request), without asking again what is known | ✅ |
| Make the order as the chat service says: thank-you words, payment link, call to confirm, tag and deal | ✅ |
| Messages with a button, a picture or a file; own words for every sentence; English, Spanish or French | ✅ |
| Everything else of the canvas: conditions, tickets, deals, callbacks, calls, the AI, other workflows | ✅ |
| Try the chat beside the canvas before anybody sees it; take an answer back; the way lights up | ✅ |
| The order in which flows are looked at; 6 ready flows; report with bookings, orders, hand-overs and the questions where people stop | ✅ |

Tests: `tests/chatflows.py` and `tests/chatflows.cjs` in the frontend.

## Email
| Feature | Status |
|---|---|
| Mail servers from the panel, for the platform and for each company, with a test that explains the problem | ✅ |
| Companies without a server send over that of the platform, with a daily limit | ✅ |
| Invitations and forgotten passwords by a link that works once | ✅ |
| Voicemail with the recording, missed calls, due tasks; each person chooses; queues and ring groups have their own list | ✅ |
| "Send an email" in automations and message series | ✅ |
| List of all emails with status, reason and a new try | ✅ |

## Safe sending

| Area | What it does | State |
|---|---|---|
| Sending domains | Reads SPF, DKIM, DMARC and MX of every sender address, says what is missing and shows the finished record to copy. Knows the common mail services. Checked every day | ✅ |
| Signature | The system can sign emails itself (DKIM, 2048 bit). It starts only when the record is found | ✅ |
| Returned emails | From three sides: the mail server refuses at once, a report arrives in the mailbox (IMAP), or the mail service tells it (SES, SendGrid, Mailgun, Postmark, Brevo, Mailjet, SparkPost, Resend, own form) | ✅ |
| Blocked addresses | Addresses that do not exist and people who marked an email as spam get nothing more. A full mailbox counts after several times | ✅ |
| Limit for each person | At most so many messages in so many days, over email, SMS, WhatsApp and robo calls together. A series waits, a campaign leaves the person out, important news may ignore it | ✅ |
| People who never open | Left out of email campaigns after a number of emails | ✅ |
| Slow start and daily limit | A new sender starts with 50 a day and grows by half each day. Campaigns can have a server of their own | ✅ |
| Campaign stops itself | When too many emails come back or too many people report spam. It says why | ✅ |
| Customer groups | Got, opened, clicked an email in the last days, or not | ✅ |

## Consent

| Area | What it does | State |
|---|---|---|
| Topics | What a company writes about. A topic goes to everybody who did not say no, or only to people who chose it | ✅ |
| Choice page | Each customer has an own page, linked in every campaign email: email, SMS, WhatsApp, topics, a break of 30 or 90 days, or nothing at all. Texts and look come from the panel | ✅ |
| Who gets campaigns | For each way: everybody who did not say no, or only people who said yes | ✅ |
| Confirming an address | A form can ask new people to press a button in an email. Asked once more, never more than three times. Who left comes back only this way | ✅ |
| Box in a form | Website forms and landing pages can show a box with own words. It counts for the ways and the topic that the company chooses | ✅ |
| Consent record | Every yes and no with time, place, words, internet address and who wrote it. Nobody can change it | ✅ |
| Everywhere the same | Campaigns, broadcasts, series, customer groups, import, joining contacts, API (`/v1/contacts/{id}/consent`, `/v1/topics`), events `contact.opted_in`, `contact.opted_out`, `contact.confirmed` | ✅ |
| Postal address | Stands under every campaign email | ✅ |

## Websites

One line on a website shows who visits, what they look at, what stays in the cart and which campaign brought them. It works alone with the marketing module and is set up in the panel.

| Part | What it does |
|---|---|
| Script | `/w/<number>.js`, loaded without slowing the page. Counts pages (also those that change without loading), visits, time, device and where people come from: ads, search, social media, email, SMS, WhatsApp, AI answers, other websites, own campaigns |
| Products and carts | Shopify and WooCommerce carts, products described for Google (schema.org, Open Graph) and events for Google Analytics 4 are understood without work. Everything else with one line: `switchyard('product' / 'cart' / 'order' / 'event', …)`. Products are matched with the connected shop |
| Who it is | A visitor becomes known through one of our forms, a link in a campaign, or when the website says so. Without a signature a page can never change a contact. A second person at the same browser gets a history of their own |
| Privacy | A question first if wanted, "do not track" and Global Privacy Control followed, visits deleted after the days you choose, own office left out, `#sy-off` for single browsers. Who says no is only a number |
| Left carts | After the minutes you choose, the event `site.cart_left` starts automations, once per cart and day. An order from the shop closes the cart |
| Pages | Websites, Visitors (live, with every step of every visit), Carts, Website report (sources, campaigns, way from visit to order, products, searches), and "On your website" on each contact |
| Also | Customer groups by visit, page, product and left cart; events for webhooks and automations; `GET /v1/carts`; the visits of landing pages |

Only addresses on the list of the website may report. Links, pictures and names from a browser are cleaned before they can appear in a message. Tests: `tests/sites.py`, and in call-f `tests/sites.cjs` with a small shop in a real browser.

### Pop-ups

| Part | What it does |
|---|---|
| Places | In the middle, in a corner, a bar at the top or at the bottom. Six ready examples, everything can be changed, with a live preview for computer and phone |
| Goals | Fill in a form (its consent box, topic, tag and confirming email count here too), open a page, a chat or a call, copy a code, or only read |
| When | After seconds, after a part of the page, when somebody is about to leave, between two dates |
| Who | New or returning, known or unknown, bought or not, a customer group, where they came from, pages, cart, phone or computer. Never again after a success, and a rest of the days you choose after closing |
| Extras | A countdown, "only {{missing}} until free delivery" that follows the cart, own colours and letters, picture, dark look |
| Two versions | Half of the people see each. The page says whether the difference is more than chance, and shows orders in the 30 days after |
| Safe | It lives in its own box, so the style of the shop cannot break it and it cannot break the shop. Keyboard, screen reader and phone are covered. The visitor's browser never learns the rules about persons |

Tests: `tests/popups.py`, and `tests/popups.cjs` in call-f.

### Coupons and shop journeys

| Part | What it does |
|---|---|
| Coupons | Percent, a fixed amount or free delivery. A code of its own for each person, one code for everybody, or a list of codes from elsewhere. Smallest order, last day, days each code is good, once per person |
| Made in the shop | Shopify, WooCommerce and your own shop make each code themselves, so the discount works at the till. Without a connection the code is taken by hand or over the API |
| Where a code goes | Email and SMS campaigns, message series, automations, pop-ups, and by hand on the page of a contact when agents may. `{{coupon}}`, `{{coupon_gives}}` and `{{coupon_until}}` fill in the text |
| No double codes | The same person keeps a code until it is used or too old. A test message never uses one up |
| Results | Given, used, sales and average order, by day and by where the code came from |
| Ready journeys | Cart left behind, looked but did not buy, back in stock, cheaper now, after the purchase, welcome with a coupon, win back. One click fills in the whole series |
| Waiting for products | "Tell me when it is back" and "when it is cheaper" as a pop-up, a form or over the API. People who asked are told even when they get no other offers |
| Products | Stock and prices come from the connected shops, also for companies that have only Marketing |

A list of used codes is read from Shopify and WooCommerce every 30 minutes; orders over the shop's webhook count at once. Tests: `tests/coupons.py`, and `tests/coupons.cjs` in call-f.

### Better emails

| Part | What it does |
|---|---|
| Parts of an email | Heading, text, button, picture (address or file, with a link), products, two or three columns, coupon, links, line. Each part can stand in the middle, in a coloured box, and be shown only to a customer group or to everybody but one |
| Products | Chosen ones, favourites, the newest, cheaper than before, what this person looked at, what is similar to it, or what is in their cart. Price and stock are looked up when each email goes out; sold out products and those that the person bought are left out, and no product comes twice |
| Look and designs | Colours, logo and letters for each email. Eight emails to start from, and own designs under Marketing → Campaigns → Email designs |
| Values | `{{first_name \| or there}}` gives another word when a value is empty |
| AI | Writes the email or text from your facts in a tone and language, gives ideas for the subject, and makes one text shorter, friendlier, more formal, correct or translated. Counts against the limit of the company |
| Check | Addresses that do not answer, values that nobody has, capitals, long subjects, pictures without a description, size, missing coupon or mail server. It runs again before the email goes out |
| Preview | As a phone or a computer, and as any contact sees it |
| Best hour | Each person gets it in the hour in which they usually open, click or visit, within the sending hours of the campaign |
| Once more | To those who did not open it, some days later by itself or as a draft by hand, with another subject |
| Where people clicked | The email with the share of people on each button, picture and product. The same address in two places counts for each place. "Show it in the browser" is in every email |

Some mail programs open every email by themselves, so "opened" is always a little too high. Tests: `tests/mails.py`, and `tests/mails.cjs` in call-f.

### Points and value of customers

| Part | What it does |
|---|---|
| Rules for points | For what people do (26 things: website, forms, emails, texts, broadcasts, calls, meetings, orders, opting out) and for who they are (the same rules as customer groups). Each rule has points, how often it counts and for how many days. Marketing → People → Points |
| Fading | Points for what people do are worth half after a time you choose. Points for who somebody is count while it is true |
| Reasons | The contact page shows where every point comes from. Points by hand or from automations stay beside them, and two contacts that become one keep theirs |
| Hot, warm, cold | Own limits. A change is the event `contact.level`, for automations, message series and other systems, seconds after it happened |
| Customer value | Best, comes back, new, bought once, good but late, sleeping, lost. Late is measured by the usual time between the orders of each customer, or by days you set. A change is the event `customer.group` |
| Using it | One click makes a customer group of any of them and starts an email, SMS, robo call or broadcast. "Interest" and "As a customer" are rules for groups |
| Report | How the groups change, sales by group, who bought again within one to six months, recency by frequency, which rules find hot people |

The next twelve months are an estimate: average order × orders a year at the pace so far, only for customers who come back and are not late.

### Marketing plans, profit and approval
| What | Where |
|---|---|
| One plan over all ways: email, SMS, robo calls, WhatsApp, series, ads, posts, links, forms, coupons and names in the address (`utm_campaign`), with a goal, a budget, dates and a responsible person | Marketing plans |
| Costs count by themselves: ads from Meta, WhatsApp by the prices of Meta, texts, calls and emails by your prices. Everything else is written down and can be spread over days | Marketing costs |
| At 80% and 100% of the budget the responsible person is told. If you want, campaigns, broadcasts and Meta ads of the plan are paused by themselves | Marketing plans |
| Who gets the credit for a sale: the last, the first, all the same, or the first and last most. You also choose the number of days, and what is left of a sale after the goods are paid | Marketing plans, How sales are counted |
| A copy of a plan has new dates, its costs and drafts of its messages | Marketing plan |
| Everything that goes out in one month, with plans as bars and your sales days. What still waits can be dragged to another day | Marketing calendar, Sales days |
| Somebody has to say yes first: for campaigns, broadcasts and posts, from a number of people on, and always by a second person if you want. A change after the approval needs a new one | Approvals |
| Some people get nothing, for one campaign or for all marketing. The page compares who bought, and says so when there are too few people to be sure | Comparison groups |
| What each campaign, ad, post and link costs and brings, the way of customers to the order, the time until it, and what a new customer costs | What marketing brings |

Events for other systems: `plan.budget`, `marketing.check`. The right to approve is part of each role.

### Surveys, reviews and mentions
| What | Where |
|---|---|
| Four kinds: would you recommend us (0 to 10), how happy were you, how easy was it, and your own questions. Each has more questions, and you choose who sees which: happy, so-so or unhappy people | Surveys |
| Asks by itself after an order was paid, an order arrived, a ticket was solved, a call or a meeting: hours later, only between the hours you set, by email, SMS or WhatsApp, for all or for a part of the people, with one reminder. Nobody gets the same survey again before the days you set | Surveys |
| The question stands in the email and one tap answers it. A program that only opens the link saves nothing | Surveys, Email campaigns |
| The same link in campaigns, series, automations (`{{survey_5}}`), on paper or on a website | Surveys |
| An unhappy customer: a task, an email and a notice for the person you choose, and a list of answers that nobody looked at | Survey answers |
| The result over time, all answers, by staff member, own words of customers and a summary of them by AI | Surveys |
| A coupon as a thank-you: for everybody who answers, never only for good answers | Surveys |
| Reviews of each product of an order with stars, words and pictures. You let them through or answer them. Hiding needs a reason, and "it is bad" is none | Reviews |
| Reviews and stars on your website with one line of HTML; "Bought it" stands only on reviews of real orders | Reviews, Websites |
| Who names or tags you on Instagram, names your page on Facebook or recommends it: in one list, answered from here | Mentions |
| Groups of customers by their last answer or review, points for them, and the report "What customers say" | Customer groups, Points, Reports |

Events for other systems: `survey.answered`, `review.received`, `mention.received`. What the networks do not give: mentions in stories, in posts of private accounts, and answers to tagged pictures.

### Leads from other networks

| What | How |
|---|---|
| Google Ads | Its lead forms call an address of ours for every lead. Address and key are copied from the panel into Google. The test of Google shows up on the page and makes no contact |
| TikTok, LinkedIn and others | Through Make, Zapier or any tool that can send a web request. JSON of any shape and simple forms are understood, with the usual names of fields |
| Names we do not know | They are listed with an example, and somebody says once what they mean |
| Then | The same path as for Meta: a contact without doubles, tags, an owner, a call campaign, lead rules, automations, the list with the time until somebody answered |
| Safety | A key for each connection that can be changed, the same lead only once, a limit for each minute, a wrong key and a lead without phone and email are shown on the page |

### Results for Google, LinkedIn and TikTok
Marketing, Ads, Results for networks. The networks learn which clicks and leads became good leads and sales, so that they look for more people like those. Meta was there before; now Google Ads, LinkedIn and TikTok are on the same page.
- Google and LinkedIn: a person presses “Sign in”. The app behind it is entered once by the super admin (Marketing, Network apps), or a company uses its own. Only the person who started a sign-in can finish it. TikTok: the ID and the access token of the pixel.
- Told are won deals, orders and purchases on the website, and contacts that became qualified, each once. The last click before the sale counts, for 90 days (TikTok 28). A sale can wait up to 5 days, so that cancelled orders are never told.
- Usually only the number that the network gave the click goes out. Email address and phone number go out only if the company switches it on, and only hashed.
- Trouble at a network is tried again, a refusal is shown with its reason. Google checks sales later: after 30 minutes we ask what became of them. When a sign-in ends, its owner gets a notice and results wait up to a week.
- Goals at LinkedIn can be made from the panel. At Google they are made in Google Ads and their number is entered.
- Tested against `tests/netmock.py`, a stand-in written from the public documentation. No real account was used. Google and LinkedIn must approve an app before other companies can sign in with it.

### Posts on LinkedIn, TikTok, YouTube and Google Business, and Google reviews
Marketing, Social media, Channels. A person signs in once for each network, and its pages, accounts and places stand in the post calendar next to Facebook and Instagram. A company with only the marketing module can use them without Meta.
- One post goes to all chosen channels. Each can have its own text and its own choices: title, who can see it, button, made for children, comments, paid partnership. The preview shows each channel.
- What a network does not take is said while writing, not at publishing time: length, number and kind of files, a missing title.
- LinkedIn: text, a link with a title, up to 20 pictures, or a video. TikTok: a video or up to 35 pictures; who can see it must be chosen by hand for every post, as TikTok demands. YouTube: one video. Google Business: a text with a picture and a button.
- Each target is published by itself. If one fails, the reason is shown and “Try again” touches only that one. A network that asks us to wait gets another try later. If we do not know whether a post went out, a person is asked to look, so that nothing appears twice.
- Reviews of places on Google come to the page Reviews every 15 minutes. An answer is written here and stands at Google at once. They are not shown by our website widget, because Google does not want that.
- Numbers (reach, likes) come only for Facebook and Instagram so far.
- Tested against `tests/netmock.py`, no real account was used. Before others can use an app, LinkedIn must approve the Community Management API, TikTok must check the app (until then only the owner sees the posts, and TikTok does not approve tools that a company makes for its own accounts), and Google must give access to its Business Profile APIs.

### Two versions of a landing page

| What | How |
|---|---|
| Second version | A copy of the page where one thing is changed. From 10 to 70 of 100 visitors see it, and the same person always sees the same one, without a cookie |
| What counts | How many visitors fill in the form. Robots and whoever sends the form twice are left out |
| When it is over | After a whole week, at least 100 visits for each version, and 95% certainty. The page says in plain words what is still missing, and how likely it is that the second one is better |
| Then | The better one stays by itself, or somebody decides. After 60 days without a clear difference the first one stays. Earlier tests are kept with their numbers |
| Safety | The content cannot be changed while a test runs, because the numbers would mix two pages |

### Notifications in the browser
Marketing, Notifications. Short messages on the phone or computer of people who allowed them on the website, also when it is closed. Many of them never gave a name or an address, so this reaches people whom no email can reach.
| What | How |
|---|---|
| Asking | A pop-up asks first and the browser only after a yes, because browsers block websites that ask at once. Who said "not now" or whose browser cannot do it is left in peace |
| Two ways | A small window of our address, which works on every website, or one file on the website itself. With the file the browser shows the name of the website |
| Who it is | A browser joins the contact as soon as we know who it is. A person with several browsers gets a message once, and if one browser is gone, another one takes over |
| Campaigns | Title, text, picture, link, until when it is worth showing, two versions with a winner, topics, groups, a limit per person, approval, comparison group. Everybody who allowed it, also without a name |
| By themselves | A welcome, one reminder of a left cart, the step "Send a notification" in automations and series, and `POST /v1/notifications` |
| Numbers | Sent, shown, clicked, and what people bought within 7 days. Reports, Notifications |
| Test | It appears in the browser of whoever writes it |

- Each company has its own pair of keys. Messages are sealed for one browser (RFC 8291) and signed (RFC 8292), so the services of Google, Apple, Mozilla and Microsoft cannot read them. We send only to addresses of these four.
- Not possible: on iPhones and iPads only after somebody added the website to the home screen (iOS 16.4 or newer). Pictures do not appear in Safari.
- Tested in a real Chrome, and against a stand-in that opens and checks every message as the services do. The services themselves cannot be reached from the test machine.

### Rewards and friends
| What | Where |
|---|---|
| Points for every order. They wait until the order arrived and cannot come back any more, and they go again when it is cancelled or returned | Rewards program |
| Points for joining, the first order, a birthday, a review (good or bad), a survey, the confirmed address, complete details. Anything else with the step "Give points" in automations and series, or over the API | Rewards program, Automations |
| Gifts: a new code for the shop each time, or something your team hands over, with a list of what waits. Only from a level, or only so often, if you want | Gifts, Points history |
| Levels by what somebody spent or by points, over the months you choose: more points for each order, points on getting there, other advantages | Levels |
| Points that nobody uses end after the months you set, never without a warning before | Rewards program |
| Every member has an own page without a password: points, gifts, levels, history, link for friends. Whoever lost it asks for it with the email address or phone number; the page never says who is a customer | Own page |
| Friends: the friend gets a code by email, the customer gets points when the first order arrived and stayed. Same device, internet connection, name, address or email, or very many friends: a person decides | Friends |
| Nobody brings themselves, a customer or a second spelling of an address that came before | Friends |
| Points by hand need a reason and stand in the history with the name. There is a limit for a day, and nobody does it for their own account. The right is part of the role | Contact, Points history |
| {{points}}, {{reward_level}}, {{rewards_link}} and {{friend_link}} in campaigns, series and automations; groups of customers by points, level and friends; the AI in the chat knows the points of who writes | Messages, Customer groups |
| Report: members compared with others, points given, used and ended, gifts, levels, who brings friends, changes by hand | Reports |

Events for other systems: `reward.joined`, `reward.earned`, `reward.level`, `reward.taken`, `reward.expiring`, `reward.changed`, `friend.joined`, `friend.ordered`. API: `/v1/points`.

## Blog

Marketing, group Blog. For companies with marketing or Meta; people without the right do not see it.

| What | How it works |
| --- | --- |
| Writing | Pictures, tables, questions with answers, products, forms and films. A check beside the text says what search engines and readers miss. Pasted pages are cleaned, scripts never get in |
| Going online | At once, at a time, or after somebody approved it. Changes to an article that is online wait until they are published. Earlier versions stay, and an old address leads to the new one |
| The pages | Topics, authors, 12 languages, search, feed, site map and the data search engines read. On the own address of the company or on the platform |
| Readers | Visits and people who read to the end are counted without a cookie. Forms below an article that make a contact with the article as the source |
| Emails | About each new article, or once a week as a collection: ready to send, or sent by itself during the day |
| Moving in | WordPress and feeds with topics, authors, dates and pictures. A second import brings nothing twice |
| AI | Ideas, a plan, a whole article, and titles for search results. What it writes is cleaned like everything else |
| Other systems | API to read and write articles (right `articles`), and the event `article.published` |

## Being found

Marketing, group Being found. For companies with marketing or Meta. The numbers come from Google Search Console, which is free. Somebody signs in once with the Google account that sees the website there.

| What | How it works |
| --- | --- |
| Google search | Clicks, times shown and average place for 7 days up to 12 months, against the time before; words and pages that win and lose; devices and countries. “Worth a look” counts what can be improved and leads to the list |
| Search words | Close to the top (place 8 to 20), few clicks for their place, two of your pages for one word, new, watched. A word leads to its article, or starts a new one |
| Pages at Google | Whether Google shows a page, what it says if not, and what to do about it. Articles are asked about first, because Google allows 2,000 questions a day for a website |
| Answers of AI | How often Google’s AI showed your pages, visitors from assistants such as ChatGPT, and which programs read the blog |
| Website check | Reads up to 1,000 pages of any website and finds 35 kinds of mistakes and remarks: dead links, slow pages, missing titles, hidden pages, wrong site maps and more. It obeys robots.txt, reads slowly and changes nothing. Every week or month by itself, with a notice about new mistakes |
| Search setup | Sign-in, websites, site maps, telling Bing and others at once (IndexNow), tags of Google and Bing, who gets notices |
| In the editor of an article | Whether it is in Google, its clicks, and the words people search that are not in the text yet |

The numbers of the last two or three days still grow, so comparisons leave them out. Google keeps 16 months; they are fetched in steps, and the same time is kept here. The report, the report by email and the API (`GET /v1/search`, right `search`) use the same numbers.

For the platform owner: the Google app (Marketing, Network apps) needs the Search Console API and the right `webmasters`. Google checks apps with this right before anybody may use them.

## CRM structure
| Feature | State |
|---|---|
| Companies with their people, deals, calls, notes and tickets on one page; made by themselves from the contacts | ✅ |
| Several pipelines, each with its own stages, chance to win and days until a deal counts as stuck | ✅ |
| Reason for each lost deal; the way of a deal through the stages | ✅ |
| Own fields for contacts, companies, deals and tickets: in forms, lists, filters, imports, exports and the API | ✅ |
| Filters on every list, saved as views for oneself or the team; choice of columns | ✅ |
| Event `deal.stuck` for automations and webhooks | ✅ |
| Sales report by pipeline: how deals move on, reasons, time to win, best companies, likely income | ✅ |

## CRM daily work

| Feature | State |
|---|---|
| Lead rules: which leads (source and any field), who gets them, in turns with shares or to the person with the fewest open leads, only people who are there, most open leads | ✅ |
| Time to get in touch, counted in the opening hours; the lead goes to the next person when nobody did, and the supervisor hears of it | ✅ |
| Change, tag, email, share out or delete many lines at once, also all lines of a filter | ✅ |
| Emails from the contact: own mailbox, texts to start from, files, copies, send later, signature; all of it in the history | ✅ |
| Emails to many contacts, each with their own words and a link to stop them | ✅ |
| Calendar by day, week and month: move with the mouse, colleagues, shifts, tasks | ✅ |
| Invitations with a calendar file, reminders by email, and what became of the meeting | ✅ |
| Calendars of Google, Outlook and others as busy times; own meetings on the phone | ✅ |
| Booking pages without code: people, hours, length, breaks, questions; the guest moves or cancels alone; also in a frame on a website | ✅ |
| Lead report (how fast answers win) and meeting report | ✅ |

Sources: [Dynamics 365 lead distribution](https://learn.microsoft.com/en-us/dynamics365/sales/understand-lead-distributions-assignment-rules) · [RealGeeks lead assignment](https://support.realgeeks.com/Lead-Assignment) · [monday.com lead routing](https://monday.com/blog/crm-and-sales/automated-lead-routing/) · [LeadSquared lead routing](https://www.leadsquared.com/learn/sales/lead-routing-guide/) · [Zoho calendar booking](https://help.zoho.com/portal/en/kb/crm/collaborate-and-increase-team-productivity/calendar-management/articles/calendar-booking) · [Nutshell scheduler](https://www.nutshell.com/features/meeting-scheduler)

## Tickets
| Feature | State |
|---|---|
| Emails become tickets: a mailbox that is read (IMAP), or emails that a mail service forwards | ✅ |
| Answers find their ticket by the number inside the email, never by the subject of a stranger; absences, newsletters and mail loops are recognised | ✅ |
| A page for customers without an account, also inside a website: write, add files, follow, answer, rate | ✅ |
| Tickets also from calls, chats, call flows, the AI, automations and other systems | ✅ |
| One page for a ticket: emails, chat, notes and what happened; ready texts, files, copies, drafts and summary by the AI; who else is there | ✅ |
| Teams that share new tickets out by turns or by load, only to people who are there, with a limit | ✅ |
| Categories, own fields, and rules that sort new tickets | ✅ |
| Answer times by priority in the opening hours: first answer, next answer, solution; steps before and after they are over | ✅ |
| Join tickets, open again, follow-up tickets, reminders and closing when the customer is silent | ✅ |
| Report: speed, answer times kept, ratings, categories, teams, people, age of open tickets | ✅ |

Sources: [Zendesk answer times](https://support.zendesk.com/hc/en-us/articles/4408829459866-Defining-SLA-policies) · [how they work](https://support.zendesk.com/hc/en-us/articles/5600997516058-About-SLA-policies-and-how-they-work) · [pausing the clock](https://support.zendesk.com/hc/en-us/articles/4408825745690-Can-I-pause-the-SLA-timer-or-reset-it-under-certain-conditions) · [GitLab support metrics](https://handbook.gitlab.com/handbook/security/customer-support-operations/zendesk/metrics-definitions/) · [Freshdesk ticketing](https://www.freshworks.com/freshdesk/ticketing/) · [emails in the wrong ticket](https://support.zendesk.com/hc/en-us/articles/4408821051034-Why-do-emails-thread-to-the-wrong-ticket) · [Auto-Submitted](https://docs.whmcs.com/troubleshooting/troubleshoot-the-support-system/ticket-replies/auto-submitted-header-errors) · [mail loops](https://community.intercom.com/proactive-support-11/autoresponder-emails-from-customers-creating-ticket-loops-10850) · [numbers in emails](https://community.hubspot.com/t/help-desk-email-channel-should-issue-and-parse-its-own-thread-identifier/157990)

## Help pages, files and voicemail

### Help pages

Pages: Support, Help pages (articles, topics, what people look for, what readers say, settings) and Reports, Help page report. They come with Sales or with Website chat.

| What | Details |
|---|---|
| Writing | The editor of the blog with pictures, tables, films, questions and buttons. It saves by itself, changes to an article that is online wait until you put them online, 50 earlier versions, two people cannot overwrite each other |
| Public pages | Own look, own address or own domain, topics with topics inside, 12 languages with links between them, a print and phone layout, data and a site map for search engines. An address that changed leads on |
| Only for the team | An article that customers never see: not on the pages, not in the search, not in the chat, and the AI does not answer from it |
| Search | While somebody types, with half words, words with an ending, and the other words that you write down for an article |
| What nobody found | A list of what people looked for without an answer. One click starts the article. Email addresses and numbers in a search are never kept |
| Did it help? | Yes or no, and what was missing. The team gets a list to work off |
| Website chat | Answers before anybody writes, the article opens inside the window |
| Form for a ticket | Shows answers while somebody writes, and counts how often that was enough |
| Answers of the team | A button in the Inbox and in tickets puts the link into the answer. From a ticket one makes an article |
| AI | Writes an article from a few notes or from a solved ticket, translates, makes it shorter. The AI in chats and calls answers from the public articles without a second copy to look after |
| Report | Visits, opinions, searches without an answer, tickets that were not needed, by article and by place |
| API | `/v1/help/articles`, `/v1/help/search`, events `help.published` and `help.feedback` |

### Files on customers

Contacts, companies, deals and your own kinds of records keep files: contracts, plans, photos. Who may see the record may open them, nobody else. A file can have a last day; the person who added it and the owner of the customer hear about it before. Programs are refused, a file is never opened inside the panel as a page, and the space per company is set by the platform. A copy of a person holds their files, deleting the person deletes them. API: `/v1/record-files`, events `file.added` and `file.ending`.

### Voicemail as text

Every message is written out, with what the caller wants in one line, the number or time for a call back, and whether it is urgent in the sense that you write down. It stands on the page, in the call and in the one email about it. Card and account numbers can be hidden. People of a queue have the messages of their queue. Without the service for listening the message still arrives, and the text follows when the service is back. Event: `voicemail.received`.

Tests: `tests/help.py`, `tests/files.py`, `tests/vmtext.py` (real calls) and `tests/help.cjs`, `tests/files.cjs` in the frontend.

## Written calls
| Feature | State |
|---|---|
| Recorded calls are written down after they end, customer and agent apart, also after a transfer and in a conference; music on hold is left out | ✅ |
| A page for each call: who talked when, play from any sentence, find a word, summary, next steps that become tasks, tips for the agent | ✅ |
| Which calls: kinds, queues, a share of them, a shortest length; or one call by hand | ✅ |
| Search in all calls: words, whole sentences, who said it, mood, result, topic, agent, queue, time | ✅ |
| Word groups: mark a call when words are said, or when the team forgot to say them; tag it and tell somebody | ✅ |
| Scorecards for people and for the AI, with a reason and the sentence for each question, and questions that fail the whole call | ✅ |
| People check and correct the scores of the AI; the report shows how far both are apart | ✅ |
| Agents see their own calls, scores and tips, can disagree, and get an answer | ✅ |
| Card and account numbers are hidden before anything is saved or sent to the AI; texts are deleted after the days you choose | ✅ |
| Report: moods, topics, solved calls, how much agents talk, silence, interruptions, questions, words | ✅ |
| Also in the API, as the event `call.written`, in the history of the contact, and in the price list for each started minute | ✅ |

Sources: [Google contact center insights](https://docs.cloud.google.com/contact-center/insights/docs/features) · [Dialpad](https://www.dialpad.com/features/conversation-intelligence/) · [IBM on conversation intelligence](https://www.ibm.com/think/topics/conversation-intelligence) · [AssemblyAI in contact centers](https://www.assemblyai.com/blog/conversation-intelligence-in-contact-centers) · [EvaluAgent](https://www.evaluagent.com/auto-quality-assurance/) · [AmplifAI](https://www.amplifai.com/solutions/contact-center-quality-management-auto-qa) · [mistakes of automatic scoring](https://kaizo.com/blog/auto-qa-mistakes/) · [Retell scorecard](https://www.retellai.com/da/learn/voice-agent-qa-scorecard-for-evaluating-call-quality-and-reliability) · [one channel for each speaker](https://docs.medallia.com/voci/audio-capture/audio-data-and-accuracy/single-channel-mono-and-channel-separated-audio)

## Planning, leaderboards and alerts

| Feature | Where |
|---|---|
| Calls expected for every half hour, from the last weeks (newer weeks count more, special days are taken out) | Staff forecast |
| People needed (Erlang C): goal, most busy time, planned people who are not there, growth | Staff forecast, Planning settings |
| How right the last forecast was, for all queues together and for each one | Staff forecast |
| Week and day plan next to what the calls need; drag to another person or day; drafts that only planners see | Week plan |
| Suggested shifts that respect leave, rest, hours in a week and other shifts; copy a week | Week plan |
| Who should be here now, and who is late | Week plan, Day |
| Shift types with breaks and weekdays | Shift types |
| Ask for leave in days or hours; days per year, notice, weekdays that count; private reasons read “Away” | My schedule, Leave and swaps, Leave types |
| A planner sees touched shifts, others away and days left before answering, and says why | Leave and swaps |
| Give a shift away, ask one colleague, swap two shifts, take a free one; with or without a planner’s yes | My schedule, Leave and swaps |
| People on leave get no leads, no tickets and no booked meetings; shifts and leave in the calendar and in the calendar feed | Everywhere |
| Points for calls, scores, chats, tickets, deals, meetings and tasks; a day, a week, a month or own dates; goal, prize; all names, the first three or only oneself | Leaderboards |
| Twelve things to watch, with limit, how long, queues, opening hours, people, email and repeats; somebody takes care of it | Alerts, Alert rules |
| Shifts, late, missed and days of leave | Attendance report |

A company with only the CRM has the plan, leave, swaps and leaderboards too, without the forecast. Tests: `tests/planning.py`, `internal/staff` and `tests/planning.cjs` in the frontend.

### Time clock and working hours

| What | Where |
|---|---|
| Clock in and out, breaks that are paid or not, today and this week | Button at the top of every page, My hours |
| Start by the phone: ready for calls is the start of work, a break on the phone is a break of the clock, clocking out turns the phone off | Time clock settings |
| Calls only after clocking in, only from the networks of the office, not earlier than some minutes before the shift | Time clock settings |
| Somebody forgot to clock out: the end of the shift is written down, both sides get a notice, and the week cannot be approved until it is checked | Time sheets |
| Ask for a correction with a reason; old and new side by side; accept or refuse with an answer | My hours, Corrections |
| Who is at work, on a break, late, on leave; clock somebody in or out | Who is here |
| The week of everybody, approve one, some or all, open again; an approved week cannot be changed | Time sheets |
| Overtime by day, by second step and by week, nights, holidays, automatic breaks, rounding; ready rules to start from | Time clock settings |
| Normal hours, pay for an hour and payroll number of each person | Contracts and pay |
| File for the payroll by person or by day, report with cost, by email too | Time sheets, Hours report |
| Terminals and other systems clock people in; hours can be fetched | `POST /v1/clock`, `GET /v1/hours`, events `clock.in`, `clock.out`, `hours.approved`, `hours.overtime` |

Nobody corrects or approves the own hours, unless nobody else can. Supervisors see hours, not pay. The time clock works in every module, also without phones. It counts hours; it does not know the labour law of a country, so check the rules with somebody who does.

## Desk phones and the phone system

| Feature | Where |
|---|---|
| Phones read their settings by themselves: Yealink, Grandstream, Fanvil, Snom, Poly; any other phone or app by hand | Desk phones, Setup |
| Many phones at once from a list; the maker is known from the hardware address | Desk phones, Add many |
| Only a phone that is allowed gets its settings: from any address on the first day, then only from the address it used | Desk phones |
| Keys next to the display with lamps: colleagues, parking places, queues, opening hours, groups, numbers; one set for many phones | Phone keys |
| Transfer, ask first, conference, park and record with the keys of the phone, and with its transfer button | Dial codes |
| A person can have a desk phone and the browser: both ring | Extensions, Desk phones |
| Shared desks: sign in with a code on the phone (*77) or in the panel, evening sign-out, numbers that always work | Shared desks, Desk phone settings |
| Speak to a colleague without ringing (*74), and to a group of phones (*75 or by text) | Paging, My greeting |
| Announcements every day at a set time | Timed announcements |
| Holidays, special days with other times, every year or once; close or open by hand, also from a phone (*71) with a lamp | Opening hours |
| Own greeting as text or recorded in the browser or on the phone (*98), with an end date; messages on the phone (*97) with a light | My greeting |
| How long recordings stay: for the company, for a queue, at most what the plan allows; marked ones stay for ever | Recording storage |
| Phones that are not connected or were refused their settings | Phone health |

Tests: `tests/phones.py` and `tests/phones.cjs` in the frontend.

## Call flows

| Feature | Where |
|---|---|
| 36 kinds of steps, drawn with the mouse; steps of modules that are off are not offered | Call flows |
| The caller answers by voice: known words at once, everything else through the AI, in any language; keys always work | Ask and listen |
| A PIN or card digits that nobody sees and that are gone after the call | Ask for digits, Check a code |
| Wait or call back: how busy a queue is, how long it takes, and a promise to call | How busy is it, Call back |
| What happens when somebody hangs up before talking: a call back, a WhatsApp message, a task | Call arrives |
| The person in charge of the customer, or who spoke to them last; dial an extension | Person in charge, Dial an extension |
| The last order and its parcel, only for the phone number it belongs to; a link to pay | Find order, Payment link |
| A rating after the agent hung up, in the call, the reports and the webhook `call.rated` | Ask for a rating |
| Tasks, deals, tickets, stages, emails, series and campaigns; fields of the contact | Do in the panel, Change contact |
| Several comparisons in one step, calculations, values said digit by digit, as an amount or a date | If, Set value |
| Texts shared by all flows | Shared values |
| A test call as any customer, at any date and time, that sends and changes nothing | Test |
| Tests that are kept, run before publishing, and say which way changed | Test, Kept tests |
| Hints for paths that end without a word | On the canvas |
| How many callers took each path, and where they hung up | Traffic |
| 19 examples that ask for the queue, hours or template they need; copy, save as a file, read a file | Call flows |
| Choices, hang-ups, ratings and call backs of each flow | Call flow report |

Tests: `tests/flows.py` with real calls, `internal/flow/flow_test.go`, and `tests/builder.cjs` in the frontend.

## Own reports, dashboards and reports by email

Every module keeps its own report. On top of them each company builds its own, without code.

| What people want | How it is solved |
|---|---|
| Count anything the company records | Calls, scores, time of agents, contacts, deals, tasks, meetings, tickets, orders, parcels, payments, messages, ads and more. A list appears only when its module is on |
| Different ways to count | Number of records, share, sum, average, middle value, lowest, highest, different values, and one sum divided by another. Each number can have its own conditions |
| Look at it the right way | Big numbers with the time before and a goal, columns, line, bars, ring, table, grid with darker cells, or the records themselves |
| Split and narrow | By any field, by hour, day, week, month, quarter, year, weekday or hour of the day, and by a second field. Conditions as in all other lists |
| See what is behind a number | A click opens the records. Only for roles that may open that list; others see sums and never names or numbers of customers |
| A quick start | 36 ready reports and 7 ready dashboards. Each is a copy that can be changed |
| One screen for the team | Dashboards with order and width by hand, one time for all, full screen for a wall, refreshed every minute |
| Share it | Only me, some roles, or everyone who may see reports. Only the maker and the administrator change it |
| Take it along | Excel with real numbers, times and percentages, or CSV. Also for the report of every module |
| Let it arrive by itself | Any report or dashboard, every day, week or month, to people and other addresses, with a file, or only when there is something to report. It is made with the rights of the person who set it up, and stops when that person may not see it any more |
| Use it in other software | `GET /v1/reports` and `GET /v1/reports/{id}` for reports that are shared with everyone |

Tests: `tests/reports.py` compares the results with the database, checks rights, files and emails; `tests/reports.cjs` in the frontend does it as people do.

## Ask your data

Reports, Ask your data. A question in plain words becomes an answer with a chart: "Which city refused the most orders last month?"

- **The numbers never come from the AI.** It chooses the records, the fields and the time; the same engine as in Own reports counts. Under each answer stands how it was counted, and a click on a bar opens the records.
- **Going on**: "and by courier?" keeps what was asked before. A question can lead to several reports side by side.
- **Keeping it**: an answer becomes an own report, which goes on a dashboard, out by email, into the builder or into an Excel file.
- **Rights**: people see only what their role sees. The right "Ask the data" is given by role. Only the person sees the own questions, and they are deleted after 90 days.
- **Words of your company**: what "refused", "VIP" or "the Lahore line" means here. Answers that did not help are listed with the remark of the person, so that the missing word is found.
- **Everywhere**: type a question into the search (Ctrl K), let a report by email begin with two or three sentences on what stands out, or ask through the API (`POST /v1/ask`).
- **Without the AI** the page says why and leads to the report builder. Questions count into the AI use and limits of the company.

## The business of the platform

Everything is set in the panel of the platform owner. Nothing here needs a change of code or files.

| What | Where |
|---|---|
| Plans with a price per month and per year, a setup fee, prices for more people and calls, free days, and what is offered to everyone | Companies, Plans |
| Companies sign up by themselves: they confirm the email, choose a password, and the account is ready. Or you look at each one first | Companies, Sign-ups and Sign-up settings |
| New companies pay calls from a balance, so nobody can call over your carriers for free. Emails from throwaway addresses can be refused | Sign-up settings |
| Reminders before the free days end. After that only the plan and the invoices are open; the data stays | by itself |
| Invoices each month or year with numbers without gaps, tax, a PDF and a page to pay; written by hand too, with drafts | Billing, Invoices and Invoice settings |
| Own price, discount with an end, own tax rate for one company | Companies, one company, Change details |
| Companies pay with Stripe, Razorpay, Paystack, any other payment service, or a bank transfer that you confirm | Billing, Ways to be paid and Payments received |
| Reminders on days that you choose. After some days the panel closes, and opens by itself when the invoice is paid. Emergency numbers can always be called. A company can be excepted | Invoice settings |
| Companies change their plan themselves. More counts at once and only the difference is paid; less counts from the next period. The price is shown before | Company, Your plan |
| Money for calls is added with an invoice | Your plan |
| End of the account at the end of the paid time, with the reason, and a way back until then | Your plan |
| Monthly income, invoiced and paid, who owes, how old open invoices are, from sign-up to customer, why companies leave | Billing, Revenue report |
| Name, logo, small picture, colour and sign-in page of the platform: in the panel, in emails, on invoices and pages for customers | Companies, Brand |
| The same for one company, and its own web address with its own certificate, if its plan has it | Company, Your brand |
| News, planned work and problems: for all or for some plans, companies, modules or only administrators; behind the bell, as a banner, or by email; who read it | Companies, Announcements |

An own address: the company adds a CNAME record that points to the server, enters the address in the panel and presses Check. Caddy makes the certificate at the first visit, and only for addresses that are entered in the panel.

Cards are not charged automatically. Every invoice has a link to pay.

Tests: `tests/platform.py` goes from the sign-up to the end of an account with emails, payments and closing; `tests/billing.cjs` in the frontend does it in the browser; `internal/api/invoices_test.go` checks periods, tax and prices.

## Encrypted lines and card details

Pages: Call centre, Recording rules and Recording pauses. Carriers: Trunks of a company, Carriers of the platform.

| What | Details |
|---|---|
| Encrypted connection | Per trunk: UDP, TCP or TLS. The certificate of the provider is checked. A provider with its own authority: paste its certificate, and only this trunk trusts it |
| Encrypted sound | Not at all, when the provider can, or only encrypted. “Only” refuses every call without it |
| Check with one button | Says in plain words what is wrong: other name in the certificate, unknown authority, expired, no TLS on this port. It is repeated by itself, and the health page warns before a certificate ends |
| On each call | A lock says whether the line, or the line and the sound, were encrypted |
| Pause for card details | A button in the call, *9 on a desk phone, `pauseRecording()` in the dialer for websites, or the API. The recording keeps its length and is silent. It goes on by itself after a time that you choose, and the agent can ask for more |
| By itself | In your own software with our dialer: while the agent is in a card field, or on pages that you list |
| People who listen in | Hear nothing during a pause and see why |
| Stopping a recording | Can be forbidden for agents, for companies that have to record whole calls |
| What slipped through | When calls are written down, card numbers leave the text, and on demand the sentence becomes silent in the recording for good |
| Proof | A list of all pauses: who, how, how long, and those where the time was up, because there a number may be on the recording |

## Signing in

Pages: Settings, Security. The platform has the same three pages for its own people.

| What | Details |
|---|---|
| Second step for everybody | On or off, with days to set it up. After that a person sees nothing else until it is done. Ten codes for a lost phone, each works once. An administrator with the same rights or more can take it away |
| Sign in with Google, Microsoft, or any service with OpenID Connect | A company connects its own, the platform can offer some to everybody. New people can get in by themselves with a role that you choose, as many as the plan has |
| No passwords | For everybody or for all but some roles. It cannot be turned on before it works for you, and the last service cannot be deleted meanwhile |
| One field for the email address | A company shows with a DNS record that a domain is its own. Then its people type only their address and come to the right service |
| Only from the office | Networks with names, roles that may work from anywhere. The page says who would be out, and nobody can lock themselves out |
| How long | Out after some minutes without work (a call counts as work), and a new sign-in after some days |
| Devices | Everybody sees their own and signs them out. Administrators see all. An email about a device nobody saw before |

How people are recognised: by the number that the service gives them, never by the email address. The address counts only the first time, and only where it can be trusted: in the directory of the company, or at Google for Gmail and Google Workspace. The people of the platform always connect a service themselves first. Only somebody with all rights of a company may set up a service, because a service can open every account.

Locked out of the platform: `switchyard unlock` on the server takes back its sign-in rules, `switchyard unlock you@example.com` also the second step of one person.

Tests: `tests/signin.py` with forged, old, foreign and stolen answers of a service; `tests/signin.cjs` in the frontend.

## Who sees which customers

Pages: Team, Teams; Team, Roles; the box “Shared with” on contacts, companies, deals and tickets.

| What | Details |
|---|---|
| Teams | With a lead and teams below each other. A lead sees what the teams below have |
| A choice for each kind | Contacts, companies and tasks; deals, quotes and invoices; tickets; conversations; calls and recordings. Each is everything, their teams or only their own |
| What nobody has yet | Can be seen or not, so free leads can be picked up |
| Helping | Who takes a call or a chat sees that customer for 30 days, without the deals |
| Sharing | One contact, company, deal or ticket with a person or a team, until a day if wanted, with a note |
| No doubles | A number or an address of a customer that belongs to a colleague is refused with the name of the colleague. An import leaves those customers as they were and says how many |
| Everywhere the same | The database keeps the limits: lists, search, reports, own dashboards, files, recordings, exports and live messages. Nobody can give a role more than they see themselves |

## Notices and the app

Pages: Work, Notices; Work, App and devices. Everybody has them, also the platform.

| What | Details |
|---|---|
| Notices | What somebody was told stays for 60 days: missed calls, voicemail, messages of their customers, team chat, tickets, tasks that are due, orders, quotes and invoices, alerts, shifts. By kind, only what is not read, and each leads to what it is about. Ten messages of one customer are one line |
| An app | The panel installs on phones and computers, with the name and picture of the company at its own address. Without the internet it says so |
| Notices on devices | While nobody looks at the panel. Each person chooses the kinds, quiet hours, and whether names appear on the lock screen. A test for each device; removing one, or signing out there, ends it |
| Calls while the app is closed | The device rings with the name of the caller. Answer opens the app, its phone connects, and the person talks. Decline sends the caller on at once. Nobody comes: the forwarding for “not connected” applies, and a missed call stays |
| Queues while the app is closed | A choice of the agent. The dialer never counts such agents, because its customers cannot wait for an app |
| Phone numbers in other programs | A tapped `tel:` number stands in the keypad of the app, ready to call |

Messages to devices are sealed for the device (RFC 8291) and signed (RFC 8292); the services of the browser makers cannot read them. On an iPhone notices need the app on the home screen, and there the two buttons of a call are missing: a tap opens the app.

Tests: `tests/app.py` with real calls to a phone that is not there yet; `tests/app.cjs` in the frontend.

## Customer accounts

One page of the company, `/my/<name>`, where a customer signs in and finds everything between both sides. There is no password.

- **Signing in**: a code by email, or by SMS where the company wants to pay for it. It works once, for 15 minutes, with five tries. An invitation from the page of the contact works once for 7 days. A shop with its own sign-in sends its customer straight in with `POST /v1/account-links`. The answers never tell who is a customer.
- **What is there**: requests with a form for a new one, quotes to read and sign, invoices and payments with what is still open, orders and parcels with the way to the courier, appointments and booking pages, files, points, and which messages the person wants. What waits for the customer stands on top. Each part can be switched off, and only parts of modules that the company has are offered.
- **Never shown**: drafts, notes of the team, tickets the team wrote for itself, meetings that did not come from a booking page, and everything of other customers.
- **For companies as customers**: one person can see the requests, quotes, invoices and files of all contacts of their company.
- **Files both ways**: a file of the team is seen after **The customer sees it** is switched on, with a mark when it was opened. What a customer sends lands on the contact, and the owner gets a notice. Programs are refused.
- **Own details**: name and address at once; a new email address or phone number after a code that goes there. Older sign-ins with the old address end.
- **The team** sees the last visit on the contact, live, and the whole list under Support. Who is blocked is out at once.
- The pages of a quote, invoice, ticket, order, booking and of the points lead back to the account, and the forms know who writes.
- Events `account.opened` and `account.changed`, contacts from the page have the source `account`.

## Data of customers

Pages: Settings, Data of customers. Four pages with an own permission, because they reach everything about a person.

| What | Details |
|---|---|
| Asking | On a public page with your logo, by your team, or through the API. On the page, a person confirms the email address first. A phone number that they type counts only after somebody checked it, so nobody gets the data of a stranger |
| In time | The last day is counted from the day they asked, with a reminder a week before and when it is late. Longer is possible up to three months, with a reason that the person gets by email |
| The copy | One ZIP file: a page to read, a table for each part, one file for other software, recordings, voicemails and pictures. The person opens a link that ends after some days, and the file goes with it |
| Other contacts of the same person | Are offered when they share the number or the address |
| Deletion | Shows before what goes, what only loses the name, and what stays because of tax law. Calls and deals keep their figures, so reports stay right. Recordings and files leave the disk. Not while a call goes on, and not for a person who is on hold, for example for a court |
| Orders and payments | Keep the name for as many years as you say, then it goes by itself |
| Not coming back | An old list, the dialer, a broadcast, an ad and another CRM leave the person out and say so. For that, only a one-way mark of the number and the address is kept, never the number or the address |
| Proof | What went, what stays and why, who did it, and which other CRM still has the person. It does not say who it was. A number or an address can be checked against it |
| How long data stays | Per kind: chats, SMS, emails, tickets, written calls, numbers in calls, names on orders, leads, people who never bought, audit log. It says how much would go before you save |

Backups that were made before still hold the data until they are replaced. After you restore one, delete these people again.

Tests: `tests/privacy.py` puts a person into every corner of the platform, deletes them, and then searches every table and the disk for what is left; `tests/privacy.cjs` in the frontend does it in the browser. `TestEveryTableOfAPerson` fails when a new table can hold a person and nobody said what happens to it.

## Working together

| What | Where |
|---|---|
| Colleagues write to each other: one to one, groups, open rooms, with @names, files, links to a customer, ticket, order or call, and questions about a customer that also stand on the record | Work, Team chat. Rules: Settings, Team chat settings |
| Invoices for customers: from a quote, from time on tickets or empty; numbers without gaps, credit notes, part payments, payment link, reminders, repeating invoices, own page and PDF, report | Sales, Customer invoices |
| What was deleted waits for 30 days (0 to 180) and comes back with everything that belonged to it | Settings, Recycle bin |
| Time spent on tickets with a clock or by hand, with a price, onto an invoice | Ticket, Ticket settings |
| Other systems open with the right customer at a call: when it rings, when it is answered, or with a button | Call centre, Links at a call |
| Getting started: only the steps that the modules need, ticked off when they are really done | Work, Getting started |
| A ticket straight from a chat or a call. It keeps the link to the messages and the recording | Inbox, Agent desk, Call history |
| A warning before an agent calls a number on the do-not-call list; `sure: true` in the API | Agent desk, `POST /v1/calls` |
| A parcel finds its order, and so its customer, by the number of the order | Orders, Parcels |

## Compared with Salesforce, HubSpot and others
What this platform does better, and where the others are still ahead. The others change their plans often: check their pages before you quote a price or a limit.

| | This platform | Salesforce, HubSpot, Zoho, Pipedrive |
|---|---|---|
| Own phone system: lines, numbers, queues, call flows, desk phones, live monitoring | Built in, on your own Asterisk | A partner product or an extra licence for a full call centre |
| Dialer with several modes, lead lists, calling rules by country | Built in | Mostly by partners |
| Robo calls that confirm orders of a shop, with keys, address check and offers | Built in | Not a usual part |
| AI that answers phone calls and chats, with any AI provider | Built in, your own key | Their own AI, usually paid by use |
| WhatsApp, Messenger, Instagram and ads in one inbox, WhatsApp calls in the queues | Built in | Partly built in, partly by partners |
| Own kinds of records | Every company, up to 60 | HubSpot: only in the Enterprise plans |
| Automations with branches, waiting and "nothing happened in time" | Every company | HubSpot and Pipedrive: in the higher plans. A Pipedrive run ends when the awaited event does not come |
| Resell it: companies, plans, invoices, own brand and address | Built in | Not possible |
| Where the data is | On your server | On theirs |

Where the others are ahead:
- A market with thousands of ready apps, and many partners who know the product. Here there are a public API, webhooks, live data addresses, and ready connections to four CRMs.
- Certificates such as SOC 2 and ISO 27001. This platform has none; big customers may ask for them.
- Apps in the phone stores. Here the web app works on a phone, but there is no store app.
- Very large installations. The load test (`tests/load.py`) sends 60 calls while 24 connections use the panel; 56 were up at the same moment, and the panel answered 540 requests a second without an error. Thousands of agents were not tested.
- A builder for whole websites, and data about competitors in searches. Here there are landing pages, a blog, and the numbers of your own website from Google.
- Programming inside the product (Salesforce Apex). Here a web request step or the API does that job in another system.

## Sources
What buyers look for in 2026: [8x8 checklist](https://www.8x8.com/blog/2026-contact-center-buyers-checklist), [NICE](https://www.nice.com/info/10-call-center-software-features-to-look-for-in-2026), [CX Today](https://www.cxtoday.com/contact-center/what-to-look-for-when-purchasing-contact-center-software-the-2026-buyers-guide/), [GetVoIP](https://getvoip.com/blog/contact-center-software-requirements/), [RingCentral vs 3CX](https://www.ringcentral.com/competitors/ringcentral-vs-3cx.html), [CloudTalk](https://www.cloudtalk.io/3cx-vs-ringcentral), [HubSpot vs Pipedrive](https://www.g2.com/compare/hubspot-sales-hub-vs-pipedrive), [Zendesk vs Freshdesk](https://zapier.com/blog/zendesk-vs-freshdesk/)

Comparison: [own objects at HubSpot](https://community.hubspot.com/t/custom-objects-for-professional-plans/45626), [Salesforce vs HubSpot](https://softwarefinder.com/resources/salesforce-vs-hubspot), [another comparison](https://dev.to/2gelbuy/hubspot-vs-salesforce-which-crm-is-right-for-you-in-2026-4900), [Pipedrive wait step](https://support.pipedrive.com/en/article/automation-wait-for-condition.md)

Own records and automations: [HubSpot workflow actions](https://knowledge.hubspot.com/workflows/choose-your-workflow-actions), [Zoho workflow rules](https://help.zoho.com/portal/en/kb/crm/automate-business-processes/workflows/articles/configuring-workflow-rules), [Pipedrive automations](https://support.pipedrive.com/en/category/features/workflow-automation.md) and [their wait step](https://support.pipedrive.com/en/article/automation-wait-for-condition.md)

Billing, white label and announcements: [Stripe on unpaid invoices](https://stripe.com/resources/more/dunning-management-101-why-it-matters-and-key-tactics-for-businesses), [Chargebee on unpaid invoices](https://www.chargebee.com/blog/dunning-management-for-saas-business/), [SaaS billing practices](https://dodopayments.com/blogs/saas-billing-best-practices), [GoHighLevel SaaS mode](https://supplygem.com/gohighlevel-saas-mode/) and [its white label](https://revenuegeeks.com/guides/gohighlevel-white-label), [announcement patterns](https://www.saasui.design/blog/saas-banner-announcement-ux-patterns), [Appcues on banners](https://www.appcues.com/blog/in-product-banners), [Qlik announcement banner](https://help.qlik.com/en-US/cloud-services/Subsystems/Hub/Content/Sense_Hub/Admin/configure-announcement-banner.htm)

Reports: [HubSpot report builder](https://knowledge.hubspot.com/reports/create-reports-with-the-custom-report-builder) and [how it works](https://knowledge.hubspot.com/reports/understand-the-custom-report-builder), [Zoho scheduled reports](https://help.zoho.com/portal/en/community/topic/enhancements-in-reports-schedule-static-reports-group-date-and-time-based-fields-using-more-criteria-and-more), [3CX scheduled reports](https://www.3cx.com/docs/scheduled-reports) and [call reports](https://www.3cx.com/docs/manual/call-reports/), [Yeastar scheduled reports](https://help.yeastar.com/en/p-series-cloud-edition/administrator-guide/schedule-call-reports.html), [RingCentral performance report](https://support.ringcentral.com/s/article/10752-Analytics-Portal-Create-Performance-Report-RingCentral), [RingCX scheduled reports](https://support.ringcentral.com/engagevoice/analytics/scheduling-reports-historical-reports.html), [RingCX analytics](https://assets.ringcentral.com/us/datasheet/ringcx-analytics.pdf)

Dialer: [Genesys attempt limits](https://help.genesys.cloud/articles/limit-contact-attempts/) and [their newer rules](https://help.genesys.cloud/announcements/genesys-cloud/attempt-control-enhancements/), [Google campaign management](https://docs.cloud.google.com/contact-center/ccai-platform/docs/campaign-management), [RingCX outbound](https://support.ringcentral.com/au/en/ringcx/admins/outbound-routing.html), [VICIdial lists](https://dev.to/gamlin/vicidial-list-management-best-practices-stop-burning-your-best-leads-4267), [Convoso list mix](https://help.convoso.com/hc/en-us/articles/27653861149851). Time zones by number come from [libphonenumber](https://github.com/google/libphonenumber) (Apache 2.0).

Call flows: [Twilio Studio widgets](https://www.twilio.com/docs/studio/widget-library), [Twilio Studio guide](https://www.twilio.com/docs/studio/user-guide), [3CX Call Flow Designer](https://www.3cx.com/docs/manual/call-flow-designer/), [Talkdesk waiting time](https://studio.talkdesk.com/docs/estimated-waiting-time), [Talkdesk callback](https://studio.talkdesk.com/docs/callback), [Talkdesk same agent](https://studio.talkdesk.com/docs/assigning-a-call-to-the-same-agent), [NICE CXone simulation](https://help.nicecxone.com/Content/Studio/testdebug/simulateinteractions.htm), [Amazon Connect simulation](https://docs.aws.amazon.com/connect/latest/adminguide/simulation-example.md)

Desk phones: [FusionPBX templates](https://github.com/fusionpbx/fusionpbx/tree/master/resources/templates/provision), [Yealink auto provisioning](https://www.manualslib.com/manual/1599211/), [Grandstream provisioning](https://documentation.grandstream.com/), [Yeastar guides for Fanvil and Yealink](https://help.yeastar.com/), [Snom function keys](https://service.snom.com/), [Asterisk hints](https://docs.asterisk.org/Configuration/Dialplan/Extension-State-and-Hints/), [3CX](https://www.3cx.com/docs/).

[Pipedrive pipelines](https://support.pipedrive.com/en/article/pipelines) · [Pipedrive rotting deals](https://support.pipedrive.com/en/article/the-rotting-feature) ·
[3CX switchboard](https://www.3cx.com/blog/unified-communications/call-management-switchboard/) ·
[3CX wallboard](https://www.3cx.com/blog/unified-communications/call-management-wallboard/) ·
[3CX call centre](https://www.3cx.com/blog/unified-communications/call-center-module/) ·
[RingCentral supervisor tools](https://www.ringcentral.com/contact-center/supervisor-tools.html) ·
[RingCentral call monitoring](https://www.ringcentral.com/office/features/call-monitoring/overview.html) ·
[Asterisk sound quality score](https://docs.asterisk.org/Deployment/Media-Experience-Score/) ·
[VICIdial guide](https://dev.to/gamlin/vicidial-the-complete-guide-to-open-source-call-center-software-j2n) ·
[VICIdial features](https://inextrix.com/top-10-vicidial-features-you-should-know-about) ·
[CloudTalk features](https://cloudtalk.io/features/) · [CloudTalk power dialer](https://www.cloudtalk.io/power-dialer/) ·
[Five9 vs Talkdesk](https://www.sourceforge.net/software/compare/Five9-vs-Talkdesk) ·
[Pipedrive vs Zoho](https://www.g2.com/compare/pipedrive-vs-pipeliner-crm-vs-zoho-crm) ·
[Pipedrive vs HubSpot](https://www.techrepublic.com/article/pipedrive-vs-hubspot/) ·
[ScaleIVR](https://apps.shopify.com/scaleivr-calling) · [IVRSolutions](https://apps.shopify.com/ivr-solutions-1) · [Moose COD IVR](https://apps.shopify.com/cod-ivr-order-verifier) · [Confirmify](https://apps.shopify.com/confirmify) · [Konfirm](https://apps.shopify.com/konfirm-1) ·
[FTC telemarketing rule](https://www.govinfo.gov/content/pkg/FR-2004-11-17/pdf/04-25470.pdf) ·
[Meta campaigns](https://developers.facebook.com/documentation/ads-commerce/marketing-api/get-started/manage-campaigns) ·
[Meta webhooks](https://developers.facebook.com/documentation/business-messaging/whatsapp/webhooks/create-webhook-endpoint)

Planning, leaderboards and alerts: [Genesys workforce management](https://help.genesys.cloud/?p=60233) and [for agents](https://help.genesys.cloud/articles/about-workforce-management-for-agents/), [Dialpad WFM](https://www.dialpad.com/features/workforce-management-software/), [Erlang C, Grypp](https://grypp.io/tools/erlang-c-staffing-calculator/), [Erlang C, Lorikeet](https://www.lorikeetcx.ai/articles/call-center-staffing-erlang-c-2026), [Twilio Flex alerts](https://static0.twilio.com/docs/flex/admin-guide/setup/alerts/alerts-contact-center-metrics), [Vonage real time](https://vbctraining.vonage.com/contact-center-supervisors-and-admins-real-time/), [NICE real-time analytics](https://www.nice.com/glossary/real-time-analytics-for-contact-centers), [Plecto gamification](https://www.plecto.com/blog/customer-service/5-ways-call-center-gamification-improves-customer-service/), [Sariio](https://sariio.ai/insights/does-gamification-work-in-call-centres), [HiveDesk](https://www.hivedesk.com/blog/workforce-management/challenges-employee-shift-scheduling).

### Events

| What | Where |
|---|---|
| Openings, workshops, talks: at a place, online, or both. Each has its own page with picture, time (also in the time of the visitor), map and the places that are left, in the colours of the company | Events |
| Registering with your own questions, guests, a phone number if you want one, and a box for offers that is never ticked beforehand. The contact is found or made, with source and tag | Event page |
| The ticket: a code for the door, a file for every calendar, Google Calendar, and "I cannot come". The same address again only gets the ticket by email, so nobody sees whether somebody else comes | Ticket |
| Places: never more people than places, also when many register in the same second. The waiting list moves up by itself, groups only when they fit | Events |
| Paid places with every way to pay that the company has. A place is kept for the time you set. Money that comes too late still gets a place if there is one, otherwise the team is told to give it back | Events, Payments |
| Up to six reminders by email, SMS, WhatsApp or notification. A new time or place: one button tells everybody. Words to all, to people with a place, or to the waiting list. Cancelling tells everybody at once | Events |
| Online: the room opens 30 minutes before, only from the ticket. Whoever joins counts as there | Ticket |
| Check-in at the door: the camera of a phone or computer, a hand scanner, or the name. It says who it is, and warns: used already, other event, other day, waiting list, not paid. People who are not on the list can be let in | Check-in |
| A right of its own for people who only stand at the door | Roles |
| The same event again: once, or every day, week or month | Events |
| One page with all events, for the website and profiles | Page of all events |
| A QR code of every link for posters, flyers and receipts, as a picture or for printing. The same for surveys, landing pages and booking pages | Events, Surveys, Landing pages |
| Everything else knows events: a part for emails, a link in every text (`{{event_5}}`), customer groups (was at, did not come, waits), automations, a survey afterwards, the plan, the calendar, the contact, own reports | Marketing |
| Who registered, who was there, how early people register, new contacts, money | Event report |

For other systems: `GET /v1/marketing/events`, `POST /v1/marketing/events/{id}/people`, and `event.registered`, `event.waiting`, `event.cancelled`, `event.came`, `event.missed`. The check-in needs an internet connection. The online room is a link of your own (Zoom, Meet, Teams): the system does not show videos itself.

## Price lists and currencies

| Page | What it does |
|---|---|
| Sales, Price lists | Who pays what: customers, companies, groups or everybody. The rule begins with the normal price, the cost, another list or nothing, with a percentage, rounding (9,990) and dates |
| One price list | Every product with its normal price, cost, price here and what is left. Prices for quantities, search, import from CSV with a check first, file, copy |
| Quotes and invoices | The price of the customer comes by itself and follows the quantity. A price below the list counts as a discount and can need approval. Another customer or currency: the lines change only after a yes |
| The customer's page | Where a quantity can be changed, the prices for more are shown and used |
| Settings, Currencies | What the company uses, own rates in place of the platform's, the last weeks, currencies without a rate |
| Reports, Products and prices | Sales by product, list and person, how far below the list, what is left after costs |
| Super admin, Currencies | By hand, ExchangeRate-API, European Central Bank or an own address; asked once a day; a change above a limit waits for a person; a rate can stay fixed |
| API | `GET /v1/products`, `GET /v1/prices`; quotes and invoices without a price take the one of the customer |

The first list that has a price counts: the customer's own, the company's, groups, everybody. A list for groups or everybody counts only in its own currency. Costs are seen only with the permission “Change prices and see costs”. Tests: `tests/prices.py`, `internal/pricing`, and in call-f `tests/prices.cjs`. Not tested with the real rate services.

## Documents to sign and to follow

| Page | What it does |
|---|---|
| Sales, Documents | Agreements that people sign or approve online, and documents where you see who reads them. Boxes for draft, out, signed, declined and run out |
| Writing one | From a template, as text (headings, lists, tables, blanks that fill themselves from the contact, company, deal), or an own PDF where places are put on the pages with the mouse or the keys. The page beside it is the real file |
| Who signs | Up to ten people: the contact, a colleague, somebody else. All at once or one after the other. By email, SMS, in the chat, or with a link. An own signing page in English, Spanish or French |
| The signing page | Made for phones: jumps to what is missing, drawn or typed signature, initials, ticks, choices, texts, dates. A code to the email or phone first, if you want. Refusing with a reason |
| After sending | Seen at once when somebody opens it, how long they read each page, reminders by themselves, more time, somebody else instead, withdraw, copy, save as a template |
| The signed PDF | With a last page: who, when, from where, how proved, and the number of the file. Everybody can check a file at `/sign/check` |
| Documents to read | An own link per reader, or one link for everybody; who opens it leaves name and email and becomes a contact |
| Everything else knows it | Contact, deal, history, search, customer portal, automations and message series, notifications, recycle bin, privacy copy and erasing, own rights |
| Reports, Document report | Signed, declined and why, how long it takes, by template and person, what is read |
| API | `GET/POST /v1/documents`, `GET /v1/document-templates` and more in the API guide; six `document.*` events |

The proof is the SHA-256 number of the file, the log and the check page. It is not a qualified electronic signature with a certificate of a trust service. Tests: `tests/papers.py`, and in call-f `tests/papers.cjs`.

## Lists from files, and a copy of everything

| What | How |
|---|---|
| Import on every list | Companies, deals, tickets, tasks, products, extensions, phone book, team, saved replies, contacts and your own kinds of records. Excel (.xlsx, with the choice of the page) and CSV with commas, semicolons or tabs, up to 50,000 lines |
| Columns | Found by themselves, also with the words that other programs use. A column can be the same value for every line |
| Names, not numbers | Pipelines, stages, people, categories, companies and links are written as names. A contact or a company that is not here yet comes along |
| Old records | The day a deal was opened and closed or a ticket was solved stays, so reports of last year are right |
| Check first | Looks at the first 1,000 lines and says what would happen. Nothing is saved |
| Again | Find what is here already by name, code, email or number, then change it or leave it |
| Quiet | Nobody gets a message, and no automation, webhook or other CRM hears of it, unless you want it |
| Lines with a problem | Stay out, with the line and the reason, and come back as a file to correct |
| Settings, Imports | Every file, who brought it, what came of it, and the way back: new rows go to the recycle bin |
| Export on every list | Excel or CSV, with the filters of the page and only what the person may see. Own right “Save lists as a file” |
| Settings, Copy of all data | One ZIP file: every list with names for Excel, every table for other software, files and recordings, and a first page that explains it. Needs the password, colleagues with the same right hear of it, the link lives ten minutes and the file seven days. Or every week or month by itself |
| Never in the copy | Passwords, keys, tokens, secrets of phones, PINs, what the platform pays for calls, and rows of other companies. A test looks at every column of the database |

Tests: `tests/takeout.py`, `internal/api/companycopy_test.go`, and in call-f `tests/takeout.cjs`.

## Help from the provider, and its access to a company

A company writes to the people who run the platform under **Settings, Help from provider**: a topic, a few words, the page it happens on, screenshots and files. Every answer stays there and also comes by email. Who may set up the company sees all of its requests, everybody else their own. A company that is closed because it has not paid can still ask.

The platform works on them under **Help, Help requests**: what waits for it, what waits for the company, who has it, notes that the company never sees, and the way into the account. **Help report** shows how much is asked, how fast the first answer comes, how long it takes, by company, topic and person. **Help settings** has the mailbox of the help team, the topics and the words above the page.

**An administrator of the platform cannot open a company by itself.** One of these has to be true:

- The company allowed it, for a time (one hour to 30 days), either for looking only or also for changing things. It can give less than was asked.
- The company said that its provider may come in at any time.
- Nobody of the company has signed in yet, so the platform still sets it up.
- An emergency: with the own password and a reason, for one hour. The company is told at once. The platform can switch this off.
- The platform set the rule "at any time" under Help settings. The companies see that this is the rule.

Each visit is written down with its time and the number of changes, and both sides read the same list. The company ends a visit with one click, and the open panel closes at that moment. Somebody from the platform inside a company can never decide about access, and adding people to a company takes the right to change things. The team chat and the copy of all data stay closed in any case.

Tests: `tests/provider.py`, and in call-f `tests/provider.cjs`.

## Number shop

The platform sorts its numbers into price groups, and companies take numbers by themselves.

- Platform, Phone network, **Number prices**: switch the shop on, words above it, how many days a number rests after a company gave it back, and the most numbers one company may have. Each group has a country, a city, a kind, a currency, the setup price, the rent each month and what the number costs you. A group can ask for papers first.
- Platform, **Numbers**: choose numbers and give them a group or an own price. **Number report**: rent, cost and what is left, by group and by company.
- Company, **Get a number**: free numbers by country, city, kind or digits. The prices show before anything is taken. Right away it is under Numbers, ready for a call flow or a queue.
- How it is paid follows the company: from its balance for calls, as a line on the invoice of its plan (the first invoice covers only the days until then), or on an invoice of its own each month.
- Numbers that need papers go to the platform as a request with files. Somebody of the platform gives the number or refuses with a reason, in the same conversation.
- A number is given back now or at the end of the month that is paid, and can be kept until then. A company cannot delete a number of the provider.
- When a company is deleted, its numbers go back to the platform.

Numbers still come from your carrier: you add them under Numbers. Ordering them automatically at a carrier is not built.

## Resellers

A company can sell the platform to companies of its own, under its own name and at its own prices.

- Platform, Companies, **Resellers**: turn a company into a reseller and agree on the terms: percent off for plans, numbers, calls, messages and AI, a price list for calls of its own, which plans it may sell, how many companies, and whether it may open their accounts. A company can be moved to a reseller, or taken over from one, without losing data.
- The reseller gets the group **Partner** in its sidebar: Overview, Companies, Invoices, Help requests, Prices, Partner settings, Sales and costs.
- **Prices**: for each plan the own name and price, next to what the reseller pays and what stays. For calls and numbers a percentage on top. One company can have its own price, discount or percentage. Companies never see what the reseller pays.
- **Invoices** of these companies carry the name, tax and number form of the reseller. They are paid over its own ways to pay. When nobody pays, its own rules remind and close the panel.
- **What the reseller pays**: plans by the day, collected for one invoice each month. Calls, messages, AI and numbers are taken from the balance of the reseller when its companies use them. When that balance is used up, the calls and messages of all its companies wait.
- **Help**: the reseller answers the questions of its companies, or leaves that to the platform. Opening an account follows the same rules as for the platform: the company allows it, and everything is written down.
- A reseller with companies cannot be deleted or switched off.

Sign-up under the own address of a reseller is not built: the reseller adds its companies itself.

## Telegram and own channels

Module “Other chat apps”. Everything that works on WhatsApp works here too: the Inbox, automatic answers, menus, AI agents, services, orders, payment links, labels, ratings, links with QR codes, privacy exports.

- **Telegram bots** (Messages, Other apps). Paste the token from BotFather, and the bot is connected. With a public address Telegram sends messages to us, signed with a secret of each bot; without one the system fetches them every two seconds. Commands, the description, the first answer and the button beside the text field are set in the panel.
- **The phone number.** Telegram hides it. An agent or the first answer shows a button, the person taps it, and Telegram confirms that the number is theirs. Then the chat joins the contact with its orders, calls and tickets. A number that somebody only types is never trusted.
- **From a contact.** “Copy Telegram invitation” makes a link with a signature. Whoever starts the bot with it joins this contact.
- **Your own account.** With Telegram Business, chats of a personal account land here too, and the bot answers in its name.
- **Campaigns** (Marketing). Text, picture and button to everybody who started a bot, also without a phone number. Two texts can be tested, people stop with /stop, and clicks, answers and orders are counted. Automations and message series have a step for Telegram, customer groups know who can be reached there.
- **Own channels.** Any other app (LINE, Viber, a marketplace, your phone app) hands over messages through the API and gets the answers as signed requests. The page shows the addresses, an example and a test.
- **Reports.** “Chat app report” (chats, answers, numbers shared, ratings for each bot and channel) and “Telegram campaign report”.

Use case: a furniture shop prints a QR code on its delivery notes. The customer scans it, the bot knows the order, the AI answers “where is my parcel”, and a colleague takes over when it asks for a refund. Later the same people get the spring offer without paying for each message.

## Fax

Offices, clinics, lawyers, insurers and authorities still ask for a fax. Here it is part of the phone system, so no extra service and no machine is needed.

- **Fax lines** (Fax). Each has the number the other side sees, the name at the top of every page, a cover page, the quality, how often and how fast it tries again, and how many go out at once. Arrived faxes can also go to email addresses, with the pages as a PDF.
- **Receiving.** A number leads to a fax line (Numbers), or it stays a number for calls and takes faxes too: Asterisk hears the tone of the machine, ends the call for the team and takes the pages. In a call flow there is the step “Receive a fax”.
- **Sending.** PDF, JPG and PNG, a text on the cover page, or a quote, an invoice or a signed document with one click. The preview shows what comes out of the other machine. To one number or to many, now or at a chosen time.
- **When it does not work.** Busy, no answer, a person instead of a machine, a line that breaks: the list says so in plain words and tries again by itself. After a break the next try starts at the page that is missing.
- **Over the internet.** A trunk can switch on T.38, then the pages travel as data. Without it they travel as sound, with error correction.
- **Linked to everything.** The contact is found by fax number or phone number, the fax stands in their history, automations start when one arrives, gets through or fails, “Send a fax” is a step of automations and message series, other programs use `/v1/faxes`, and the cost comes off the balance like a call.
- **Fax report.** Pages in and out, how many got through, tries, costs, people, and why others failed.

## Emails with contacts, in both directions

Use case: Bilal writes an offer from the contact. The customer answers to Bilal's normal address. The answer stands with the customer a minute later, the reminder is done, the series of emails stops, and a colleague who takes over sees all of it.

| What | How | |
|---|---|---|
| Connecting | With Google or Microsoft without a password, or with server and password (SMTP and IMAP). The administrator switches it on in the sign-in service | ✅ |
| What comes in | Emails from contacts, answers to our emails also from another address, and what a colleague wrote to contacts from the phone | ✅ |
| What stays private | Of every other email only sender, receivers and subject line are looked at, and nothing is kept. Addresses and domains can be left out for good. Nothing is marked as read | ✅ |
| Who reads it | Colleagues who see the contact, or only the owner of the mailbox | ✅ |
| Old emails | The last 30 days come along at the start (0 to 365), without notices | ✅ |
| Page Emails | Conversations by contact: unread, to answer, waiting, mine or the whole team, search in the text. Answer in place, files, AI draft from the knowledge of the company, AI summary | ✅ |
| Reminder | “Remind me without an answer” makes a task, and an answer finishes it | ✅ |
| Linked with | History of the contact, tasks, automations and webhooks (`email.received`), series, results of email campaigns, notices, API (`GET /v1/emails`), privacy export and erasing, joining contacts | ✅ |
| Problems | A right that was taken back, a wrong password or a service that was switched off is told in words, to the person and on the page | ✅ |

The same sign-in works for the mail server of the company and for support mailboxes.

## Video

Meetings run through Asterisk itself, as a bridge that passes every camera on. Guests open a link in the browser and need no app and no account.

- **Video rooms** (Video). Each has one link that never changes, an owner, a waiting room, a limit of people, first words, and rules for the screen, the chat, the recording, the minutes and the stars.
- **A link for one meeting** from a contact, a deal, a ticket, a chat or the calendar. It goes out by email, SMS or into the chat, and runs out by itself.
- **Waiting room.** Whoever owns the room hears that somebody waits, lets them in or sends them away. A planned meeting says when it starts, and a cancelled one says so.
- **In the meeting:** cameras, microphone, screen, raised hand, chat with links, silence somebody, send somebody out, close the door, end it for everybody.
- **On a normal phone.** People join the same meeting by phone through a conference room, and everybody sees their number and when they speak.
- **Beside a phone call.** The agent asks a caller from the website to show their camera. The call goes on, and the picture stands beside it.
- **Recording** of the sound in the phone system, and of the picture when the host starts it. Everybody sees that it runs. Both play in the panel and are deleted after the time set under privacy.
- **Minutes by the AI:** a summary, what was decided, and what is to do. One press makes a task of a promise.
- **Automations:** `send_video` makes a link for the contact and sends it. Events: `video.waiting`, `video.ended`, `video.notes`.
- **Report** with time, people, stars, devices, and who left before anybody came. The price for each minute and person belongs to the plan of the company.

Use case: a buyer asks in the chat if a sofa fits. The agent sends a link, sees the room through the camera, shows the plan on the screen and sends the quote. The minutes, the recording and the task for delivery stand at the contact.

## Delivery problems and returns

Two parts of Orders that save parcels and money. Both work for orders from shops, from the API and from the chat.

### Delivery problems

- **It starts by itself** when a courier says that a parcel was not handed over, whatever words the courier uses. Each parcel has one case, also after the third try of the driver.
- **The customer is asked** in the open chat, by WhatsApp template, SMS or email, with a link that needs no account. Possible answers: bring it again on a chosen day, another address, another phone number, collect it, or send it back.
- **Nobody answers?** The customer is called after the time you set. In the call they press a key, and the same answer is saved. After that your rule decides, or a person.
- **The courier hears it** by a request to its API, by email, or from a list your team copies. You write the request in the panel, so a new courier needs no new code. When a courier does not answer, it is tried again.
- **“That is not true.”** When the customer says that nobody came, it is counted for each courier and stands in the report.
- **Linked with:** parcels, order paths (robot calls), chats and the AI, history of the contact, customer account, automations (`parcel.problem`, `parcel.answered`), API and webhooks.

Use case: the courier reports “nobody at home” at 11:00. The customer taps “tomorrow” in WhatsApp at 11:04, and the courier has the new day at 11:05. Without an answer the robot calls at 13:00.

### Returns

- **The customer asks** on your return page, in the customer account, in the chat with the AI, or your team writes it down. They choose the products, a reason and a wish, and add photos.
- **Limits** hold everywhere: days after the delivery (longer for some reasons), products that are never taken back, and what a customer may wish for.
- **Your rules decide**, from top to bottom: yes, no, a person, or keep the goods and get a part of the money. Conditions use worth, reason, city, photo, earlier returns and more.
- **On the way back** the customer sees the address, sends the number of the parcel, and gets reminders. What is not sent in time is closed.
- **At the end** you give money back (with the way and the number of the transfer, and a correction of the bill), credit as a code that can be worth more than the money, or another product as a new order. Goods go back into the stock.
- **Linked with:** orders, products and stock, coupons, bills, payments, risk of the buyer, chats, customer account, automations (`return.asked`, `return.changed`), API.

Use case: a lamp is too small. The customer picks “another product” on the page, the rule says yes at once, and they see where to send it. When it arrives, one press makes the order for the bigger lamp.

Money itself is moved by you or your payment service. The panel writes down how it went back.

## Practise with an AI customer
Team, Practice. The AI plays a customer, on the phone or as a chat. Nobody real is on the line.
- **Practise**: the own tasks, all cases, the own average and what was done before. "Call" rings the own phone, "Chat" opens a talk in the browser. While it runs, the page shows the task and what gives points, but not what the customer hides.
- **After it**: points for each question of the scorecard with the reason and the line it is about, what went well, what to do next time, one own sentence said better, whether the customer was satisfied, the recording, and what was behind the case. "Practise again" starts the same case once more.
- **Practice cases**: who the customer is, mood (8), how hard (3), what happened, doubts and surprises, when they are satisfied, what is right here, language, voice, longest time, scorecard and the share needed to pass. Eight ready cases. The AI writes a case from one sentence, or from a real call; names, numbers and addresses are left out.
- **Practice tasks**: cases for people or teams, how often each has to be passed, until when. People hear about it at once, also those who join the team later, get a reminder the day before, and see the number in the sidebar. The trainer hears when everybody is done.
- **Practice results**: people with average, share passed and open tasks; every practice to read and hear; a remark that the person gets as a notice.
- **Linked to**: scorecards of quality scores, leaderboards (points for passed practices), report "Practice report" and own reports, reports by email, automations and webhooks (`practice.scored`), AI costs, recycle bin, copy of all data. Practices never count as calls of customers.
- **Rights**: "Practise" and "Write practice cases and see results" per role.

## Customer journeys (Reports)

- **Customer journeys**: a company sets the steps of its customers, such as "Left their data in an ad", "Was called", "A deal was won". About 50 things can be a step, from the website, ads, campaigns, chats, calls, sales, orders, surveys and events. Each can be limited, for example to one queue, campaign, shop or step of a deal. Steps can be optional, and the order can be fixed or free. Ten ready journeys.
- **One journey**: how many people came to each step, the share, the usual time in between, the money, the same number of days before, the days, and who gets further by source, city, responsible person, interest or kind of customer. Visitors whom nobody knows yet are counted too.
- **Who stopped**: a list for each step. One click makes a customer group that stays up to date (campaigns, broadcasts, lead lists, message series) or an automation (`journey.stopped`, `journey.done`), also as a webhook.
- **Advice**: the AI reads the numbers and says what to do first.
- **Ways to the sale**: the most frequent ways before a sale or any other moment, or what follows it, how many steps it takes, and what goes together with it.
- **Linked to**: customer groups, automations and workflows, webhooks, reports by email, recycle bin, copy of all data, erasing a person, AI costs.
- **Rights**: see with "See reports", change with "Build reports and dashboards"; names of people need "See contacts".

## Numbers that rest (Call centre, Lines)

Phone companies mark numbers that call much, and people stop answering them. The platform looks after that by itself.

- **Numbers that call**: each number with its answered calls now and in the month before, how many people hang up at once, calls of today, and what uses it. One click shows the last six weeks, all rests, and who calls instead.
- **When numbers rest**: a number is tired when too few calls are answered, when the share falls, or when people hang up at once. The company sets each limit, how long a rest takes, whether further rests are longer, and what happens when no number is left: go on, or wait.
- **Another number steps in** by itself, for dialer campaigns, order calls and robo calls: on the same line, as near as possible to the person who is called, with the fewest calls of the day. The call says which number was replaced. Fax numbers never step in.
- **So that they do not get tired**: most calls a day for all numbers or for one, and a slow start for new and rested numbers.
- **By hand**: let a number rest for some days, never let it rest, no automatic calls, or use another number in all campaigns, lists, call scripts and shops at once.
- **Linked**: an alert when too few numbers may call, the events `number.resting` and `number.back` for automations and other software, the caller ID report, the state of a campaign, orders that wait say why, `GET /v1/caller-numbers`, and the number shop when a number is worn out.

## Visits to customers (Sales, On the road)

For companies whose people drive to customers: sellers, merchandisers, installers.

- **Areas**: a part of the market by towns, words in the address, or a circle on the map, with the person who looks after it. Every contact finds its area when the address changes. The most exact rule wins: words, then the circle, then the town. New customers without an owner can go to the person of the area. An area chosen by hand stays.
- **My route**: the stops of a day with times, kilometres and a drawing of the way. “Best way” finds the shortest order, comes to agreed times in time, and starts where the phone is. Stops also move by hand. The whole way opens in the map of the phone (the first ten stops, more is not possible there). At the end of the day people write down their kilometres.
- **Planning**: from the route, the contact, many contacts at once, the API, an automation or a message series (step “Plan a visit”). Suggestions name customers near the other stops and those who were not visited for the longest time.
- **A visit** is made on the phone: arriving (with the distance to the customer), the steps of its kind (tick, number, words, choice, photo, signature), an order that becomes a quote or an invoice with the prices of this customer, the result, notes and the next visit. What is written is kept at once. Photos are files of the customer. The first visit fills in where a customer is; a place sent in a chat does too.
- **Kinds of visits** hold the steps and the usual length. **Regular visits** plan every customer of a group or an area once in so many days, on chosen weekdays, with a limit for each day, and not on days of leave.
- **Who is where** shows the team on a day. The place is read only on arriving and leaving, never in between.
- **Visit settings**: whether a place is needed, what counts as near, the start of the day, speed, money for a kilometre, telling the customer the day before (email, SMS), planning again when nobody was there, quote or invoice.
- **Links**: history and box on the contact, customer account (appointments), customer groups (“Area”, “Was visited by us”), customer journeys, leaderboards, events `visit.started`, `visit.done`, `visit.nobody`, `visit.missed`, `GET` and `POST /v1/visits`, data of one person, recycle bin, copy of all data.
- **Visit report**: made, went well, nobody there, sales, kilometres and money by person, customers reached by area, and the answers counted.
- **Rights**: “Make visits, and plan the own route” and “Plan visits of others, set up areas and regular visits”.
- Distances are straight lines with 30% added. There is no road map and no traffic in them.

## Projects after the sale (Sales, Projects)

For companies that do something for the customer after the deal: furnishing, installing, repairing, setting up.

- **Project templates** hold the steps with their days, their part of the price, and their tasks, each on its own line (“Measure all rooms (3 h)” plans three hours). A template can start by itself when a deal is won, in all pipelines or in one.
- **A project** starts by hand, from a contact, from a deal (name, customer, price and person come along), from a won deal, an automation, a message series, or the API. Its steps follow each other from the first day on, and every task has its person and its day.
- **Steps** close with their last task and open again when a task opens again. Then the people of the next step hear of it, and the person in charge when all is done. A late step is told once. Steps and tasks are put into another order by hand, and all dates move together.
- **Hours**: one clock for each person, here or on a ticket, shown at the top of every page. A forgotten clock stops after 12 hours. Time can be written down and corrected later. At 80 and 100 percent of the planned hours the person in charge hears of it.
- **Invoices**: a price for the whole project in parts, or a price for each hour. Finished steps and open hours become the draft of an invoice, by hand or by itself. Nothing is charged twice; a cancelled invoice sets its steps and hours free.
- **Project plan**: all projects beside each other by week, late steps in red, and below the planned hours of every person in every week.
- **Hours in projects**: every entry, and which of it is on an invoice.
- **Links**: boxes on the contact and the deal, history, customer account (the steps, only for projects that are shown), tasks, files of the customer, customer journeys, leaderboards, recycle bin, privacy, company copy, events `project.started`, `project.step_done`, `project.late`, `project.hours_used`, `project.done`, `GET` and `POST /v1/projects`, data lists `projects` and `project_hours`.
- **Project report**: running, late, finished, hours, money on invoices and money that waits, what an hour brought so far, and planned against real days by template.
- **Rights**: “See projects, work on tasks and write down hours” and “Start and change projects, steps and templates”. Who works in a project of a customer that they may not see elsewhere still sees the project.

## LINE, Viber and RCS

Furniture shop with buyers in Japan and families in Manila: the first write on LINE, the second on Viber, and everybody at home gets a text with a picture instead of a bare SMS.

- **LINE accounts** and **Viber bots** (Messages, Other apps): connected with the keys of the company; we tell LINE and Viber the address for messages ourselves. Chats land in the Inbox with the same team, queues, automatic answers, chat flows, AI, orders and payments as WhatsApp. Pictures, files, places, stickers and buttons come and go.
- LINE: an answer within about a minute after a message is free and goes out as an answer; later ones count in the plan, and the page shows how many are left. Viber: sent, delivered and read for each message, and asking for the phone number with one tap. Viber does not prove the number, and the Inbox says so.
- **Chat app campaigns** (Marketing) reach everybody who wrote on Telegram, LINE or Viber and wants offers, in one or in all of them. Automations, message series and journeys have the step “Write in a chat app”.
- **Chat links** count where people come from, also for LINE and Viber. From a contact, “Invite to a chat app” gives a link that joins the chat with this contact.
- **RCS senders** (Marketing, SMS): directly with Google, or any other service described in the panel (request, answer, reports), without code. A text then carries the name and logo of the company, a picture, a title and up to four buttons (open a page, call, answer with one tap). It is used for campaigns, reminders, automations, one-time codes, the Inbox and the API (`POST /v1/sms` with `rich`).
- **A phone without RCS gets the SMS**, at once when Google says so, or after the minutes you choose when the phone is off. The message is taken back first, so nobody gets it twice. The SMS carries the addresses of the buttons, as short links that count clicks.
- The SMS report shows what went as RCS, who read it, and why others got an SMS.
- **Rights and privacy**: same as the other chat apps and SMS. STOP works everywhere. The data of a person covers these chats and phones.
- Tested against stand-ins for the three services (`tests/appmock.py`), not with real accounts.

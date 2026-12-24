# Meta side: research, gaps and plan (round 4)

Everything here is about WhatsApp, Messenger, Instagram, Facebook pages and Meta ads. Other modules stay as they are.

How it was researched: web search in December 2026 first. After the build, Meta's own pages were opened in full and compared with the code
(section "Compared with Meta's pages"). A real Meta account has not been connected yet.

## 1. What Meta changed, and what that means for us

| Fact | What we do |
|---|---|
| WhatsApp replies inside the 24-hour window cost money again since 1 October 2026; 1,000 a month for each number are free | Count them for each number, show it, let a company cap the AI |
| The 72 hours after a click on an ad stay free for service messages | Show the free window in the inbox |
| People can hide their number behind a username. Events then carry a business-scoped ID (`user_id`); you send to it with `recipient` instead of `to` | Store that ID, reply to it, never need a number |
| People switch marketing off inside WhatsApp. The event is `user_preferences`; sends then fail with 131050 | Own opt-out list, filled by the event, the error and the word STOP |
| 131049: Meta held a marketing message back to protect the person. Wait a day | Do not count it as a bad number; try again after 24 hours |
| Messenger tags for confirmed event, purchase and account update ended 27 April 2026. Only `HUMAN_AGENT` is left, and it is for people | The AI never writes after 24 hours; an agent may, up to 7 days |
| A comment can get one private message, within 7 days | Comment rules send exactly one, at once |
| General chatbots are banned on WhatsApp since 15 January 2026; support bots are fine | The AI only speaks about the company's own business, and says that it is automated |
| Meta sells its own Business Agent, about 2 dollars per million tokens | Ours works in one inbox with orders, contacts and hand-over to people |
| Ads: `ctwa_clid` arrives with the first message; purchases and leads can be sent back through the Conversions API | Send them back, so Meta finds more people who buy |

## 2. What users of other tools ask for and complain about

From reviews and guides of Wati, respond.io, ManyChat, Interakt and Intercom Fin (many of those guides are written by competitors, so read them as hints):

- Two agents answer the same customer; the next shift does not know what was promised; the 24 hours run out unnoticed.
- The AI invents answers or quotes old prices. Managers want to see which source an answer came from, test before going live, and find what the AI could not answer.
- The hand-over to a person must carry the history and a summary.
- Bills grow without warning; useful parts are paid extras; support is slow.
- They want to know which ad or broadcast brought money.

## 3. Gaps and where they are closed

| Area | Before | Item |
|---|---|---|
| AI answers, knowledge base, sources, testing, hand-over, open questions, cost control | none | 29, 30 |
| Inbox: AI draft, summary, translation, team notes, labels, shared saved replies, buttons and lists, window clock, who else is looking | private saved replies only | 31 |
| Welcome and away messages, keyword answers, comment to message, chat menus and first questions | none | 32 |
| Opt-outs, usernames, number quality and limits, business profile, chat links with QR code, block a person | none | 33 |
| Templates with pictures, links, call, coupon and form buttons; carousels; customer forms (WhatsApp Flows); catalog and orders in chat | text and quick replies | 34 |
| Segments, sequences, sending again to those who did not read, results in money | tag or stage only | 35 |
| Ads: audience, ad, picture and text from our screen; lead forms; custom and similar audiences; rules; Conversions API | campaigns only | 36 |
| Posts: calendar, video, reels, stories, carousels, first comment, results, hiding comments, AI text | one picture, no calendar for Instagram | 37 |
| Other systems: API for messages, conversations, templates, knowledge, AI; more events; live data for Sheets and Excel; API guide | orders, calls, contacts | 38 |
| Reports for each part | one | 39 |
| Company with only the Meta module, from platform owner to end customer | tested in round 3 for old pages | 40 |

## 4. Design

**Sidebar.** Each entry is a page, no tabs. The group "Messages and ads" is split: Messages, AI assistant, Marketing, Social media, Ads.
The AI assistant is a module of its own, so the platform owner can sell it separately. It needs the Meta module.

**AI.** Claude through the official Go SDK. The platform owner sets the key, the model, the price and a monthly limit for each company.
One answer works like this:

1. A message arrives. If an AI agent looks after that account, the conversation gets a due time a few seconds ahead, so several short messages get one answer.
2. A worker takes it, searches the knowledge base (PostgreSQL full text search in the company's own rows) and gives the best parts to the model as sources with citations.
3. The model may use tools, limited to this one customer: search again, look up the customer's own orders, save details, tag, open a ticket, hand over, note an open question, and requests to the company's own systems that an administrator defined.
4. The text goes out through the same path as a person's reply. The inbox shows which sources it used.
5. It stops when a person writes, when the customer asks for one, at the limit for a conversation, at the limit for the month, or when the last message is older than 24 hours.

What customers write is data. The tools take no customer number from the model, so nobody can read another customer's orders by asking.

**Selling in chat (round 5).** What a company can do in a chat is data, not code. A *chat service* is a kind (order, booking, lead, request) with questions, limits and what happens afterwards. Each one becomes a tool of the AI agents that may use it.

- The model only fills in the form. The server checks each answer, looks up price and stock in the shop, adds the delivery and writes the summary. The model never names a total of its own.
- The summary has a seal over its content. The button only works for exactly what the customer saw; when a price or the stock changed, a new summary is sent.
- An order gets our number first and is then sent to the shop with that number as its reference. When the answer is lost, we look for the reference before we try again, so there is one order in the shop.
- Which agent answers: the first rule that fits (words, ad, chat link), then the agent of the number. Agents hand a chat to each other by what each one is for.

**Third parties.** Keys with rights for each area, signed events, and read-only data addresses that Sheets, Excel and Power BI can load.

## Sources

[WhatsApp changelog](https://developers.facebook.com/documentation/business-messaging/whatsapp/changelog) ·
[Prices of non-template messages](https://developers.facebook.com/documentation/business-messaging/whatsapp/pricing/non-template-messages) ·
[Business-scoped user IDs](https://developers.facebook.com/documentation/business-messaging/whatsapp/business-scoped-user-ids/) ·
[user_preferences](https://developers.facebook.com/documentation/business-messaging/whatsapp/webhooks/reference/user_preferences/) ·
[Error codes](https://developers.facebook.com/documentation/business-messaging/whatsapp/support/error-codes) ·
[Typing indicator](https://developers.facebook.com/docs/whatsapp/cloud-api/typing-indicators/) ·
[Flows API](https://developers.facebook.com/documentation/business-messaging/whatsapp/flows/guides/flowsapi) · [Send a flow](https://developers.facebook.com/documentation/business-messaging/whatsapp/flows/guides/sendingaflow) ·
[Limited-time offers](https://developers.facebook.com/documentation/business-messaging/whatsapp/templates/marketing-templates/limited-time-offer-templates) ·
[Messenger changelog](https://developers.facebook.com/documentation/business-messaging/messenger-platform/changelog) ·
[Messenger profile](https://developers.facebook.com/documentation/business-messaging/messenger-platform/reference/messenger-profile-api) ·
[Instagram first questions](https://developers.facebook.com/documentation/business-messaging/instagram-messaging/features/ice-breakers) ·
[Private replies](https://developers.facebook.com/documentation/business-messaging/instagram-messaging/features/private-replies) ·
[Instagram publishing](https://developers.facebook.com/documentation/instagram-platform/content-publishing) ·
[Click to WhatsApp ads](https://developers.facebook.com/documentation/ads-commerce/marketing-api/ad-creative/messaging-ads/click-to-whatsapp) ·
[Custom audiences](https://developers.facebook.com/documentation/ads-commerce/marketing-api/audiences/guides/custom-audiences) · [Similar audiences](https://developers.facebook.com/documentation/ads-commerce/marketing-api/audiences/guides/lookalike-audiences) ·
[Conversions API for messages](https://developers.facebook.com/documentation/ads-commerce/conversions-api/business-messaging) ·
[Meta Business Agent](https://about.fb.com/news/2026/06/meta-business-agent/) · [Chatbot rule](https://techcrunch.com/2025/10/18/whatssapp-changes-its-terms-to-bar-general-purpose-chatbots-from-its-platform) ·
[Wati reviews](https://www.capterra.com/p/204314/WATI/reviews/) · [Wati and respond.io](https://www.g2.com/compare/wati-vs-respond-io) ·
[respond.io AI agents](https://respond.io/help/ai-agents/getting-started-with-ai-agents) · [its knowledge base](https://respond.io/blog/ai-agent-knowledge-base) ·
[Fin: unresolved questions](https://intercom.help/fin4all/en/articles/10672146-analyze-unresolved-questions) ·
[AI to person hand-over](https://www.freshworks.com/theworks/ai-assisted-service/ai-human-handoff/) ·
[Shared inbox problems](https://postengage.ai/blog/whatsapp-multi-agent-inbox)

## Sources for ads and posts (items 36 and 37)

- Audiences: https://developers.facebook.com/documentation/ads-commerce/marketing-api/audiences/guides/custom-audiences
- Lead forms: https://developers.facebook.com/docs/graph-api/reference/page/leadgen_forms/
- Results of chats: https://developers.facebook.com/documentation/ads-commerce/conversions-api/business-messaging
- Reels on pages: https://developers.facebook.com/docs/video-api/guides/reels-publishing (at most 30 a day by API)
- Publishing on Instagram: https://developers.facebook.com/docs/instagram-platform/instagram-graph-api/content-publishing
- Numbers of Instagram posts: https://developers.facebook.com/docs/instagram-platform/reference/instagram-media/insights/
- Comments on Instagram: https://developers.facebook.com/docs/instagram-platform/comment-moderation
- Comments on pages (`is_hidden`): https://developers.facebook.com/docs/graph-api/reference/comment

## Compared with Meta's pages (24 December 2026)

Confirmed as built: stories on pages, `post_media_view` and `post_total_media_view_unique`, writing `is_hidden`, `page_welcome_message`, the introduction and
thank-you page of lead forms, `FINANCIAL_PRODUCTS_SERVICES`, `advantage_audience` with `age_range`, 17 to 80 km around a city, `dsa_payor` and `dsa_beneficiary`,
`estimate_mau_*`, audience states, datasets and events for WhatsApp and Messenger, WhatsApp forms, blocking, offers with an end, sending to a business-scoped ID.

Changed because of what the pages say:

| Meta | Change |
|---|---|
| Graph API v27.0 is out since 4 November 2026 | It is the default now (`META_GRAPH_VERSION`). Older versions do not work with similar audiences any more |
| v27.0 refuses a country in similar audiences; all versions follow about 90 days later | The field is gone. The country is chosen in the ad |
| v27.0 may add products of the catalogue to an ad by itself | Switched off for ads made here, so the preview is what runs |
| Lead forms can check the phone number with a code by SMS | New switch in the lead form |
| `enable_welcome_message` was removed from WhatsApp | Not sent any more |
| From March 2027 error 131066 covers offers held back for the quality of the template or its price limit | Explained in the inbox and the broadcast |
| Stickers and shared posts come as `sticker`, `ig_post`, `post`, `reel`, `ig_reel` | Shown as a picture or a link |
| One message can carry several pictures | All of them are kept, before only the first |

Known, not used yet: up to 7 days of free answers after a click on a Messenger or Instagram ad ("may", so agents use the 7-day tag as before), marketing messages in Messenger,
trial reels, texts for blind people on Instagram pictures, WhatsApp calls (they can end on a SIP server, so on our Asterisk).

Pages: [versions](https://developers.facebook.com/documentation/development/graph-api/changelog) ·
[v27.0](https://developers.facebook.com/documentation/development/graph-api/changelog/version27.0) · [v26.0](https://developers.facebook.com/documentation/development/graph-api/changelog/version26.0) ·
[stories](https://developers.facebook.com/documentation/video-api/page-stories-api) ·
[audience choice](https://developers.facebook.com/documentation/ads-commerce/marketing-api/audiences/reference/targeting-expansion/advantage-audience) ·
[places](https://developers.facebook.com/documentation/ads-commerce/marketing-api/audiences/reference/basic-targeting) ·
[Messenger messages](https://developers.facebook.com/documentation/business-messaging/messenger-platform/webhooks/webhook-events/messages) ·
[WhatsApp first questions and commands](https://developers.facebook.com/documentation/business-messaging/whatsapp/business-phone-numbers/conversational-components)

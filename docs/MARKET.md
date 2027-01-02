# What the market has, and what is still missing here

Written at the start of round 14 (January 2027). Every idea from the market was looked up in our own code and documents first. What exists already is not repeated here, see [FEATURES.md](FEATURES.md).

How to read it: each item says who needs it, what happens, and what it is linked with. An item counts only when it is linked with the rest. Order: what most companies need first.

| No. | Feature | A real use case | Linked with | State |
|---|---|---|---|---|
| 113 | Video calls through Asterisk: from the website and by a link, screen sharing, meeting rooms, recording | A customer shows a broken sofa leg, the agent sends the right part. A seller shows a kitchen plan to three people | Queues, conference rooms, contact, tickets, deals, calendar and booking page, recordings, call report, portal | done |
| 114 | One canvas for every workflow: calls in, calls out, chats, orders and marketing as boxes and lines, with run history, errors and repeating | A cart is left behind: wait one hour, WhatsApp, no answer, the robot calls, “1” creates the order, “2” goes to an agent | Automations, call flows, AI, campaigns, other systems by web request | done |
| 115 | Chat flows drawn by hand, for companies that do not want an AI to answer | A clinic asks: which doctor, which day, name. The booking stands in the calendar | Inbox, all chat channels, booking, orders, tickets | done |
| 116 | Failed deliveries and returns | The courier says “nobody at home”. The robot calls at once, the customer chooses tomorrow or a new address, and the courier gets it | Couriers, order confirmation, portal, refunds, risk of the customer | done |
| 117 | Ask your data in plain words | “Which city refused the most orders last month?” gives a table and a chart that can be kept as a report | Own reports, dashboards, reports by email, rights | done |
| 118 | Practice calls with an AI customer | A new agent practises an angry customer ten times before the first real call, and gets points for it | AI on the phone, scorecards, leaderboards, planning | done |
| 119 | The whole way of a customer, over all channels | How many who saw the advert, chatted and were called have bought? Where do they stop? | Visitors, chats, calls, orders, campaigns | done |
| 120 | Numbers that rest: answer rate of each caller number, pausing worn-out numbers | Fewer people answer because a number is marked as spam. It rests, another one takes over | Dialer, robo calls, number shop, alerts | done |
| 121 | Areas, visits and projects | A seller visits eight shops in Multan: route of the day, checking in at the place, photo, order. After the sale the project has steps, hours and an invoice | Teams, contacts, calendar, orders, invoices, time clock | visits and areas done, projects open |
| 122 | RCS, LINE and Viber | A text message with pictures and buttons; where a phone cannot do it, a normal SMS goes out | Inbox, campaigns, automations | open |
| 123 | Search words, competitors, page for the profile link, partners who recommend | The shop sees that “corner sofa” fell from place 4 to 11 and which page needs work. A blogger gets 5 percent of each sale by their link | Blog, Search Console, short links, coupons, commissions | open |
| 124 | Looking at the same page together | The customer does not find the button, the agent points at it on the customer's page. Passwords and cards stay hidden | Website chat, website calls, video | open |
| 125 | For large companies: SCIM, a test company, a page about disturbances | Somebody leaves the company, and the account is closed within minutes, without anybody here doing it | Company sign-in, roles, help from the provider | open |

Looked at and left out: courses and paid member areas, live shopping shows, social networks of one's own. They are products of their own and no customer of a call centre buys them there. Copying a voice is left out because of misuse.

## Sources

- Video and looking together: [Forasoft](https://www.forasoft.com/blog/article/video-call-center-software-development), [Vonage video](https://www.vonage.com/resources/articles/video-contact-center/), [8x8 co-browsing](https://www.8x8.com/products/contact-center/co-browse), [Zoom buyer's guide](https://www.zoom.com/en/blog/ccaas-buyers-guide/)
- Video in Asterisk: [Asterisk as an SFU](https://www.asterisk.org/asterisk-15-multi-stream-media-sfu/), [CyberMegaPhone](https://docs.asterisk.org/Configuration/WebRTC/Installing-and-Configuring-CyberMegaPhone), [limits of streams](https://community.asterisk.org/t/video-conference-max-video-streams-hard-coded-limit/86906)
- Workflows: [n8n](https://n8n.io/vs/zapier), [delays in HubSpot](https://insidea.com/blog/hubspot/kb/how-to-use-delays-and-timing-controls-in-hubspot-workflows)
- Orders with payment at the door: [WhatsApp or calls](https://www.hillteck.com/blog/cod-verification-ivr-vs-whatsapp.html), [fewer returns](https://www.bot.space/blog/how-to-reduce-rto-ecommerce), [90 days plan](https://www.clickpost.ai/90-day-rto-reduction-playbook)
- Trends: [TechTarget](https://www.techtarget.com/enterprise-software/tip/CX-trends-enterprise-leaders-should-know-in-2026), [Zoom](https://www.zoom.com/es/blog/customer-experience-trends/)
- Marketing suites: [HighLevel features](https://supplygem.com/gohighlevel-features/)

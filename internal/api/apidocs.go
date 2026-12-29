package api

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
)

// The guide in the panel and /v1/openapi.json come from this list. A test checks that every address of the API is in it.

type apiDoc struct {
	Call  string      `json:"call"` // METHOD /v1/path
	Scope string      `json:"scope"`
	Group string      `json:"group"`
	Title string      `json:"title"`
	About string      `json:"about"`
	Query [][2]string `json:"query"` // name, meaning
	Body  string      `json:"body"`
	Reply string      `json:"reply"`
}

const (
	gStart, gMsg, gPeople, gPosts = "Start", "Messages", "Contacts and groups", "Posts and comments"
	gKnow, gData, gEvents, gPhone = "Knowledge and AI", "Lists and reports", "Events", "Calls and orders"
	gBlog                         = "Blog"
	exMsg                         = `{"message":{"id":8841,"conversation_id":312,"direction":"out","kind":"text","text":"Your parcel is on its way.","status":"sent","created_at":"2026-05-04T09:12:44Z"}}`
	exConv                        = `{"id":312,"kind":"dm","channel":"whatsapp","account_id":4,"contact_id":97,"customer":"923005551000","name":"Rabia Sheikh","status":"open","assignee_email":"ayesha@example.com","labels":["Delivery"],"unread":1,"last_text":"Where is my parcel?","free_text_until":"2026-05-05T09:11:02Z","rating":null}`
	exContact                     = `{"id":97,"name":"Rabia Sheikh","phone":"923005551000","email":"rabia@example.com","city":"Lahore","tags":["vip"],"offers_allowed":true}`
	page, limitHelp               = "Take “next” of the last answer to get the next page.", "How many at most."
)

var apiDocs = []apiDoc{
	{"GET /v1/me", "", gStart, "Check the key", "Tells you which company the key belongs to and what it may do. Tools use it to test a connection.", nil, "", `{"company":{"name":"Northwind Living","timezone":"Asia/Karachi","currency":"PKR","modules":["crm","meta","ai"]},"key":"Website","scopes":["messages","contacts"]}`},

	{"POST /v1/messages", "messages", gMsg, "Send a message", "Within 24 hours after the customer wrote, send free text, with buttons, a link or a file if you like. Later, WhatsApp only takes an approved template. If a text is too late, the answer is 409 with the code “window”. Send an Idempotency-Key header, so that a retry never sends the message twice.", nil,
		`{"to":"923005551000","template":{"name":"order_shipped","language":"en_US","values":["Rabia","1001"]}}`, exMsg},
	{"GET /v1/messages/{id}", "messages", gMsg, "Look at one message", "The status is sent, delivered, read or failed. The event message.status tells you without asking.", nil, "", exMsg},
	{"GET /v1/conversations", "messages", gMsg, "List conversations", "The last changed ones come first. " + page, [][2]string{{"channel", "whatsapp, facebook or instagram"}, {"status", "open or closed"}, {"phone", "The number of a customer"}, {"contact_id", "One contact"}, {"updated_after", "Only what changed after this time"}, {"before", "“next” of the last answer"}, {"limit", "At most 100"}}, "", `{"conversations":[` + exConv + `],"next":null}`},
	{"GET /v1/conversations/{id}", "messages", gMsg, "Look at one conversation", "free_text_until says until when you may write without a template.", nil, "", `{"conversation":` + exConv + `}`},
	{"GET /v1/conversations/{id}/messages", "messages", gMsg, "Read a conversation", "The oldest message comes first. " + page, [][2]string{{"after", "The ID of the last message you have"}, {"limit", "At most 200"}}, "", `{"messages":[{"id":8840,"direction":"in","kind":"text","text":"Where is my parcel?","status":"sent","created_at":"2026-05-04T09:11:02Z"}],"next":null}`},
	{"PATCH /v1/conversations/{id}", "messages", gMsg, "Change a conversation", "Close it, give it to a colleague, set labels or leave a note for the team. Send only what should change.", nil, `{"status":"closed","assignee_email":"ayesha@example.com","labels":["Delivery"],"note":"Refund paid in our shop system."}`, `{"conversation":` + exConv + `}`},
	{"GET /v1/accounts", "messages|posts", gMsg, "List connected accounts", "WhatsApp numbers, Facebook pages, Instagram and ad accounts with their IDs. “channels” are LinkedIn pages, TikTok, YouTube and Google Business.", nil, "", `{"accounts":[{"id":4,"channel":"whatsapp","name":"Sales","external_id":"1000001","enabled":true}],"channels":[{"id":2,"channel":"linkedin","name":"Northwind","external_id":"5001","enabled":true}]}`},
	{"GET /v1/templates", "messages", gMsg, "List WhatsApp templates", "Only approved ones can be sent.", [][2]string{{"status", "For example approved"}}, "", `{"templates":[{"id":12,"account_id":4,"name":"order_shipped","language":"en_US","category":"UTILITY","body":"Hello {{1}}, order {{2}} is on its way.","status":"APPROVED"}]}`},
	{"GET /v1/series", "messages", gMsg, "List message series", "Series of messages that were made in the panel.", nil, "", `{"series":[{"id":3,"name":"Welcome","enabled":true,"start_on":"hand","steps":3,"people":41}]}`},
	{"POST /v1/series/{id}/people", "messages", gMsg, "Start a series for somebody", "Send “contact_id”, or a phone number that becomes a contact. The values can be used in the messages.", nil, `{"phone":"923005551000","name":"Rabia Sheikh","values":{"product":"Desk lamp"}}`, `{"contact_id":97,"started":true}`},
	{"DELETE /v1/series/{id}/people/{contact}", "messages", gMsg, "Stop a series for somebody", "", nil, "", `{"stopped":true}`},

	{"GET /v1/contacts", "contacts", gPeople, "Find contacts", "At most 100. To get the next page, send the ID of the last one as “after”.", [][2]string{{"phone", "A phone number"}, {"email", "An email address"}, {"after", "The ID of the last contact you have"}}, "", `{"contacts":[` + exContact + `]}`},
	{"GET /v1/contacts/{id}", "contacts", gPeople, "Look at one contact", "offers_allowed is false when the person wrote STOP.", nil, "", `{"contact":` + exContact + `}`},
	{"POST /v1/contacts", "contacts", gPeople, "Add or complete a contact", "A contact with the same phone number is completed, not added twice.", nil, `{"name":"Rabia Sheikh","phone":"923005551000","email":"rabia@example.com","city":"Lahore","tags":["web"],"custom":{"plan":"gold"}}`, `{"id":97,"created":false}`},
	{"POST /v1/contacts/{id}/tags", "contacts", gPeople, "Add and remove tags", "", nil, `{"add":["vip"],"remove":["new"]}`, `{"contact":{"id":97,"tags":["vip","web"]}}`},
	{"POST /v1/contacts/{id}/offers", "contacts", gPeople, "Allow or stop offers", "When you allow offers, say in “from” where the person agreed. Keep the proof.", nil, `{"on":true,"from":"Checkout of our shop"}`, `{"ok":true}`},
	{"GET /v1/contacts/{id}/consent", "contacts", gPeople, "See what a contact agreed to", "For each way and each topic, with the record of every yes and no and the link to the page where the customer chooses.", nil, "", `{"ways":[{"way":"email","on":true,"has":true,"since":"2026-03-01T09:00:00Z","said":true,"waiting":false,"need_yes":false}],"topics":[{"id":3,"name":"Offers","about":"","on":true,"said":false}],"paused_until":null,"link":"https://example.com/my-messages/97-…","record":[]}`},
	{"PUT /v1/contacts/{id}/consent", "contacts", gPeople, "Write down a yes or a no", "Send “way” (email, sms or whatsapp) or “topic_id”. For a yes, say in “from” where the person agreed.", nil, `{"way":"email","on":true,"from":"Checkout of our shop"}`, `{"ok":true}`},
	{"POST /v1/data-requests", "privacy", gPeople, "Ask for a copy, a correction or a deletion", "Send “kind” (copy, correct or delete) and “contact_id”, “phone” or “email”. A person of the team looks at it and decides; nothing is deleted by this call. The event person.erased tells you when it is done.", nil, `{"kind":"delete","email":"rabia@example.com","words":"Please delete my account"}`, `{"request":{"id":12,"kind":"delete","status":"open","source":"api","created_at":"2026-05-04T09:12:44Z","due_on":"2026-06-03","done_at":null,"copy_ready":false}}`},
	{"GET /v1/data-requests/{id}", "privacy", gPeople, "Look at one data request", "The status is open, done or refused.", nil, "", `{"request":{"id":12,"kind":"delete","status":"open","source":"api","created_at":"2026-05-04T09:12:44Z","due_on":"2026-06-03","done_at":null,"copy_ready":false}}`},
	{"GET /v1/coupons/{code}", "contacts", gPeople, "Is a code good?", "For shops that are not connected: ask before you take something off.", nil, "", `{"valid":true,"why":"","coupon_id":3,"name":"Welcome","type":"percent","value":10,"currency":"","min_amount":5000,"gives":"10% off","until":"2026-01-31T18:59:00Z","combine":false}`},
	{"POST /v1/coupons/{code}/use", "contacts", gPeople, "A code was used", "Tell us the order that used it. The same order may be told again.", nil, `{"number":"1084","amount":91500,"currency":"PKR"}`, `{"used":true}`},
	{"POST /v1/coupons/give", "contacts", gPeople, "Give a code to a contact", "The same person keeps a code until it is used or too old.", nil, `{"coupon_id":3,"contact_id":97}`, `{"code":"HI7KQ2MXPA","until":"2026-01-31T18:59:00Z","gives":"10% off"}`},
	{"GET /v1/points/{contact}", "contacts", gPeople, "Points of a customer", "For your till or your shop. “contact” is an ID, a phone number that starts with +, or an email address.", nil, "", `{"contact_id":97,"name":"Sara Malik","points":1240,"waiting":320,"level":"Gold","page":"https://crm.example.com/rewards/5f0c…","friend_link":"https://crm.example.com/friend/K7M2QX9PA","gifts":[{"id":2,"name":"500 off","points":500,"by_hand":false}]}`},
	{"POST /v1/points/{contact}", "contacts", gPeople, "Give or take points", "For something of your own, for example a visit. The customer reads “why”. The same “ref” counts once. Orders that we know bring their points themselves.", nil, `{"points":50,"why":"Visited our shop","ref":"visit-2026-01-14-97"}`, `{"contact_id":97,"name":"Sara Malik","points":1290,"waiting":320,"level":"Gold"}`},
	{"POST /v1/points/{contact}/take", "contacts", gPeople, "Take a gift for points", "Gives the code of the gift. The same “ref” takes it once.", nil, `{"gift_id":2,"ref":"till-7741"}`, `{"id":812,"name":"500 off","code":"THX7KQ2MXPA","gives":"PKR 500 off","until":"2026-03-14T18:59:00Z","by_hand":false,"balance":790}`},
	{"POST /v1/waits", "contacts", gPeople, "Tell a contact when a product is back", "want is stock or price. The product must be in a connected shop.", nil, `{"contact_id":97,"product_id":"NW-101","want":"stock"}`, `{"ok":true}`},
	{"GET /v1/carts", "contacts", gPeople, "List carts", "Carts of your websites, newest first.", nil, "", `{"carts":[{"id":31,"contact_id":97,"status":"left","total":91500,"currency":"PKR","pieces":2,"items":[{"id":"NW-101","name":"Oslo sofa","qty":1,"price":89000}],"url":"https://shop.example.com/cart"}]}`},
	{"GET /v1/marketing/events", "contacts|outreach", gPeople, "List events", "Openings, workshops and webinars that are still to come, for a calendar on your website. “left” is empty when there is no limit.", nil, "", `{"events":[{"id":7,"name":"Workshop: light at home","about":"Bring a plan of your room.","kind":"place","place":"Showroom Gulberg","address":"12 Main Boulevard, Lahore","starts_at":"2026-05-16T11:00:00Z","ends_at":"2026-05-16T13:00:00Z","price":0,"currency":"","url":"https://crm.example.com/event/5f0c…","open":true,"full":false,"left":8}]}`},
	{"POST /v1/marketing/events/{id}/people", "contacts|outreach", gPeople, "Register somebody for an event", "Send “contact_id”, or a name with an email address or a phone number. “state” is coming, waiting (all places are taken) or unpaid. The ticket goes out by email. Somebody who is on the list already is not added twice.", nil, `{"name":"Sara Malik","email":"sara@example.com","guests":1}`, `{"id":412,"state":"coming","ticket_url":"https://crm.example.com/pass/9b1d…"}`},
	{"GET /v1/topics", "contacts", gPeople, "List topics", "What customers can choose on their page.", nil, "", `{"topics":[{"id":3,"name":"Offers","about":"One email a month","chosen_only":false}]}`},
	{"GET /v1/record-types", "records", gPeople, "List your own kinds of records", "What your company made under Settings, Record types, with the steps and the fields.", nil, "", `{"record_types":[{"type":"vehicles","name":"Vehicles","one":"vehicle","steps":[{"key":"waiting","name":"Waiting","done":false}],"fields":[{"key":"brand","name":"Brand","kind":"text","required":false}]}]}`},
	{"GET /v1/records/{type}", "records", gPeople, "Find records", "At most 100. To get the next page, send the ID of the last one as “after”. Every field can be a filter, for example ?step=waiting&brand=Toyota.", [][2]string{{"q", "Words in the title or in a field"}, {"changed_since", "Only what changed after this time"}, {"after", "The ID of the last record you have"}, {"limit", "At most 100"}}, "", `{"records":[{"id":88,"number":"VH-12","title":"LEB-1234","step":"waiting","contact":{"id":97,"name":"Rabia Sheikh"},"owner":{"id":5,"name":"Ayesha Khan"},"fields":{"brand":"Toyota","price":4500000,"insured_until":"2026-12-31"},"created_at":"2026-05-04T09:11:02Z","updated_at":"2026-05-04T09:11:02Z"}]}`},
	{"GET /v1/records/{type}/{id}", "records", gPeople, "Look at one record", "", nil, "", `{"id":88,"number":"VH-12","title":"LEB-1234","step":"waiting","contact":{"id":97,"name":"Rabia Sheikh"},"owner":{"id":5,"name":"Ayesha Khan"},"fields":{"brand":"Toyota","price":4500000,"insured_until":"2026-12-31"},"created_at":"2026-05-04T09:11:02Z","updated_at":"2026-05-04T09:11:02Z"}`},
	{"POST /v1/records/{type}", "records", gPeople, "Add or complete a record", "“contact”, “company” and “owner” take an ID, a name, an email address or a phone number. With “match”, a record that has the same value in that field is changed, not added twice.", nil, `{"title":"LEB-1234","step":"waiting","contact":"923005551000","fields":{"brand":"Toyota","price":4500000},"match":"title"}`, `{"id":88,"number":"VH-12","title":"LEB-1234","step":"waiting","contact":{"id":97,"name":"Rabia Sheikh"},"owner":{"id":5,"name":"Ayesha Khan"},"fields":{"brand":"Toyota","price":4500000,"insured_until":"2026-12-31"},"created_at":"2026-05-04T09:11:02Z","updated_at":"2026-05-04T09:11:02Z"}`},
	{"PATCH /v1/records/{type}/{id}", "records", gPeople, "Change a record", "Send only what should change. An empty value empties the field.", nil, `{"step":"ready","fields":{"price":4400000}}`, `{"id":88,"number":"VH-12","title":"LEB-1234","step":"waiting","contact":{"id":97,"name":"Rabia Sheikh"},"owner":{"id":5,"name":"Ayesha Khan"},"fields":{"brand":"Toyota","price":4500000,"insured_until":"2026-12-31"},"created_at":"2026-05-04T09:11:02Z","updated_at":"2026-05-04T09:11:02Z"}`},
	{"DELETE /v1/records/{type}/{id}", "records", gPeople, "Delete a record", "", nil, "", `{"ok":true}`},
	{"POST /v1/records/{type}/{id}/notes", "records", gPeople, "Write a note on a record", "", nil, `{"text":"The papers are complete."}`, `{"ok":true}`},
	{"GET /v1/groups", "contacts", gPeople, "List groups", "Groups are made in the panel, for example “Bought in the last 30 days”. The people are counted when you ask.", nil, "", `{"rows":[{"id":5,"name":"Good customers","people":214,"reach":198}]}`},
	{"GET /v1/groups/{id}/contacts", "contacts", gPeople, "List the people of a group", page, [][2]string{{"after", "“next” of the last answer"}, {"limit", "At most 1000"}}, "", `{"contacts":[` + exContact + `],"next":97}`},

	{"POST /v1/posts", "posts", gPosts, "Plan a post", "Publishes on the “accounts” (Facebook, Instagram) and the “channels” (LinkedIn, TikTok, YouTube, Google Business). “options” has the choices for each channel: title, who, comments, duet, stitch, own, partner, kids, button. TikTok needs “who”. Leave out “at” to publish now. “kind” is post, reel or story. Upload pictures and films first.", nil, `{"accounts":[5,6],"kind":"post","text":"New in our shop.","files":[31],"at":"2026-05-06T15:00:00Z"}`, `{"id":77}`},
	{"GET /v1/posts/{id}", "posts", gPosts, "Look at a post", "Shows for each account if the post is waiting, done or failed, and why.", nil, "", `{"post":{"id":77,"kind":"post","text":"New in our shop.","publish_at":"2026-05-06T15:00:00Z","targets":[{"account_id":5,"state":"done","channel_id":null,"post_id":"3000001_91","problem":""}]}}`},
	{"DELETE /v1/posts/{id}", "posts", gPosts, "Delete a planned post", "Only before it is published.", nil, "", `{"ok":true}`},
	{"GET /v1/blog/articles", "articles", gBlog, "List articles", "The articles that are online, newest first. Show them on your own website or in your app.", [][2]string{{"topic", "Name or address of a topic"}, {"tag", "Only with this tag"}, {"lang", "Language, for example en"}, {"limit", "At most 100"}, {"skip", "How many to leave out at the start"}}, "", `{"articles":[{"id":31,"title":"How high should a lamp hang over a table?","slug":"lamp-over-a-table","summary":"Between 60 and 75 cm.","picture":"https://…/m/…","topic":"Light","author":"Sana Iqbal","lang":"en","tags":["lamps"],"published_at":"2026-05-04T09:00:00Z","url":"https://www.example.com/blog/lamp-over-a-table"}],"more":false}`},
	{"GET /v1/blog/articles/{slug}", "articles", gBlog, "Read an article", "With the whole text as HTML. Scripts are never in it. Take the address or the ID.", nil, "", `{"article":{"id":31,"title":"How high should a lamp hang over a table?","slug":"lamp-over-a-table","html":"<p>Between 60 and 75 cm.</p>","seo_title":"","seo_about":""}}`},
	{"POST /v1/blog/articles", "articles", gBlog, "Write an article", "Without “publish” it stays a draft. With “at” it goes online at that time. A topic or an author that does not exist yet is added. If articles need an approval in your company, “waiting” is true.", nil, `{"title":"How to clean brass","html":"<p>Warm water and a soft cloth are enough.</p>","summary":"Warm water, a soft cloth, no acid.","topic":"Care","author":"Sana Iqbal","tags":["brass"],"word":"clean brass","publish":true}`, `{"article":{"id":32,"slug":"how-to-clean-brass","state":"live","words":240,"score":71,"url":"https://www.example.com/blog/how-to-clean-brass"}}`},
	{"PUT /v1/blog/articles/{id}", "articles", gBlog, "Change an article", "Send only what changes. Changes to an article that is online wait until you send “publish”.", nil, `{"summary":"Warm water and a soft cloth.","publish":true}`, `{"article":{"id":32,"slug":"how-to-clean-brass","state":"live","words":240,"score":74,"url":"https://www.example.com/blog/how-to-clean-brass"}}`},
	{"GET /v1/search", "search", gBlog, "Numbers of Google search", "What Google Search Console counted for your website: clicks, how often it was shown, and the average place. For dashboards and spreadsheets.", [][2]string{{"by", "day, word, page, country, device, or ai for the answers of the AI of Google"}, {"days", "How many days up to the last whole one, usually 28, at most 480"}, {"site", "The ID of a website, if you have several"}, {"limit", "At most 1000"}}, "", `{"site":"www.example.com","from":"2026-11-27","to":"2026-12-24","rows":[{"name":"lamp over dining table","clicks":128,"shown":2410,"place":3.4}]}`},
	{"POST /v1/files", "messages|posts|articles", gPosts, "Upload a file", "Send the file as a form field with the name “file”. Use the ID in messages and posts.", nil, "", `{"file":{"id":31,"name":"lamp.jpg","type":"image/jpeg","size":48211,"url":"https://…/m/…"}}`},
	{"POST /v1/comments/{id}/{act}", "messages", gPosts, "Work on a comment", "“act” is reply, hide, show or delete. A reply needs a text; with “private” it goes to the person as a direct message. The IDs come from GET /v1/data/comments.", nil, `{"text":"It is 1.9 m high.","private":false}`, `{"ok":true}`},

	{"PUT /v1/shops/{id}/products/{ref}", "messages", gData, "Write a product", "For a shop of the kind “List kept here”. “ref” is your own ID: the same ID is replaced. Leave stock out when you do not count it. If you have an online shop, connect it instead and we read the products ourselves.", nil, `{"name":"Cotton shirt","description":"100% cotton","category":"Shirts","price":2500,"currency":"PKR","image":"https://shop.example.com/shirt.jpg","url":"https://shop.example.com/shirt","variants":[{"id":"M","name":"Medium","stock":4},{"id":"L","name":"Large","price":2700,"stock":0}]}`, `{"id":812}`},
	{"POST /v1/chat-orders/{id}/state", "messages", gData, "Say how an order from a chat is getting on", "“id” is our number (C14), or the ID of your shop. The state is accepted, sent, done or cancelled. The customer gets the message that the company wrote for this state.", nil, `{"status":"sent","tracking":"TCS778","tracking_url":"https://track.example.com/TCS778"}`, `{"id":14,"status":"sent"}`},

	{"POST /v1/payments", "payments", gData, "Ask for a payment", "Makes a link that a customer can pay from, with the ways to pay that the company set up. Give order_id for an order from a chat, or your own amount. With send true and a conversation the link is written into the chat. minutes is how long it can be paid, 0 has no end.", nil, `{"amount":18500,"currency":"PKR","about":"Order 1042","name":"Rabia Sheikh","phone":"923005551000","email":"rabia@example.com","minutes":1440}`, `{"id":31,"url":"https://panel.example.com/pay/ab12","status":"open","amount":18500,"currency":"PKR","about":"Order 1042","order_id":null,"conversation_id":null,"contact_id":null,"reference":"","created_at":"2026-05-04T09:12:44Z"}`},
	{"GET /v1/payments/{id}", "payments", gData, "Read one payment", "The state is open, check (a receipt waits for your team), paid, expired, cancelled or returned.", nil, "", `{"id":31,"url":"https://panel.example.com/pay/ab12","status":"paid","amount":18500,"currency":"PKR","about":"Order 1042","order_id":null,"conversation_id":null,"contact_id":null,"reference":"cs_a1b2","created_at":"2026-05-04T09:12:44Z"}`},
	{"POST /v1/parcels", "parcels", gData, "Add or move a parcel", "Tell us the tracking number, and we ask the courier where it is and write to the customer. Without courier it is found by the number. Send the same number again to complete it. With state (booked, on_way, out, failed, delivered, returned) you say yourself where it is, for example with your own drivers.", nil, `{"number":"FC-20418","order":"1042","name":"Rabia Sheikh","phone":"923005551000","city":"Lahore"}`, `{"id":12,"number":"FC-20418","courier":"Fast Courier","order":"1042","state":"on_way","words":"Arrived at the hub","place":"Lahore","expected":"","url":"https://fast.example.com/t?n=FC-20418","name":"Rabia Sheikh","phone":"923005551000","conversation_id":null,"contact_id":97,"changed_at":"2026-05-04T09:12:44Z","created_at":"2026-05-03T16:40:10Z"}`},
	{"GET /v1/parcels/{number}", "parcels", gData, "Read one parcel", "Where it is, in the words of the courier and as one of six states.", nil, "", `{"id":12,"number":"FC-20418","courier":"Fast Courier","order":"1042","state":"on_way","words":"Arrived at the hub","place":"Lahore","expected":"","url":"https://fast.example.com/t?n=FC-20418","name":"Rabia Sheikh","phone":"923005551000","conversation_id":null,"contact_id":97,"changed_at":"2026-05-04T09:12:44Z","created_at":"2026-05-03T16:40:10Z"}`},

	{"GET /v1/tickets", "tickets", gPeople, "List tickets", page, [][2]string{{"status", "open, waiting, hold or resolved"}, {"email", "Tickets of one customer"}, {"contact_id", "Tickets of one contact"}, {"after", "“next” of the last answer"}, {"limit", "At most 200"}}, "", `{"tickets":[{"id":501,"number":"#118","subject":"Drawer does not close","status":"open","priority":"high"}],"next":null}`},
	{"GET /v1/tickets/{id}", "tickets", gPeople, "Read one ticket", "With everything that was written in it.", nil, "", `{"ticket":{"id":501,"number":"#118","subject":"Drawer does not close","status":"open","priority":"high","category":"Repairs","assignee_email":"ayesha@example.com","contact_id":97,"email":"rabia@example.com","due_at":"2026-05-04T11:00:00Z","late":false},"messages":[{"id":1,"written_by":"customer","name":"Rabia Sheikh","text":"The left drawer is stuck.","files":[],"at":"2026-05-04T09:00:00Z"}]}`},
	{"POST /v1/tickets", "tickets", gPeople, "Open a ticket", "For a contact form of your own, or for an alarm of another system. The customer gets the same confirmation as after an email. Send an email address or a phone number, so that somebody can answer.", nil, `{"subject":"Drawer does not close","text":"The left drawer is stuck.","name":"Rabia Sheikh","email":"rabia@example.com","category":"Repairs","priority":"high","tags":["shop"]}`, `{"ticket":{"id":501,"number":"#118","subject":"Drawer does not close","status":"open","priority":"high","category":"Repairs","assignee_email":"ayesha@example.com","contact_id":97,"email":"rabia@example.com","due_at":"2026-05-04T11:00:00Z","late":false},"messages":[{"id":1,"written_by":"customer","name":"Rabia Sheikh","text":"The left drawer is stuck.","files":[],"at":"2026-05-04T09:00:00Z"}]}`},
	{"PATCH /v1/tickets/{id}", "tickets", gPeople, "Change a ticket", "Send only what changes.", nil, `{"status":"resolved","priority":"normal","category":"Repairs","assignee_email":"ayesha@example.com"}`, `{"ticket":{"id":501,"number":"#118","subject":"Drawer does not close","status":"open","priority":"high","category":"Repairs","assignee_email":"ayesha@example.com","contact_id":97,"email":"rabia@example.com","due_at":"2026-05-04T11:00:00Z","late":false},"messages":[{"id":1,"written_by":"customer","name":"Rabia Sheikh","text":"The left drawer is stuck.","files":[],"at":"2026-05-04T09:00:00Z"}]}`},
	{"POST /v1/tickets/{id}/messages", "tickets", gPeople, "Write in a ticket", "written_by is team (the customer gets an email), customer (your system passes on what the customer wrote) or note (only your team sees it).", nil, `{"text":"We send somebody tomorrow.","written_by":"team","name":"Ayesha Khan","status":"waiting"}`, `{"ticket":{"id":501,"number":"#118","subject":"Drawer does not close","status":"open","priority":"high","category":"Repairs","assignee_email":"ayesha@example.com","contact_id":97,"email":"rabia@example.com","due_at":"2026-05-04T11:00:00Z","late":false},"messages":[{"id":1,"written_by":"customer","name":"Rabia Sheikh","text":"The left drawer is stuck.","files":[],"at":"2026-05-04T09:00:00Z"}]}`},
	{"GET /v1/quotes", "quotes", gPeople, "List quotes", page, [][2]string{{"status", "draft, sent, accepted, declined, expired or withdrawn"}, {"contact_id", "Quotes of one contact"}, {"deal_id", "Quotes of one deal"}, {"after", "“next” of the last answer"}, {"limit", "At most 200"}}, "", `{"quotes":[{"id":14,"number":"Q-1014","title":"Lamps for the office","status":"sent","contact_id":97,"deal_id":40,"currency":"PKR","total":118000,"value":118000,"monthly":0,"yearly":0,"paid":0,"valid_until":"2026-06-30","sent_at":"2026-06-01T09:00:00Z","opened_at":null,"answered_at":null,"signer":"","reason":"","url":"https://crm.example.com/quote/5f0c…","items":[{"id":"a1","name":"Desk lamp","qty":10,"price":11800}]}],"next":14}`},
	{"GET /v1/quotes/{id}", "quotes", gPeople, "Read one quote", "With its lines. “on” says if the customer chose an optional line.", nil, "", `{"quote":{"id":14,"number":"Q-1014","title":"Lamps for the office","status":"sent","contact_id":97,"deal_id":40,"currency":"PKR","total":118000,"value":118000,"monthly":0,"yearly":0,"paid":0,"valid_until":"2026-06-30","sent_at":"2026-06-01T09:00:00Z","opened_at":null,"answered_at":null,"signer":"","reason":"","url":"https://crm.example.com/quote/5f0c…","items":[{"id":"a1","name":"Desk lamp","qty":10,"price":11800}]}}`},
	{"POST /v1/quotes", "quotes", gPeople, "Make a quote", "“contact” is an ID, a phone number that starts with +, or an email address. With “template” you start from a quote template of the panel, and your lines are added. A line takes product_id or name, qty, price, off (%), tax (%), every (month or year), option and change (the customer may change the quantity). What you leave out comes from the quote settings. Send “send” as email, sms, chat or link to give it to the customer at once.", nil, `{"title":"Lamps for the office","contact":"rabia@example.com","items":[{"name":"Desk lamp","qty":10,"price":11800},{"name":"Assembly","qty":1,"price":4000,"option":true}],"send":"email"}`, `{"quote":{"id":14,"number":"Q-1014","title":"Lamps for the office","status":"sent","contact_id":97,"deal_id":40,"currency":"PKR","total":118000,"value":118000,"monthly":0,"yearly":0,"paid":0,"valid_until":"2026-06-30","sent_at":"2026-06-01T09:00:00Z","opened_at":null,"answered_at":null,"signer":"","reason":"","url":"https://crm.example.com/quote/5f0c…","items":[{"id":"a1","name":"Desk lamp","qty":10,"price":11800}]}}`},
	{"POST /v1/quotes/{id}/send", "quotes", gPeople, "Send a quote", "“way” is email, sms, chat or link. With link nothing is sent, and you pass the address on yourself. A quote with a discount above the limit of the company needs an approval in the panel first.", nil, `{"way":"email","text":""}`, `{"quote":{"id":14,"number":"Q-1014","title":"Lamps for the office","status":"sent","contact_id":97,"deal_id":40,"currency":"PKR","total":118000,"value":118000,"monthly":0,"yearly":0,"paid":0,"valid_until":"2026-06-30","sent_at":"2026-06-01T09:00:00Z","opened_at":null,"answered_at":null,"signer":"","reason":"","url":"https://crm.example.com/quote/5f0c…","items":[{"id":"a1","name":"Desk lamp","qty":10,"price":11800}]}}`},
	{"PUT /v1/knowledge/{ref}", "knowledge", gKnow, "Write an article", "Keeps the knowledge base in step with your own system. “ref” is your own ID: the same ID is replaced, not added twice.", nil, `{"title":"Delivery times","text":"Lahore: 1 day. Other cities: 2 to 4 days.","folder":"Delivery","url":"https://shop.example.com/delivery"}`, `{"id":18,"ref":"delivery","created":true}`},
	{"GET /v1/knowledge", "knowledge", gKnow, "List the knowledge base", page, [][2]string{{"folder", "One folder"}, {"after", "“next” of the last answer"}, {"limit", "At most 200"}}, "", `{"articles":[{"id":18,"ref":"delivery","kind":"article","title":"Delivery times","folder":"Delivery","enabled":true,"status":"ready"}],"next":null}`},
	{"DELETE /v1/knowledge/{ref}", "knowledge", gKnow, "Delete an article", "Works for articles that were written through the API.", nil, "", `{"ok":true}`},
	{"POST /v1/knowledge/search", "knowledge", gKnow, "Search the knowledge base", "Finds the best passages, without AI and without costs. Good for a search box on your help page.", nil, `{"q":"How long does delivery take?","limit":5}`, `{"results":[{"source_id":18,"title":"Delivery times","url":"https://shop.example.com/delivery","text":"Lahore: 1 day.","score":0.8}]}`},
	{"POST /v1/ai/answer", "knowledge", gKnow, "Ask your AI agent", "Gives the answer of your AI agent, with the articles it used. Use it for a chat on your website. “me” is true for what the visitor wrote. When “handed” has a text, a person should take over. Each answer counts towards your AI limit.", nil, `{"messages":[{"me":true,"text":"How long does delivery to Lahore take?"}]}`, `{"text":"One day.","sources":[{"title":"Delivery times"}],"steps":[],"handed":"","summary":""}`},

	{"GET /v1/data", "data", gData, "See which lists there are", "With their columns.", nil, "", `{"data":[{"key":"ads","label":"Ad results by day","columns":[{"name":"day"},{"name":"spend"}]}]}`},
	{"GET /v1/data/{set}", "data", gData, "Read a list", "For example messages, leads, ads, posts, comments, broadcasts, conversations or chat_orders. The oldest row comes first. " + page, [][2]string{{"from", "From this day, for example 2026-05-01"}, {"to", "Up to and without this day"}, {"after", "“next” of the last answer"}, {"limit", "At most 1000"}}, "", `{"rows":[{"id":501,"day":"2026-05-03","campaign":"Spring lamps","currency":"PKR","spend":4200.00,"clicks":310,"leads":18}],"next":null}`},
	{"GET /v1/reports", "data", gData, "List own reports", "Reports that were built in the panel and are shared with everyone.", nil, "", `{"reports":[{"id":12,"name":"Calls each day","about":"","data":"calls","show":"columns","updated_at":"2026-05-04T09:12:00Z"}]}`},
	{"GET /v1/reports/{id}", "data", gData, "Read a report", "Counted when you ask. “sums” says what s0, s1 and so on stand for. Times are in seconds.", [][2]string{{"period", "Another time than the saved one: today, yesterday, 7d, 30d, 90d, 365d, week, last_week, month, last_month, quarter, last_quarter, year, last_year, all or custom"}, {"from", "With custom: the first day"}, {"to", "With custom: the last day"}}, "", `{"id":12,"name":"Calls each day","report":{"show":"columns","by":{"name":"started_at","label":"Start","kind":"ts"},"step":"day","sums":[{"name":"s0","label":"Calls","kind":"num"}],"rows":[{"k":"2026-05-03","s0":41},{"k":"2026-05-04","s0":38}],"total":{"s0":79},"count":79}}`},

	{"GET /v1/events", "events", gEvents, "See which events there are", "With an example of each.", nil, "", `{"events":[{"name":"message.received","about":"A customer wrote.","sample":{"message_id":8840,"text":"Where is my parcel?"}}]}`},
	{"POST /v1/hooks", "events", gEvents, "Subscribe to events", "We send a signed POST to your address when something happens. Keep the secret to check the signature. If your address answers 410, the subscription ends. Zapier, Make and n8n use this.", nil, `{"url":"https://hooks.example.com/abc","events":["message.received","lead.received"]}`, `{"id":9,"url":"https://hooks.example.com/abc","events":["lead.received","message.received"],"secret":"whsec_…"}`},
	{"GET /v1/hooks", "events", gEvents, "List your subscriptions", "Those that were made with this key.", nil, "", `{"hooks":[{"id":9,"url":"https://hooks.example.com/abc","events":["lead.received"],"enabled":true}]}`},
	{"DELETE /v1/hooks/{id}", "events", gEvents, "End a subscription", "", nil, "", `{"ok":true}`},

	{"POST /v1/orders", "orders", gPhone, "Confirm an order by phone", "We call the customer and tell your callback_url what they decided: confirmed, cancelled, change_requested, agent or no_answer. Sending the same ID again changes nothing.", nil, `{"id":"1001","customer_name":"Rabia Sheikh","phone":"923005551000","amount":2499,"currency":"PKR","items":[{"name":"Desk lamp","qty":1}],"callback_url":"https://shop.example.com/orders/hook"}`, `{"order":{"id":55,"external_id":"1001","status":"pending","attempts":0},"created":true}`},
	{"GET /v1/orders/{id}", "orders", gPhone, "Look at an order", "With the ID of your shop.", nil, "", `{"order":{"id":55,"external_id":"1001","status":"confirmed","attempts":1}}`},
	{"POST /v1/orders/{id}/delivery", "orders", gPhone, "Say what became of the parcel", "state is sent, failed, delivered or returned. Parcels that come back count for the risk of the next order. With failed, we can call the customer and ask when to try again.", nil, `{"state":"returned","note":"Refused at the door"}`, `{"changed":true}`},
	{"GET /v1/buyers/{phone}", "orders", gPhone, "Look at a buyer", "Ask this in your checkout to decide if you offer cash on delivery.", nil, "", `{"buyer":{"phone":"923005551000","orders":4,"confirmed":3,"cancelled":1,"delivered":2,"returned":1,"blocked":false}}`},
	{"POST /v1/codes", "orders", gPhone, "Send a one-time code", "We read the code out in a call, or send it on WhatsApp. way is call or whatsapp, and empty means what you chose under Order settings. With order_id, the right code proves the phone number of that order.", nil, `{"phone":"923005551000","order_id":"1001","way":"call"}`, `{"id":"Xy3…","way":"call","digits":4,"expires_in":600}`},
	{"POST /v1/codes/{id}/check", "orders", gPhone, "Check what the buyer typed", "Each try counts. After the last one the code is over.", nil, `{"code":"4821"}`, `{"ok":true}`},
	{"POST /v1/orders/{id}/cancel", "orders", gPhone, "Stop calling for an order", "", nil, "", `{"ok":true}`},
	{"POST /v1/calls", "calls", gPhone, "Call with one click", "Rings the agent first, then the customer.", nil, `{"agent_email":"agent@example.com","number":"923005551000"}`, `{"ok":true}`},
	{"GET /v1/calls/{id}", "calls", gPhone, "Look at a call", "", nil, "", `{"call":{"id":901,"direction":"outbound","result":"answered","talk_seconds":84}}`},
	{"POST /v1/calls/{id}/recording", "calls", gPhone, "Pause the recording of a call", "While the customer gives card details. “action” is pause or resume. The recording goes on by itself after the time under Call centre, Recording rules; send pause again to make it longer.", nil, `{"action":"pause"}`, `{"ok":true}`},
	{"GET /v1/calls/{id}/text", "calls", gPhone, "Read a call", "What was said, who said it and when, with the summary and the score. It is there when the event call.written arrives.", nil, "", `{"text":{"call_id":901,"summary":"The lamp came broken. Ayesha sends a new one tomorrow.","topic":"broken item","mood":"neutral","result":"open","score":86},"lines":[{"at":"2026-05-04T10:00:03Z","who":"customer","text":"Hello, my lamp is broken."}]}`},
	{"POST /v1/sms", "outreach", gMsg, "Send an SMS", "Goes out over your SMS service. The answer comes at once, and the events sms.delivered and sms.failed tell the rest.", nil, `{"to":"923005551000","text":"Your table is ready."}`, `{"id":70,"parts":1}`},
	{"GET /v1/sms/{id}", "outreach", gMsg, "Look at an SMS", "The status is pending, sent, delivered or failed.", nil, "", `{"text":{"id":70,"direction":"out","phone":"923005551000","text":"Your table is ready.","status":"delivered","error":""}}`},
	{"POST /v1/notifications", "outreach", gMsg, "Send a notification", "Appears on the phone or computer of a contact who allowed notifications on your website. Title is needed, the rest is not. After the given hours it is not shown any more.", nil, `{"contact_id":97,"title":"Your sofa is ready","text":"Pick it up until 8 pm.","url":"https://shop.example.com/orders","hours":24}`, `{"id":310}`},
	{"GET /v1/notifications/{id}", "outreach", gMsg, "Look at a notification", "The status is pending, sent, shown or failed.", nil, "", `{"notification":{"id":310,"contact_id":97,"title":"Your sofa is ready","status":"shown","clicked_at":null}}`},
	{"GET /v1/campaigns", "outreach", gMsg, "List campaigns", "By email, SMS and robo call, with their numbers. Those of the kind demand take people from you.", nil, "", `{"campaigns":[{"id":6,"name":"Payment reminder","channel":"call","kind":"demand","status":"running","stats":{"total":12,"yes":7}}]}`},
	{"POST /v1/campaigns/{id}/people", "outreach", gMsg, "Send a campaign to one person", "For a campaign on demand: a robo call, an email or a text that you wrote in the panel. values fills in its {{placeholders}}. Send contact_id or to.", nil, `{"to":"923005551000","name":"Rabia Sheikh","values":{"amount":"2,499 PKR","date":"Friday"}}`, `{"id":310}`},
	{"GET /v1/campaign-people/{id}", "outreach", gMsg, "See what one person did", "For a robo call, choice is yes, no, agent, sms, stop or machine.", nil, "", `{"person":{"id":310,"campaign_id":6,"address":"923005551000","status":"answered","choice":"yes","key":"1"}}`},
	{"POST /v1/dialer/token", "dialer", gPhone, "Sign an agent in to the embedded dialer", "Ask for it on your server, never in the browser.", nil, `{"agent_email":"agent@example.com"}`, `{"token":"…","expires_in":3600}`},
}

type eventDoc struct {
	About, module string
	Sample        M
}

const phoneMods = "calls|dialer|robocall"

func orderSample(status string) M {
	return M{"id": "1001", "order_id": 55, "number": "1001", "customer_name": "Rabia Sheikh", "phone": "923005551000", "amount": 2499, "currency": "PKR", "status": status, "by": "customer", "contact_id": 97}
}

var eventInfo = map[string]eventDoc{
	"message.received":         {"A customer wrote, or commented on a post.", chatMod, M{"message_id": 8840, "conversation_id": 312, "contact_id": 97, "channel": "whatsapp", "kind": "dm", "type": "text", "from": "923005551000", "phone": "923005551000", "name": "Rabia Sheikh", "text": "Where is my parcel?"}},
	"message.heard":            {"The words of a voice message were written down.", chatMod, M{"message_id": 8842, "conversation_id": 312, "text": "Salam, where is my parcel?"}},
	"whatsapp.call_permission": {"A customer answered if you may call them on WhatsApp.", "meta+calls", M{"phone": "923005551000", "status": "temporary", "until": "2026-08-01T12:00:00Z"}},
	"message.sent":             {"You wrote to a customer: a person, the AI, a broadcast or another system.", chatMod, M{"message_id": 8841, "conversation_id": 312, "contact_id": 97, "channel": "whatsapp", "kind": "dm", "type": "text", "to": "923005551000", "text": "It arrives tomorrow.", "by_person": true}},
	"message.status":           {"A message was delivered or read, or it failed.", chatMod, M{"message_id": 8841, "conversation_id": 312, "status": "read", "error": ""}},
	"conversation.handed_over": {"The AI gave a conversation to a person.", chatMod, M{"conversation_id": 312, "contact_id": 97, "channel": "whatsapp", "from": "923005551000", "name": "Rabia Sheikh", "reason": "The customer asked for a person", "summary": "Wants to change the address of order 1001."}},
	"conversation.closed":      {"Someone closed a conversation.", chatMod, M{"conversation_id": 312, "user_id": 3}},
	"conversation.rated":       {"A customer rated the service.", chatMod, M{"conversation_id": 312, "contact_id": 97, "channel": "whatsapp", "rating": 5}},
	"form.answered":            {"A customer filled in a WhatsApp form.", "meta", M{"form": "Book a visit", "form_id": 2, "conversation_id": 312, "contact_id": 97, "answers": M{"day": "Friday", "people": "2"}}},
	"site.visit":               {"A known customer came to the website.", "outreach", M{"contact_id": 97, "site": "Shop", "path": "/sofas", "way": "email", "source": "switchyard", "campaign": "Autumn collection"}},
	"site.page":                {"A known customer opened a page.", "outreach", M{"contact_id": 97, "site": "Shop", "path": "/prices", "page": "Prices"}},
	"site.product":             {"A known customer looked at a product.", "outreach", M{"contact_id": 97, "site": "Shop", "path": "/p/oslo", "product": "Oslo sofa", "product_id": "NW-101", "item_id": 12, "price": 89000, "currency": "PKR", "url": "https://shop.example.com/p/oslo", "image": ""}},
	"site.cart_left":           {"A known customer put something in the cart and did not order.", "outreach", M{"contact_id": 97, "cart_id": 31, "site": "Shop", "total": 91500, "currency": "PKR", "pieces": 2, "url": "https://shop.example.com/cart", "products": "Oslo sofa, Lamp", "product": "Oslo sofa", "image": "", "checkout": true}},
	"site.product_left":        {"A known customer looked at a product and left without putting anything in the cart.", "outreach", M{"contact_id": 97, "site": "Shop", "product": "Oslo sofa", "products": "Lamp, Oslo sofa", "item_id": 12, "price": 89000, "currency": "PKR", "url": "https://shop.example.com/p/oslo", "image": "", "available": true}},
	"product.wanted":           {"Somebody wants to know when a product is back, or cheaper.", "outreach", M{"contact_id": 97, "product": "Oslo sofa", "item_id": 12, "url": "https://shop.example.com/p/oslo", "want": "stock"}},
	"product.back":             {"A product is back, for each person who asked or who saw that it was sold out.", "outreach", M{"contact_id": 97, "asked": "yes", "product": "Oslo sofa", "item_id": 12, "price": 89000, "currency": "PKR", "url": "https://shop.example.com/p/oslo", "image": ""}},
	"product.cheaper":          {"A product costs less, for each person who asked or who looked at it in the last 30 days and bought nothing.", "outreach", M{"contact_id": 97, "asked": "no", "product": "Oslo sofa", "item_id": 12, "price": 79000, "old_price": 89000, "percent": 11, "currency": "PKR", "url": "https://shop.example.com/p/oslo", "image": ""}},
	"coupon.given":             {"Somebody got a code.", "outreach", M{"contact_id": 97, "coupon_id": 3, "coupon": "Welcome", "code": "HI7KQ2MXPA", "gives": "10% off", "until": "2026-01-31T18:59:00Z", "by": "pop-up"}},
	"contact.level":            {"Somebody became hot, warm or cold by the rules for points.", pointMod, M{"contact_id": 97, "level": "hot", "before": "warm", "points": 74}},
	"customer.group":           {"A customer moved to another group: best, loyal, new, one_time, at_risk, sleeping or lost.", pointMod, M{"contact_id": 97, "group": "at_risk", "before": "loyal", "orders": 4, "spent": 218000, "currency": "PKR", "days": 61}},
	"reward.joined":            {"A customer takes part in your rewards now.", mktMod, M{"contact_id": 97, "name": "Sara Malik", "points": 0, "balance": 0, "level": "Silver", "link": "https://crm.example.com/rewards/5f0c…"}},
	"reward.earned":            {"Points of a customer count now: for an order that arrived and stayed, or for something else. for is order, or what they did.", mktMod, M{"contact_id": 97, "name": "Sara Malik", "points": 915, "balance": 1240, "level": "Gold", "for": "order", "link": "https://crm.example.com/rewards/5f0c…"}},
	"reward.level":             {"A customer reached a higher level.", mktMod, M{"contact_id": 97, "name": "Sara Malik", "points": 100, "balance": 1340, "level": "Gold", "link": "https://crm.example.com/rewards/5f0c…"}},
	"reward.taken":             {"A customer took a gift. by_hand means that somebody of your team hands it over.", mktMod, M{"contact_id": 97, "gift_id": 2, "gift": "500 off", "points": 500, "balance": 740, "code": "THX7KQ2MXPA", "by_hand": false}},
	"reward.expiring":          {"Points of a customer end soon, because they did not order for a long time.", mktMod, M{"contact_id": 97, "name": "Sara Malik", "points": 740, "balance": 740, "level": "Gold", "until": "2026-02-28T00:00:00Z", "link": "https://crm.example.com/rewards/5f0c…"}},
	"reward.changed":           {"Somebody of your team, an automation or the API changed points. user_id is 0 when it was not a person.", mktMod, M{"contact_id": 97, "points": 200, "balance": 940, "why": "The parcel was late", "user_id": 4}},
	"friend.joined":            {"Somebody came with the link of a customer and got their code.", mktMod, M{"contact_id": 131, "name": "Omar Sheikh", "email": "omar@example.com", "brought_by": 97, "friend_id": 12}},
	"friend.ordered":           {"The first order of a friend arrived and stayed, so the customer who brought them gets the points.", mktMod, M{"contact_id": 97, "name": "Sara Malik", "friend": "Omar Sheikh", "points": 500, "balance": 1440, "level": "Gold", "link": "https://crm.example.com/rewards/5f0c…"}},
	"survey.answered":          {"A customer answered a survey. mood is good, mid or bad.", mktMod, M{"answer_id": 81, "survey_id": 2, "survey": "After the order", "kind": "recommend", "contact_id": 97, "name": "Sara Malik", "score": 4, "mood": "bad", "text": "The sofa came two days late."}},
	"article.published":        {"An article of the blog went online for the first time.", mktMod, M{"article_id": 31, "title": "How high should a lamp hang over a table?", "url": "https://www.example.com/blog/lamp-over-a-table"}},
	"event.registered":         {"Somebody has a place at an event: registered, paid, or moved up from the waiting list.", mktMod, M{"event_id": 7, "event": "Workshop: light at home", "person_id": 412, "contact_id": 97, "name": "Sara Malik", "email": "sara@example.com", "phone": "923005551000", "guests": 1, "state": "coming", "starts_at": "2026-05-16T11:00:00Z", "when": "Saturday, 16 May 2026, 16:00 to 18:00 (PKT)", "place": "Showroom Gulberg, 12 Main Boulevard", "link": "https://crm.example.com/pass/9b1d…", "source": "page"}},
	"event.waiting":            {"Somebody is on the waiting list of an event.", mktMod, M{"event_id": 7, "event": "Workshop: light at home", "person_id": 412, "contact_id": 97, "name": "Sara Malik", "email": "sara@example.com", "phone": "923005551000", "guests": 1, "state": "waiting", "starts_at": "2026-05-16T11:00:00Z", "when": "Saturday, 16 May 2026, 16:00 to 18:00 (PKT)", "place": "Showroom Gulberg, 12 Main Boulevard", "link": "https://crm.example.com/pass/9b1d…", "source": "page"}},
	"event.cancelled":          {"A registration ended. by is guest, team, time (not paid) or event (the whole event was cancelled).", mktMod, M{"event_id": 7, "event": "Workshop: light at home", "person_id": 412, "contact_id": 97, "name": "Sara Malik", "email": "sara@example.com", "phone": "923005551000", "guests": 1, "state": "cancelled", "starts_at": "2026-05-16T11:00:00Z", "when": "Saturday, 16 May 2026, 16:00 to 18:00 (PKT)", "place": "Showroom Gulberg, 12 Main Boulevard", "link": "https://crm.example.com/pass/9b1d…", "by": "guest", "was": "coming"}},
	"event.came":               {"Somebody was checked in at an event, or opened the online room.", mktMod, M{"event_id": 7, "event": "Workshop: light at home", "person_id": 412, "contact_id": 97, "name": "Sara Malik", "email": "sara@example.com", "phone": "923005551000", "guests": 1, "state": "coming", "starts_at": "2026-05-16T11:00:00Z", "when": "Saturday, 16 May 2026, 16:00 to 18:00 (PKT)", "place": "Showroom Gulberg, 12 Main Boulevard", "link": "https://crm.example.com/pass/9b1d…"}},
	"event.missed":             {"Somebody registered and did not come, one hour after the end. Only for events where somebody was checked in.", mktMod, M{"event_id": 7, "event": "Workshop: light at home", "person_id": 412, "contact_id": 97, "name": "Sara Malik", "email": "sara@example.com", "phone": "923005551000", "guests": 1, "state": "coming", "starts_at": "2026-05-16T11:00:00Z", "when": "Saturday, 16 May 2026, 16:00 to 18:00 (PKT)", "place": "Showroom Gulberg, 12 Main Boulevard", "link": "https://crm.example.com/pass/9b1d…"}},
	"review.received":          {"A customer wrote a review, or one came from Facebook.", mktMod, M{"review_id": 12, "contact_id": 97, "product": "Oslo sofa", "stars": 5, "text": "Very comfortable.", "source": "ours"}},
	"mention.received":         {"Somebody named you on Instagram or Facebook.", "meta", M{"mention_id": 5, "channel": "instagram", "kind": "tag", "name": "homeideas", "text": "New corner with @northwind", "url": "https://www.instagram.com/p/x/"}},
	"plan.budget":              {"A marketing plan used 80% or all of its budget.", mktMod, M{"plan_id": 4, "plan": "Autumn sofas", "percent": 82, "spent": 123000, "budget": 150000, "currency": "PKR"}},
	"marketing.check":          {"A campaign, a broadcast or a post waits for an approval, was approved or sent back.", mktMod, M{"kind": "campaign", "id": 12, "name": "Winter clearance", "people": 840, "state": "waiting", "by": "Ayesha Khan"}},
	"coupon.used":              {"An order used a code.", "outreach", M{"contact_id": 97, "coupon_id": 3, "coupon": "Welcome", "code": "HI7KQ2MXPA", "number": "1084", "amount": 91500, "currency": "PKR"}},
	"site.order":               {"A known customer ordered on the website.", "outreach", M{"contact_id": 97, "site": "Shop", "path": "/thanks", "number": "1084", "amount": 91500, "currency": "PKR"}},
	"site.event":               {"Your website reported something of its own about a known customer.", "outreach", M{"contact_id": 97, "site": "Shop", "path": "/plan", "name": "Room planner used", "data": M{"room": "kitchen"}}},
	"site.notifications_on":    {"Somebody allowed notifications on your website. The contact is empty while nobody knows the visitor.", "outreach", M{"contact_id": 97, "site": "Shop", "page": "/sofas", "browser": "Chrome", "device": "phone"}},
	"link.clicked":             {"Someone opened the link in a message.", "meta|outreach", M{"contact_id": 97, "phone": "923005551000", "url": "https://shop.example.com/sale"}},
	"chat.order":               {"A customer ordered in a chat, or sent a cart from the catalogue in WhatsApp.", talkMod, M{"order_id": 14, "conversation_id": 312, "contact_id": 97, "name": "Rabia Sheikh", "phone": "923005551000", "items": []M{{"id": "LAMP-1", "name": "Desk lamp", "quantity": 1, "price": 2499}}, "amount": 2499, "currency": "PKR", "note": ""}},
	"chat.order_changed":       {"The state of an order, a booking or a request from a chat changed: accepted, sent, done or cancelled.", talkMod, M{"order_id": 14, "number": "1084", "kind": "order", "status": "sent", "by": "shop", "contact_id": 97, "conversation_id": 312, "tracking": "TCS778"}},
	"chat.order_failed":        {"The shop did not take an order from a chat. Somebody must look at it.", talkMod, M{"order_id": 14, "number": "C14", "name": "Rabia Sheikh", "phone": "923005551000", "amount": 18500, "currency": "PKR", "problem": "The shop answered 400: This product cannot be bought.", "conversation_id": 312, "contact_id": 97}},
	"payment.paid":             {"The money of a payment arrived.", payMod, M{"payment_id": 31, "status": "paid", "amount": 18500, "currency": "PKR", "about": "Order C14", "order_id": 14, "conversation_id": 312, "contact_id": 97, "name": "Rabia Sheikh", "phone": "923005551000", "reference": "cs_a1b2"}},
	"payment.check":            {"A customer sent a receipt for a transfer. Your team has to look if the money is there.", payMod, M{"payment_id": 31, "status": "check", "amount": 18500, "currency": "PKR", "about": "Order C14", "order_id": 14, "conversation_id": 312, "contact_id": 97, "name": "Rabia Sheikh", "phone": "923005551000", "reference": "TRX-7781"}},
	"payment.expired":          {"A payment was not made in time.", payMod, M{"payment_id": 31, "status": "expired", "amount": 18500, "currency": "PKR", "about": "Order C14", "order_id": 14, "conversation_id": 312, "contact_id": 97, "name": "Rabia Sheikh", "phone": "923005551000", "reference": ""}},
	"parcel.moved":             {"A parcel is in a new state: booked, on_way, out, failed, delivered or returned.", parcelMod, M{"parcel_id": 12, "number": "FC-20418", "courier": "Fast Courier", "state": "out", "before": "on_way", "words": "Out for delivery", "place": "Lahore", "expected": "", "url": "https://fast.example.com/t?n=FC-20418", "order_id": 14, "order_number": "C14", "conversation_id": 312, "contact_id": 97, "name": "Rabia Sheikh", "phone": "923005551000"}},
	"chat.request":             {"A customer booked, left their details or asked for something in a chat.", talkMod, M{"order_id": 15, "number": "C15", "service": "Showroom visit", "kind": "booking", "conversation_id": 312, "contact_id": 97, "name": "Rabia Sheikh", "phone": "923005551000", "answers": M{"day": "2026-05-31", "time": "14:30"}}},
	"contact.created":          {"There is a new contact.", "", M{"id": 97, "contact_id": 97, "name": "Rabia Sheikh", "phone": "923005551000", "source": "whatsapp"}},
	"email.returned":           {"An email came back because the address does not exist. It is blocked from now on.", "", M{"contact_id": 97, "email": "ali@example.com", "why": "550 5.1.1 No such user"}},
	"email.spam":               {"Someone marked an email as spam. They get no more offers by email.", "", M{"contact_id": 97, "email": "ali@example.com", "why": "Marked as spam"}},
	"data_request.created":     {"Somebody asked for a copy of their data, a correction or a deletion.", "", M{"request_id": 12, "kind": "delete", "source": "page"}},
	"person.erased":            {"Everything about a person was deleted. Delete them in your other programs too.", "", M{"request_id": 12, "proof": 7, "contact_ids": []int{97}, "others": []M{{"name": "HubSpot", "kind": "hubspot", "object": "contacts", "id": "551"}}}},
	"contact.confirmed":        {"Someone confirmed the email address that was written into a form.", "", M{"contact_id": 97, "email": "rabia@example.com", "form": "Newsletter"}},
	"contact.opted_out":        {"Someone wants no more offers.", "", M{"contact_id": 97, "phone": "923005551000", "by": "customer", "channel": "email"}},
	"contact.opted_in":         {"Someone wants offers again.", "", M{"contact_id": 97, "phone": "923005551000", "by": "customer", "channel": "email"}},
	"lead.received":            {"Someone filled in a lead form in an ad, or a form on your website. A form in a pop-up also tells popup, popup_id and page.", "", M{"contact_id": 97, "name": "Rabia Sheikh", "phone": "923005551000", "email": "rabia@example.com", "campaign": "Spring lamps", "form_id": "555", "answers": M{"budget": "Up to 5,000"}}},
	"ads.rule":                 {"An ad rule did something, for example stopped a campaign.", "meta", M{"rule": "Stop expensive ads", "campaign": "Spring lamps", "campaign_id": 8, "text": "Paused, a lead cost 910 PKR.", "ok": true}},
	"post.published":           {"A post is online.", "meta", M{"post_id": 77, "account_id": 5, "channel": "facebook", "kind": "post", "external_id": "3000001_91", "text": "New in our shop."}},
	"post.failed":              {"Meta did not take a post.", "meta", M{"post_id": 77, "account_id": 6, "channel": "instagram", "problem": "The picture is too narrow."}},
	"whatsapp.number_changed":  {"Meta changed the quality or the limit of your number.", "meta", M{"account_id": 4, "text": "The quality of your number is now medium."}},
	"lead.assigned":            {"A new lead got its person.", "crm", M{"contact_id": 97, "name": "Rabia Sheikh", "phone": "923005551000", "user_id": 5, "user": "Ayesha Khan", "rule": "Website leads", "why": "rule", "due_at": "2026-05-31T09:15:00Z"}},
	"lead.late":                {"Nobody got in touch with a lead in time.", "crm", M{"contact_id": 97, "name": "Rabia Sheikh", "phone": "923005551000", "user": "Ayesha Khan", "rule": "Website leads"}},
	"ticket.created":           {"There is a new ticket.", "crm", M{"id": 501, "ticket_id": 501, "number": "#118", "subject": "Drawer does not close", "status": "open", "priority": "high", "source": "email", "contact_id": 97, "name": "Rabia Sheikh", "email": "rabia@example.com", "user_id": 12, "user": "Ayesha Khan"}},
	"ticket.replied":           {"A customer wrote in a ticket.", "crm", M{"id": 501, "ticket_id": 501, "number": "#118", "subject": "Drawer does not close", "status": "open", "priority": "high", "source": "email", "contact_id": 97, "name": "Rabia Sheikh", "email": "rabia@example.com", "user_id": 12, "user": "Ayesha Khan", "text": "It is still stuck.", "from": "Rabia Sheikh"}},
	"ticket.answered":          {"Somebody of your team answered a customer.", "crm", M{"id": 501, "ticket_id": 501, "number": "#118", "subject": "Drawer does not close", "status": "open", "priority": "high", "source": "email", "contact_id": 97, "name": "Rabia Sheikh", "email": "rabia@example.com", "user_id": 12, "user": "Ayesha Khan", "text": "We send somebody tomorrow.", "by": "Ayesha Khan"}},
	"ticket.late":              {"An answer time was missed. “what” is first, next or solve.", "crm", M{"id": 501, "ticket_id": 501, "number": "#118", "subject": "Drawer does not close", "status": "open", "priority": "high", "source": "email", "contact_id": 97, "name": "Rabia Sheikh", "email": "rabia@example.com", "user_id": 12, "user": "Ayesha Khan", "what": "first", "due_at": "2026-05-04T11:00:00Z"}},
	"ticket.resolved":          {"A ticket is solved.", "crm", M{"id": 501, "ticket_id": 501, "number": "#118", "subject": "Drawer does not close", "status": "open", "priority": "high", "source": "email", "contact_id": 97, "name": "Rabia Sheikh", "email": "rabia@example.com", "user_id": 12, "user": "Ayesha Khan"}},
	"ticket.rated":             {"A customer rated your help, from 1 to 5.", "crm", M{"id": 501, "ticket_id": 501, "number": "#118", "subject": "Drawer does not close", "status": "open", "priority": "high", "source": "email", "contact_id": 97, "name": "Rabia Sheikh", "email": "rabia@example.com", "user_id": 12, "user": "Ayesha Khan", "rating": 5, "text": "Very quick."}},
	"meeting.booked":           {"There is a new meeting.", "crm", M{"id": 51, "title": "Showroom visit, Rabia Sheikh", "kind": "phone", "starts_at": "2026-05-31T09:00:00Z", "ends_at": "2026-05-31T09:30:00Z", "when": "Sunday, 31 May 2026, 14:00 (PKT)", "place": "By phone. We call you on 923005551000", "user_id": 5, "user": "Ayesha Khan", "contact_id": 97, "name": "Rabia Sheikh", "phone": "923005551000", "email": "rabia@example.com", "status": "planned", "page_id": 2, "link": "https://crm.example.com/booked/6f1c", "by_guest": true}},
	"meeting.moved":            {"A meeting has a new time, place or person.", "crm", M{"id": 51, "title": "Showroom visit, Rabia Sheikh", "kind": "phone", "starts_at": "2026-05-31T09:00:00Z", "ends_at": "2026-05-31T09:30:00Z", "when": "Sunday, 31 May 2026, 14:00 (PKT)", "place": "By phone. We call you on 923005551000", "user_id": 5, "user": "Ayesha Khan", "contact_id": 97, "name": "Rabia Sheikh", "phone": "923005551000", "email": "rabia@example.com", "status": "planned", "page_id": 2, "link": "https://crm.example.com/booked/6f1c", "by_guest": true}},
	"meeting.cancelled":        {"A meeting was cancelled.", "crm", M{"id": 51, "title": "Showroom visit, Rabia Sheikh", "kind": "phone", "starts_at": "2026-05-31T09:00:00Z", "ends_at": "2026-05-31T09:30:00Z", "when": "Sunday, 31 May 2026, 14:00 (PKT)", "place": "By phone. We call you on 923005551000", "user_id": 5, "user": "Ayesha Khan", "contact_id": 97, "name": "Rabia Sheikh", "phone": "923005551000", "email": "rabia@example.com", "status": "cancelled", "page_id": 2, "link": "https://crm.example.com/booked/6f1c", "by_guest": false}},
	"meeting.soon":             {"A reminder of a meeting is due. minutes says which one.", "crm", M{"id": 51, "title": "Showroom visit, Rabia Sheikh", "kind": "phone", "starts_at": "2026-05-31T09:00:00Z", "ends_at": "2026-05-31T09:30:00Z", "when": "Sunday, 31 May 2026, 14:00 (PKT)", "place": "By phone. We call you on 923005551000", "user_id": 5, "user": "Ayesha Khan", "contact_id": 97, "name": "Rabia Sheikh", "phone": "923005551000", "email": "rabia@example.com", "status": "planned", "page_id": 2, "link": "https://crm.example.com/booked/6f1c", "minutes": 60}},
	"leave.asked":              {"Somebody asks for leave.", Core, M{"id": 12, "user_id": 3, "user": "Hamza Tariq", "kind": "Holiday", "starts_at": "2026-06-07T19:00:00Z", "ends_at": "2026-06-12T19:00:00Z"}},
	"leave.approved":           {"Leave was approved, or entered by a planner.", Core, M{"id": 12, "user_id": 3, "user": "Hamza Tariq", "kind": "Holiday", "starts_at": "2026-06-07T19:00:00Z", "ends_at": "2026-06-12T19:00:00Z"}},
	"leave.denied":             {"Leave was refused.", Core, M{"id": 12, "user_id": 3, "user": "Hamza Tariq", "kind": "Holiday", "starts_at": "2026-06-07T19:00:00Z", "ends_at": "2026-06-12T19:00:00Z"}},
	"leave.cancelled":          {"Leave was taken back.", Core, M{"id": 12, "user_id": 3, "user": "Hamza Tariq", "kind": "Holiday", "starts_at": "2026-06-07T19:00:00Z", "ends_at": "2026-06-12T19:00:00Z"}},
	"plan.published":           {"Shifts were published. People can see them now.", Core, M{"from": "2026-06-01", "days": 7, "shifts": 25, "people": 5}},
	"alert.started":            {"Something needs attention, as an alert rule of the company says.", "calls|dialer|meta|telephony", M{"id": 8, "rule": "Line of callers", "what": "waiting", "text": "Support: 7 callers wait", "value": 7, "queue_id": 2, "user_id": nil}},
	"alert.ended":              {"An alert is over.", "calls|dialer|meta|telephony", M{"id": 8, "rule": "Line of callers", "what": "waiting", "text": "Support: 7 callers wait", "started_at": "2026-06-01T09:00:00Z", "seconds": 240}},
	"meeting.held":             {"A meeting took place.", "crm", M{"id": 51, "title": "Showroom visit, Rabia Sheikh", "kind": "phone", "starts_at": "2026-05-31T09:00:00Z", "ends_at": "2026-05-31T09:30:00Z", "when": "Sunday, 31 May 2026, 14:00 (PKT)", "place": "By phone. We call you on 923005551000", "user_id": 5, "user": "Ayesha Khan", "contact_id": 97, "name": "Rabia Sheikh", "phone": "923005551000", "email": "rabia@example.com", "status": "held", "page_id": 2, "link": "https://crm.example.com/booked/6f1c"}},
	"meeting.missed":           {"The guest did not come to a meeting.", "crm", M{"id": 51, "title": "Showroom visit, Rabia Sheikh", "kind": "phone", "starts_at": "2026-05-31T09:00:00Z", "ends_at": "2026-05-31T09:30:00Z", "when": "Sunday, 31 May 2026, 14:00 (PKT)", "place": "By phone. We call you on 923005551000", "user_id": 5, "user": "Ayesha Khan", "contact_id": 97, "name": "Rabia Sheikh", "phone": "923005551000", "email": "rabia@example.com", "status": "missed", "page_id": 2, "link": "https://crm.example.com/booked/6f1c"}},
	"deal.stuck":               {"A deal stays in its stage longer than you want.", "crm", M{"id": 40, "title": "Office lamps", "amount": 120000, "stage": "Proposal", "days": 12, "owner_id": 5, "contact_id": 97}},
	"quote.sent":               {"A quote went to the customer.", "crm", M{"id": 14, "quote_id": 14, "number": "Q-1014", "title": "Lamps for the office", "total": 118000, "monthly": 0, "yearly": 0, "currency": "PKR", "contact_id": 97, "deal_id": 40, "name": "Rabia Sheikh", "email": "rabia@example.com", "phone": "923005551000", "url": "https://crm.example.com/quote/5f0c…", "way": "email"}},
	"quote.opened":             {"The customer looked at a quote for the first time.", "crm", M{"id": 14, "quote_id": 14, "number": "Q-1014", "title": "Lamps for the office", "total": 118000, "monthly": 0, "yearly": 0, "currency": "PKR", "contact_id": 97, "deal_id": 40, "name": "Rabia Sheikh", "email": "rabia@example.com", "phone": "923005551000", "url": "https://crm.example.com/quote/5f0c…"}},
	"quote.question":           {"The customer asked something about a quote.", "crm", M{"id": 14, "quote_id": 14, "number": "Q-1014", "title": "Lamps for the office", "total": 118000, "monthly": 0, "yearly": 0, "currency": "PKR", "contact_id": 97, "deal_id": 40, "name": "Rabia Sheikh", "email": "rabia@example.com", "phone": "923005551000", "url": "https://crm.example.com/quote/5f0c…", "text": "Is the assembly included?"}},
	"quote.accepted":           {"The customer accepted a quote.", "crm", M{"id": 14, "quote_id": 14, "number": "Q-1014", "title": "Lamps for the office", "total": 118000, "monthly": 0, "yearly": 0, "currency": "PKR", "contact_id": 97, "deal_id": 40, "name": "Rabia Sheikh", "email": "rabia@example.com", "phone": "923005551000", "url": "https://crm.example.com/quote/5f0c…", "signer": "Rabia Sheikh", "by_hand": false}},
	"quote.declined":           {"The customer declined a quote.", "crm", M{"id": 14, "quote_id": 14, "number": "Q-1014", "title": "Lamps for the office", "total": 118000, "monthly": 0, "yearly": 0, "currency": "PKR", "contact_id": 97, "deal_id": 40, "name": "Rabia Sheikh", "email": "rabia@example.com", "phone": "923005551000", "url": "https://crm.example.com/quote/5f0c…", "reason": "price", "note": ""}},
	"quote.expired":            {"A quote ran out without an answer.", "crm", M{"id": 14, "quote_id": 14, "number": "Q-1014", "title": "Lamps for the office", "total": 118000, "monthly": 0, "yearly": 0, "currency": "PKR", "contact_id": 97, "deal_id": 40, "name": "Rabia Sheikh", "email": "rabia@example.com", "phone": "923005551000", "url": "https://crm.example.com/quote/5f0c…"}},
	"quote.paid":               {"The customer paid for a quote.", "crm", M{"id": 14, "quote_id": 14, "number": "Q-1014", "title": "Lamps for the office", "total": 118000, "monthly": 0, "yearly": 0, "currency": "PKR", "contact_id": 97, "deal_id": 40, "name": "Rabia Sheikh", "email": "rabia@example.com", "phone": "923005551000", "url": "https://crm.example.com/quote/5f0c…", "paid": 59000}},
	"deal.won":                 {"A deal was won.", "crm", M{"id": 40, "title": "Office lamps", "amount": 120000, "contact_id": 97}},
	"deal.lost":                {"A deal was lost.", "crm", M{"id": 40, "title": "Office lamps", "amount": 120000, "contact_id": 97}},
	"sms.received":             {"A customer sent a text.", smsMod, M{"sms_id": 71, "contact_id": 97, "phone": "923005551000", "name": "Rabia Sheikh", "text": "Yes, please"}},
	"sms.delivered":            {"A text reached the phone of the customer.", smsMod, M{"sms_id": 70, "phone": "923005551000"}},
	"sms.failed":               {"A text could not be sent.", smsMod, M{"sms_id": 70, "phone": "923005551000"}},
	"robo_call.answered":       {"Somebody pressed a key in a robo call.", smsMod, M{"id": 310, "campaign_id": 6, "contact_id": 97, "name": "Rabia Sheikh", "phone": "923005551000", "key": "1", "choice": "yes", "label": "Is coming"}},
	"robo_call.ended":          {"A robo call is over, with all its tries.", smsMod, M{"id": 310, "campaign_id": 6, "contact_id": 97, "name": "Rabia Sheikh", "phone": "923005551000", "status": "answered", "choice": "yes"}},
	"call.started":             {"A call began.", phoneMods, M{"id": 901, "direction": "inbound", "from": "923005551000", "to": "924235550100"}},
	"call.answered":            {"Someone picked up.", phoneMods, M{"id": 901, "from": "923005551000", "to": "924235550100"}},
	"call.rated":               {"A caller rated a call with a key.", "flows", M{"id": 901, "from": "923005551000", "to": "924235550100", "direction": "inbound", "rating": 4, "of": 5}},
	"ai_call.ended":            {"The AI finished a call, with a summary of what was said.", phoneMod, M{"ai_call_id": 41, "call_id": 901, "agent": "Sara", "contact_id": 97, "phone": "923005551000", "name": "Rabia Sheikh", "direction": "inbound", "seconds": 96, "outcome": "done", "reason": "", "summary": "Wanted to know when the lamp arrives. It arrives tomorrow.", "topic": "delivery time", "mood": "happy"}},
	"call.written":             {"A call was written down, with a summary, the mood, words you look for and the score.", speechMod, M{"call_id": 901, "contact_id": 97, "name": "Rabia Sheikh", "phone": "923005551000", "direction": "inbound", "user_id": 3, "agent": "Ayesha Khan", "queue": "Sales", "seconds": 184, "summary": "The lamp came broken. Ayesha sends a new one tomorrow.", "topic": "broken item", "reason": "The lamp was broken.", "result": "open", "mood": "neutral", "next_steps": []M{{"text": "Send a new lamp tomorrow", "who": "us"}}, "agent_share": 44, "score": 86, "words": []string{"Complaint"}}},
	"call.ended":               {"A call ended.", phoneMods, M{"id": 901, "direction": "inbound", "from": "923005551000", "to": "924235550100", "result": "answered", "talk_seconds": 84, "user_id": 3, "campaign_id": 0, "order_id": 0, "via": "whatsapp", "conversation_id": 312}},
	"order.confirmed":          {"The customer confirmed the order.", "robocall", orderSample("confirmed")},
	"order.cancelled":          {"The customer cancelled the order.", "robocall", orderSample("cancelled")},
	"order.change_requested":   {"The customer wants to change the order.", "robocall", orderSample("change_requested")},
	"order.agent":              {"The customer wants to talk to somebody.", "robocall", orderSample("agent")},
	"order.no_answer":          {"Nobody picked up after all tries.", "robocall", orderSample("no_answer")},
	"order.failed":             {"The order could not be called.", "robocall", orderSample("failed")},
	"order.review":             {"An order waits until a person decides, because an order path says so.", "robocall", orderSample("review")},
	"order.changed":            {"The address was corrected, or the customer took an offer. what is address or offer.", "robocall", M{"id": "1001", "order_id": 55, "number": "1001", "what": "address", "amount": 2499, "currency": "PKR", "address": "House 12, Street 4, Gulberg", "city": "Lahore"}},
	"order.paid":               {"The customer paid a cash on delivery order before the delivery.", "robocall", M{"id": "1001", "order_id": 55, "number": "1001", "paid": 2250, "amount": 2499, "currency": "PKR", "contact_id": 97}},
	"order.redeliver":          {"A parcel could not be handed over, and the customer wants it again.", "robocall", orderSample("confirmed")},
	"order.refused":            {"A parcel could not be handed over, and the customer does not want it any more.", "robocall", orderSample("cancelled")},
	"record.created":           {"A record was added: a contact, a company, a deal, a ticket, a task, a meeting, an order, or a record of a kind that you made. “record” is the kind.", "", M{"record": "vehicles", "id": 88, "title": "LEB-1234", "user_id": 5}},
	"record.changed":           {"A record was changed. “changes” has each field with its old and its new value.", "", M{"record": "vehicles", "id": 88, "title": "LEB-1234", "user_id": 5, "changes": M{"step": M{"from": "waiting", "to": "ready"}}}},
	"record.deleted":           {"A record was deleted.", "", M{"record": "vehicles", "id": 88, "title": "LEB-1234", "user_id": 5}},
	"balance.low":              {"Your balance is low.", "", M{"balance": 180.5, "currency": "PKR"}},
	"balance.empty":            {"Your balance is used up.", "", M{"balance": 0, "currency": "PKR"}},
}

func eventsFor(modules []string) []M {
	out := []M{}
	for _, e := range WebhookEvents {
		if x := eventInfo[e]; allows(modules, x.module) {
			out = append(out, M{"name": e, "about": x.About, "sample": x.Sample})
		}
	}
	return out
}

func (id *Ident) mods() []string {
	out := []string{}
	for m, on := range id.Modules {
		if on {
			out = append(out, m)
		}
	}
	return out
}

func (s *Server) openGuide(r *http.Request, id *Ident) (any, error) {
	mods := id.mods()
	calls := []apiDoc{}
	for _, d := range apiDocs {
		for _, x := range strings.Split(d.Scope, "|") {
			if x == "" || allows(mods, scopeModule[x]) {
				calls = append(calls, d)
				break
			}
		}
	}
	sets := []dataSet{}
	for _, d := range dataSets {
		if allows(mods, d.Module) {
			sets = append(sets, d)
		}
	}
	scopes := []string{}
	for _, x := range scopeNames {
		if allows(mods, scopeModule[x]) {
			scopes = append(scopes, x)
		}
	}
	return M{"url": s.Cfg.PublicURL, "calls": calls, "events": eventsFor(mods), "data": sets, "scopes": scopes}, nil
}

var pathParam = regexp.MustCompile(`\{(\w+)\}`)

// schemaOf describes an example.
func schemaOf(v any) M {
	switch x := v.(type) {
	case map[string]any:
		p := M{}
		for k, y := range x {
			p[k] = schemaOf(y)
		}
		return M{"type": "object", "properties": p}
	case []any:
		if len(x) == 0 {
			return M{"type": "array", "items": M{}}
		}
		return M{"type": "array", "items": schemaOf(x[0])}
	case string:
		return M{"type": "string"}
	case float64:
		return M{"type": "number"}
	case bool:
		return M{"type": "boolean"}
	}
	return M{}
}

// openAPI is the same list in the format that Postman, Make, Power Automate and code generators read.
func openAPI(base string) M {
	content := func(ex string) M {
		var v any
		json.Unmarshal([]byte(ex), &v)
		return M{"application/json": M{"schema": schemaOf(v), "example": v}}
	}
	paths := map[string]M{}
	for _, d := range apiDocs {
		method, path, _ := strings.Cut(d.Call, " ")
		params := []M{}
		for _, m := range pathParam.FindAllStringSubmatch(path, -1) {
			params = append(params, M{"name": m[1], "in": "path", "required": true, "schema": M{"type": "string"}})
		}
		for _, q := range d.Query {
			params = append(params, M{"name": q[0], "in": "query", "description": q[1], "schema": M{"type": "string"}})
		}
		if method == "POST" && path != "/v1/files" {
			params = append(params, M{"name": "Idempotency-Key", "in": "header", "description": "A retry with the same value gets the first answer again.", "schema": M{"type": "string", "maxLength": 200}})
		}
		op := M{"operationId": strings.ToLower(method) + strings.NewReplacer("/v1", "", "/", "_", "{", "", "}", "").Replace(path), "summary": d.Title, "description": d.About, "tags": []string{d.Group}, "parameters": params,
			"responses": M{"200": M{"description": "Done", "content": content(d.Reply)}, "default": M{"description": "A problem", "content": M{"application/json": M{"schema": M{"$ref": "#/components/schemas/Error"}}}}}}
		if d.Body != "" {
			op["requestBody"] = M{"required": true, "content": content(d.Body)}
		} else if path == "/v1/files" {
			op["requestBody"] = M{"required": true, "content": M{"multipart/form-data": M{"schema": M{"type": "object", "required": []string{"file"}, "properties": M{"file": M{"type": "string", "format": "binary"}}}}}}
		}
		if paths[path] == nil {
			paths[path] = M{}
		}
		paths[path][strings.ToLower(method)] = op
	}
	return M{"openapi": "3.0.3", "info": M{"title": "Switchyard API", "version": "1", "description": "Messages, contacts, posts, knowledge, lists and events. Send the API key as a bearer token."}, "servers": []M{{"url": base}}, "security": []M{{"key": []string{}}}, "paths": paths,
		"components": M{"securitySchemes": M{"key": M{"type": "http", "scheme": "bearer"}}, "schemas": M{"Error": M{"type": "object", "properties": M{"error": M{"type": "object", "properties": M{"code": M{"type": "string"}, "message": M{"type": "string"}, "field": M{"type": "string"}}}}}}}}
}

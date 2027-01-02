package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/hours"
	"github.com/haroon218/call-b/internal/mail"
	"github.com/jackc/pgx/v5"
)

// Reports as files and as emails. Every report, own or of a module, becomes one or more sheets first.

type repSheet struct {
	Title, Sub string
	Tiles      []repTile
	Head       []repHead
	Rows       [][]any // raw values: text, numbers, times
	Last       []any   // the line with the totals
	Cur        string
	More       int
	Zone       *time.Location
	Bars       int // the column that is drawn as a bar, from 1
}

type repHead struct{ Label, Kind string }
type repTile struct {
	Label, Kind string
	Value       any
	Was         any
	Goal        float64
}

func (x *repSheet) empty() bool {
	return len(x.Rows) == 0 && !slices.ContainsFunc(x.Tiles, func(t repTile) bool { return asNumber(t.Value) != 0 })
}

var plainWord = regexp.MustCompile(`^[a-z]+(_[a-z]+)*$`)

func thousands(v float64, most int) string {
	t := strconv.FormatFloat(math.Abs(v), 'f', most, 64)
	if strings.Contains(t, ".") {
		t = strings.TrimRight(strings.TrimRight(t, "0"), ".")
	}
	whole, rest, _ := strings.Cut(t, ".")
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	if rest != "" {
		whole += "." + rest
	}
	if v < 0 && whole != "0" {
		whole = "-" + whole
	}
	return whole
}

func lasting(sec float64) string {
	n := int64(math.Round(sec))
	switch {
	case n < 3600:
		return fmt.Sprintf("%d:%02d", n/60, n%60)
	case n < 48*3600:
		return fmt.Sprintf("%d h %d min", n/3600, n%3600/60)
	}
	return thousands(float64(n)/86400, 1) + " days"
}

// say writes one value for people.
func (x *repSheet) say(kind string, v any) string {
	switch y := v.(type) {
	case nil:
		return "–"
	case bool:
		return map[bool]string{true: "Yes", false: "No"}[y]
	case time.Time:
		if kind == "date" {
			return y.Format("2 Jan 2006")
		}
		return y.In(x.Zone).Format("2 Jan 2006, 15:04")
	case string:
		if y == "" {
			return "None"
		}
		if plainWord.MatchString(y) && kind != "name" {
			if y == "ai" {
				return "AI"
			}
			y = strings.ReplaceAll(y, "_", " ")
			return strings.ToUpper(y[:1]) + y[1:]
		}
		return y
	case float64, int64, int32, int:
		n := asNumber(y)
		switch kind {
		case "money":
			return strings.TrimSpace(x.Cur + " " + thousands(n, map[bool]int{true: 0, false: 2}[math.Abs(n) >= 10000]))
		case "secs":
			return lasting(n)
		case "mins":
			return lasting(n * 60)
		case "ms":
			return thousands(n/1000, 1) + " s"
		case "pct":
			return thousands(n, 1) + "%"
		}
		return thousands(n, map[bool]int{true: 0, false: 1}[math.Abs(n) >= 1000])
	}
	return fmt.Sprint(v)
}

// stepWords writes a step of the time for people.
func stepWords(step, k string) string {
	switch step {
	case "weekday":
		if n := int(atoi(k)); n >= 1 && n <= 7 {
			return time.Weekday(n % 7).String()
		}
	case "clock":
		if k != "" {
			return fmt.Sprintf("%02d:00", atoi(k))
		}
	case "hour":
		if t, err := time.Parse("2006-01-02 15:04", k); err == nil {
			return t.Format("Mon 2 Jan, 15:04")
		}
	case "week":
		if t, err := time.Parse("2006-01-02", k); err == nil {
			return "Week of " + t.Format("2 Jan 2006")
		}
	case "month":
		if t, err := time.Parse("2006-01", k); err == nil {
			return t.Format("January 2006")
		}
	case "quarter":
		if len(k) == 7 {
			return "Quarter " + k[6:] + " of " + k[:4]
		}
	case "day":
		if t, err := time.Parse("2006-01-02", k); err == nil {
			return t.Format("Mon 2 Jan 2006")
		}
	}
	return first(k, "None")
}

func dates(a, b time.Time, all bool) string {
	if all {
		return "All the time"
	}
	b = b.Add(-time.Second)
	if a.Format("20060102") == b.Format("20060102") {
		return a.Format("Monday, 2 January 2006")
	}
	if a.Year() == b.Year() {
		return a.Format("2 January") + " to " + b.Format("2 January 2006")
	}
	return a.Format("2 January 2006") + " to " + b.Format("2 January 2006")
}

// sheet turns the answer of an own report into a table.
func (o *repOut) sheet(name string, loc *time.Location) repSheet {
	x := repSheet{Title: name, Sub: dates(o.From, o.To, o.All), Cur: o.Cur, Zone: loc}
	at := func(i int) string { return "s" + strconv.Itoa(i) }
	if o.Show == "rows" {
		for _, c := range o.Cols {
			x.Head = append(x.Head, repHead{c.Label, c.Kind})
		}
		for _, r := range o.Rows {
			l := []any{}
			for i := range o.Cols {
				l = append(l, r["c"+strconv.Itoa(i)])
			}
			x.Rows = append(x.Rows, l)
		}
		x.More = o.Count - len(o.Rows)
		return x
	}
	if o.By == nil {
		for i, m := range o.Sums {
			t := repTile{Label: m.Label, Kind: m.Kind, Value: o.Total[at(i)]}
			if o.Before != nil {
				t.Was = o.Before[at(i)]
			}
			if i == 0 {
				t.Goal = o.Goal
			}
			x.Tiles = append(x.Tiles, t)
		}
		return x
	}
	label := func(f *repField, step, k string) string {
		if k == restKey {
			return "All others"
		}
		if step != "" {
			return stepWords(step, k)
		}
		return x.say("text", k)
	}
	x.Head = []repHead{{o.By.Label, "name"}}
	if len(o.Then) > 0 {
		for _, t := range o.Then {
			x.Head = append(x.Head, repHead{label(o.Across, o.ThenAt, t), o.Sums[0].Kind})
		}
		x.Head = append(x.Head, repHead{"Total", o.Sums[0].Kind})
	} else {
		for _, m := range o.Sums {
			x.Head = append(x.Head, repHead{m.Label, m.Kind})
		}
		if len(o.Sums) == 1 && o.Sums[0].Kind != "pct" {
			x.Bars = 2
		}
	}
	for _, r := range o.Rows {
		k, _ := r["k"].(string)
		l := []any{label(o.By, o.Step, k)}
		for i := range o.Then {
			l = append(l, r["v"+strconv.Itoa(i)])
		}
		for i := range o.Sums {
			l = append(l, r[at(i)])
		}
		x.Rows = append(x.Rows, l)
	}
	x.Last = []any{"Total"}
	for range o.Then {
		x.Last = append(x.Last, "")
	}
	for i := range o.Sums {
		x.Last = append(x.Last, o.Total[at(i)])
	}
	x.More = o.More
	return x
}

// ── reports of the modules ──

type modPart struct {
	key, title string
	cols       string // key=Label or key=Label:kind, the first one names the line
}

var repShapes = map[string][]modPart{
	"calls":       {{"totals", "", "calls=Calls,inbound=Incoming,outbound=Outgoing,answered=Answered,abandoned=Hung up waiting,avg_wait=Average wait:secs,avg_talk=Average talk:secs"}, {"results", "How calls ended", "result=Result,n=Calls"}, {"dispositions", "Outcomes", "name=Outcome,n=Calls"}},
	"queues":      {{"rows", "Queues", "name=Queue,offered=Calls,answered=Answered,in_sla=In time,abandoned=Hung up,avg_wait=Average wait:secs,max_wait=Longest wait:secs,avg_talk=Average talk:secs"}},
	"agents":      {{"rows", "People", "name=Person,calls=Calls,inbound=Incoming,outbound=Outgoing,talk=Talk time:secs,avg_talk=Average talk:secs,hold=On hold:secs,wins=Success,qa=Score"}},
	"hours":       {{"totals", "", "people=People,paid=Hours:mins,over=Overtime:mins,night=At night:mins,free=On holidays:mins,planned=Planned:mins"}, {"rows", "People", "name=Person,days=Days,paid=Hours:mins,normal=Normal:mins,over=Overtime of the day:mins,week=Overtime of the week:mins,night=At night:mins,rest=Breaks:mins,planned=Planned:mins"}},
	"commissions": {{"totals", "", "amount=Commission:money,base=Sales that count:money,items=Items,people=People,paid=Paid:money,approved=Approved:money,open=Not approved yet:money"}, {"rows", "People", "name=Person,items=Items,base=Sales:money,amount=Commission:money,lead=As team lead:money,fixed=Corrections:money,hand=Extra:money"}, {"plans", "Plans", "name=Plan:name,items=Items,base=Sales:money,amount=Commission:money"}},
	"attendance": {{"rows", "People", "name=Person,days=Days,signed_in=Signed in:secs,talk=On calls:secs,free=Available:secs,wrapup=Wrap-up:secs,break=Breaks:secs,planned=Planned:secs,late=Came late,missed=Shifts missed,leave_days=Days of leave"},
		{"breaks", "Breaks", "name=Reason,n=Times"}},
	"speech": {{"totals", "", "calls=Calls written down,minutes=Minutes,unhappy=Unhappy customers,solved=Solved,score=Average score,reviews=Scored calls"}, {"topics", "Topics", "name=Topic,n=Calls,unhappy=Unhappy"}, {"rows", "People", "name=Person,calls=Calls,share=Talks (%),quiet=Silence (%),unhappy=Unhappy,score=Score"}},
	"dialer": {{"totals", "", "attempts=Calls,people=Reached,connected=Connected,abandoned=Lost,machines=Machines,wins=Success,talk=Talk time:secs"}, {"rows", "Campaigns", "name=Campaign,attempts=Calls,people=Reached,connected=Connected,abandoned=Lost,wins=Success,talk=Talk time:secs,left=Still to call"},
		{"agents", "People", "name=Person,calls=Calls,wins=Success,talk=Talk time:secs"}},
	"lists":        {{"totals", "", "calls=Calls,called=People called,reached=Reached,wins=Success,talk=Talk time:secs,cost=Price of the calls:money"}, {"rows", "Lists", "name=List,campaign=Campaign,calls=Calls,called=People called,reached=Reached,wins=Success,cost=Price:money,left=Still to call"}},
	"ai-campaigns": {{"totals", "", "dialled=Calls,calls=Picked up,talks=Talks,wins=Success,person=Passed to a person,seconds=Usual length:secs,price=Paid for the AI:money"}, {"rows", "Campaigns", "name=Campaign,agent=AI agent,dialled=Calls,talks=Talks,wins=Success,person=Passed to a person,price=Paid:money,left=Still to call"}, {"results", "What came out", "name=Outcome,n=Talks"}},
	"callers":      {{"totals", "", "numbers=Numbers,calls=Calls,people=Reached,failed=Failed"}, {"rows", "Numbers", "number=Number:name,calls=Calls,people=Reached,short=Hung up at once,failed=Failed"}, {"rests", "Rests", "number=Number:name,calls=Calls,rate=Answered (%),rate_before=Before (%)"}},
	"orders": {{"totals", "", "orders=Orders,confirmed=Confirmed,cancelled=Cancelled,no_answer=Not answered,open=Open,confirmed_amount=Confirmed value:money,cancelled_amount=Cancelled value:money"}, {"stores", "Shops", "name=Shop:name,orders=Orders,confirmed=Confirmed,cancelled=Cancelled,no_answer=Not answered,confirmed_amount=Confirmed value:money"},
		{"ways", "How it was decided", "name=Way,n=Orders"}},
	"customer-value": {{"totals", "", "people=Customers,again=Bought more than once,fresh=First order,left=Late or lost,spent=Spent in all:money,year=Next 12 months:money"}, {"groups", "Groups", "name=Group,n=Customers,amount=Spent:money"}, {"again", "Bought again", "month=First order in,people=Customers,m1=Within 1 month,m2=2 months,m3=3 months,m4=4 months,m5=5 months,m6=6 months"}},
	"rewards":        {{"totals", "", "joined=New members,given=Points given,used=Points used,expired=Points not used in time,sales=Sales to members,share=Share of all sales (%),friends=Friends who ordered,friend_sales=Sales to friends"}, {"gifts", "Gifts", "name=Gift,n=Taken,points=Points"}, {"levels", "Levels", "name=Level,people=Members,average=Bought on average"}, {"friends", "Who brings friends", "name=Name,came=Came,ordered=Ordered,sales=Sales"}},
	"web-calls":      {{"totals", "", "calls=Calls,talked=Talked,missed=Not answered,wait=Waited:secs,talk=Talk time:secs,stars=Rating"}, {"topics", "What it was about", "name=Topic,calls=Calls,talked=Talked,missed=Not answered,wait=Waited:secs,talk=Talk time:secs,stars=Rating"}, {"pages", "Pages where people call", "name=Page,calls=Calls,talked=Talked,missed=Not answered,wait=Waited:secs,talk=Talk time:secs,stars=Rating"}, {"rows", "Buttons", "name=Button,calls=Calls,talked=Talked,missed=Not answered,wait=Waited:secs,talk=Talk time:secs,stars=Rating"}},
	"chat-flows":     {{"totals", "", "runs=Chats with a flow,done=Went to the end,handed=Given to a person,taken=Taken over by the team,silent=Stopped answering,failed=Failed,booked=Bookings,orders=Orders"}, {"flows", "Chat flows", "name=Name,runs=Chats,done=Went to the end,handed=Given to a person,silent=Stopped answering,booked=Bookings,orders=Orders"}, {"leave", "Where people stop", "name=Chat flow,step=Question,late=No answer,other=Wrote something else"}},
	"chat-apps":      {{"totals", "", "chats=Chats,missed=Without an answer,wait=First answer after:secs,contacts=With a contact,numbers=Shared their number,orders=Orders,stopped=Stopped the bot,stars=Rating"}, {"apps", "Bots and channels", "name=Name,chats=Chats,messages=Messages,missed=Without an answer,wait=First answer after:secs,contacts=With a contact,orders=Orders,stars=Rating"}, {"people", "People", "name=Name,chats=Chats,messages=Messages,stars=Rating"}, {"links", "Links that bring people", "name=Link,n=Chats"}},
	"website-chat":   {{"totals", "", "chats=Chats,missed=Without an answer,by_ai=Answered by the AI alone,by_people=With a person,wait=First answer after:secs,contacts=With a contact,stars=Rating"}, {"rows", "Website chats", "name=Chat,chats=Chats,missed=Without an answer,by_ai=By the AI alone,wait=First answer after:secs,stars=Rating"}, {"pages", "Where chats begin", "name=Page,chats=Chats,missed=Without an answer,contacts=With a contact"}, {"people", "People", "name=Name,chats=Chats,messages=Messages,stars=Rating"}, {"invites", "Invitations", "name=Invitation,shown=Shown,opened=Opened,answered=Answered"}},
	"website": {{"totals", "", "visits=Visits,people=Visitors,views=Pages seen,one_page=Left after one page,known=Visitors we got to know,seconds=Time on the site:secs"}, {"money", "", "orders=Orders,amount=Value:money"}, {"carts", "", "lost=Carts left behind,back=Came back and bought"}, {"rows", "Where they came from", "name=Source:name,way=Way,campaign=Campaign,visits=Visits,people=Visitors,orders=Orders,amount=Value:money"},
		{"funnel", "On the way to the order", "name=Step,n=Visits"}, {"pages", "Pages", "name=Page:name,n=Seen"}, {"products", "Products", "name=Product:name,n=Visitors"}},
	"email":     {{"totals", "", "sent=Sent,delivered=Delivered,opened=Opened,clicked=Clicked,stopped=Do not want more,returned=Came back,spam=Marked as spam,failed=Failed"}, {"rows", "Campaigns", "name=Campaign:name,sent=Sent,opened=Opened,clicked=Clicked,stopped=Do not want more,returned=Came back,orders=Orders,amount=Value:money"}, {"links", "Links", "name=Link:name,n=People"}, {"problems", "Problems", "name=Problem:name,n=Times"}},
	"sms":       {{"totals", "", "sent=Sent,delivered=Delivered,clicked=Clicked,replied=Answered,stopped=Do not want more,failed=Failed"}, {"texts", "", "parts=Parts of texts,received=Received,rcs=Sent as RCS,seen=Read (RCS),fell=SMS instead of RCS"}, {"rows", "Campaigns", "name=Campaign:name,sent=Sent,delivered=Delivered,clicked=Clicked,replied=Answered,stopped=Do not want more,orders=Orders,amount=Value:money"}, {"fell", "Why as SMS", "name=Reason:name,n=Times"}, {"problems", "Problems", "name=Problem:name,n=Times"}},
	"telegram":  {{"totals", "", "sent=Sent,clicked=Clicked,replied=Answered,stopped=Want no more,failed=Failed"}, {"subs", "", "people=People who started a bot,came=New,lost=Lost"}, {"rows", "Campaigns", "name=Campaign:name,sent=Sent,clicked=Clicked,replied=Answered,orders=Orders,amount=Value:money"}, {"links", "Links", "name=Address,n=People"}},
	"push":      {{"totals", "", "sent=Sent,delivered=Shown,clicked=Clicked,failed=Failed"}, {"subs", "", "people=Browsers that take them,came=New,lost=Lost"}, {"rows", "Campaigns", "name=Campaign:name,sent=Sent,delivered=Shown,clicked=Clicked,orders=Orders,amount=Value:money"}, {"sources", "What they came from", "name=Kind,n=Sent,shown=Shown,clicked=Clicked"}, {"browsers", "Browsers", "name=Browser,n=People"}},
	"robo":      {{"totals", "", "sent=Called,delivered=Answered,no_answer=Not answered,yes=Said yes,no=Said no,agent=Talked to a person,machine=Machines,stopped=Do not want more,failed=Failed"}, {"rows", "Campaigns", "name=Campaign:name,sent=Called,delivered=Answered,yes=Said yes,no=Said no,agent=Talked to a person,orders=Orders,amount=Value:money"}, {"keys", "Keys", "name=Key,n=People"}, {"problems", "Problems", "name=Problem:name,n=Times"}},
	"search":    {{"totals", "", "clicks=Clicks,shown=Shown,rate=Clicks in %,place=Average place,ai=Shown in answers of AI"}, {"words", "Words", "name=Word,clicks=Clicks,shown=Shown,place=Place"}, {"rows", "Pages", "name=Page,clicks=Clicks,shown=Shown,place=Place"}, {"countries", "Countries", "name=Country,clicks=Clicks,shown=Shown"}},
	"blog":      {{"totals", "", "visits=Visits,reads=Read to the end,leads=Entries,people=New contacts,fresh=New articles,live=Articles online"}, {"rows", "Articles", "name=Article:name,visits=Visits,search=From a search,reads=Read to the end,leads=Entries"}, {"ways", "How they came", "name=Way,n=Visits,leads=Entries"}, {"topics", "Topics", "name=Topic,articles=Articles,visits=Visits,leads=Entries"}},
	"events":    {{"totals", "", "events=Events,registered=Registered,cancelled=Cancelled,expected=Expected,came=Were there,fresh=New contacts,amount=Paid:money"}, {"rows", "Events", "name=Event:name,registered=Registered,coming=On the list,came=Were there,cancelled=Cancelled,waiting=Waiting,amount=Paid:money"}, {"sources", "How they came", "name=Way,n=Registered,came=Were there"}},
	"feedback":  {{"totals", "", "answers=Answers,good=Happy,mid=So-so,bad=Unhappy,handled=Unhappy and looked after,nps=Would recommend us,reviews=Reviews,stars=Stars"}, {"rows", "Surveys", "name=Survey,asked=Asked,answers=Answers,score=Result,good=Happy,bad=Unhappy"}, {"products", "Reviews", "name=Product,n=Reviews,stars=Stars,bad=One or two stars"}, {"people", "By person", "name=Name,n=Answers,score=Result,bad=Unhappy"}},
	"credit":    {{"totals", "", "all_orders=Orders,all_amount=Sales:money,orders=Orders after marketing,amount=Sales after marketing:money,leads=New contacts from marketing,counted=Counted costs:money,own=Other costs:money"}, {"rows", "What brought it", "name=Name:name,way=By,people=People,cost=Cost:money,orders=Orders,leads=New contacts,last=Sales by the last one:money,first=Sales by the first one:money,equal=Sales shared equally:money"}},
	"customers": {{"totals", "", "orders=Orders,confirmed=Confirmed,cancelled=Cancelled,confirmed_amount=Confirmed value:money"}, {"rows", "Customers", "name=Customer:name,orders=Orders,confirmed=Confirmed,cancelled=Cancelled,calls=Calls,price=Charged:money,balance=Balance:money"}},
	"risk":      {{"totals", "", "orders=Orders,delivered=Delivered,returned=Came back,lost=Value that came back:money,cancelled=Cancelled before shipping,bad_address=Address not complete"}, {"levels", "Risk", "name=Risk,orders=Orders,confirmed=Confirmed,delivered=Delivered,returned=Came back"}, {"cities", "Cities", "name=City:name,orders=Orders,delivered=Delivered,returned=Came back,lost=Value:money"}},
	"offers":    {{"totals", "", "said=Offers made,taken=Taken,amount=Added value:money,paid=Paid before delivery,paid_amount=Paid:money"}, {"rows", "Offers", "name=Offer:name,item=Product:name,said=Made,taken=Taken,amount=Added value:money"}},
	"sales": {{"totals", "", "won=Won:money,won_n=Deals won,lost_n=Deals lost,open=Open:money,likely=Likely:money"}, {"owners", "Won by", "name=Person:name,n=Deals,amount=Value:money"}, {"stages", "Pipeline", "name=Stage:name,pipeline=Pipeline:name,n=Deals,amount=Value:money"},
		{"reasons", "Why deals were lost", "name=Reason:name,n=Deals,amount=Value:money"}},
	"leads":     {{"totals", "", "n=New contacts,won=Became customers,given=Given to people,touched=Contacted,late=Too late,wait=Time to the first contact:secs"}, {"sources", "Sources", "name=Source,n=Contacts,customers=Customers,won=Won:money"}, {"rows", "People", "name=Person:name,given=Received,touched=Contacted,late=Too late,wait=First contact:secs,customers=Customers"}},
	"help":      {{"totals", "", "visits=Visits,yes=Helped,no=Did not help,searches=Searches,nothing=Found nothing,solved=Did not have to write,wrote=Wrote to us,live=Articles online"}, {"rows", "Articles", "name=Article:name,visits=Visits,yes=Helped,no=Did not help"}, {"missing", "Looked for and not found", "name=Words:name,n=Times"}},
	"quotes":    {{"totals", "", "sent=Sent,opened=Opened,accepted=Accepted,declined=Declined,expired=Ran out,value=Value sent:money,won=Value accepted:money,hours=Hours until the answer"}, {"people", "People", "name=Person:name,sent=Sent,opened=Opened,accepted=Accepted,won=Value accepted:money"}, {"reasons", "Why customers declined", "name=Reason,n=Quotes"}},
	"faxes":     {{"totals", "", "received=Received,pages_in=Pages received,sent=Sent,through=Got through,failed=Failed,pages_out=Pages sent,tries=Tries for each"}, {"lines", "Fax lines", "name=Line,received=Received,sent=Sent,through=Got through,failed=Failed,pages=Pages"}, {"people", "Who sent", "name=Person:name,sent=Sent,through=Got through,failed=Failed,pages=Pages"}, {"reasons", "Why faxes failed", "name=Reason,n=Faxes"}},
	"video":     {{"totals", "", "meetings=Meetings,customers=Customers,seconds=Time together:secs,average=On average:secs,people=People in a meeting,minutes=Minutes of everybody,price=Price:money,stars=Stars,gave_up=Left before anybody came"}, {"rooms", "Kinds of meetings", "name=Kind,meetings=Meetings,seconds=Time:secs,people=People"}, {"people", "People", "name=Person:name,meetings=Meetings,customers=Customers,seconds=Time:secs,stars=Stars"}, {"devices", "What guests use", "name=Browser and device,n=People"}},
	"documents": {{"totals", "", "sent=Sent,opened=Opened,done=Signed by everybody,declined=Declined,expired=Ran out,waiting=Still waiting,hours=Hours until the last signature"}, {"templates", "Templates", "name=Template,sent=Sent,opened=Opened,done=Signed,declined=Declined,hours=Hours"}, {"people", "People", "name=Person:name,sent=Sent,opened=Opened,done=Signed,declined=Declined"}, {"reasons", "Why people declined", "name=Reason,title=Document,who=Who:name"}, {"reading", "Documents to read", "name=Document,visits=Visits,readers=Readers,seconds=Time:secs,got=Downloads"}},
	"products":  {{"totals", "", "amount=Sales:money,full_price=At the price of the list:money,n=Quotes and invoices,customers=Customers"}, {"rows", "Products", "name=Product,qty=Quantity,n=Sales,amount=Amount:money,full_price=At the price of the list:money"}, {"lists", "Price lists", "name=Price list,n=Sales,amount=Amount:money,full_price=At the price of the list:money"}},
	"invoices":  {{"totals", "", "n=Invoices,total=Invoiced:money,paid=Received:money,open=Open now:money,late=Late now:money,credited=Credited:money,days=Days until paid,monthly=Repeating each month:money"}, {"ages", "How old the open amounts are", "name=Age,n=Invoices,amount=Open:money"}, {"owing", "Who owes the most", "name=Customer:name,n=Invoices,late=Late:money,amount=Open:money"}, {"items", "What was invoiced", "name=Line:name,n=Invoices,amount=Amount:money"}},
	"meetings":  {{"totals", "", "n=Meetings,held=Took place,missed=Guest did not come,cancelled=Cancelled,booked=Booked by the guest"}, {"rows", "People", "name=Person:name,n=Meetings,held=Took place,missed=Did not come,cancelled=Cancelled"}},
	"tickets": {{"totals", "", "opened=New,solved=Solved,open=Open now,late=Late now,first_seconds=First answer:secs,solve_seconds=Solved after:secs,rating=Rating"}, {"kinds", "Categories", "name=Category:name,opened=New,solved=Solved,open=Open,first_seconds=First answer:secs,rating=Rating"},
		{"rows", "People", "name=Person:name,opened=New,solved=Solved,open=Open,first_seconds=First answer:secs,solve_seconds=Solved after:secs,rating=Rating"}},
	"messages":          {{"totals", "", "received=Received,sent=Sent,failed=Failed,conversations=Conversations"}, {"channels", "Channels", "name=Channel,n=Messages"}, {"rows", "People", "name=Person:name,sent=Sent,conversations=Conversations"}, {"rated", "Ratings", "name=Person:name,stars=Stars,n=Ratings"}},
	"chat-sales":        {{"totals", "", "orders=Orders,amount=Value:money,bookings=Bookings,requests=Requests,by_ai=Taken by the AI,by_person=Taken by people,unfinished=Not finished"}, {"sellers", "Who sold", "name=Name:name,n=Orders,amount=Value:money"}, {"products", "Products", "name=Product:name,n=Sold,amount=Value:money"}},
	"payments":          {{"totals", "", "asked=Asked,paid=Paid,open=Open,expired=Expired,amount=Received:money,waiting=Still open:money"}, {"methods", "Ways to pay", "name=Way:name,n=Payments,amount=Amount:money"}, {"people", "Asked by", "name=Person:name,asked=Asked,paid=Paid,amount=Received:money"}},
	"delivery-problems": {{"totals", "", "n=Parcels that could not be handed over,answered=Customers answered,saved=Delivered after all,lost=Went back,missed=Nobody came,hours=Hours until the answer"}, {"couriers", "Couriers", "name=Courier:name,n=Problems,answered=Answered,saved=Delivered after all,lost=Went back,missed=Nobody came"}, {"reasons", "Reasons", "name=Reason:name,n=Problems,answered=Answered,saved=Delivered after all,lost=Went back"}, {"cities", "Cities", "name=City:name,n=Problems,saved=Delivered after all,lost=Went back"}},
	"projects":          {{"totals", "", "running=Running now,started=Started,done=Finished,late=Late now,hours=Hours,billable=Hours that customers pay,billed=Invoices:money,waiting=Not on an invoice yet:money"}, {"people", "People", "name=Person:name,hours=Hours,billable=Customers pay,projects=Projects,tasks=Tasks done"}, {"projects", "Projects", "name=Project:name,customer=Customer,progress=Done:%,planned=Planned hours,hours=Hours,price=Price:money,hour=Money for each hour:money"}, {"templates", "Kinds of projects", "name=Template:name,done=Finished,planned=Planned days,days=Days it took,hours=Hours"}},
	"visits":            {{"totals", "", "n=Visits,done=Made,nobody=Nobody was there,missed=Did not happen,good=Went well,customers=Customers visited,minutes=Minutes at a customer,sales=Quotes and invoices:money,km=Kilometres"}, {"people", "People", "name=Person:name,n=Planned,done=Made,nobody=Nobody there,missed=Did not happen,good=Went well,away=Arrived far away,minutes=Minutes at a customer,sales=Quotes and invoices:money,km=Kilometres,pay=Money for the way:money"}, {"areas", "Areas", "name=Area:name,customers=Customers,visited=Visited,left=Not visited,done=Visits,sales=Quotes and invoices:money"}, {"kinds", "Kinds of visits", "name=Kind:name,done=Made,good=Went well,minutes=Minutes"}},
	"journeys":          {{"rows", "Customer journeys", "name=Journey:name,n=People at the start,done=At the end,rate=Reached the end (%),before=The days before (%),money=Value:money,worst=Most stop before"}},
	"practice":          {{"totals", "", "n=Practised,passed=Passed,average=Average (%),people=People,minutes=Minutes,open=Tasks still open"}, {"people", "People", "name=Person:name,n=Practised,passed=Passed,average=Average (%),first=First (%),last=Last (%)"}, {"cases", "Cases", "name=Case:name,n=Practised,passed=Passed,average=Average (%)"}, {"questions", "What is hard", "name=Question:name,n=Answers,average=Average (%)"}},
	"customer-returns":  {{"totals", "", "n=Returns,orders=Orders,done=Finished,declined=Declined,kept=Without giving all the money back,days=Days until finished"}, {"reasons", "Reasons", "name=Reason:name,n=Returns,done=Finished,kept=Without giving all the money back"}, {"products", "Products", "name=Product:name,pieces=Pieces,reason=Most often because"}, {"cities", "Cities", "name=City:name,n=Returns"}},
	"parcels":           {{"totals", "", "n=Parcels,delivered=Delivered,returned=Came back,failed=Could not be handed over,days=Days on the way,slow=Slow"}, {"couriers", "Couriers", "name=Courier:name,n=Parcels,delivered=Delivered,returned=Came back,failed=Failed,days=Days"}, {"cities", "Cities", "name=City:name,n=Parcels,delivered=Delivered,returned=Came back,days=Days"}},
	"whatsapp":          {{"totals", "", "sent=Sent,delivered=Delivered,read=Read,failed=Failed,paid=Charged,free=Not charged,cost=Cost:money"}, {"numbers", "Numbers", "name=Number:name,sent=Sent,delivered=Delivered,read=Read,failed=Failed,cost=Cost:money"}, {"kinds", "Kinds of messages", "name=Kind,sent=Sent,paid=Charged,cost=Cost:money"}},
	"whatsapp-calls":    {{"totals", "", "calls=Calls,inbound=Incoming,answered=Answered,missed=Missed,outbound=Outgoing,out_answered=Answered by customers,talk=Talk time:secs,cost=Cost:money"}, {"agents", "People", "name=Person:name,inbound=Incoming,outbound=Outgoing,talk=Talk time:secs"}},
	"marketing":         {{"totals", "", "sent=Sent,delivered=Delivered,read=Read,clicked=Clicked,replied=Answered,stopped=Do not want more"}, {"money", "", "orders=Orders from marketing,amount=Value:money"}, {"rows", "What was sent", "name=Name:name,people=People,read=Read,clicked=Clicked,replied=Answered,orders=Orders,amount=Value:money"}},
	"ads":               {{"totals", "", "spend=Spent:money,seen=Seen,clicks=Clicks,results=Results,orders=Orders,amount=Value:money"}, {"rows", "Campaigns", "name=Campaign:name,spend=Spent:money,clicks=Clicks,results=Results,orders=Orders,amount=Value:money"}},
	"posts":             {{"totals", "", "posts=Posts,reach=Reached,views=Views,likes=Likes,comments=Comments,shares=Shares,followers=Followers"}, {"rows", "Pages", "name=Page:name,channel=Channel,posts=Posts,reach=Reached,talk=Reactions,followers=Followers,gained=New followers"}},
	"ai":                {{"totals", "", "answers=Answers,conversations=Conversations,solved=Solved by the AI,handed=Given to a person,failed=Failed,price=Price:money"}, {"rows", "Agents", "name=Agent:name,answers=Answers,conversations=Conversations,handed=Given to a person"}, {"questions", "What it could not answer", "name=Question:name,n=Times"}},
	"ai-calls":          {{"totals", "", "calls=Calls,done=Finished by the AI,person=Given to a person,minutes=Minutes,avg_seconds=Average length:secs,price=Price:money"}, {"rows", "Agents", "name=Agent:name,calls=Calls,done=Finished,person=Given to a person,avg_seconds=Average length:secs,price=Price:money"}, {"topics", "Topics", "name=Topic,n=Calls"}},
	"lines":             {{"totals", "", "calls=Calls,inbound=Incoming,outbound=Outgoing,out_answered=Outgoing answered,out_failed=Outgoing failed"}, {"rows", "Lines", "name=Line:name,calls=Calls,inbound=Incoming,outbound=Outgoing,failed=Failed,talk=Talk time:secs"}, {"numbers", "Numbers", "number=Number:name,label=Name:name,calls=Calls,answered=Answered,abandoned=Hung up"}},
	"flows":             {{"totals", "", "calls=Calls,reached=Reached somebody,ai=Went to the AI,voicemail=Left a message,left_menu=Left in the menu,left_queue=Left in the queue,callbacks=Callbacks,seconds=Time in the flow:secs,stars=Rating"}, {"rows", "Call flows", "name=Call flow:name,calls=Calls,reached=Reached somebody"}},
}

func repTitle(kind string) string {
	for _, m := range Menu {
		if m.Path == "/reports/"+kind {
			if kind == "chat-sales" {
				return "Chat sales report"
			}
			return m.Label
		}
	}
	return "Report"
}

func (s *Server) repKindList(_ *http.Request, id *Ident) (any, error) {
	l := []M{}
	for _, m := range Menu {
		if k, ok := strings.CutPrefix(m.Path, "/reports/"); ok && repShapes[k] != nil && id.moduleOn(reportModule[k]) {
			l = append(l, M{"key": k, "label": repTitle(k), "group": m.Group})
		}
	}
	return M{"rows": l}, nil
}

func (s *Server) moduleSheets(ctx context.Context, id *Ident, kind, period, from, to string) ([]repSheet, error) {
	parts := repShapes[kind]
	if parts == nil {
		return nil, notFound()
	}
	r, err := http.NewRequestWithContext(ctx, "GET", "/api/reports/"+kind+"?"+url.Values{"range": {period}, "from": {from}, "to": {to}}.Encode(), nil)
	if err != nil {
		return nil, err
	}
	r.SetPathValue("kind", kind)
	v, err := s.reportData(r, id)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var d map[string]any
	if err = json.Unmarshal(b, &d); err != nil {
		return nil, err
	}
	sp := s.span(r, id)
	loc := hours.Zone(sp.tz)
	sub, l := dates(sp.from.In(loc), sp.to.In(loc), false), []repSheet{}
	for _, p := range parts {
		x := repSheet{Title: p.title, Sub: sub, Zone: loc, Cur: sp.cur}
		if t, ok := d["totals"].(map[string]any); ok {
			if c, _ := t["currency"].(string); c != "" {
				x.Cur = c
			}
		}
		keys := []string{}
		for _, c := range strings.Split(p.cols, ",") {
			k, label, _ := strings.Cut(c, "=")
			label, kind, _ := strings.Cut(label, ":")
			keys, x.Head = append(keys, k), append(x.Head, repHead{label, first(kind, "num")})
		}
		switch y := d[p.key].(type) {
		case map[string]any: // numbers of the whole company
			for i, k := range keys {
				if v, ok := y[k]; ok {
					x.Tiles = append(x.Tiles, repTile{Label: x.Head[i].Label, Kind: x.Head[i].Kind, Value: v})
				}
			}
			x.Head = nil
		case []any:
			if x.Head[0].Kind == "num" {
				x.Head[0].Kind = "text"
			}
			for _, r := range y {
				m, _ := r.(map[string]any)
				line := []any{}
				for _, k := range keys {
					line = append(line, m[k])
				}
				x.Rows = append(x.Rows, line)
			}
			if len(x.Head) == 2 && x.Head[1].Kind == "num" {
				x.Bars = 2
			}
		}
		if len(x.Tiles) > 0 || len(x.Rows) > 0 {
			l = append(l, x)
		}
	}
	if len(l) == 0 {
		l = []repSheet{{Sub: sub, Zone: loc}}
	}
	return l, nil
}

// ── files ──

func (x *repSheet) csv(w *csv.Writer) error {
	head := []string{}
	for _, h := range x.Head {
		head = append(head, h.Label+map[string]string{"secs": " (seconds)", "mins": " (minutes)", "money": map[bool]string{true: " (" + x.Cur + ")"}[x.Cur != ""], "pct": " (%)"}[h.Kind])
	}
	cell := func(kind string, v any) string {
		switch y := v.(type) {
		case nil:
			return ""
		case float64:
			return strconv.FormatFloat(math.Round(y*100)/100, 'f', -1, 64)
		case time.Time:
			return y.In(x.Zone).Format(map[bool]string{true: "2006-01-02", false: "2006-01-02 15:04:05"}[kind == "date"])
		case string:
			return csvSafe(y)
		}
		return fmt.Sprint(v)
	}
	for _, t := range x.Tiles {
		if err := w.Write([]string{t.Label, cell(t.Kind, t.Value)}); err != nil {
			return err
		}
	}
	if len(head) == 0 {
		return nil
	}
	if err := w.Write(head); err != nil {
		return err
	}
	for _, r := range x.Rows {
		l := []string{}
		for i, v := range r {
			l = append(l, cell(x.Head[i].Kind, v))
		}
		if err := w.Write(l); err != nil {
			return err
		}
	}
	return nil
}

func csvFile(l []repSheet) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("\ufeff") // so that Excel reads names in every script
	w := csv.NewWriter(&b)
	for i := range l {
		if i > 0 {
			w.Write([]string{""})
		}
		if len(l) > 1 && l[i].Title != "" {
			w.Write([]string{csvSafe(l[i].Title)})
		}
		if err := l[i].csv(w); err != nil {
			return nil, err
		}
	}
	w.Flush()
	return b.Bytes(), w.Error()
}

var sheetBad = strings.NewReplacer("[", " ", "]", " ", ":", " ", "*", " ", "?", " ", "/", " ", "\\", " ", "'", " ")

func colName(i int) string {
	n := ""
	for i++; i > 0; i = (i - 1) / 26 {
		n = string(rune('A'+(i-1)%26)) + n
	}
	return n
}

// xlsxFile writes a workbook with one page for each sheet. Numbers stay numbers, times stay times.
func xlsxFile(l []repSheet) ([]byte, error) {
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	put := func(name, text string) error {
		w, err := z.Create(name)
		if err == nil {
			_, err = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" + text))
		}
		return err
	}
	esc := func(t string) string {
		t = strings.Map(func(r rune) rune {
			if r < 32 && r != '\n' && r != '\t' || r == 0xFFFE || r == 0xFFFF {
				return -1
			}
			return r
		}, strings.ToValidUTF8(t, ""))
		if len(t) > 32000 {
			t = strings.ToValidUTF8(t[:32000], "")
		}
		return html.EscapeString(t)
	}
	types, rels, book, used := "", "", "", map[string]bool{}
	for i := range l {
		x, n := &l[i], strconv.Itoa(i+1)
		name := strings.TrimSpace(sheetBad.Replace(first(x.Title, "Totals")))
		if r := []rune(name); len(r) > 28 {
			name = strings.TrimSpace(string(r[:28]))
		}
		for base, k := name, 2; used[strings.ToLower(name)]; k++ {
			name = base + " " + strconv.Itoa(k)
		}
		used[strings.ToLower(name)] = true
		types += `<Override PartName="/xl/worksheets/sheet` + n + `.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`
		rels += `<Relationship Id="rId` + n + `" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet` + n + `.xml"/>`
		book += `<sheet name="` + esc(name) + `" sheetId="` + n + `" r:id="rId` + n + `"/>`
		var b strings.Builder
		row := 0
		line := func(cells []string) {
			row++
			b.WriteString(`<row r="` + strconv.Itoa(row) + `">`)
			for c, v := range cells {
				if v != "" {
					b.WriteString(strings.Replace(v, "@", colName(c)+strconv.Itoa(row), 1))
				}
			}
			b.WriteString(`</row>`)
		}
		word := func(t, style string) string {
			return `<c r="@" t="inlineStr" s="` + style + `"><is><t xml:space="preserve">` + esc(t) + `</t></is></c>`
		}
		cell := func(kind string, v any, bold bool) string {
			num := func(f float64, style string) string {
				return `<c r="@" s="` + style + `"><v>` + strconv.FormatFloat(f, 'f', -1, 64) + `</v></c>`
			}
			switch y := v.(type) {
			case nil:
				return ""
			case time.Time:
				t := y.In(x.Zone)
				t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.UTC)
				return num(t.Sub(time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)).Hours()/24, map[bool]string{true: "6", false: "5"}[kind == "date"])
			case float64, int32, int64, int:
				n := asNumber(y)
				switch kind {
				case "secs":
					return num(n/86400, "3")
				case "mins":
					return num(n/1440, "3")
				case "pct":
					return num(n/100, "4")
				}
				return num(n, "2")
			case string:
				if y == "" {
					return ""
				}
			}
			return word(x.say(kind, v), map[bool]string{true: "1", false: "0"}[bold])
		}
		if x.Title != "" {
			line([]string{word(x.Title, "1")})
		}
		line([]string{word(x.Sub, "0")})
		line(nil)
		for _, t := range x.Tiles {
			line([]string{word(t.Label, "0"), cell(t.Kind, t.Value, false)})
		}
		if len(x.Head) > 0 {
			h := []string{}
			for _, c := range x.Head {
				h = append(h, word(c.Label+map[bool]string{true: " (" + x.Cur + ")"}[c.Kind == "money" && x.Cur != ""], "1"))
			}
			line(h)
			for _, r := range x.Rows {
				c := []string{}
				for i, v := range r {
					c = append(c, cell(x.Head[i].Kind, v, false))
				}
				line(c)
			}
			if x.Last != nil {
				c := []string{}
				for i, v := range x.Last {
					c = append(c, cell(x.Head[i].Kind, v, true))
				}
				line(c)
			}
		}
		if err := put("xl/worksheets/sheet"+n+".xml", `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><cols><col min="1" max="1" width="30" customWidth="1"/><col min="2" max="30" width="18" customWidth="1"/></cols><sheetData>`+b.String()+`</sheetData></worksheet>`); err != nil {
			return nil, err
		}
	}
	for _, f := range [][2]string{
		{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>` + types + `</Types>`},
		{"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets>` + book + `</sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + rels + `<Relationship Id="rIdS" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/></Relationships>`},
		{"xl/styles.xml", `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><numFmts count="4"><numFmt numFmtId="170" formatCode="#,##0.##"/><numFmt numFmtId="171" formatCode="[h]:mm:ss"/><numFmt numFmtId="172" formatCode="0.0%"/><numFmt numFmtId="173" formatCode="yyyy\-mm\-dd\ hh:mm"/></numFmts><fonts count="2"><font><sz val="11"/><name val="Calibri"/></font><font><b/><sz val="11"/><name val="Calibri"/></font></fonts><fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills><borders count="1"><border/></borders><cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs><cellXfs count="7"><xf xfId="0"/><xf fontId="1" applyFont="1" xfId="0"/><xf numFmtId="170" applyNumberFormat="1"/><xf numFmtId="171" applyNumberFormat="1"/><xf numFmtId="172" applyNumberFormat="1"/><xf numFmtId="173" applyNumberFormat="1"/><xf numFmtId="14" applyNumberFormat="1"/></cellXfs><cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles></styleSheet>`},
	} {
		if err := put(f[0], f[1]); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

const xlsxMime = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"

func fileFor(as string, l []repSheet) (data []byte, mime string, err error) {
	if as == "xlsx" {
		data, err = xlsxFile(l)
		return data, xlsxMime, err
	}
	data, err = csvFile(l)
	return data, "text/csv; charset=utf-8", err
}

var fileBad = regexp.MustCompile(`[^\p{L}\p{N} _.-]+`)

func fileName(name string) string {
	return first(strings.Trim(strings.Join(strings.Fields(fileBad.ReplaceAllString(cutRunes(name, 80), " ")), " "), ". "), "Report")
}

// repFile gives a report as a file: a saved one, one that is being built, or the report of a module.
func (s *Server) repFile(r *http.Request, id *Ident) (any, error) {
	var in struct {
		repAsk
		ID   int64  `json:"id"`
		Kind string `json:"kind"`
		As   string `json:"as"`
		Name string `json:"name"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	ctx, name, l := r.Context(), first(in.Name, "Report"), []repSheet{}
	switch {
	case in.Kind != "":
		var err error
		if l, err = s.moduleSheets(ctx, id, in.Kind, first(in.Period, "30d"), in.From, in.To); err != nil {
			return nil, err
		}
		name = repTitle(in.Kind)
	default:
		var d repDef
		if in.ID != 0 {
			var err error
			if name, d, err = s.repDefOf(ctx, id, in.ID); err != nil {
				return nil, err
			}
		} else if in.Def == nil || !id.Can("reports.build") {
			return nil, forbidden()
		} else {
			d = *in.Def
		}
		in.use(&d)
		o, err := s.repRun(ctx, id, d, in.Look, 20000)
		if err != nil {
			return nil, err
		}
		l = []repSheet{o.sheet(name, hours.Zone(s.zone(ctx, id.Company)))}
	}
	b, mime, err := fileFor(in.As, l)
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "export", "reports", nil, M{"name": name, "as": first(in.As, "csv")})
	file := fileName(name) + "." + map[bool]string{true: "xlsx", false: "csv"}[in.As == "xlsx"]
	return fileReply(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(file))
		w.Header().Set("Cache-Control", "private, no-store")
		w.Write(b)
	}), nil
}

// ── the page of the email ──

func (x *repSheet) html(b *strings.Builder) {
	e := html.EscapeString
	if x.Title != "" {
		b.WriteString(`<h2 style="margin:26px 0 2px;font-size:17px;font-weight:600">` + e(x.Title) + `</h2>`)
	}
	if x.Sub != "" {
		b.WriteString(`<p style="margin:0 0 10px;font-size:13px;color:#5a6785">` + e(x.Sub) + `</p>`)
	}
	if len(x.Tiles) > 0 {
		b.WriteString(`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="margin:0 0 6px">`)
		for i, t := range x.Tiles {
			if i%3 == 0 {
				b.WriteString(`<tr>`)
			}
			b.WriteString(`<td width="33%" valign="top" style="padding:10px 12px;border:1px solid #dfe4ee"><div style="font-size:12px;color:#5a6785">` + e(t.Label) + `</div><div style="font-size:21px;font-weight:600;line-height:1.35">` + e(x.say(t.Kind, t.Value)) + `</div>`)
			if t.Was != nil {
				b.WriteString(`<div style="font-size:12px;color:#5a6785">` + e(change(t)) + `</div>`)
			}
			if t.Goal > 0 {
				b.WriteString(`<div style="font-size:12px;color:#5a6785">Goal ` + e(x.say(t.Kind, t.Goal)) + `</div>`)
			}
			b.WriteString(`</td>`)
			if i%3 == 2 {
				b.WriteString(`</tr>`)
			}
		}
		for i := len(x.Tiles); i%3 != 0; i++ {
			b.WriteString(`<td></td>`)
			if i%3 == 2 {
				b.WriteString(`</tr>`)
			}
		}
		b.WriteString(`</table>`)
	}
	if len(x.Head) == 0 {
		return
	}
	if len(x.Rows) == 0 {
		b.WriteString(`<p style="margin:6px 0;color:#5a6785">Nothing in this period.</p>`)
		return
	}
	// A wide table does not fit in an email: the first columns are shown, the rest is in the file and in the panel.
	cols, rows := min(len(x.Head), 7), x.Rows
	if len(rows) > 40 {
		rows = rows[:40]
	}
	big := 0.0
	if x.Bars > 0 {
		for _, r := range rows {
			big = max(big, asNumber(r[x.Bars-1]))
		}
	}
	right := func(i int) bool {
		return i > 0 && slices.Contains([]string{"num", "money", "secs", "mins", "pct", "ms"}, x.Head[i].Kind)
	}
	cell := func(tag, text, more string, i int) {
		align := "left"
		if right(i) {
			align = "right"
		}
		b.WriteString(`<` + tag + ` align="` + align + `" style="padding:7px 8px;border-bottom:1px solid #e6eaf2;` + more + `">` + text + `</` + tag + `>`)
	}
	b.WriteString(`<table width="100%" cellpadding="0" cellspacing="0" style="border-collapse:collapse;font-size:13.5px"><tr>`)
	for i := range cols {
		cell("th", e(x.Head[i].Label), "font-size:12px;font-weight:600;color:#5a6785", i)
	}
	if big > 0 {
		b.WriteString(`<th width="34%" style="border-bottom:1px solid #e6eaf2"></th>`)
	}
	b.WriteString(`</tr>`)
	for _, r := range rows {
		b.WriteString(`<tr>`)
		for i := range cols {
			cell("td", e(cutRunes(x.say(x.Head[i].Kind, r[i]), 120)), "", i)
		}
		if big > 0 {
			w := max(1, int(math.Round(asNumber(r[x.Bars-1])/big*100)))
			b.WriteString(`<td style="border-bottom:1px solid #e6eaf2;padding-left:10px"><div style="background:#1d4ed8;height:10px;border-radius:2px;width:` + strconv.Itoa(w) + `%"></div></td>`)
		}
		b.WriteString(`</tr>`)
	}
	if x.Last != nil {
		b.WriteString(`<tr>`)
		for i := range cols {
			t := ""
			if x.Last[i] != "" {
				t = e(x.say(x.Head[i].Kind, x.Last[i]))
			}
			cell("td", t, "font-weight:600", i)
		}
		b.WriteString(`</tr>`)
	}
	b.WriteString(`</table>`)
	if n := x.More + len(x.Rows) - len(rows); n > 0 {
		b.WriteString(`<p style="margin:8px 0;font-size:13px;color:#5a6785">And ` + thousands(float64(n), 0) + ` more.</p>`)
	}
}

func change(t repTile) string {
	a, b := asNumber(t.Value), asNumber(t.Was)
	switch {
	case t.Kind == "pct":
		return fmt.Sprintf("%+.1f points", a-b)
	case b == 0 && a == 0:
		return "As before"
	case b == 0:
		return "Nothing before"
	}
	return fmt.Sprintf("%+.0f%% than before", (a-b)/math.Abs(b)*100)
}

func (x *repSheet) text(b *strings.Builder) {
	if x.Title != "" {
		b.WriteString("\n" + strings.ToUpper(x.Title) + "\n")
	}
	for _, t := range x.Tiles {
		b.WriteString(t.Label + ": " + x.say(t.Kind, t.Value) + "\n")
	}
	for i, r := range x.Rows {
		if i == 40 {
			b.WriteString("…\n")
			break
		}
		l := []string{x.say(x.Head[0].Kind, r[0])}
		for j := 1; j < min(len(r), 7); j++ {
			l = append(l, x.Head[j].Label+" "+x.say(x.Head[j].Kind, r[j]))
		}
		b.WriteString(strings.Join(l, ", ") + "\n")
	}
	if len(x.Head) > 0 && len(x.Rows) == 0 {
		b.WriteString("Nothing in this period.\n")
	}
}

func reportHTML(company, title, note, link, foot string, l []repSheet) string {
	e := html.EscapeString
	var b strings.Builder
	b.WriteString(`<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>` + e(title) + `</title></head><body style="margin:0;padding:28px 12px;background:#f3f5f9;font-family:Segoe UI,Helvetica,Arial,sans-serif;color:#16203a"><table role="presentation" width="100%" cellpadding="0" cellspacing="0"><tr><td align="center"><table role="presentation" width="720" cellpadding="0" cellspacing="0" style="max-width:720px;width:100%;background:#ffffff;border:1px solid #dfe4ee;border-radius:8px"><tr><td style="padding:22px 28px 28px;font-size:15px;line-height:1.5"><p style="margin:0;font-size:13px;color:#5a6785">` + e(company) + `</p><h1 style="margin:2px 0 4px;font-size:22px;font-weight:600">` + e(title) + `</h1>`)
	if note != "" {
		b.WriteString(`<p style="margin:8px 0">` + strings.ReplaceAll(e(note), "\n", "<br>") + `</p>`)
	}
	for i := range l {
		l[i].html(&b)
	}
	if link != "" {
		b.WriteString(`<p style="margin:26px 0 0"><a href="` + e(link) + `" style="display:inline-block;background:#1d4ed8;color:#ffffff;text-decoration:none;font-weight:600;padding:11px 20px;border-radius:6px">Open in the panel</a></p>`)
	}
	b.WriteString(`<p style="margin:22px 0 0;font-size:12px;color:#5a6785">` + e(foot) + `</p></td></tr></table></td></tr></table></body></html>`)
	return b.String()
}

// ── by email ──

type repMail struct {
	ID, Company, Owner       int64
	Name, What, Kind, Period string
	Report, Board            int64
	Every                    string
	Days                     []int32
	MonthDay                 int
	At                       string
	People                   []int64
	Emails                   []string
	Note, File               string
	SkipEmpty                bool
	AIWords                  bool
	Next                     *time.Time
	Fails                    int
	CompanyName, Zone        string
}

const repMailCols = "m.id,m.company_id,coalesce(m.owner_id,0),m.name,m.what,m.kind,m.period,coalesce(m.report_id,0),coalesce(m.board_id,0),m.every,m.days,m.month_day,to_char(m.at,'HH24:MI'),m.people,m.emails,m.note,m.file,m.skip_empty,m.ai_words,m.next_at,m.fails,c.name,c.timezone FROM report_mails m JOIN companies c ON c.id=m.company_id"

// nextMail is the next time after a moment.
func nextMail(every string, days []int32, monthDay int, at string, after time.Time) time.Time {
	var h, m int
	fmt.Sscanf(at, "%d:%d", &h, &m)
	for i := range 800 {
		d := time.Date(after.Year(), after.Month(), after.Day()+i, h, m, 0, 0, after.Location())
		if !d.After(after) {
			continue
		}
		wd := int32((int(d.Weekday())+6)%7 + 1)
		switch every {
		case "month":
			last := time.Date(d.Year(), d.Month()+1, 0, 0, 0, 0, 0, d.Location()).Day()
			if d.Day() != min(monthDay, last) {
				continue
			}
		case "week":
			if len(days) == 0 && wd != 1 || len(days) > 0 && wd != days[0] {
				continue
			}
		default:
			if len(days) > 0 && !slices.Contains(days, wd) {
				continue
			}
		}
		return d
	}
	return after.AddDate(1, 0, 0)
}

func repResources() {
	kinds := []string{}
	for _, m := range Menu {
		if k, ok := strings.CutPrefix(m.Path, "/reports/"); ok && repShapes[k] != nil {
			kinds = append(kinds, k)
		}
	}
	define(&Resource{Name: "report_mails", Label: "Reports by email", One: "report by email", Table: "report_mails", View: "reports.mail", Edit: "reports.mail", Search: []string{"name"}, Order: "t.name,t.id", Empty: "Let a report arrive by itself, for example the calls of yesterday every morning.",
		Extra: "(SELECT o.name FROM own_reports o WHERE o.id=t.report_id) AS report_name,(SELECT b.name FROM report_boards b WHERE b.id=t.board_id) AS board_name,(SELECT u.name FROM users u WHERE u.id=t.owner_id) AS owner,ARRAY(SELECT u.name FROM users u WHERE u.id=ANY(t.people) ORDER BY u.name) AS people_names",
		Fields: []Field{f("name", "Name", "text").R().L(), f("what", "What", "enum").E("module", "own", "board").D("module").R(), f("kind", "Report", "enum").E(kinds...).When("what=module"), f("report_id", "Own report", "int").When("what=own"), f("board_id", "Dashboard", "int").When("what=board"),
			f("period", "Which time", "enum").E(repPeriods[:len(repPeriods)-1]...).H("Leave it empty to use the time of the report itself."), f("every", "How often", "enum").E("day", "week", "month").D("day").R().L(), f("days", "On these days", "ints").D([]int{}), f("month_day", "Day of the month", "int").D(1).B(1, 31), f("at", "At", "time").D("08:00").R().L(),
			f("people", "To these people", "ints").To("users").D([]int{}), f("emails", "To other addresses", "tags").D([]string{}), f("note", "Words above the report", "long"), f("file", "With a file", "enum").E("none", "csv", "xlsx").D("none").R(), f("ai_words", "Some sentences by the AI on top", "bool").D(false).Only("mod:ai").H("The AI says what stands out. Each email costs one AI answer."), f("skip_empty", "Only when there is something to report", "bool").D(false), f("active", "On", "bool").D(true).L(),
			f("next_at", "Next time", "ts").RO().L(), f("last_at", "Last time", "ts").RO().L(), f("state", "Last result", "text").RO(), f("error", "Problem", "text").RO(), f("sent", "Emails sent", "int").RO()},
		Before: func(h *hook) error {
			ctx := h.R.Context()
			if _, ok := h.Vals["what"]; !h.New && !ok { // who changes anything needs the right to the report itself
				var what string
				if err := h.Tx.QueryRow(ctx, "SELECT what FROM report_mails WHERE id=$1", h.Row).Scan(&what); err != nil {
					return err
				}
				h.Vals["what"] = what
			}
			_, people0 := h.Vals["people"]
			_, emails0 := h.Vals["emails"]
			h.together("report_mails", "what", "kind", "report_id", "board_id", "people", "emails")
			switch h.str("what") {
			case "module":
				if m, ok := reportModule[h.str("kind")]; !ok {
					return badField("kind", "Choose a report.")
				} else if !h.ID.moduleOn(m) {
					return badField("kind", "This report needs a part of the system that your company does not have.")
				}
				h.Vals["report_id"], h.Vals["board_id"] = nil, nil
			case "own", "board":
				key, table, seen, other := "report_id", "own_reports", repSeen, "board_id"
				if h.str("what") == "board" {
					key, table, seen, other = "board_id", "report_boards", repMine, "report_id"
				}
				var ok bool // nobody receives what they could not open
				if err := h.Tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM "+table+" t WHERE t.id=$4 AND "+seen+")", h.ID.repArgs(atoi(h.str(key)))...).Scan(&ok); err != nil {
					return err
				}
				if !ok {
					return badField(key, "Choose a report.")
				}
				h.Vals["kind"], h.Vals[other] = "", nil
			}
			var n int
			var bad *string
			emails, people := wordsOf(h.str("emails")), []int64{}
			for _, x := range wordsOf(h.str("people")) {
				people = append(people, atoi(x))
			}
			if err := h.Tx.QueryRow(ctx, "SELECT count(*) FROM users WHERE id=ANY($1) AND status='active' AND client_id IS NULL", people).Scan(&n); err != nil {
				return err
			}
			for _, x := range emails {
				if _, err := mail.Address(x); err != nil {
					bad = &x
				}
			}
			if bad != nil {
				return badField("emails", "“"+*bad+"” is not an email address.")
			}
			if n+len(emails) == 0 {
				return badField("people", "Choose who receives it.")
			}
			if !people0 { // read only
				delete(h.Vals, "people")
			}
			if !emails0 {
				delete(h.Vals, "emails")
			}
			if n+len(emails) > 50 {
				return badField("people", "At most 50 people can receive one report.")
			}
			return nil
		},
		After: func(h *hook) error { // the report is made with the rights of the person who set it up last
			ctx := h.R.Context()
			var m repMail
			if err := h.Tx.QueryRow(ctx, "SELECT every,days,month_day,to_char(at,'HH24:MI') FROM report_mails WHERE id=$1", h.Row).Scan(&m.Every, &m.Days, &m.MonthDay, &m.At); err != nil {
				return err
			}
			slices.Sort(m.Days)
			next := nextMail(m.Every, m.Days, m.MonthDay, m.At, time.Now().In(hours.Zone(h.S.zone(ctx, h.ID.Company))))
			_, err := h.Tx.Exec(ctx, "UPDATE report_mails SET owner_id=nullif($2,0),next_at=$3,fails=0,error='',days=$4 WHERE id=$1", h.Row, h.ID.User, next, m.Days)
			return err
		}})
}

// wordsOf reads a list, as JSON when it was sent, or as {a,b} when it comes from the table.
func wordsOf(v string) []string {
	l := []string{}
	if strings.HasPrefix(v, "[") {
		var raw []any
		json.Unmarshal([]byte(v), &raw)
		for _, x := range raw {
			if f, ok := x.(float64); ok {
				x = int64(f)
			}
			l = append(l, fmt.Sprint(x))
		}
		return l
	}
	for _, x := range strings.Split(strings.Trim(v, "{}"), ",") {
		if x = strings.Trim(x, `"`); x != "" {
			l = append(l, x)
		}
	}
	return l
}

func (s *Server) repMailTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT "+repMailCols+" WHERE m.active AND m.next_at<=now() AND c.status IN ('active','trial') AND NOT (c.status='trial' AND coalesce(c.trial_ends_at<now(),false)) ORDER BY m.next_at LIMIT 50")
	if err != nil {
		slog.Error("reports by email", "err", err)
		return
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[repMail])
	if err != nil {
		slog.Error("reports by email", "err", err)
		return
	}
	for i := range l {
		m := &l[i]
		c, stop := context.WithTimeout(ctx, 2*time.Minute)
		n, state, err := s.repMailSend(c, m, nil)
		stop()
		next := nextMail(m.Every, m.Days, m.MonthDay, m.At, time.Now().In(hours.Zone(m.Zone)))
		why := ""
		if err != nil {
			state, why = "failed", problemWords(err)
			if m.Fails++; m.Fails < 3 && next.After(time.Now().Add(time.Hour)) { // the mail server or the database may come back
				next = time.Now().Add(time.Duration(m.Fails*10) * time.Minute)
			} else {
				m.Fails = 0
			}
		} else {
			m.Fails = 0
		}
		if _, err = s.DB.Sys.Exec(ctx, "UPDATE report_mails SET next_at=$2,last_at=now(),state=$3,error=$4,fails=$5,sent=sent+$6 WHERE id=$1 AND next_at=$7", m.ID, next, state, why, m.Fails, n, m.Next); err != nil {
			slog.Error("reports by email", "err", err)
		}
		s.changed("report_mails", m.Company)
	}
}

func problemWords(err error) string {
	var e *Err
	if errors.As(err, &e) {
		return e.Message
	}
	if errors.Is(err, errNoMail) {
		return "No mail server is set up."
	}
	slog.Error("reports by email", "err", err)
	return "Something went wrong. It is tried again."
}

// repMailMake builds the report with the rights of the person who set it up.
func (s *Server) repMailMake(ctx context.Context, m *repMail, id *Ident) (l []repSheet, link string, err error) {
	if !id.Can("reports.mail") || !id.Can("reports.view") {
		return nil, "", &Err{403, "forbidden", "The person who set this up may not send reports any more. Open it and save it again.", ""}
	}
	one := func(n int64) error {
		name, d, err := s.repDefOf(ctx, id, n)
		if err != nil {
			return err
		}
		if m.Period != "" {
			d.Period, d.From, d.To = m.Period, "", ""
		}
		o, err := s.repRun(ctx, id, d, nil, 20000)
		if err != nil {
			return err
		}
		l = append(l, o.sheet(name, hours.Zone(m.Zone)))
		return nil
	}
	switch m.What {
	case "module":
		period := m.Period
		if period == "" || period == "all" {
			period = map[string]string{"week": "last_week", "month": "last_month"}[m.Every]
		}
		l, err = s.moduleSheets(ctx, id, m.Kind, first(period, "yesterday"), "", "")
		link = "/reports/" + m.Kind
	case "own":
		err = one(m.Report)
		link = "/own-reports/" + itoa(m.Report)
	case "board":
		var raw []byte
		if err = s.DB.Tenant(ctx, id.Company, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, "SELECT t.items FROM report_boards t WHERE t.id=$4 AND "+repMine, id.repArgs(m.Board)...).Scan(&raw)
		}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				err = notFound()
			}
			return
		}
		var items []boardItem
		if err = json.Unmarshal(raw, &items); err != nil {
			return
		}
		for _, x := range items {
			if e := one(x.ID); e != nil && e != repOff { // a module that was switched off does not stop the rest
				var known *Err
				if !errors.As(e, &known) {
					return nil, "", e
				}
				l = append(l, repSheet{Title: "A report could not be made", Sub: known.Message, Zone: time.UTC})
			}
		}
		link = "/dashboards/" + itoa(m.Board)
	}
	return l, strings.TrimRight(s.Cfg.PublicURL, "/") + link, err
}

func (s *Server) repMailSend(ctx context.Context, m *repMail, only *Ident) (n int, state string, err error) {
	id, err := s.loadIdent(ctx, m.Owner)
	if err != nil || id.Company != m.Company && !id.Super {
		return 0, "", &Err{403, "forbidden", "The person who set this up cannot sign in any more. Open it and save it again.", ""}
	}
	id.Company = m.Company
	if only != nil {
		id = only
	}
	l, link, err := s.repMailMake(ctx, m, id)
	if err != nil {
		return 0, "", err
	}
	if m.SkipEmpty && only == nil && !slices.ContainsFunc(l, func(x repSheet) bool { return !x.empty() }) {
		return 0, "empty", nil
	}
	mails := outMail{Company: m.Company, Kind: "report", Subject: m.Name}
	if len(l) > 0 {
		mails.Subject += ", " + l[0].Sub
	}
	if m.File != "none" {
		b, mime, err := fileFor(m.File, l)
		if err != nil {
			return 0, "", err
		}
		if len(b) > 8<<20 {
			return 0, "", &Err{422, "large", "The file is too large for an email. Choose a shorter time.", ""}
		}
		mails.Attach = []mailData{{fileName(m.Name) + "." + m.File, mime, b}}
	}
	var t strings.Builder
	note := m.Note
	if m.AIWords && id.moduleOn("ai") {
		if w := s.reportWords(ctx, m.Company, m.Owner, m.Name, l); w != "" {
			note = strings.TrimSpace(w + "\n\n" + note)
		}
	}
	if note != "" {
		t.WriteString(note + "\n")
	}
	for i := range l {
		l[i].text(&t)
	}
	foot := "You receive this because " + id.Name + " set up “" + m.Name + "” for you."
	mails.Text = strings.TrimSpace(t.String()) + "\n\n" + foot
	mails.HTML, mails.Button, mails.Link = reportHTML(m.CompanyName, m.Name, note, link, foot, l), "Open in the panel", link
	type to struct {
		ID    int64
		Email string
	}
	people := []to{}
	if only != nil {
		people = []to{{only.User, only.Email}}
	} else {
		rows, err := s.DB.Sys.Query(ctx, "SELECT id,email FROM users WHERE company_id=$1 AND id=ANY($2) AND status='active' AND client_id IS NULL ORDER BY id", m.Company, m.People)
		if err != nil {
			return 0, "", err
		}
		if people, err = pgx.CollectRows(rows, pgx.RowToStructByPos[to]); err != nil {
			return 0, "", err
		}
		for _, e := range m.Emails {
			people = append(people, to{0, e})
		}
	}
	done := map[string]bool{}
	for _, p := range people {
		if k := strings.ToLower(p.Email); done[k] {
			continue
		} else {
			done[k] = true
		}
		x := mails
		x.To, x.User = p.Email, p.ID
		if only == nil && m.Next != nil { // a second try does not reach those who have it already
			x.Once = fmt.Sprintf("report:%d:%d:%s", m.ID, m.Next.Unix(), strings.ToLower(p.Email))
		}
		if err = s.mail(ctx, x); err != nil {
			return n, "", err
		}
		n++
	}
	return n, "sent", nil
}

func (s *Server) repMailOf(r *http.Request, id *Ident) (*repMail, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Sys.Query(r.Context(), "SELECT "+repMailCols+" WHERE m.id=$1 AND m.company_id=$2", n, id.Company)
	if err != nil {
		return nil, err
	}
	m, err := pgx.CollectOneRow(rows, pgx.RowToStructByPos[repMail])
	if errors.Is(err, pgx.ErrNoRows) {
		err = notFound()
	}
	return &m, err
}

// repMailNow sends the report at once: to the person who asks, or to everybody.
func (s *Server) repMailNow(r *http.Request, id *Ident) (any, error) {
	var in struct{ All bool }
	if err := body(r, &in); err != nil {
		return nil, err
	}
	m, err := s.repMailOf(r, id)
	if err != nil {
		return nil, err
	}
	if !s.limits.ok("repmail:"+itoa(id.Company), 30, time.Hour) {
		return nil, &Err{429, "slow_down", "Too many emails at once. Try again in an hour.", ""}
	}
	only := id
	if in.All {
		only, m.Next = nil, nil
	}
	n, state, err := s.repMailSend(r.Context(), m, only)
	if err != nil {
		if errors.Is(err, errNoMail) {
			return nil, conflict("No mail server is set up. Add one under Mail server.")
		}
		return nil, err
	}
	if in.All && state == "sent" {
		s.DB.Sys.Exec(r.Context(), "UPDATE report_mails SET last_at=now(),state='sent',error='',sent=sent+$2 WHERE id=$1", m.ID, n)
		s.audit(r, id, "send", "report_mails", m.ID, M{"people": n})
	}
	return M{"sent": n, "state": state, "to": map[bool]string{true: "", false: id.Email}[in.All]}, nil
}

func (s *Server) repMailLook(r *http.Request, id *Ident) (any, error) {
	m, err := s.repMailOf(r, id)
	if err != nil {
		return nil, err
	}
	l, link, err := s.repMailMake(r.Context(), m, id)
	if err != nil {
		return nil, err
	}
	sub := m.Name
	if len(l) > 0 {
		sub += ", " + l[0].Sub
	}
	if m.AIWords && id.moduleOn("ai") { // this look costs nothing
		m.Note = strings.TrimSpace("(Here the AI says what stands out.)\n\n" + m.Note)
	}
	return M{"subject": sub, "html": reportHTML(m.CompanyName, m.Name, m.Note, link, "You receive this because "+id.Name+" set up “"+m.Name+"” for you.", l)}, nil
}

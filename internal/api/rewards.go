package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	std "maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
)

// Rewards. Customers collect points for orders and other things and take gifts for them. The points of an order
// wait until it can not come back any more, and every change is a line in reward_moves.

const rewardEdit = "outreach.edit|meta.edit"

// rewardWay is something besides orders that brings points. SQL gives contact_id, at and ref for company $1.
type rewardWay struct {
	Key, Name, Help, Module string
	Points, Most            int
	SQL                     string
}

var rewardWays = []rewardWay{
	{"join", "Joins the program", "Once.", "", 100, 1, "SELECT contact_id,joined_at AS at,contact_id::text AS ref FROM reward_members WHERE company_id=$1"},
	{"first", "First order", "Extra points, as soon as those of the order count.", "", 200, 1, "SELECT contact_id,min(good_at) AS at,contact_id::text AS ref FROM reward_moves WHERE company_id=$1 AND kind='order' AND state='good' GROUP BY 1"},
	{"birthday", "Has a birthday", "The customer writes the day on their page once.", "", 200, 1, "SELECT contact_id,d::timestamptz AS at,contact_id||':'||extract(year FROM d) AS ref FROM (SELECT contact_id,(birthday+make_interval(years=>(extract(year FROM now())-extract(year FROM birthday))::int))::date AS d FROM reward_members WHERE company_id=$1 AND birthday IS NOT NULL AND birthday_at<date_trunc('year',now())+(birthday-date_trunc('year',birthday))-interval '7 days') x WHERE d<=now() AND d>now()-interval '7 days'"},
	{"review", "Writes a review", "For every review of something they bought, also a bad one. The website says that it brought points.", "", 50, 5, "SELECT contact_id,at,id::text AS ref FROM reviews WHERE company_id=$1 AND bought AND answer_id IS NOT NULL AND contact_id IS NOT NULL"},
	{"survey", "Answers a survey", "For every answer, happy or not.", "", 20, 4, "SELECT contact_id,done_at AS at,id::text AS ref FROM survey_answers WHERE company_id=$1 AND complete AND contact_id IS NOT NULL"},
	{"news", "Confirms the email address", "When you ask people to confirm that they want your emails.", "outreach", 50, 1, "SELECT id,email_on_at,id::text FROM contacts WHERE company_id=$1 AND email_on_at IS NOT NULL AND email_off_at IS NULL"},
	{"profile", "Tells you about themselves", "Phone number, email, city and birthday are known.", "", 50, 1, "SELECT k.id,now(),k.id::text FROM contacts k JOIN reward_members m ON m.contact_id=k.id WHERE k.company_id=$1 AND k.phone<>'' AND k.email<>'' AND k.city<>'' AND m.birthday IS NOT NULL"},
}

func rewardWayOf(key string) *rewardWay {
	if i := slices.IndexFunc(rewardWays, func(w rewardWay) bool { return w.Key == key }); i >= 0 {
		return &rewardWays[i]
	}
	return nil
}

var rewardTells = []string{"joined", "earned", "level", "expiring", "friend"}

func rewardResources() {
	again := func(h *hook) error {
		_, err := h.S.DB.Sys.Exec(h.R.Context(), "UPDATE reward_setup SET run_at=NULL WHERE company_id=$1", h.ID.Company)
		return err
	}
	const see = "outreach.view|meta.edit|rewards.give"
	define(&Resource{Name: "reward_levels", Module: mktMod, Label: "Levels", One: "level", Table: "reward_levels", View: see, Edit: rewardEdit, Search: []string{"name"}, Order: "t.starts", Empty: "Customers who buy more climb higher.",
		Extra:  "(SELECT count(*) FROM reward_members m WHERE m.level_id=t.id) AS people",
		Fields: []Field{f("name", "Name", "text").R().L(), f("starts", "Starts at", "num").D(0).B(0, 1e11).L(), f("times", "Points times", "num").D(1).B(0, 20).L(), f("bonus", "Points when somebody gets there", "int").D(0).B(0, 1000000).L(), f("perks", "What else they get", "long")},
		Done:   again})
	define(&Resource{Name: "reward_ways", Module: mktMod, Label: "Ways to get points", One: "way", Table: "reward_ways", View: see, Edit: rewardEdit, Order: "t.id",
		Fields: []Field{f("act", "What", "text").R().O().L(), f("points", "Points", "int").D(50).B(1, 1000000).L(), f("at_most", "At most so often in a year", "int").D(1).B(1, 1000).L(), f("enabled", "On", "bool").D(true).L()},
		Before: func(h *hook) error {
			if w := rewardWayOf(h.str("act")); h.New && (w == nil || w.Module != "" && !h.ID.moduleOn(w.Module)) {
				return badField("act", "Choose what brings points.")
			}
			return nil
		}, Done: again})
	define(&Resource{Name: "reward_gifts", Module: mktMod, Label: "Gifts", One: "gift", Table: "reward_gifts", View: see, Edit: rewardEdit, Search: []string{"name"}, Order: "t.points,t.id", Empty: "Say what customers get for their points.",
		Extra: "(SELECT count(*) FROM reward_moves m WHERE m.gift_id=t.id AND m.kind='gift' AND m.state='good') AS taken",
		Fields: []Field{f("name", "Name", "text").R().L(), f("note", "More about it", "long"), f("points", "Costs", "int").R().B(1, 10000000).L(), f("coupon_id", "Coupon", "ref").To("coupons").L(), f("by_hand", "Somebody hands it over", "bool").D(false).L(),
			f("level_id", "Only from level", "ref").To("reward_levels").L(), f("at_most", "At most so often for one person", "int").D(0).B(0, 1000), f("enabled", "On", "bool").D(true).L()},
		Before: func(h *hook) error {
			h.together("reward_gifts", "coupon_id", "by_hand")
			hand := h.str("by_hand") == "true"
			c := atoi(h.str("coupon_id"))
			if _, ok := h.Vals["by_hand"]; !ok && !h.New {
				return nil // only something else changes
			}
			if hand && c != 0 {
				h.Vals["coupon_id"] = nil
			} else if !hand && c == 0 {
				return badField("coupon_id", "Choose a coupon, or say that somebody hands it over.")
			}
			if hand {
				return nil
			}
			return ownCodes(h, "coupon_id", c)
		}})
	define(&Resource{Name: "reward_members", Module: mktMod, Label: "Members", One: "member", Table: "reward_members", View: see, Edit: rewardEdit, NoCreate: true, NoDelete: true, Search: []string{"friend_code"}, Order: "t.balance DESC,t.id", Empty: "Customers appear here with their first order, or when they join.",
		Find: []string{"(SELECT concat_ws(' ',k.name,k.phone,k.email) FROM contacts k WHERE k.id=t.contact_id)"},
		Fields: []Field{f("contact_id", "Customer", "ref").To("contacts").RO().L(), f("level_id", "Level", "ref").To("reward_levels").RO().L(), f("balance", "Points", "int").RO().L(), f("waiting", "Still waiting", "int").RO().L(), f("earned", "Earned in all", "int").RO().L(), f("counts", "Counts for the level", "num").RO(),
			f("last_at", "Last change", "ts").RO().L(), f("joined_at", "Since", "ts").RO().L(), f("birthday", "Birthday", "date").RO(), f("source", "Came from", "text").RO(), f("blocked", "Stopped", "bool").RO().L(), f("blocked_why", "Why", "text").RO()}})
	define(&Resource{Name: "reward_moves", Module: mktMod, Label: "Points history", One: "line", Table: "reward_moves", View: see, Edit: rewardEdit, NoCreate: true, NoDelete: true, Search: []string{"note", "code"}, Order: "t.at DESC,t.id DESC", Empty: "Every change of points is written down here.",
		Find:  []string{"(SELECT concat_ws(' ',k.name,k.phone,k.email) FROM contacts k WHERE k.id=t.contact_id)"},
		Marks: map[string]string{"open": "t.open", "hand": "t.kind='hand'"}, Flags: [][2]string{{"open", "Gifts to hand over"}, {"hand", "Changed by hand"}},
		Fields: []Field{f("at", "When", "ts").RO().L(), f("contact_id", "Customer", "ref").To("contacts").RO().L(), f("kind", "What", "enum").E("order", "back", "way", "friend", "level", "gift", "hand", "expired").RO().L(), f("points", "Points", "int").RO().L(), f("state", "State", "enum").E("waiting", "held", "good", "gone").RO().L(),
			f("note", "Note", "text").RO().L(), f("user_id", "By", "ref").To("users").RO().L(), f("good_at", "Counts from", "ts").RO(), f("amount", "Amount", "num").RO(), f("code", "Code", "text").RO(), f("act", "For", "text").RO(), f("open", "To hand over", "bool").RO()}})
	define(&Resource{Name: "reward_friends", Module: mktMod, Label: "Friends", One: "friend", Table: "reward_friends", View: see, Edit: rewardEdit, NoCreate: true, NoDelete: true, Search: []string{"code"}, Order: "t.at DESC,t.id DESC", Empty: "Everybody whom a customer brings appears here.",
		Find:  []string{"(SELECT concat_ws(' ',k.name,k.phone,k.email) FROM contacts k WHERE k.id=t.contact_id)", "(SELECT concat_ws(' ',k.name,k.phone,k.email) FROM contacts k WHERE k.id=t.friend_id)"},
		Marks: map[string]string{"check": "t.signs<>'{}' AND t.looked_at IS NULL AND t.state='ordered'"}, Flags: [][2]string{{"check", "Look at it"}},
		Fields: []Field{f("at", "When", "ts").RO().L(), f("contact_id", "Brought by", "ref").To("contacts").RO().L(), f("friend_id", "Friend", "ref").To("contacts").RO().L(), f("state", "State", "enum").E("open", "ordered", "good", "refused").RO().L(), f("amount", "Order", "num").RO().L(), f("signs", "What looks odd", "json").RO().L(), f("why", "Why", "text").RO().L(),
			f("code", "Code", "text").RO(), f("ordered_at", "Ordered", "ts").RO(), f("good_at", "Counts since", "ts").RO(), f("looked_at", "Looked at", "ts").RO(), f("looked_by", "By", "ref").To("users").RO()}})
}

// ownCodes refuses a coupon with one code for everybody: people would pass it on.
func ownCodes(h *hook, field string, coupon int64) error {
	var kind string
	if h.Tx.QueryRow(h.R.Context(), "SELECT kind FROM coupons WHERE id=$1", coupon).Scan(&kind) != nil {
		return badField(field, "This coupon does not exist any more.")
	}
	if kind == "shared" {
		return badField(field, "Choose a coupon with an own code for each person.")
	}
	return nil
}

type rewardSetup struct {
	Company                        int64
	On                             bool
	Code, Name, Unit, Intro, Terms string
	Per                            float64
	Points                         int
	Auto                           bool
	Since                          time.Time
	Wait, Blind, Months, Warn      int
	By                             string
	LevelMonths, HandMost          int
	FriendOn                       bool
	FriendPoints                   int
	FriendCoupon                   *int64
	FriendMin                      float64
	FriendMost                     int
	FriendWords, Shop              string
	Tell                           []string
	Money, Zone                    string
	Live                           bool
}

func (s *Server) rewardsOf(ctx context.Context, where string, args ...any) (*rewardSetup, error) {
	rows, err := s.DB.Sys.Query(ctx, `SELECT r.company_id,r.enabled,r.code,r.name,r.unit,r.intro,r.terms,r.per_amount::float8,r.per_points,r.auto,r.since,r.wait_days,r.blind_days,r.expire_months,r.warn_days,r.level_by,r.level_months,r.hand_most,
		r.friend_on,r.friend_points,r.friend_coupon_id,r.friend_min::float8,r.friend_most,r.friend_words,r.shop_url,r.tell,coalesce(nullif(c.settings->>'currency',''),'USD'),c.timezone,c.status IN ('active','trial') AND c.modules && '{meta,outreach}' FROM reward_setup r JOIN companies c ON c.id=r.company_id WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	v, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[rewardSetup])
	return &v, err
}

// ── counting ──

func (s *Server) rewardsTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, `SELECT r.company_id FROM reward_setup r JOIN companies c ON c.id=r.company_id WHERE r.enabled AND c.status IN ('active','trial') AND c.modules && '{meta,outreach}' AND (r.run_at IS NULL OR r.run_at<now()-interval '15 minutes') ORDER BY r.run_at NULLS FIRST LIMIT 20`)
	if err != nil {
		slog.Error("rewards", "err", err)
		return
	}
	for _, c := range must(pgx.CollectRows(rows, pgx.RowTo[int64])) {
		s.rewardsRun(ctx, c)
	}
}

// rewardEvents are followed by a new count within seconds.
var rewardEvents = regexp.MustCompile(`^(order\.|chat_order\.|deal\.|parcel\.|survey\.answered|review\.received|coupon\.used|email\.confirmed|consent\.)`)

func (s *Server) touchRewards(ctx context.Context, company int64) {
	s.DB.Sys.Exec(ctx, "UPDATE reward_setup SET run_at=NULL WHERE company_id=$1 AND enabled AND run_at IS NOT NULL", company)
}

type rewardNews struct {
	Contact int64
	What    string // joined, earned, level, expiring, friend
	Points  int
	More    M
}

const rewardGood = "CASE e.state WHEN 'good' THEN e.end_at+make_interval(days=>$3::int) ELSE CASE WHEN $4::int>0 THEN e.at+make_interval(days=>$4::int) END END"

// rewardsRun brings the points of a company up to date with what happened. It can run as often as you like: every line has a key.
func (s *Server) rewardsRun(ctx context.Context, company int64) {
	u, err := s.rewardsOf(ctx, "r.company_id=$1", company)
	if err != nil {
		return
	}
	var news []rewardNews
	// A program that starts today does not write to everybody about the orders of last year.
	quiet := false
	err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		exec := func(q string, args ...any) error { _, err := tx.Exec(ctx, q, args...); return err }
		tell := func(what string, q string, args ...any) error { // the query gives a contact, points and words
			rows, err := tx.Query(ctx, q, args...)
			if err != nil {
				return err
			}
			l, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (n rewardNews, err error) {
				var word string
				n.What = what
				err = r.Scan(&n.Contact, &n.Points, &word)
				n.More = M{"word": word}
				return n, err
			})
			news = append(news, l...)
			return err
		}
		if err := exec("SELECT pg_advisory_xact_lock(7703,$1::int)", company); err != nil {
			return err
		}
		// First, so that a change while this runs is counted again.
		if err := exec("UPDATE reward_setup SET run_at=now() WHERE company_id=$1", company); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, "SELECT NOT counted FROM reward_setup WHERE company_id=$1", company).Scan(&quiet); err != nil {
			return err
		}
		if err := exec(`CREATE TEMP TABLE sold ON COMMIT DROP AS SELECT e.sale,e.contact_id,e.at,e.state,e.end_at,e.address,e.numbers,round(coalesce(e.amount,0)*coalesce((SELECT per_base FROM currencies WHERE code=$2)/nullif(c.per_base,0),1),2) AS amount
			FROM sale_states($1) e LEFT JOIN currencies c ON c.code=e.currency JOIN contacts k ON k.id=e.contact_id AND k.company_id=$1`, company, u.Money); err != nil {
			return err
		}
		if err := exec("CREATE INDEX ON sold(sale); CREATE INDEX ON sold(contact_id); ANALYZE sold"); err != nil {
			return err
		}
		if u.Auto {
			if err := tell("joined", `INSERT INTO reward_members(company_id,contact_id,friend_code,source,joined_at) SELECT $1,contact_id,`+friendCode+`,'order',min(at) FROM sold WHERE at>=$2 AND state<>'gone' GROUP BY contact_id ON CONFLICT (contact_id) DO NOTHING RETURNING contact_id,0,'order'`, company, u.Since); err != nil {
				return err
			}
		}
		// Orders: new ones, and those that changed while their points still wait.
		if err := exec(`INSERT INTO reward_moves(company_id,contact_id,key,kind,points,state,at,good_at,amount,times)
			SELECT $1,e.contact_id,'s:'||e.sale,'order',floor(floor(e.amount/$5::numeric)*$6::int*coalesce(l.times,1)),'waiting',e.at,`+rewardGood+`,e.amount,coalesce(l.times,1) FROM sold e JOIN reward_members m ON m.contact_id=e.contact_id AND NOT m.blocked LEFT JOIN reward_levels l ON l.id=m.level_id
				WHERE e.state<>'gone' AND e.at>=$2 AND ($7 OR e.at>=m.joined_at-interval '1 hour') AND floor(floor(e.amount/$5::numeric)*$6::int*coalesce(l.times,1))>0
			ON CONFLICT (company_id,key) WHERE key<>'' DO UPDATE SET state='waiting',contact_id=excluded.contact_id,amount=excluded.amount,good_at=excluded.good_at,points=floor(floor(excluded.amount/$5::numeric)*$6::int*reward_moves.times)
				WHERE reward_moves.state='waiting' AND (reward_moves.amount,reward_moves.good_at,reward_moves.contact_id) IS DISTINCT FROM (excluded.amount,excluded.good_at,excluded.contact_id) OR reward_moves.state='gone'`,
			company, u.Since, u.Wait, u.Blind, u.Per, u.Points, u.Auto); err != nil {
			return err
		}
		// Cancelled, sent back, or not a sale any more: the points go, also when they counted already.
		if err := exec(`UPDATE reward_moves v SET state='gone' WHERE v.company_id=$1 AND v.kind='order' AND v.state='waiting' AND NOT EXISTS (SELECT 1 FROM sold e WHERE 's:'||e.sale=v.key AND e.state<>'gone')`, company); err != nil {
			return err
		}
		if err := exec(`INSERT INTO reward_moves(company_id,contact_id,key,kind,points,good_at,amount) SELECT $1,v.contact_id,'b'||substr(v.key,2),'back',-v.points,now(),-v.amount FROM reward_moves v
			WHERE v.company_id=$1 AND v.kind='order' AND v.state='good' AND NOT EXISTS (SELECT 1 FROM sold e WHERE 's:'||e.sale=v.key AND e.state<>'gone') ON CONFLICT (company_id,key) WHERE key<>'' DO UPDATE SET state='good',at=now() WHERE reward_moves.state='gone'`, company); err != nil {
			return err
		}
		if err := exec(`UPDATE reward_moves b SET state='gone' FROM sold e WHERE b.company_id=$1 AND b.kind='back' AND b.state='good' AND b.key='b:'||e.sale AND e.state<>'gone'`, company); err != nil {
			return err
		}
		if err := s.friendsRun(ctx, tx, u); err != nil {
			return err
		}
		// What waited long enough counts now.
		if err := tell("earned", `WITH g AS (UPDATE reward_moves v SET state='good',told=true WHERE v.company_id=$1 AND v.state='waiting' AND v.good_at<=now() AND EXISTS (SELECT 1 FROM reward_members m WHERE m.contact_id=v.contact_id AND NOT m.blocked) RETURNING v.contact_id,v.points,v.kind)
			SELECT contact_id,sum(points)::int,'order' FROM g WHERE kind='order' GROUP BY 1`, company); err != nil {
			return err
		}
		if err := tell("friend", `WITH g AS (UPDATE reward_friends f SET state='good',good_at=now() FROM reward_moves v WHERE f.company_id=$1 AND f.state='ordered' AND v.company_id=$1 AND v.key='f:'||f.id AND v.state='good' RETURNING f.contact_id,v.points,f.friend_id)
			SELECT g.contact_id,g.points,coalesce(k.name,'') FROM g LEFT JOIN contacts k ON k.id=g.friend_id`, company); err != nil {
			return err
		}
		if err := s.waysRun(ctx, tx, u, tell); err != nil {
			return err
		}
		// Points that nobody uses end, but never without a warning before.
		if u.Months > 0 {
			if err := rewardSums(ctx, tx, u, nil); err != nil { // an order that counts since a moment ago keeps the points
				return err
			}
			const idle = "company_id=$1 AND balance>0 AND last_at<now()-make_interval(months=>$2::int)"
			if err := exec("UPDATE reward_members SET warned_at=NULL WHERE company_id=$1 AND warned_at<last_at", company); err != nil {
				return err
			}
			if u.Warn > 0 {
				if err := tell("expiring", "UPDATE reward_members SET warned_at=now() WHERE company_id=$1 AND balance>0 AND NOT blocked AND warned_at IS NULL AND last_at<now()-make_interval(months=>$2::int)+make_interval(days=>$3::int) RETURNING contact_id,balance,greatest(last_at+make_interval(months=>$2::int),now()+make_interval(days=>$3::int))::text", company, u.Months, u.Warn); err != nil {
					return err
				}
			}
			if err := exec("INSERT INTO reward_moves(company_id,contact_id,key,kind,points,good_at) SELECT $1,contact_id,'x:'||id||':'||now()::date,'expired',-balance,now() FROM reward_members WHERE "+idle+" AND ($3::int=0 OR warned_at<=now()-make_interval(days=>$3::int)) ON CONFLICT DO NOTHING", company, u.Months, u.Warn); err != nil {
				return err
			}
		}
		if err := rewardSums(ctx, tx, u, nil); err != nil {
			return err
		}
		// A higher level brings its points once a year.
		if err := tell("level", `WITH was AS (SELECT m.id,m.contact_id,m.level_id,o.starts AS old,(SELECT l.id FROM reward_levels l WHERE l.company_id=$1 AND l.starts<=m.counts ORDER BY l.starts DESC LIMIT 1) AS now FROM reward_members m LEFT JOIN reward_levels o ON o.id=m.level_id WHERE m.company_id=$1),
			c AS (UPDATE reward_members m SET level_id=was.now,level_at=now() FROM was WHERE m.id=was.id AND was.now IS DISTINCT FROM was.level_id RETURNING m.contact_id,was.now,was.old),
			b AS (INSERT INTO reward_moves(company_id,contact_id,key,kind,points,good_at,note) SELECT $1,c.contact_id,'l:'||l.id||':'||c.contact_id||':'||extract(year FROM now()),'level',l.bonus,now(),l.name FROM c JOIN reward_levels l ON l.id=c.now WHERE l.bonus>0 AND (c.old IS NULL OR l.starts>c.old) ON CONFLICT DO NOTHING RETURNING contact_id,points)
			SELECT c.contact_id,coalesce(b.points,0),l.name FROM c JOIN reward_levels l ON l.id=c.now LEFT JOIN b ON b.contact_id=c.contact_id WHERE l.starts>coalesce(c.old,0)`, company); err != nil {
			return err
		}
		if err := rewardSums(ctx, tx, u, nil); err != nil {
			return err
		}
		return exec("UPDATE reward_setup SET counted=true WHERE company_id=$1 AND NOT counted", company)
	})
	if err != nil {
		slog.Error("rewards", "company", company, "err", err)
		s.DB.Sys.Exec(ctx, "UPDATE reward_setup SET run_at=now() WHERE company_id=$1", company) // not at once again
		return
	}
	if quiet {
		news = slices.DeleteFunc(news, func(n rewardNews) bool { return n.What != "expiring" })
	}
	for _, n := range news {
		s.rewardTell(ctx, u, n)
	}
	s.changed("reward_members", company)
}

// friendCode is short enough to say on the phone.
const friendCode = "upper(translate(substr(replace(gen_random_uuid()::text,'-',''),1,9),'01','XY'))"

func (s *Server) waysRun(ctx context.Context, tx pgx.Tx, u *rewardSetup, tell func(what, q string, args ...any) error) error {
	rows, err := tx.Query(ctx, "SELECT act,points,at_most,since FROM reward_ways WHERE company_id=$1 AND enabled", u.Company)
	if err != nil {
		return err
	}
	type way struct {
		Act          string
		Points, Most int
		Since        time.Time
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[way])
	if err != nil {
		return err
	}
	for _, w := range l {
		d := rewardWayOf(w.Act)
		if d == nil {
			continue
		}
		since := w.Since
		if w.Act == "join" || w.Act == "first" { // also for those who are there from the start
			since = u.Since
		}
		if err = tell("earned", `WITH x AS (SELECT y.contact_id,y.at,y.ref,row_number() OVER (PARTITION BY y.contact_id,extract(year FROM y.at) ORDER BY y.at) AS n FROM (`+d.SQL+`) y(contact_id,at,ref) JOIN reward_members m ON m.contact_id=y.contact_id AND NOT m.blocked WHERE y.at>=$2::timestamptz-interval '1 day' AND y.at<=now())
			INSERT INTO reward_moves(company_id,contact_id,key,kind,act,points,at,good_at) SELECT $1,contact_id,'w:'||$3::text||':'||ref,'way',$3::text,$4::int,at,now() FROM x WHERE n<=$5::int ON CONFLICT DO NOTHING RETURNING contact_id,points,act`, u.Company, since, w.Act, w.Points, w.Most); err != nil {
			return err
		}
	}
	return nil
}

// friendsRun looks for the first order of everybody who was brought.
func (s *Server) friendsRun(ctx context.Context, tx pgx.Tx, u *rewardSetup) error {
	exec := func(q string, args ...any) error { _, err := tx.Exec(ctx, q, args...); return err }
	const theirs = "(e.contact_id=f.friend_id OR EXISTS (SELECT 1 FROM coupon_uses y WHERE y.code_id=f.code_id AND y.number<>'' AND y.number=ANY(e.numbers)))"
	const plain = `regexp_replace(lower(%s),'[^a-z0-9]','','g')`
	home := func(x string) string { return fmt.Sprintf(plain, x) }
	// Somebody who bought before is no new customer.
	if err := exec(`UPDATE reward_friends f SET state='refused',why='Was a customer before' WHERE f.company_id=$1 AND f.state='open' AND EXISTS (SELECT 1 FROM sold e WHERE e.contact_id=f.friend_id AND e.at<f.at AND e.state<>'gone')`, u.Company); err != nil {
		return err
	}
	if err := exec(`WITH n AS (SELECT DISTINCT ON (f.id) f.id,e.sale,e.amount,e.at,f.contact_id,e.contact_id AS buyer,e.address FROM reward_friends f JOIN sold e ON `+theirs+` AND e.at>=f.at AND e.state<>'gone' WHERE f.company_id=$1 AND f.state='open' AND e.amount>=$2 ORDER BY f.id,e.at)
		UPDATE reward_friends f SET state=CASE WHEN n.buyer=f.contact_id THEN 'refused' ELSE 'ordered' END,why=CASE WHEN n.buyer=f.contact_id THEN 'Ordered with the own link' ELSE '' END,sale=n.sale,amount=n.amount,ordered_at=n.at,
			signs=ARRAY(SELECT DISTINCT unnest(f.signs||CASE WHEN length(`+home("n.address")+`)>7 AND (EXISTS (SELECT 1 FROM sold o WHERE o.contact_id=f.contact_id AND `+home("o.address")+`=`+home("n.address")+`) OR EXISTS (SELECT 1 FROM contacts k WHERE k.id=f.contact_id AND k.address<>'' AND `+home("k.address||k.city")+`=`+home("n.address")+`)) THEN '{address}'::text[] ELSE '{}' END
				||CASE WHEN $3::int>0 AND (SELECT count(*) FROM reward_friends o WHERE o.contact_id=f.contact_id AND o.id<>f.id AND o.state IN ('ordered','good') AND o.ordered_at>n.at-interval '30 days')>=$3::int THEN '{many}'::text[] ELSE '{}' END)) FROM n WHERE n.id=f.id`, u.Company, u.FriendMin, u.FriendMost); err != nil {
		return err
	}
	if err := exec(`INSERT INTO reward_moves(company_id,contact_id,key,kind,points,state,at,good_at,amount,note) SELECT $1,f.contact_id,'f:'||f.id,'friend',$2::int,CASE WHEN f.signs<>'{}' AND f.looked_at IS NULL THEN 'held' ELSE 'waiting' END,f.ordered_at,`+rewardGood+`,f.amount,coalesce((SELECT name FROM contacts WHERE id=f.friend_id),'')
			FROM reward_friends f JOIN sold e ON e.sale=f.sale WHERE f.company_id=$1 AND f.state='ordered' AND $2::int>0 AND e.state<>'gone'
		ON CONFLICT (company_id,key) WHERE key<>'' DO UPDATE SET state=excluded.state,good_at=excluded.good_at WHERE reward_moves.state IN ('waiting','held') AND (reward_moves.state,reward_moves.good_at) IS DISTINCT FROM (excluded.state,excluded.good_at)`, u.Company, u.FriendPoints, u.Wait, u.Blind); err != nil {
		return err
	}
	if u.FriendPoints == 0 {
		if err := exec("UPDATE reward_friends f SET state='good',good_at=now() FROM sold e WHERE f.company_id=$1 AND f.state='ordered' AND e.sale=f.sale AND e.state='good'", u.Company); err != nil {
			return err
		}
	}
	// The friend sent it back: no points, or they go again.
	return exec(`WITH g AS (UPDATE reward_friends f SET state='refused',why='The order was cancelled or came back' WHERE f.company_id=$1 AND f.state IN ('ordered','good') AND f.sale<>'' AND NOT EXISTS (SELECT 1 FROM sold e WHERE e.sale=f.sale AND e.state<>'gone') RETURNING f.id),
		w AS (UPDATE reward_moves v SET state='gone' FROM g WHERE v.company_id=$1 AND v.key='f:'||g.id AND v.state IN ('waiting','held'))
		INSERT INTO reward_moves(company_id,contact_id,key,kind,points,good_at,note) SELECT $1,v.contact_id,'bf:'||g.id,'back',-v.points,now(),v.note FROM g JOIN reward_moves v ON v.company_id=$1 AND v.key='f:'||g.id AND v.state='good' ON CONFLICT DO NOTHING`, u.Company)
}

// rewardSums adds up the lines of all members, or of one.
func rewardSums(ctx context.Context, tx pgx.Tx, u *rewardSetup, contact any) error {
	counts := "coalesce(sum(v.amount) FILTER (WHERE v.state='good' AND v.kind IN ('order','back') AND NOT v.key LIKE 'bf:%' AND w.on_),0)"
	if u.By == "points" {
		counts = "coalesce(sum(v.points) FILTER (WHERE v.state='good' AND v.kind IN ('order','back','way','friend') AND w.on_),0)"
	}
	_, err := tx.Exec(ctx, `WITH n AS (SELECT m.id,coalesce(sum(v.points) FILTER (WHERE v.state='good'),0)::int AS balance,coalesce(sum(v.points) FILTER (WHERE v.state IN ('waiting','held')),0)::int AS waiting,coalesce(sum(v.points) FILTER (WHERE v.state='good' AND (v.points>0 OR v.kind='back')),0)::int AS earned,
			greatest(0,`+counts+`) AS counts,greatest(m.joined_at,max(coalesce(v.good_at,v.at)) FILTER (WHERE v.state='good' AND v.kind IN ('order','way','friend','gift','hand','level'))) AS last_at
			FROM reward_members m LEFT JOIN reward_moves v ON v.contact_id=m.contact_id AND v.company_id=$1 CROSS JOIN LATERAL (SELECT $2::int=0 OR v.at>now()-make_interval(months=>$2::int) AS on_) w WHERE m.company_id=$1 AND ($3::bigint IS NULL OR m.contact_id=$3) GROUP BY m.id)
		UPDATE reward_members m SET balance=n.balance,waiting=n.waiting,earned=n.earned,counts=n.counts,last_at=n.last_at FROM n WHERE m.id=n.id AND (m.balance,m.waiting,m.earned,m.counts,m.last_at) IS DISTINCT FROM (n.balance,n.waiting,n.earned,n.counts,n.last_at)`, u.Company, u.LevelMonths, contact)
	return err
}

// ── telling ──

func (s *Server) rewardLink(u *rewardSetup, code string) string {
	return s.site(u.Company) + "/rewards/" + code
}

func (s *Server) rewardTell(ctx context.Context, u *rewardSetup, n rewardNews) {
	var code, name, mail, level string
	var balance int
	if s.DB.Sys.QueryRow(ctx, "SELECT m.code,k.name,k.email,m.balance,coalesce((SELECT name FROM reward_levels WHERE id=m.level_id),'') FROM reward_members m JOIN contacts k ON k.id=m.contact_id WHERE m.contact_id=$1 AND m.company_id=$2", n.Contact, u.Company).Scan(&code, &name, &mail, &balance, &level) != nil {
		return
	}
	word, _ := n.More["word"].(string)
	out := M{"contact_id": n.Contact, "name": name, "points": n.Points, "balance": balance, "level": level, "link": s.rewardLink(u, code)}
	got := pointNum(n.Points) + " " + u.Unit
	var subject, text string
	switch n.What {
	case "joined":
		subject, text = "Welcome to "+u.Name, "from now on you collect "+u.Unit+" with every order. On your page you see how many you have, and what you get for them."
	case "earned":
		if out["for"] = word; word == "join" { // the welcome says enough
			s.Emit(u.Company, "reward.earned", out)
			return
		}
		subject, text = "You have "+got+" more", "thank you. "+upper(got)+" are now yours, "+pointNum(balance)+" in all. They wait for you on your page."
	case "level":
		subject, text = "You are now "+word, "you reached a new level: **"+word+"**."
		if n.Points > 0 {
			text += " You get " + got + " for it."
		}
	case "expiring":
		when := ""
		for _, f := range []string{"2006-01-02 15:04:05.999999-07", "2006-01-02 15:04:05-07"} {
			if t, err := time.Parse(f, word); err == nil {
				when = s.dayWords(ctx, u.Company, &t)
				out["until"] = t.UTC().Format(time.RFC3339)
				break
			}
		}
		subject, text = "Your "+u.Unit+" end on "+when, "you still have "+got+". They end on "+when+" if you do not use them or order again before."
	case "friend":
		out["friend"] = word
		subject, text = "A friend ordered: "+got+" for you", "thank you for bringing "+first(firstName(word), "a friend")+". You get "+got+" for it."
	}
	s.Emit(u.Company, map[string]string{"joined": "reward.joined", "earned": "reward.earned", "level": "reward.level", "expiring": "reward.expiring", "friend": "friend.ordered"}[n.What], out)
	if slices.Contains(u.Tell, n.What) {
		s.rewardMail(ctx, u, n.Contact, mail, subject, "Hello {{first_name}},\n\n"+text, "See my "+u.Unit, s.rewardLink(u, code), true)
	}
}

// rewardMail writes to a customer in the look of the company. Asked: they did not ask for it at this moment, so what they chose counts.
func (s *Server) rewardMail(ctx context.Context, u *rewardSetup, contact int64, to, subject, text, button, link string, unasked bool) error {
	if to == "" {
		return errors.New("no email address")
	}
	if unasked {
		var ok bool
		if s.DB.Sys.QueryRow(ctx, "SELECT wants(k,'email',NULL) AND k.email_off_at IS NULL FROM contacts k WHERE k.id=$1", contact).Scan(&ok); !ok {
			return errors.New("wants no emails")
		}
	}
	data, _ := json.Marshal(M{"contact_id": contact})
	vars, _ := s.eventVars(ctx, u.Company, data)
	o := &outreach{Company: u.Company, CompanyName: s.companyName(ctx, u.Company)}
	o.C.Blocks = []block{{Type: "text", Text: text}}
	if link != "" {
		o.C.Blocks = append(o.C.Blocks, block{Type: "button", Text: button, URL: link})
	}
	page, plain := s.outHTML(ctx, o, vars, contact, "", newLinks(s, o))
	err := s.mail(ctx, outMail{Company: u.Company, Kind: "outreach", To: to, Subject: cutRunes(subject, 200), Text: plain, HTML: page, Contact: contact})
	if err != nil && !errors.Is(err, errNoMail) {
		slog.Warn("email about rewards", "err", err)
	}
	return err
}

func pointNum(n int) string { return strings.TrimSuffix(cash(float64(n), ""), " ") }

// ── members, points by hand and gifts ──

// rewardJoin makes somebody a member, or finds them.
func (s *Server) rewardJoin(ctx context.Context, u *rewardSetup, contact int64, source string) (fresh bool, err error) {
	var id int64
	err = s.DB.Sys.QueryRow(ctx, "INSERT INTO reward_members(company_id,contact_id,friend_code,source) SELECT $1,k.id,"+friendCode+",$3 FROM contacts k WHERE k.id=$2 AND k.company_id=$1 ON CONFLICT (contact_id) DO NOTHING RETURNING id", u.Company, contact, source).Scan(&id)
	if db.NotFound(err) {
		return false, nil
	}
	if err == nil {
		s.touchRewards(ctx, u.Company)
	}
	return err == nil, err
}

// rewardLine writes one line for one member. It locks the member, so that nobody spends the same points twice.
func (s *Server) rewardLine(ctx context.Context, u *rewardSetup, contact int64, check func(tx pgx.Tx, balance int, blocked bool) (kind, act, key, note string, points int, more M, err error)) (id int64, balance int, err error) {
	err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		var blocked bool
		if err := tx.QueryRow(ctx, "SELECT balance,blocked FROM reward_members WHERE contact_id=$1 AND company_id=$2 FOR UPDATE", contact, u.Company).Scan(&balance, &blocked); db.NotFound(err) {
			return conflict("This customer does not take part yet.")
		} else if err != nil {
			return err
		}
		kind, act, key, note, points, more, err := check(tx, balance, blocked)
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, "INSERT INTO reward_moves(company_id,contact_id,key,kind,act,points,note,user_id,gift_id,open,good_at,told) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,now(),true) ON CONFLICT DO NOTHING RETURNING id", u.Company, contact, key, kind, act, points, note, more["user"], more["gift"], more["open"] == true).Scan(&id)
		if db.NotFound(err) {
			return errTwice
		} else if err != nil {
			return err
		}
		balance += points
		return rewardSums(ctx, tx, u, contact)
	})
	return id, balance, err
}

var errTwice = errors.New("this was done already")

type rewardGift struct {
	ID      int64
	Name    string
	Points  int
	Coupon  *int64
	Hand    bool
	Level   *int64
	Most    int
	LevelIs string
	Starts  *float64
}

type takenGift struct {
	ID      int64      `json:"id"`
	Name    string     `json:"name"`
	Code    string     `json:"code"`
	Gives   string     `json:"gives"`
	Until   *time.Time `json:"until,omitempty"`
	Hand    bool       `json:"by_hand"`
	Balance int        `json:"balance"`
}

// rewardTake pays a gift with points. Once is a word of the page, so that two taps are one gift.
func (s *Server) rewardTake(ctx context.Context, u *rewardSetup, contact, gift int64, once string, user int64) (*takenGift, error) {
	var g rewardGift
	id, balance, err := s.rewardLine(ctx, u, contact, func(tx pgx.Tx, balance int, blocked bool) (string, string, string, string, int, M, error) {
		no := func(err error) (string, string, string, string, int, M, error) { return "", "", "", "", 0, nil, err }
		if err := tx.QueryRow(ctx, "SELECT g.id,g.name,g.points,g.coupon_id,g.by_hand,g.level_id,g.at_most,coalesce(l.name,''),l.starts::float8 FROM reward_gifts g LEFT JOIN reward_levels l ON l.id=g.level_id WHERE g.id=$1 AND g.company_id=$2 AND g.enabled", gift, u.Company).Scan(&g.ID, &g.Name, &g.Points, &g.Coupon, &g.Hand, &g.Level, &g.Most, &g.LevelIs, &g.Starts); db.NotFound(err) {
			return no(badField("gift_id", "This gift does not exist any more."))
		} else if err != nil {
			return no(err)
		}
		if blocked {
			return no(conflict("This account is stopped. Please ask us."))
		}
		if g.Coupon == nil && !g.Hand {
			return no(conflict("This gift is not ready yet."))
		}
		if balance < g.Points {
			return no(conflict(fmt.Sprintf("%s %s are missing for this gift.", pointNum(g.Points-balance), upper(u.Unit))))
		}
		if g.Starts != nil {
			var high float64
			tx.QueryRow(ctx, "SELECT coalesce((SELECT l.starts FROM reward_levels l WHERE l.id=m.level_id),-1)::float8 FROM reward_members m WHERE m.contact_id=$1", contact).Scan(&high)
			if high < *g.Starts {
				return no(conflict("This gift is for the level " + g.LevelIs + "."))
			}
		}
		if g.Most > 0 {
			var n int
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM reward_moves WHERE contact_id=$1 AND gift_id=$2 AND kind='gift' AND state='good'", contact, g.ID).Scan(&n); err != nil {
				return no(err)
			} else if n >= g.Most {
				return no(conflict("This gift was taken as often as it can be."))
			}
		}
		key := ""
		if once != "" {
			key = fmt.Sprintf("g:%d:%s", contact, cutRunes(once, 40))
		}
		return "gift", "", key, g.Name, -g.Points, M{"user": null(user), "gift": g.ID, "open": g.Hand}, nil
	})
	if err != nil {
		return nil, err
	}
	out := &takenGift{ID: id, Name: g.Name, Hand: g.Hand, Balance: balance}
	if g.Coupon != nil {
		c, err := s.freshCode(ctx, u.Company, *g.Coupon, contact, "reward")
		if err != nil { // the points are theirs again
			slog.Warn("coupon for a gift", "err", err)
			s.rewardUndo(ctx, u, id)
			return nil, conflict("This gift does not work at the moment. Your " + u.Unit + " are still there. Try again later.")
		}
		out.Code, out.Gives, out.Until = c.Code, c.Gives, c.Until
		s.DB.Sys.Exec(ctx, "UPDATE reward_moves SET code=$2,until=$3 WHERE id=$1", id, c.Code, c.Until)
	} else {
		s.Hub.ToPerm(u.Company, "rewards.give", "notice", M{"text": "A customer took a gift: " + g.Name, "path": "/reward-history?flag=open"})
	}
	s.Emit(u.Company, "reward.taken", M{"contact_id": contact, "gift_id": g.ID, "gift": g.Name, "points": g.Points, "balance": balance, "code": out.Code, "by_hand": g.Hand})
	s.changed("reward_members", u.Company)
	return out, nil
}

func (s *Server) rewardUndo(ctx context.Context, u *rewardSetup, move int64) error {
	return pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		var contact int64
		if err := tx.QueryRow(ctx, "UPDATE reward_moves SET state='gone',open=false WHERE id=$1 AND company_id=$2 AND kind='gift' AND state='good' RETURNING contact_id", move, u.Company).Scan(&contact); err != nil {
			return err
		}
		return rewardSums(ctx, tx, u, contact)
	})
}

// ── words in messages ──

var rewardWord = regexp.MustCompile(`\{\{\s*(points|points_waiting|reward_level|rewards_link|friend_link)\s*\}\}`)

// fillRewards puts the points and links of a contact into the values, when the words need them.
func (s *Server) fillRewards(ctx context.Context, company, contact int64, vars map[string]string, texts ...string) map[string]string {
	if !slices.ContainsFunc(texts, rewardWord.MatchString) || vars["rewards_link"] != "" {
		return vars
	}
	out := std.Clone(vars)
	if out == nil {
		out = map[string]string{}
	}
	u, err := s.rewardsOf(ctx, "r.company_id=$1", company)
	if err != nil || !u.On {
		return out
	}
	if contact == 0 {
		out["points"], out["points_waiting"], out["reward_level"] = "240", "80", "Gold"
		out["rewards_link"], out["friend_link"] = s.site(company)+"/rewards/in/"+u.Code, s.site(company)+"/rewards/in/"+u.Code
		return out
	}
	s.rewardJoin(ctx, u, contact, "message")
	var code, friend, level string
	var have, wait int
	if s.DB.Sys.QueryRow(ctx, "SELECT code,friend_code,balance,waiting,coalesce((SELECT name FROM reward_levels WHERE id=m.level_id),'') FROM reward_members m WHERE contact_id=$1", contact).Scan(&code, &friend, &have, &wait, &level) != nil {
		return out
	}
	out["points"], out["points_waiting"], out["reward_level"], out["rewards_link"], out["friend_link"] = pointNum(have), pointNum(wait), level, s.rewardLink(u, code), s.site(company)+"/friend/"+friend
	return out
}

// aboutRewards tells the AI in a chat what the customer may ask about.
func (s *Server) aboutRewards(ctx context.Context, company, contact int64) string {
	u, err := s.rewardsOf(ctx, "r.company_id=$1", company)
	if err != nil || !u.On || !u.Live {
		return ""
	}
	var code, level string
	var have, wait int
	if s.DB.Sys.QueryRow(ctx, "SELECT code,balance,waiting,coalesce((SELECT name FROM reward_levels WHERE id=m.level_id),'') FROM reward_members m WHERE contact_id=$1 AND company_id=$2 AND NOT blocked", contact, company).Scan(&code, &have, &wait, &level) != nil {
		return ""
	}
	t := fmt.Sprintf(" They have %d %s in our program %q", have, u.Unit, u.Name)
	if wait > 0 {
		t += fmt.Sprintf(" and %d more that count later", wait)
	}
	if level != "" {
		t += ", level " + level
	}
	return t + ". Gifts and the own page: " + s.rewardLink(u, code) + " (only tell them when they ask about it)."
}

func rewardReport(sp span, one, list query, grid func(cols, table, at, where string) string) {
	const in = "v.at>=$1 AND v.at<$2"
	one("totals", `SELECT (SELECT count(*) FROM reward_members WHERE joined_at>=$1 AND joined_at<$2) AS joined,(SELECT count(*) FROM reward_members) AS members,
		coalesce(sum(v.points) FILTER (WHERE v.points>0 OR v.kind='back'),0) AS given,coalesce(-sum(v.points) FILTER (WHERE v.kind='gift'),0) AS used,coalesce(-sum(v.points) FILTER (WHERE v.kind='expired'),0) AS expired,count(*) FILTER (WHERE v.kind='gift') AS gifts,
		(SELECT coalesce(sum(balance),0) FROM reward_members) AS open,(SELECT coalesce(sum(waiting),0) FROM reward_members) AS waiting,
		(SELECT count(*) FROM reward_friends WHERE at>=$1 AND at<$2) AS came,(SELECT count(*) FROM reward_friends WHERE ordered_at>=$1 AND ordered_at<$2 AND state IN ('ordered','good')) AS friends,(SELECT coalesce(sum(amount),0)::float8 FROM reward_friends WHERE ordered_at>=$1 AND ordered_at<$2 AND state IN ('ordered','good')) AS friend_sales,
		(SELECT count(*) FROM reward_friends WHERE at>=$1 AND at<$2 AND state='refused') AS refused FROM reward_moves v WHERE v.state='good' AND `+in, sp.from, sp.to)
	list("sales", `SELECT CASE WHEN y.contact_id IS NULL THEN 'Not known who' WHEN m.id IS NULL THEN 'Others' ELSE 'Members' END AS name,count(*) AS n,count(DISTINCT y.contact_id) AS people,coalesce(sum(y.amount*money_rate(y.currency,$3)),0)::float8 AS amount FROM `+salesSQL+` y LEFT JOIN reward_members m ON m.contact_id=y.contact_id AND m.joined_at<=y.at WHERE y.at>=$1 AND y.at<$2 GROUP BY 1 ORDER BY min(CASE WHEN y.contact_id IS NULL THEN 3 WHEN m.id IS NULL THEN 2 ELSE 1 END)`, sp.from, sp.to, sp.cur)
	list("series", grid("coalesce(sum(x.points) FILTER (WHERE x.points>0),0) AS given,coalesce(-sum(x.points) FILTER (WHERE x.kind='gift'),0) AS used", "reward_moves", "at", " AND x.state='good'"), sp.from, sp.to, sp.tz)
	list("why", "SELECT v.kind,v.act,count(*) AS n,sum(v.points) AS points FROM reward_moves v WHERE v.state='good' AND v.points>0 AND "+in+" GROUP BY 1,2 ORDER BY 4 DESC", sp.from, sp.to)
	list("gifts", "SELECT coalesce(g.name,v.note) AS name,count(*) AS n,-sum(v.points) AS points,count(*) FILTER (WHERE EXISTS (SELECT 1 FROM coupon_codes c WHERE v.code<>'' AND c.contact_id=v.contact_id AND c.code=v.code AND c.used_at IS NOT NULL)) AS spent FROM reward_moves v LEFT JOIN reward_gifts g ON g.id=v.gift_id WHERE v.kind='gift' AND v.state='good' AND "+in+" GROUP BY 1 ORDER BY 2 DESC LIMIT 20", sp.from, sp.to)
	list("levels", "SELECT coalesce(l.name,'No level') AS name,count(*) AS people,avg(m.counts)::float8 AS average,sum(m.balance) AS open FROM reward_members m LEFT JOIN reward_levels l ON l.id=m.level_id GROUP BY l.id,l.name,l.starts ORDER BY l.starts NULLS FIRST")
	list("friends", "SELECT k.id,k.name,count(*) AS came,count(*) FILTER (WHERE f.state IN ('ordered','good')) AS ordered,coalesce(sum(f.amount) FILTER (WHERE f.state IN ('ordered','good')),0)::float8 AS sales FROM reward_friends f JOIN contacts k ON k.id=f.contact_id WHERE f.at>=$1 AND f.at<$2 GROUP BY k.id,k.name ORDER BY 4 DESC,3 DESC LIMIT 20", sp.from, sp.to)
	list("hands", "SELECT coalesce(u.name,'Automations and API') AS name,count(*) AS n,coalesce(sum(v.points) FILTER (WHERE v.points>0),0) AS given,coalesce(-sum(v.points) FILTER (WHERE v.points<0),0) AS taken FROM reward_moves v LEFT JOIN users u ON u.id=v.user_id WHERE v.kind='hand' AND "+in+" GROUP BY 1 ORDER BY 3 DESC LIMIT 20", sp.from, sp.to)
}

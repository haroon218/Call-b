package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
)

// The rewards in the panel, for the team, and in the API, for shops and tills.

func (s *Server) rewardRoutes() {
	s.public("GET /rewards/{code}", s.rewardPage)
	s.public("POST /rewards/{code}", s.rewardPage)
	s.public("GET /rewards/in/{code}", s.rewardAsk)
	s.public("POST /rewards/in/{code}", s.rewardAsk)
	s.public("GET /friend/{code}", s.friendPage)
	s.public("POST /friend/{code}", s.friendPage)
	const see = "outreach.view|meta.edit|rewards.give"
	h := func(pattern, perm string, f func(r *http.Request, id *Ident) (any, error)) {
		s.handle(pattern, perm, func(r *http.Request, id *Ident) (any, error) {
			if !id.moduleOn(mktMod) {
				return nil, forbidden()
			}
			return f(r, id)
		})
	}
	h("GET /api/rewards", see, s.rewardsShow)
	h("PATCH /api/rewards", rewardEdit, s.rewardsSet)
	h("POST /api/rewards/examples", rewardEdit, s.rewardExamples)
	h("GET /api/rewards/of/{contact}", see+"|contacts.view", s.rewardBox)
	h("POST /api/rewards/of/{contact}/{act}", "rewards.give|"+rewardEdit, s.rewardAct)
	h("POST /api/reward-moves/{id}/{act}", "rewards.give|"+rewardEdit, s.rewardMoveAct)
	h("POST /api/reward-friends/{id}/{act}", rewardEdit, s.rewardFriendAct)
	s.rewardAPI()
}

const rewardSetupSQL = "SELECT enabled,code,name,unit,intro,terms,per_amount::float8,per_points,auto,since,wait_days,blind_days,expire_months,warn_days,level_by,level_months,hand_most,friend_on,friend_points,friend_coupon_id,friend_min::float8,friend_most,friend_words,shop_url,tell,run_at FROM reward_setup"

func (s *Server) rewardsShow(r *http.Request, id *Ident) (any, error) {
	ctx, out := r.Context(), M{}
	ways := []M{}
	for _, w := range rewardWays {
		if w.Module == "" || id.moduleOn(w.Module) {
			ways = append(ways, M{"key": w.Key, "name": w.Name, "help": w.Help, "points": w.Points, "at_most": w.Most})
		}
	}
	out["acts"], out["may"], out["money"] = ways, id.Can(rewardEdit), "USD"
	var money string
	if s.DB.Sys.QueryRow(ctx, "SELECT coalesce(nullif(settings->>'currency',''),'USD') FROM companies WHERE id=$1", id.Company).Scan(&money) == nil {
		out["money"] = money
	}
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		if _, err = tx.Exec(ctx, "INSERT INTO reward_setup(company_id) VALUES($1) ON CONFLICT DO NOTHING", id.Company); err != nil {
			return err
		}
		for k, q := range map[string]string{
			"setup":  rewardSetupSQL,
			"totals": "SELECT count(*) AS members,coalesce(sum(balance),0) AS open,coalesce(sum(waiting),0) AS waiting,(SELECT count(*) FROM reward_moves WHERE open) AS hand_over,(SELECT count(*) FROM reward_friends WHERE signs<>'{}' AND looked_at IS NULL AND state='ordered') AS look_at FROM reward_members",
			"worth":  "SELECT coalesce(max(c.value/g.points),0)::float8 AS best FROM reward_gifts g JOIN coupons c ON c.id=g.coupon_id WHERE g.enabled AND c.worth='amount' AND c.enabled"} {
			if out[k], err = db.One(ctx, tx, q); err != nil {
				return err
			}
		}
		for k, q := range map[string]string{
			"ways":   "SELECT w.id,w.act,w.points,w.at_most,w.enabled,(SELECT count(*) FROM reward_moves v WHERE v.kind='way' AND v.act=w.act AND v.state='good') AS times FROM reward_ways w ORDER BY w.id",
			"levels": "SELECT l.id,l.name,l.starts::float8,l.times::float8,l.bonus,l.perks,(SELECT count(*) FROM reward_members m WHERE m.level_id=l.id) AS people FROM reward_levels l ORDER BY l.starts",
			"gifts":  "SELECT g.id,g.name,g.note,g.points,g.coupon_id,c.name AS coupon,g.by_hand,g.level_id,l.name AS level,g.at_most,g.enabled,(SELECT count(*) FROM reward_moves v WHERE v.gift_id=g.id AND v.kind='gift' AND v.state='good') AS taken,NOT g.by_hand AND (c.id IS NULL OR NOT c.enabled OR c.ends_at<now()) AS broken FROM reward_gifts g LEFT JOIN coupons c ON c.id=g.coupon_id LEFT JOIN reward_levels l ON l.id=g.level_id ORDER BY g.points,g.id"} {
			if out[k], err = db.List(ctx, tx, q); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	u, err := s.rewardsOf(ctx, "r.company_id=$1", id.Company)
	if err != nil {
		return nil, err
	}
	out["link"] = s.site(id.Company) + "/rewards/in/" + u.Code
	out["missing"] = s.rewardMissing(ctx, u)
	return out, nil
}

// rewardMissing says what still stands in the way, in the order in which it hurts.
func (s *Server) rewardMissing(ctx context.Context, u *rewardSetup) []M {
	l := []M{}
	add := func(text, path string) { l = append(l, M{"text": text, "path": path}) }
	var gifts, broken int
	s.DB.Sys.QueryRow(ctx, "SELECT count(*) FILTER (WHERE g.enabled),count(*) FILTER (WHERE g.enabled AND NOT g.by_hand AND (c.id IS NULL OR NOT c.enabled OR c.ends_at<now())) FROM reward_gifts g LEFT JOIN coupons c ON c.id=g.coupon_id WHERE g.company_id=$1", u.Company).Scan(&gifts, &broken)
	if gifts == 0 {
		add("There is no gift yet. Points without a gift are worth nothing to a customer.", "/reward-gifts")
	}
	if broken > 0 {
		add("The coupon of a gift is off or over. Customers do not see this gift.", "/reward-gifts")
	}
	if !s.rewardMailReady(ctx, u.Company) {
		add("No mail server is set up, so customers do not hear about their points and friends get no code.", "/mail-server")
	}
	if u.FriendOn && u.FriendCoupon != nil && s.friendGets(ctx, u) == "" {
		add("The coupon for friends is off or over.", "/coupons")
	}
	if u.FriendOn && u.FriendPoints == 0 {
		add("Whoever brings a friend gets no points for it.", "")
	}
	return l
}

func (s *Server) rewardMailReady(ctx context.Context, company int64) bool {
	_, _, err := s.mailFrom(ctx, company, false)
	return err == nil
}

func (s *Server) rewardsSet(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	var in struct {
		On           *bool    `json:"enabled"`
		Name         *string  `json:"name"`
		Unit         *string  `json:"unit"`
		Intro        *string  `json:"intro"`
		Terms        *string  `json:"terms"`
		Per          *float64 `json:"per_amount"`
		Points       *int     `json:"per_points"`
		Auto         *bool    `json:"auto"`
		Since        *string  `json:"since"`
		Wait         *int     `json:"wait_days"`
		Blind        *int     `json:"blind_days"`
		Months       *int     `json:"expire_months"`
		Warn         *int     `json:"warn_days"`
		By           *string  `json:"level_by"`
		LevelMonths  *int     `json:"level_months"`
		HandMost     *int     `json:"hand_most"`
		FriendOn     *bool    `json:"friend_on"`
		FriendPoints *int     `json:"friend_points"`
		FriendCoupon *int64   `json:"friend_coupon_id"` // 0: none
		FriendMin    *float64 `json:"friend_min"`
		FriendMost   *int     `json:"friend_most"`
		FriendWords  *string  `json:"friend_words"`
		Shop         *string  `json:"shop_url"`
		Tell         []string `json:"tell"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	between := func(field string, v *int, low, high int) error {
		if v != nil && (*v < low || *v > high) {
			return badField(field, fmt.Sprintf("Use %d to %s.", low, pointNum(high)))
		}
		return nil
	}
	if err := errors.Join(between("per_points", in.Points, 0, 100000), between("wait_days", in.Wait, 0, 180), between("blind_days", in.Blind, 0, 365), between("expire_months", in.Months, 0, 60), between("warn_days", in.Warn, 0, 180), between("level_months", in.LevelMonths, 0, 60), between("hand_most", in.HandMost, 0, 1000000), between("friend_points", in.FriendPoints, 0, 1000000), between("friend_most", in.FriendMost, 0, 1000)); err != nil {
		var e *Err
		errors.As(err, &e)
		return nil, e
	}
	for k, v := range map[string]*string{"name": in.Name, "unit": in.Unit} {
		if v != nil {
			if *v = strings.TrimSpace(*v); *v == "" || len([]rune(*v)) > 40 {
				return nil, badField(k, "Write 1 to 40 letters.")
			}
		}
	}
	for k, v := range map[string]*string{"intro": in.Intro, "terms": in.Terms, "friend_words": in.FriendWords} {
		if v != nil && len(*v) > 8000 {
			return nil, badField(k, "This is too long.")
		}
	}
	switch {
	case in.Per != nil && (*in.Per < 0.01 || *in.Per > 1e9):
		return nil, badField("per_amount", "Use an amount above zero.")
	case in.FriendMin != nil && (*in.FriendMin < 0 || *in.FriendMin > 1e9):
		return nil, badField("friend_min", "Use zero or more.")
	case in.By != nil && *in.By != "spent" && *in.By != "points":
		return nil, badField("level_by", "Choose what counts for a level.")
	case in.Shop != nil && *in.Shop != "" && !httpAddr.MatchString(*in.Shop):
		return nil, badField("shop_url", "Use a full address that starts with https://.")
	case slices.ContainsFunc(in.Tell, func(t string) bool { return !slices.Contains(rewardTells, t) }):
		return nil, badField("tell", "Choose from the list.")
	}
	var since *time.Time
	if in.Since != nil {
		t, err := time.Parse(time.RFC3339, *in.Since)
		if err != nil {
			t, err = time.Parse("2006-01-02", *in.Since)
		}
		if err != nil || t.After(time.Now().AddDate(1, 0, 0)) || t.Before(time.Now().AddDate(-5, 0, 0)) {
			return nil, badField("since", "Choose a day in the last five years.")
		}
		since = &t
	}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		if in.FriendCoupon != nil && *in.FriendCoupon != 0 {
			if err := ownCodes(&hook{R: r, Tx: tx}, "friend_coupon_id", *in.FriendCoupon); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, "INSERT INTO reward_setup(company_id) VALUES($1) ON CONFLICT DO NOTHING", id.Company); err != nil {
			return err
		}
		// Switched on for the first time: orders count from now, if no other day was chosen.
		_, err := tx.Exec(ctx, `UPDATE reward_setup SET since=CASE WHEN $10::timestamptz IS NOT NULL THEN $10 WHEN $2 AND NOT enabled AND NOT counted AND since>created_at-interval '1 minute' THEN now() ELSE since END,counted=counted AND ($10::timestamptz IS NULL OR $10>=since),
			enabled=coalesce($2,enabled),name=coalesce($3,name),unit=coalesce($4,unit),intro=coalesce($5,intro),terms=coalesce($6,terms),per_amount=coalesce($7,per_amount),per_points=coalesce($8,per_points),auto=coalesce($9,auto),wait_days=coalesce($11,wait_days),blind_days=coalesce($12,blind_days),
			expire_months=coalesce($13,expire_months),warn_days=coalesce($14,warn_days),level_by=coalesce($15,level_by),level_months=coalesce($16,level_months),hand_most=coalesce($17,hand_most),friend_on=coalesce($18,friend_on),friend_points=coalesce($19,friend_points),friend_coupon_id=CASE WHEN $20::bigint IS NULL THEN friend_coupon_id ELSE nullif($20,0) END,
			friend_min=coalesce($21,friend_min),friend_most=coalesce($22,friend_most),friend_words=coalesce($23,friend_words),shop_url=coalesce($24,shop_url),tell=coalesce($25,tell),run_at=NULL WHERE company_id=$1`,
			id.Company, in.On, in.Name, in.Unit, in.Intro, in.Terms, in.Per, in.Points, in.Auto, since, in.Wait, in.Blind, in.Months, in.Warn, in.By, in.LevelMonths, in.HandMost, in.FriendOn, in.FriendPoints, in.FriendCoupon, in.FriendMin, in.FriendMost, in.FriendWords, in.Shop, in.Tell)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "updated", "reward_setup", id.Company, M{"enabled": in.On, "per_amount": in.Per, "per_points": in.Points, "wait_days": in.Wait, "expire_months": in.Months, "friend_points": in.FriendPoints, "hand_most": in.HandMost})
	s.wakeRewards()
	return M{"ok": true}, nil
}

func (s *Server) wakeRewards() {
	select {
	case s.rewardWake <- struct{}{}:
	default:
	}
}

func (s *Server) rewardExamples(r *http.Request, id *Ident) (any, error) {
	n := 0
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		ctx := r.Context()
		var per float64
		if err := tx.QueryRow(ctx, "SELECT (per_amount/greatest(per_points,1))::float8 FROM reward_setup").Scan(&per); err != nil {
			return conflict("Open the program first.")
		}
		var levels bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM reward_levels)").Scan(&levels); err != nil {
			return err
		}
		if !levels {
			for i, l := range []pageLevel{{"Silver", "", 0, 1, 0, false}, {"Gold", "Free delivery on every order", 500, 1.25, 100, false}, {"Platinum", "Free delivery, and our newest things a week earlier", 2000, 1.5, 300, false}} {
				if _, err := tx.Exec(ctx, "INSERT INTO reward_levels(company_id,name,starts,times,bonus,perks) VALUES($1,$2,CASE WHEN (SELECT level_by FROM reward_setup)='points' THEN $3::numeric ELSE $3::numeric*$4::numeric END,$5,$6,$7)", id.Company, l.Name, l.Starts, per, l.Times, l.Bonus, l.Perks); err != nil {
					return fmt.Errorf("level %d: %w", i, err)
				}
				n++
			}
		}
		for _, w := range rewardWays {
			if w.Key == "review" || w.Key == "profile" || w.Module != "" && !id.moduleOn(w.Module) {
				continue
			}
			t, err := tx.Exec(ctx, "INSERT INTO reward_ways(company_id,act,points,at_most) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING", id.Company, w.Key, w.Points, w.Most)
			if err != nil {
				return err
			}
			n += int(t.RowsAffected())
		}
		_, err := tx.Exec(ctx, "UPDATE reward_setup SET run_at=NULL")
		return err
	})
	s.wakeRewards()
	return M{"added": n}, err
}

// ── one customer ──

func (s *Server) rewardBox(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "contact")
	if err != nil {
		return nil, err
	}
	return s.rewardBoxOf(r, id, n)
}

func (s *Server) rewardBoxOf(r *http.Request, id *Ident, contact int64) (any, error) {
	ctx, out := r.Context(), M{"on": false}
	u, err := s.rewardsOf(ctx, "r.company_id=$1", id.Company)
	if db.NotFound(err) || err == nil && !u.On {
		return out, nil
	} else if err != nil {
		return nil, err
	}
	out["on"], out["name"], out["unit"], out["may"], out["edit"], out["hand_most"], out["friend_on"] = true, u.Name, u.Unit, id.Can("rewards.give|"+rewardEdit), id.Can(rewardEdit), u.HandMost, u.FriendOn
	return out, s.tenant(r, id, func(tx pgx.Tx) error {
		var ok bool
		if tx.QueryRow(ctx, "SELECT true FROM contacts WHERE id=$1", contact).Scan(&ok); !ok {
			return notFound()
		}
		one, err := db.One(ctx, tx, `SELECT m.id,m.balance,m.waiting,m.earned,m.counts::float8,m.joined_at,m.last_at,m.birthday,m.blocked,m.blocked_why,m.friend_code,l.name AS level,l.perks,(SELECT json_build_object('name',x.name,'starts',x.starts::float8) FROM reward_levels x WHERE x.starts>m.counts ORDER BY x.starts LIMIT 1) AS next,
			(SELECT count(*) FROM reward_friends f WHERE f.contact_id=m.contact_id AND f.state='good') AS friends,(SELECT k.name FROM reward_friends f JOIN contacts k ON k.id=f.contact_id WHERE f.friend_id=m.contact_id AND f.state<>'refused') AS brought_by
			FROM reward_members m LEFT JOIN reward_levels l ON l.id=m.level_id WHERE m.contact_id=$1`, contact)
		if db.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		out["member"] = one
		if u.Months > 0 {
			var end time.Time
			if tx.QueryRow(ctx, "SELECT last_at+make_interval(months=>$2::int) FROM reward_members WHERE contact_id=$1 AND balance>0", contact, u.Months).Scan(&end) == nil {
				out["ends"] = end
			}
		}
		if id.Can("rewards.give|" + rewardEdit) { // the link opens the page of the customer
			var code, friend string
			if err = tx.QueryRow(ctx, "SELECT code,friend_code FROM reward_members WHERE contact_id=$1", contact).Scan(&code, &friend); err != nil {
				return err
			}
			out["link"], out["friend_link"] = s.rewardLink(u, code), s.site(u.Company)+"/friend/"+friend
		}
		if out["moves"], err = db.List(ctx, tx, "SELECT v.id,v.kind,v.act,v.points,v.state,v.at,v.good_at,v.note,v.code,v.until,v.open,v.gift_id,u.name AS by FROM reward_moves v LEFT JOIN users u ON u.id=v.user_id WHERE v.contact_id=$1 ORDER BY v.at DESC,v.id DESC LIMIT 25", contact); err != nil {
			return err
		}
		out["gifts"], err = db.List(ctx, tx, `SELECT g.id,g.name,g.points,g.by_hand,l.name AS level,(l.id IS NULL OR l.starts<=coalesce((SELECT x.starts FROM reward_members m JOIN reward_levels x ON x.id=m.level_id WHERE m.contact_id=$1),-1)) AND (g.at_most=0 OR (SELECT count(*) FROM reward_moves v WHERE v.contact_id=$1 AND v.gift_id=g.id AND v.kind='gift' AND v.state='good')<g.at_most) AS allowed
			FROM reward_gifts g LEFT JOIN reward_levels l ON l.id=g.level_id WHERE g.enabled ORDER BY g.points`, contact)
		return err
	})
}

func (s *Server) rewardAct(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	contact, err := pathID(r, "contact")
	if err != nil {
		return nil, err
	}
	var in struct {
		Points int    `json:"points"`
		Why    string `json:"why"`
		Gift   int64  `json:"gift_id"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	in.Why = cutRunes(strings.TrimSpace(in.Why), 300)
	u, err := s.rewardsOf(ctx, "r.company_id=$1", id.Company)
	if err != nil || !u.On {
		return nil, conflict("The program is off.")
	}
	var mail string
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT email FROM contacts WHERE id=$1", contact).Scan(&mail)
	}); err != nil {
		return nil, err
	}
	act := r.PathValue("act")
	switch act {
	case "join":
		if _, err = s.rewardJoin(ctx, u, contact, "team"); err == nil {
			s.rewardsRun(ctx, u.Company)
		}
	case "give":
		_, err = s.rewardHand(ctx, u, id, contact, mail, in.Points, in.Why)
	case "take":
		g, err := s.rewardTake(ctx, u, contact, in.Gift, "", id.User)
		if err != nil {
			return nil, err
		}
		s.audit(r, id, "reward_taken", "contacts", contact, M{"gift": g.Name, "code": g.Code})
		return g, nil
	case "send":
		if mail == "" {
			return nil, conflict("This customer has no email address.")
		}
		if err = s.rewardSend(ctx, u, contact, mail, "", false); errors.Is(err, errNoMail) {
			err = conflict("No mail server is set up yet, so no email can be sent.")
		} else if err != nil {
			err = conflict("The email cannot be sent: " + strings.TrimSuffix(err.Error(), ".") + ".")
		}
	case "new-link", "stop", "go-on":
		if !id.Can(rewardEdit) {
			return nil, forbidden()
		}
		q := map[string]string{"new-link": "code=replace(gen_random_uuid()::text,'-','')", "stop": "blocked=true,blocked_why=$2", "go-on": "blocked=false,blocked_why=''"}[act]
		if act == "stop" && in.Why == "" {
			return nil, badField("why", "Say why, so that your colleagues know it.")
		}
		_, err = s.DB.Sys.Exec(ctx, "UPDATE reward_members SET "+q+" WHERE contact_id=$1 AND company_id=$3 AND $2::text IS NOT NULL", contact, in.Why, id.Company)
		s.touchRewards(ctx, u.Company)
		s.wakeRewards()
	default:
		return nil, notFound()
	}
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "reward_"+strings.ReplaceAll(act, "-", "_"), "contacts", contact, M{"points": in.Points, "why": in.Why})
	s.changed("reward_members", id.Company)
	return s.rewardBoxOf(r, id, contact)
}

// rewardHand changes points by hand. It needs a reason, has a limit for those who do not run the program, and nobody does it for themselves.
func (s *Server) rewardHand(ctx context.Context, u *rewardSetup, id *Ident, contact int64, mail string, points int, why string) (int, error) {
	if points == 0 || points > 1000000 || points < -1000000 {
		return 0, badField("points", "Say how many "+u.Unit+".")
	}
	if len([]rune(why)) < 3 {
		return 0, badField("why", "Say why. It is written down with your name.")
	}
	var own string
	s.DB.Sys.QueryRow(ctx, "SELECT email FROM users WHERE id=$1", id.User).Scan(&own)
	if own != "" && mail != "" && sameMail(own) == sameMail(mail) {
		return 0, conflict("This is your own account. Ask a colleague.")
	}
	_, balance, err := s.rewardLine(ctx, u, contact, func(tx pgx.Tx, balance int, _ bool) (string, string, string, string, int, M, error) {
		var today int
		if !id.Can(rewardEdit) {
			if err := tx.QueryRow(ctx, "SELECT coalesce(sum(abs(points)),0)::int FROM reward_moves WHERE company_id=$1 AND contact_id=$2 AND kind='hand' AND user_id=$3 AND at>now()-interval '1 day'", u.Company, contact, id.User).Scan(&today); err != nil {
				return "", "", "", "", 0, nil, err
			}
			if today+max(points, -points) > u.HandMost {
				return "", "", "", "", 0, nil, badField("points", fmt.Sprintf("You may change at most %s %s a day for one customer. Ask somebody who runs the program.", pointNum(u.HandMost), u.Unit))
			}
		}
		if balance+points < 0 {
			return "", "", "", "", 0, nil, badField("points", fmt.Sprintf("There are only %s %s to take.", pointNum(max(0, balance)), u.Unit))
		}
		return "hand", "", "", why, points, M{"user": null(id.User)}, nil
	})
	if err == nil {
		s.Emit(u.Company, "reward.changed", M{"contact_id": contact, "points": points, "balance": balance, "why": why, "user_id": id.User})
	}
	return balance, err
}

func (s *Server) rewardMoveAct(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	var kind, state, code string
	var contact int64
	var open, used, shop bool
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT v.kind,v.state,v.code,v.contact_id,v.open,coalesce(c.used_at IS NOT NULL,false),coalesce(k.shop_id IS NOT NULL,false) FROM reward_moves v LEFT JOIN coupon_codes c ON v.code<>'' AND c.contact_id=v.contact_id AND c.code=v.code LEFT JOIN coupons k ON k.id=c.coupon_id WHERE v.id=$1 ORDER BY c.id DESC LIMIT 1`, n).Scan(&kind, &state, &code, &contact, &open, &used, &shop)
	}); err != nil {
		return nil, err
	}
	if kind != "gift" || state != "good" {
		return nil, conflict("Only a gift can be changed.")
	}
	switch r.PathValue("act") {
	case "done":
		if !open {
			return nil, conflict("Somebody handed it over already.")
		}
		_, err = s.DB.Sys.Exec(ctx, "UPDATE reward_moves SET open=false,user_id=$2 WHERE id=$1", n, null(id.User))
	case "back":
		if !id.Can(rewardEdit) {
			return nil, forbidden()
		}
		if used {
			return nil, conflict("The code was used already.")
		}
		if shop {
			return nil, conflict("The code still works in your shop. Delete it there first, then give the points back by hand.")
		}
		u, e := s.rewardsOf(ctx, "r.company_id=$1", id.Company)
		if e != nil {
			return nil, e
		}
		if err = s.rewardUndo(ctx, u, n); err == nil && code != "" {
			_, err = s.DB.Sys.Exec(ctx, "UPDATE coupon_codes SET until=now() WHERE company_id=$1 AND contact_id=$2 AND code=$3 AND used_at IS NULL", id.Company, contact, code)
		}
	default:
		return nil, notFound()
	}
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "reward_gift_"+r.PathValue("act"), "contacts", contact, M{"line": n})
	s.changed("reward_moves", id.Company)
	return M{"ok": true}, nil
}

func (s *Server) rewardFriendAct(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Why string `json:"why"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	in.Why = cutRunes(strings.TrimSpace(in.Why), 300)
	ctx := r.Context()
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		var state string
		if err := tx.QueryRow(ctx, "SELECT state FROM reward_friends WHERE id=$1 FOR UPDATE", n).Scan(&state); err != nil {
			return err
		}
		switch r.PathValue("act") {
		case "accept":
			if state != "ordered" && state != "open" {
				return conflict("This is decided already.")
			}
			if _, err := tx.Exec(ctx, "UPDATE reward_friends SET looked_at=now(),looked_by=$2 WHERE id=$1", n, null(id.User)); err != nil {
				return err
			}
		case "refuse":
			if state == "refused" {
				return conflict("This is refused already.")
			}
			if in.Why == "" {
				return badField("why", "Say why, so that you can answer the customer.")
			}
			if _, err := tx.Exec(ctx, "UPDATE reward_friends SET state='refused',why=$3,looked_at=now(),looked_by=$2 WHERE id=$1", n, null(id.User), in.Why); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "UPDATE reward_moves SET state='gone',note=note||' · '||$2 WHERE key='f:'||$1::text AND state IN ('waiting','held')", itoa(n), in.Why); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "INSERT INTO reward_moves(company_id,contact_id,key,kind,points,good_at,note,user_id) SELECT company_id,contact_id,'bf:'||$1::text,'back',-points,now(),$2,$3 FROM reward_moves WHERE key='f:'||$1::text AND state='good' ON CONFLICT DO NOTHING", itoa(n), in.Why, null(id.User)); err != nil {
				return err
			}
		default:
			return notFound()
		}
		_, err := tx.Exec(ctx, "UPDATE reward_setup SET run_at=NULL")
		return err
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "friend_"+r.PathValue("act"), "reward_friends", n, M{"why": in.Why})
	s.changed("reward_friends", id.Company)
	s.wakeRewards()
	return M{"ok": true}, nil
}

// ── the API, for shops and tills ──

func (s *Server) rewardAPI() {
	show := func(ctx context.Context, u *rewardSetup, contact int64) (any, error) {
		var name, level, code, friend string
		var have, wait int
		err := s.DB.Sys.QueryRow(ctx, "SELECT k.name,m.balance,m.waiting,m.code,m.friend_code,coalesce((SELECT name FROM reward_levels WHERE id=m.level_id),'') FROM reward_members m JOIN contacts k ON k.id=m.contact_id WHERE m.contact_id=$1 AND m.company_id=$2", contact, u.Company).Scan(&name, &have, &wait, &code, &friend, &level)
		if db.NotFound(err) {
			return nil, &Err{404, "not_found", "This contact does not take part yet.", ""}
		} else if err != nil {
			return nil, err
		}
		gifts, err := db.List(ctx, s.DB.Sys, "SELECT id,name,points,by_hand FROM reward_gifts WHERE company_id=$1 AND enabled ORDER BY points", u.Company)
		return M{"contact_id": contact, "name": name, "points": have, "waiting": wait, "level": level, "page": s.rewardLink(u, code), "friend_link": s.site(u.Company) + "/friend/" + friend, "gifts": gifts}, err
	}
	who := func(f func(r *http.Request, u *rewardSetup, contact int64) (any, error)) func(r *http.Request, k *apiKey) (any, error) {
		return func(r *http.Request, k *apiKey) (any, error) {
			ctx := r.Context()
			u, err := s.rewardsOf(ctx, "r.company_id=$1", k.Company)
			if err != nil || !u.On || !u.Live {
				return nil, conflict("The program for points is off.")
			}
			who := r.PathValue("contact") // an ID, a phone number with + or an email address
			var contact int64
			if strings.Contains(who, "@") {
				err = s.DB.Sys.QueryRow(ctx, "SELECT id FROM contacts WHERE company_id=$1 AND lower(email)=lower($2) ORDER BY id LIMIT 1", k.Company, who).Scan(&contact)
			} else if strings.HasPrefix(who, "+") || strings.HasPrefix(who, "0") {
				err = s.DB.Sys.QueryRow(ctx, "SELECT id FROM contacts WHERE company_id=$1 AND phone_norm=$2 ORDER BY id LIMIT 1", k.Company, NormPhone(who, s.countryOf(ctx, k.Company))).Scan(&contact)
			} else {
				err = s.DB.Sys.QueryRow(ctx, "SELECT id FROM contacts WHERE company_id=$1 AND id=$2", k.Company, atoi(who)).Scan(&contact)
			}
			if db.NotFound(err) {
				return nil, &Err{404, "not_found", "This contact does not exist.", ""}
			} else if err != nil {
				return nil, err
			}
			return f(r, u, contact)
		}
	}
	s.v1("GET /v1/points/{contact}", "contacts", who(func(r *http.Request, u *rewardSetup, contact int64) (any, error) {
		return show(r.Context(), u, contact)
	}))
	s.v1("POST /v1/points/{contact}", "contacts", who(func(r *http.Request, u *rewardSetup, contact int64) (any, error) {
		var in struct {
			Points int    `json:"points"`
			Why    string `json:"why"`
			Ref    string `json:"ref"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.Points == 0 || in.Points > 1000000 || in.Points < -1000000 {
			return nil, badField("points", "Say how many points.")
		}
		if strings.TrimSpace(in.Why) == "" {
			return nil, badField("why", "Say what they are for. The customer reads it.")
		}
		if len(in.Ref) > 80 {
			return nil, badField("ref", "Use at most 80 letters.")
		}
		if _, err := s.rewardJoin(r.Context(), u, contact, "API"); err != nil {
			return nil, err
		}
		if err := s.rewardGive(r.Context(), u, contact, in.Points, "API", in.Why, map[bool]string{true: "a:" + in.Ref}[in.Ref != ""]); err != nil && !errors.Is(err, errTwice) {
			return nil, err
		}
		return show(r.Context(), u, contact)
	}))
	s.v1("POST /v1/points/{contact}/take", "contacts", who(func(r *http.Request, u *rewardSetup, contact int64) (any, error) {
		var in struct {
			Gift int64  `json:"gift_id"`
			Ref  string `json:"ref"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		g, err := s.rewardTake(r.Context(), u, contact, in.Gift, in.Ref, 0)
		if errors.Is(err, errTwice) {
			return nil, conflict("A gift was taken with this ref already.")
		}
		return g, err
	}))
}

// rewardGive is for automations and the API: points for something of your own, or points taken away.
func (s *Server) rewardGive(ctx context.Context, u *rewardSetup, contact int64, points int, act, why, key string) error {
	_, balance, err := s.rewardLine(ctx, u, contact, func(_ pgx.Tx, balance int, blocked bool) (string, string, string, string, int, M, error) {
		if blocked {
			return "", "", "", "", 0, nil, conflict("The account of this customer is stopped.")
		}
		if balance+points < 0 {
			return "", "", "", "", 0, nil, conflict(fmt.Sprintf("This customer has only %d points.", max(0, balance)))
		}
		return "hand", act, key, cutRunes(strings.TrimSpace(why), 300), points, M{}, nil
	})
	if err == nil {
		s.Emit(u.Company, "reward.changed", M{"contact_id": contact, "points": points, "balance": balance, "why": why, "user_id": 0})
		s.changed("reward_members", u.Company)
	}
	return err
}

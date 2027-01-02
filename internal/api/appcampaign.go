package api

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/haroon218/call-b/internal/flow"
	"github.com/jackc/pgx/v5"
)

// Offers in chat apps: Telegram, LINE and Viber. A bot may only write to people who started it, so the list of people is the list of chats, and not the contacts.

var errNoApp = errors.New("this contact has no chat with a bot of yours")

// appOn is who a bot may write to, for the people p of the bot t in the chat v.
func (o *outreach) appOn() string {
	q := "t.kind IN ('telegram','line','viber') AND t.enabled AND p.gone_at IS NULL AND p.offers AND v.peer_id NOT LIKE 'biz-%'"
	if o.C.Bot != 0 {
		q += " AND t.id=" + itoa(o.C.Bot)
	}
	return q
}

const appFrom = "chat_app_people p JOIN chat_apps t ON t.id=p.app_id JOIN conversations v ON v.id=p.conversation_id"

// appWho is the list of chats for a campaign, one for each person. $1 is the company, and the condition on contacts begins at the number after it.
func (o *outreach) appWho(where string) string {
	anon := "false"
	if o.Everyone && o.Again == nil {
		anon = "true"
		if o.Topic != nil { // who never chose a topic that must be chosen does not get it
			anon = fmt.Sprintf("NOT coalesce((SELECT chosen_only FROM topics WHERE id=%d),false)", *o.Topic)
		}
		if o.Quiet > 0 {
			anon += fmt.Sprintf(" AND NOT EXISTS (SELECT 1 FROM outreach_people y JOIN outreach z ON z.id=y.outreach_id AND z.channel='telegram' WHERE y.address=p.id::text AND y.sent_at>now()-interval '%d days')", o.Quiet)
		}
		if !o.Past && o.Kind == "campaign" {
			anon += " AND may_app(p.company_id,p.id)"
		}
	}
	return `SELECT DISTINCT ON (coalesce(v.contact_id,-p.id)) p.id,v.contact_id,coalesce(nullif(k.name,''),nullif(p.name,''),'Somebody in a chat app') AS name FROM ` + appFrom + ` LEFT JOIN contacts k ON k.id=v.contact_id WHERE p.company_id=$1 AND ` + o.appOn() + ` AND (k.id IS NOT NULL AND ` + where + ` OR v.contact_id IS NULL AND ` + anon + `) ORDER BY coalesce(v.contact_id,-p.id),p.last_at DESC,p.id DESC`
}

func (s *Server) appFill(ctx context.Context, tx pgx.Tx, o *outreach, turn string) (int64, error) {
	rules := o.quiet() + o.calm() + o.wanted()
	where, args, err := o.who(ctx, tx, 5)
	if err != nil {
		return 0, err
	}
	if where = "(" + where + ")" + rules; o.Hold > 0 && o.Kind == "campaign" && o.Again == nil {
		w, held, err := o.who(ctx, tx, 4)
		if err != nil {
			return 0, err
		}
		if _, err = tx.Exec(ctx, "INSERT INTO mkt_held(company_id,kind,ref,contact_id) SELECT $1,'campaign',$2::bigint,k.id FROM contacts k WHERE k.company_id=$1 AND EXISTS (SELECT 1 FROM "+appFrom+" WHERE v.contact_id=k.id AND "+o.appOn()+") AND ("+w+")"+rules+" AND in_share(k.id,'campaign'||$2::bigint,$3::int) ON CONFLICT DO NOTHING", append([]any{o.Company, o.ID, o.Hold}, held...)...); err != nil {
			return 0, err
		}
		where += " AND NOT EXISTS (SELECT 1 FROM mkt_held h WHERE h.kind='campaign' AND h.ref=" + itoa(o.ID) + " AND h.contact_id=k.id)"
	}
	t, err := tx.Exec(ctx, `INSERT INTO outreach_people(company_id,outreach_id,contact_id,turn,address,name,variant) SELECT $1,$2,contact_id,$3,id::text,name,CASE WHEN $4::int=0 THEN '' WHEN n*100<=$4*total THEN CASE WHEN n%2=1 THEN 'a' ELSE 'b' END ELSE '' END
		FROM (SELECT x.*,row_number() OVER (ORDER BY md5(x.id::text||($2::bigint)::text)) AS n,count(*) OVER () AS total FROM (`+o.appWho(where)+`) x) z ON CONFLICT DO NOTHING`, append([]any{o.Company, o.ID, turn, o.Share}, args...)...)
	if err == nil && o.Share == 0 {
		err = o.hours(ctx, tx)
	}
	return t.RowsAffected(), err
}

// appReach tells how many people a campaign would reach, and why others do not get it.
func (s *Server) appReach(ctx context.Context, tx pgx.Tx, o *outreach) (M, error) {
	where, args, err := o.who(ctx, tx, 2)
	if err != nil {
		return nil, err
	}
	where = "(" + where + ")"
	args = append([]any{o.Company}, args...)
	var people, able, unknown, none, unwanted, enough, held int
	if err = tx.QueryRow(ctx, "SELECT count(*),count(*) FILTER (WHERE contact_id IS NULL) FROM ("+o.appWho(where+o.quiet()+o.calm()+o.wanted())+") x", args...).Scan(&able, &unknown); err != nil {
		return nil, err
	}
	on := "EXISTS (SELECT 1 FROM " + appFrom + " WHERE v.contact_id=k.id AND " + o.appOn() + ")"
	if err = tx.QueryRow(ctx, "SELECT count(*),count(*) FILTER (WHERE NOT "+on+"),count(*) FILTER (WHERE "+on+" AND NOT (true"+o.wanted()+") AND NOT held_back(k.company_id,k.id)),count(*) FILTER (WHERE "+on+" AND NOT may_touch(k.company_id,k.id)),count(*) FILTER (WHERE "+on+" AND held_back(k.company_id,k.id)) FROM contacts k WHERE k.company_id=$1 AND "+where, args...).Scan(&people, &none, &unwanted, &enough, &held); err != nil {
		return nil, err
	}
	out := M{"people": people + unknown, "reach": able, "unknown": unknown, "no_address": none, "unwanted": unwanted}
	if o.Kind == "campaign" {
		out["held"] = held
		if !o.Past {
			out["enough"], out["asleep"] = enough, 0
		}
	}
	return out, nil
}

// appReady looks whether there is a bot that can send.
func (s *Server) appReady(ctx context.Context, o *outreach) error {
	c := &o.C
	if strings.TrimSpace(c.Text) == "" {
		return badField("text", "Write the message.")
	}
	if o.Share > 0 && strings.TrimSpace(c.TextB) == "" {
		return badField("text_b", "Write the second message, or switch the test off.")
	}
	if (strings.TrimSpace(c.Button) == "") != (strings.TrimSpace(c.URL) == "") {
		return badField("url", "The button needs words and an address.")
	}
	var bot bool
	if err := s.DB.Sys.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM chat_apps WHERE company_id=$1 AND kind IN ('telegram','line','viber') AND enabled AND ($2::bigint=0 OR id=$2))", o.Company, c.Bot).Scan(&bot); err != nil {
		return err
	} else if !bot {
		return conflict("Connect a bot of Telegram, LINE or Viber first.")
	}
	return nil
}

type appOffer struct {
	Person                  int64 // one of chat_app_people
	Text, Image, Label, URL string
	Test                    bool
}

// appSend writes to one person, and keeps the message in the chat, so that the team sees what an answer is about.
func (s *Server) appSend(ctx context.Context, company int64, m appOffer) error {
	var account, chat int64
	var may bool
	if s.DB.Sys.QueryRow(ctx, "SELECT v.account_id,v.id,p.gone_at IS NULL AND (p.offers OR $3) AND t.enabled FROM "+appFrom+" WHERE p.id=$1 AND p.company_id=$2", m.Person, company, m.Test).Scan(&account, &chat, &may) != nil || !may {
		return errNoApp
	}
	a, err := s.account(ctx, "a.id=$1", account)
	if err != nil {
		return err
	}
	c, err := s.convByID(ctx, chat)
	if err != nil {
		return err
	}
	x := content{Text: m.Text}
	if m.URL != "" {
		x.Link = [2]string{first(m.Label, "Open"), m.URL}
	}
	l := x.build(a.Channel, "")
	if m.Image != "" {
		if strings.HasPrefix(m.Image, "/m/") {
			m.Image = s.Cfg.PublicURL + m.Image
		}
		card := M{"title": m.Text, "image_url": m.Image}
		if m.URL != "" {
			card["buttons"] = []M{{"type": "web_url", "title": x.Link[0], "url": m.URL}}
		}
		l = []M{{"attachment": M{"type": "template", "payload": M{"template_type": "generic", "elements": []M{card}}}}}
	}
	ext := ""
	for _, w := range l {
		if ext, err = s.say(ctx, a, c, w, false); err != nil {
			return err
		}
	}
	media := x.media()
	if m.Image != "" {
		media["image_url"] = m.Image
	}
	return s.addMessage(ctx, company, c.id, "out", "text", m.Text, ext, media, nil)
}

// appCampaign sends a campaign to one person.
func (s *Server) appCampaign(ctx context.Context, o *outreach, p *outPerson, v map[string]string, links *linkBook) error {
	text := o.C.Text
	if p.Variant == "b" {
		text = first(o.C.TextB, text)
	}
	m := appOffer{Person: atoi(p.Address), Text: flow.Fill(links.short(ctx, text, p.Code), v), Image: o.C.Image, Label: flow.Fill(o.C.Button, v), Test: strings.HasPrefix(p.Turn, "test")}
	if u := strings.TrimSpace(flow.Fill(o.C.URL, v)); u != "" {
		m.URL = links.of(ctx, u, p.Code, "button")
	}
	if most := map[bool]int{true: 1000, false: 4000}[m.Image != ""]; len([]rune(m.Text)) > most {
		return fmt.Errorf("The message has more than %d letters.", most)
	}
	if err := s.appSend(ctx, o.Company, m); errors.Is(err, errNoApp) {
		return errors.New("This person gets no messages from the bot any more.")
	} else if err != nil {
		return err
	}
	_, err := s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET status='delivered',sent_at=now(),error='' WHERE id=$1", p.ID)
	return err
}

// appTo writes to a contact in the newest chat with a bot, for automations and series.
func (s *Server) appTo(ctx context.Context, company, contact int64, m appOffer) error {
	if s.DB.Sys.QueryRow(ctx, "SELECT p.id FROM "+appFrom+" WHERE p.company_id=$1 AND v.contact_id=$2 AND "+(&outreach{}).appOn()+" ORDER BY p.last_at DESC LIMIT 1", company, contact).Scan(&m.Person) != nil {
		return errNoApp
	}
	return s.appSend(ctx, company, m)
}

// appCame counts an answer for the campaign that this person got last, and a goodbye as well.
func (s *Server) appCame(ctx context.Context, chat int64, col string) {
	s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET "+col+"=coalesce("+col+",now()) WHERE id=(SELECT x.id FROM chat_app_people p JOIN outreach_people x ON x.address=p.id::text AND x.company_id=p.company_id JOIN outreach o ON o.id=x.outreach_id AND o.channel='telegram' WHERE p.conversation_id=$1 AND x.turn NOT LIKE 'test%' AND x.sent_at>now()-interval '7 days' ORDER BY x.sent_at DESC LIMIT 1)", chat)
}

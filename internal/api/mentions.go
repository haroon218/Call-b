package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
)

// Mentions: places on Instagram and Facebook where somebody else names the company, and reviews of the Facebook page.

type mention struct {
	Kind, Media, Comment    string // post, comment or tag
	Name, Text, Image, Link string
	Likes, Comments         int
	At                      time.Time
}

func mentionResources() {
	define(&Resource{Name: "mentions", Module: "meta", Label: "Mentions", One: "mention", Table: "mentions", View: "inbox.view", Edit: "inbox.reply", NoCreate: true, NoDelete: true, Search: []string{"name", "text"}, Order: "t.at DESC,t.id DESC", Empty: "Nobody mentioned you yet.",
		Extra: "t.image,t.link,t.comments,(SELECT a.channel FROM meta_accounts a WHERE a.id=t.account_id) AS channel,(SELECT u.name FROM users u WHERE u.id=t.replied_by) AS replied_name",
		Fields: []Field{f("at", "When", "ts").RO().L(), f("account_id", "Account", "ref").To("meta_accounts").RO().L(), f("kind", "Where", "enum").E("post", "comment", "tag").RO().L(), f("name", "Who", "text").RO().L(), f("text", "Words", "text").RO().L(), f("likes", "Likes", "int").RO().L(),
			f("state", "Status", "enum").E("open", "done").L(), f("reply", "Our answer", "text").RO(), f("replied_at", "Answered", "ts").RO()}})
}

func (s *Server) mentioned(ctx context.Context, a *metaAccount, m mention) error {
	if m.At.IsZero() {
		m.At = time.Now()
	}
	var n int64
	var fresh bool
	err := s.DB.Sys.QueryRow(ctx, `INSERT INTO mentions AS m(company_id,account_id,kind,media_id,comment_id,name,text,image,link,likes,comments,at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		ON CONFLICT (account_id,media_id,comment_id) DO UPDATE SET text=coalesce(nullif(excluded.text,''),m.text),name=coalesce(nullif(excluded.name,''),m.name),image=coalesce(nullif(excluded.image,''),m.image),link=coalesce(nullif(excluded.link,''),m.link),likes=excluded.likes,comments=excluded.comments RETURNING id,xmax=0`,
		a.Company, a.ID, m.Kind, m.Media, m.Comment, cutRunes(m.Name, 200), cutRunes(strings.ReplaceAll(m.Text, "\x00", ""), 4000), m.Image, m.Link, m.Likes, m.Comments, m.At).Scan(&n, &fresh)
	if err != nil || !fresh {
		return err
	}
	s.changed("mentions", a.Company)
	if time.Since(m.At) < 48*time.Hour { // the first look at an account brings old ones
		s.Emit(a.Company, "mention.received", M{"mention_id": n, "channel": a.Channel, "kind": m.Kind, "name": m.Name, "text": m.Text, "url": m.Link})
	}
	return nil
}

type igMedia struct {
	ID, Username, Caption, Permalink string
	MediaURL                         string `json:"media_url"`
	Thumb                            string `json:"thumbnail_url"`
	Kind                             string `json:"media_type"`
	Time                             string `json:"timestamp"`
	Likes                            int    `json:"like_count"`
	Comments                         int    `json:"comments_count"`
}

func (m *igMedia) mention(kind string) mention {
	x := mention{Kind: kind, Media: m.ID, Name: m.Username, Text: m.Caption, Link: m.Permalink, Likes: m.Likes, Comments: m.Comments, Image: first(m.Thumb, map[bool]string{true: m.MediaURL}[m.Kind != "VIDEO"])}
	x.At, _ = time.Parse("2006-01-02T15:04:05-0700", m.Time)
	return x
}

const igMediaFields = "id,username,caption,permalink,media_url,media_type,timestamp,like_count,comments_count"

// igMention asks Instagram for the words, because the event brings only numbers.
func (s *Server) igMention(ctx context.Context, a *metaAccount, media, comment string) error {
	if comment == "" {
		var out struct {
			Media igMedia `json:"mentioned_media"`
		}
		if err := s.g(ctx, a.Token, "GET", a.External, url.Values{"fields": {"mentioned_media.media_id(" + media + "){" + igMediaFields + "}"}}, nil, &out); err != nil {
			slog.Warn("instagram mention", "err", err)
		}
		m := out.Media.mention("post")
		m.Media = media
		return s.mentioned(ctx, a, m)
	}
	var out struct {
		Comment struct {
			Text, Timestamp string
			Likes           int `json:"like_count"`
			From            struct{ Username string }
			Media           igMedia
		} `json:"mentioned_comment"`
	}
	if err := s.g(ctx, a.Token, "GET", a.External, url.Values{"fields": {"mentioned_comment.comment_id(" + comment + "){text,timestamp,like_count,from,media{id,permalink,media_url,media_type}}"}}, nil, &out); err != nil {
		slog.Warn("instagram mention", "err", err)
	}
	m := out.Comment.Media.mention("comment")
	m.Media, m.Comment, m.Text, m.Name, m.Likes = media, comment, out.Comment.Text, out.Comment.From.Username, out.Comment.Likes
	m.At, _ = time.Parse("2006-01-02T15:04:05-0700", out.Comment.Timestamp)
	return s.mentioned(ctx, a, m)
}

// mentionTick looks for pictures in which somebody tagged the company, and for reviews of the page. Meta sends no event for the first.
func (s *Server) mentionTick(ctx context.Context) {
	for range 20 {
		var n int64
		if s.DB.Sys.QueryRow(ctx, "UPDATE meta_accounts SET tags_at=now() WHERE id=(SELECT a.id FROM meta_accounts a JOIN companies c ON c.id=a.company_id AND c.status IN ('active','trial') AND 'meta'=ANY(c.modules) WHERE a.enabled AND a.channel IN ('instagram','facebook') AND (a.tags_at IS NULL OR a.tags_at<now()-interval '3 hours') ORDER BY a.tags_at NULLS FIRST LIMIT 1 FOR UPDATE OF a SKIP LOCKED) RETURNING id").Scan(&n) != nil {
			return
		}
		if a, err := s.account(ctx, "a.id=$1", n); err == nil {
			s.lookForTags(ctx, a)
		}
	}
}

func (s *Server) lookForTags(ctx context.Context, a *metaAccount) error {
	if a.Channel == "facebook" {
		return s.pageReviews(ctx, a)
	}
	var out struct{ Data []igMedia }
	if err := s.g(ctx, a.Token, "GET", a.External+"/tags", url.Values{"fields": {igMediaFields}, "limit": {"50"}}, nil, &out); err != nil {
		return err
	}
	for i := range out.Data {
		if err := s.mentioned(ctx, a, out.Data[i].mention("tag")); err != nil {
			return err
		}
	}
	return nil
}

// pageReviews reads what people wrote on the Facebook page: they recommend it or not. Not every page gives them away.
func (s *Server) pageReviews(ctx context.Context, a *metaAccount) error {
	var out struct {
		Data []struct {
			Time     string `json:"created_time"`
			Kind     string `json:"recommendation_type"`
			Text     string `json:"review_text"`
			Rating   int    `json:"rating"`
			Reviewer struct{ ID, Name string }
			Story    struct{ ID string } `json:"open_graph_story"`
		}
	}
	if err := s.g(ctx, a.Token, "GET", a.External+"/ratings", url.Values{"fields": {"created_time,recommendation_type,review_text,rating,reviewer,open_graph_story"}, "limit": {"100"}}, nil, &out); err != nil {
		return err
	}
	for _, x := range out.Data {
		stars := x.Rating
		if stars < 1 || stars > 5 {
			stars = map[string]int{"positive": 5, "negative": 1}[x.Kind]
		}
		at, err := time.Parse("2006-01-02T15:04:05-0700", x.Time)
		if stars == 0 || err != nil {
			continue
		}
		var n int64
		if err = s.DB.Sys.QueryRow(ctx, "INSERT INTO reviews(company_id,account_id,name,stars,text,status,source,external_id,at) VALUES($1,$2,$3,$4,$5,'shown','facebook',$6,$7) ON CONFLICT (company_id,source,external_id) WHERE external_id<>'' DO NOTHING RETURNING id",
			a.Company, a.ID, cutRunes(x.Reviewer.Name, 200), stars, cutRunes(x.Text, 4000), first(x.Story.ID, x.Reviewer.ID+"_"+x.Time), at).Scan(&n); db.NotFound(err) {
			continue
		} else if err != nil {
			return err
		}
		if time.Since(at) < 48*time.Hour {
			s.reviewCame(a.Company, n, 0, "", stars, x.Text, "facebook")
		}
	}
	s.changed("reviews", a.Company)
	return nil
}

func (s *Server) mentionRoutes() {
	h := s.handle
	h("POST /api/mentions/look", "inbox.view", func(r *http.Request, id *Ident) (any, error) {
		if !s.limits.ok("tags:"+itoa(id.Company), 6, time.Minute) {
			return nil, &Err{429, "slow_down", "We looked just now. Wait a minute.", ""}
		}
		rows, err := s.DB.Sys.Query(r.Context(), "SELECT id FROM meta_accounts WHERE company_id=$1 AND enabled AND channel IN ('instagram','facebook') ORDER BY id", id.Company)
		if err != nil {
			return nil, err
		}
		problems := []string{}
		for _, n := range must(pgx.CollectRows(rows, pgx.RowTo[int64])) {
			a, err := s.account(r.Context(), "a.id=$1", n)
			if err != nil {
				continue
			}
			if err = s.lookForTags(r.Context(), a); err != nil {
				problems = append(problems, map[string]string{"instagram": "Instagram", "facebook": "Facebook"}[a.Channel]+": "+err.Error())
			}
			s.DB.Sys.Exec(r.Context(), "UPDATE meta_accounts SET tags_at=now() WHERE id=$1", n)
		}
		return M{"problems": problems}, nil
	})
	h("POST /api/mentions/{id}/reply", "inbox.reply", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Text string `json:"text"`
		}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		if in.Text = strings.TrimSpace(in.Text); in.Text == "" || len([]rune(in.Text)) > 1000 {
			return nil, badField("text", "Write at most 1000 characters.")
		}
		var account int64
		var kind, media, comment, had string
		if err = s.tenant(r, id, func(tx pgx.Tx) error {
			return tx.QueryRow(r.Context(), "SELECT account_id,kind,media_id,comment_id,reply FROM mentions WHERE id=$1", n).Scan(&account, &kind, &media, &comment, &had)
		}); err != nil {
			return nil, err
		}
		ctx := r.Context()
		a, err := s.account(ctx, "a.id=$1 AND a.enabled", account)
		switch {
		case db.NotFound(err):
			return nil, conflict("This account is switched off.")
		case err != nil:
			return nil, err
		case had != "":
			return nil, conflict("Somebody answered already.")
		case kind == "tag":
			return nil, conflict("Instagram allows an answer only where somebody wrote your name. Open the post to write there.")
		}
		var out json.RawMessage
		if a.Channel == "instagram" {
			b := M{"media_id": media, "message": in.Text}
			if comment != "" {
				b["comment_id"] = comment
			}
			err = s.g(ctx, a.Token, "POST", a.External+"/mentions", nil, b, &out)
		} else {
			err = s.g(ctx, a.Token, "POST", first(comment, media)+"/comments", nil, M{"message": in.Text}, &out)
		}
		if err != nil {
			return nil, metaErr(err)
		}
		_, err = s.DB.Sys.Exec(ctx, "UPDATE mentions SET reply=$2,replied_at=now(),replied_by=$3,state='done' WHERE id=$1", n, in.Text, null(id.User))
		s.changed("mentions", id.Company)
		return M{"ok": true}, err
	})
}

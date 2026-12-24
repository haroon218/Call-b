package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Posts on Facebook pages and Instagram accounts. Meta keeps them, so nothing is stored here.

type post struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	Link     string `json:"link"`
	Image    string `json:"image"`
	At       string `json:"at"`
	Likes    int    `json:"likes"`
	Comments int    `json:"comments"`
}

func (s *Server) postList(r *http.Request, id *Ident) (any, error) {
	a, err := s.ownAccount(r, id, "id")
	if err != nil {
		return nil, err
	}
	path, fields := a.External+"/posts", "id,message,created_time,permalink_url,full_picture,likes.summary(true).limit(0),comments.summary(true).limit(0)"
	switch a.Channel {
	case "facebook":
	case "instagram":
		path, fields = a.External+"/media", "id,caption,timestamp,permalink,media_url,thumbnail_url,like_count,comments_count"
	default:
		return nil, bad("Only Facebook pages and Instagram accounts have posts.")
	}
	var out struct{ Data []json.RawMessage }
	if err = s.g(r.Context(), a.Token, "GET", path, url.Values{"fields": {fields}, "limit": {"30"}}, nil, &out); err != nil {
		return nil, metaErr(err)
	}
	type count struct {
		Summary struct {
			Total int `json:"total_count"`
		}
	}
	rows := []post{}
	for _, raw := range out.Data {
		var x struct {
			ID, Message, Caption, Permalink, Timestamp string
			Created                                    string `json:"created_time"`
			PermaURL                                   string `json:"permalink_url"`
			Picture                                    string `json:"full_picture"`
			Media                                      string `json:"media_url"`
			Thumb                                      string `json:"thumbnail_url"`
			LikeCount                                  int    `json:"like_count"`
			CommentCount                               int    `json:"comments_count"`
			Likes, Comments                            count
		}
		if json.Unmarshal(raw, &x) != nil {
			continue
		}
		rows = append(rows, post{x.ID, first(x.Message, x.Caption), first(x.PermaURL, x.Permalink), first(x.Picture, x.Thumb, x.Media), first(x.Created, x.Timestamp), x.LikeCount + x.Likes.Summary.Total, x.CommentCount + x.Comments.Summary.Total})
	}
	return M{"rows": rows}, nil
}

func (s *Server) postCreate(r *http.Request, id *Ident) (any, error) {
	a, err := s.ownAccount(r, id, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Text  string     `json:"text"`
		Link  string     `json:"link"`
		Image string     `json:"image"`
		At    *time.Time `json:"at"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	in.Text = strings.TrimSpace(in.Text)
	for f, v := range map[string]string{"link": in.Link, "image": in.Image} {
		if v != "" && !strings.HasPrefix(v, "https://") {
			return nil, badField(f, "Enter an address that starts with https://.")
		}
	}
	ctx := r.Context()
	var out sent
	switch a.Channel {
	case "facebook":
		m, path := M{"message": in.Text}, a.External+"/feed"
		if in.Text == "" && in.Link == "" && in.Image == "" {
			return nil, badField("text", "Write something first.")
		}
		if in.Image != "" {
			m, path = M{"caption": in.Text, "url": in.Image}, a.External+"/photos"
		} else if in.Link != "" {
			m["link"] = in.Link
		}
		if in.At != nil {
			if d := time.Until(*in.At); d < 10*time.Minute || d > 30*24*time.Hour {
				return nil, badField("at", "Facebook takes times between 10 minutes and 30 days from now.")
			}
			m["published"], m["scheduled_publish_time"] = false, in.At.Unix()
		}
		err = s.g(ctx, a.Token, "POST", path, nil, m, &out)
	case "instagram":
		if in.Image == "" {
			return nil, badField("image", "Instagram needs a public picture address.")
		}
		if in.At != nil {
			return nil, badField("at", "Instagram posts go out right away.")
		}
		if len([]rune(in.Text)) > 2200 {
			return nil, badField("text", "Instagram allows 2200 characters.")
		}
		if err = s.g(ctx, a.Token, "POST", a.External+"/media", nil, M{"image_url": in.Image, "caption": in.Text}, &out); err != nil {
			break
		}
		made := out.ID
		// Meta fetches the picture first. Publishing works once that is done.
		for range 10 {
			var st struct {
				Code string `json:"status_code"`
			}
			if s.g(ctx, a.Token, "GET", made, url.Values{"fields": {"status_code"}}, nil, &st) != nil || st.Code != "IN_PROGRESS" {
				break
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(2 * time.Second):
			}
		}
		out = sent{}
		err = s.g(ctx, a.Token, "POST", a.External+"/media_publish", nil, M{"creation_id": made}, &out)
	default:
		return nil, bad("Only Facebook pages and Instagram accounts have posts.")
	}
	if err != nil {
		return nil, metaErr(err)
	}
	s.audit(r, id, "published a post", "meta_accounts", a.ID, nil)
	return M{"id": out.id()}, nil
}

// templateRemove deletes a template at Meta and here. Meta deletes one language only when it gets the ID too.
func (s *Server) templateRemove(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	t, err := s.template(r.Context(), id.Company, n)
	if err != nil {
		return nil, err
	}
	var used bool
	if err = s.DB.Sys.QueryRow(r.Context(), "SELECT exists(SELECT 1 FROM wa_broadcasts WHERE template_id=$1)", n).Scan(&used); err != nil {
		return nil, err
	}
	if used {
		return nil, conflict("A broadcast uses this template.")
	}
	if t.External != "" {
		a, err := s.account(r.Context(), "a.id=$1", t.Account)
		if err != nil {
			return nil, err
		}
		if err = s.g(r.Context(), a.Token, "DELETE", a.WABA+"/message_templates", url.Values{"name": {t.Name}, "hsm_id": {t.External}}, nil, nil); err != nil {
			return nil, metaErr(err)
		}
	}
	_, err = s.DB.Sys.Exec(r.Context(), "DELETE FROM wa_templates WHERE id=$1", n)
	s.audit(r, id, "deleted", "wa_templates", n, nil)
	return nil, err
}

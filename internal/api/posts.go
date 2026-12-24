package api

import (
	"encoding/json"
	"net/http"
	"net/url"
)

// The newest posts of an account, read from Meta. Planning and publishing is in social.go.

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

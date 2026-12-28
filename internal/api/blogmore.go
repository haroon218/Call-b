package api

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/article"
	"github.com/haroon218/call-b/internal/db"
)

// Articles for other programs, articles from another blog, and the report.

func (s *Server) blogAPI() {
	const cols = `p.id,p.name AS title,p.slug,p.summary,p.picture,p.picture_alt,p.tags,p.words,p.pinned,p.live_at AS published_at,coalesce(p.fresh_at,p.live_at) AS updated_at,(SELECT name FROM blog_topics t WHERE t.id=p.topic_id) AS topic,(SELECT name FROM blog_authors a WHERE a.id=p.author_id) AS author,coalesce(nullif(p.lang,''),$1) AS lang`
	tidy := func(set *blogSetup, l []M) {
		for _, x := range l {
			x["url"] = s.blogAt(set) + "/" + fmt.Sprint(x["slug"])
			x["picture"] = s.absolute(set.company, strOf(x["picture"]))
		}
	}
	s.v1("GET /v1/blog/articles", "articles", func(r *http.Request, k *apiKey) (any, error) {
		ctx, q, n := r.Context(), r.URL.Query(), max(1, qInt(r, "limit", 20, 100))
		set, err := s.blogOf(ctx, k.Company)
		if err != nil {
			return nil, err
		}
		var rows json.RawMessage
		if err = s.DB.Tenant(ctx, k.Company, func(tx pgx.Tx) (err error) {
			rows, err = db.List(ctx, tx, "SELECT "+cols+" FROM blog_posts p WHERE p.state='live' AND ($2='' OR EXISTS (SELECT 1 FROM blog_topics t WHERE t.id=p.topic_id AND $2 IN (t.slug,t.name))) AND ($3='' OR $3=ANY(p.tags)) AND ($4='' OR coalesce(nullif(p.lang,''),$1)=$4) ORDER BY p.live_at DESC,p.id DESC LIMIT "+itoa(int64(n+1))+" OFFSET "+itoa(int64(qInt(r, "skip", 0, 1<<30))), set.Lang, q.Get("topic"), q.Get("tag"), q.Get("lang"))
			return
		}); err != nil {
			return nil, err
		}
		l := mapsOf(rows)
		more := len(l) > int(n)
		if more {
			l = l[:n]
		}
		tidy(set, l)
		if l == nil {
			l = []M{}
		}
		return M{"articles": l, "more": more}, nil
	})
	s.v1("GET /v1/blog/articles/{slug}", "articles", func(r *http.Request, k *apiKey) (any, error) {
		ctx := r.Context()
		set, err := s.blogOf(ctx, k.Company)
		if err != nil {
			return nil, err
		}
		var one json.RawMessage
		if err = s.DB.Tenant(ctx, k.Company, func(tx pgx.Tx) (err error) {
			one, err = db.One(ctx, tx, "SELECT "+cols+",p.body AS html,p.seo_title,p.seo_about FROM blog_posts p WHERE p.state='live' AND $2 IN (p.slug,p.id::text)", set.Lang, r.PathValue("slug"))
			return
		}); err != nil {
			return nil, err
		}
		l := mapsOf(one)
		tidy(set, l)
		x := l[0]
		lang := strOf(x["lang"])
		body, _ := article.Show(strOf(x["html"]), func(kind string, get func(string) string, f *article.Facts) string {
			if kind == "form" { // a form belongs to our own page
				return ""
			}
			v, _, e := s.blogPart(ctx, set, kind, get, f, blogWords[lang], strOf(x["slug"]))
			if e != nil {
				err = e
			}
			return v
		}, s.blogOwner(ctx, k.Company))
		x["html"] = strings.ReplaceAll(body, `src="/m/`, `src="`+s.site(k.Company)+"/m/")
		return M{"article": x}, err
	})
	write := func(r *http.Request, k *apiKey) (any, error) {
		var in struct {
			Title, HTML, Summary, Slug, Topic, Author, Picture, Word, Lang *string
			PictureAlt                                                     *string `json:"picture_alt"`
			SeoTitle                                                       *string `json:"seo_title"`
			SeoAbout                                                       *string `json:"seo_about"`
			Tags                                                           []string
			Publish                                                        bool
			At                                                             *time.Time
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.At != nil && in.At.Before(time.Now()) {
			return nil, badField("at", "Choose a time in the future.")
		}
		ctx, id, n := r.Context(), k.ident(), atoi(r.PathValue("id"))
		set, err := s.blogOf(ctx, k.Company)
		if err != nil {
			return nil, err
		}
		var out M
		err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
			b, state := &blogText{}, ""
			if n != 0 {
				if b, state, err = s.blogRead(ctx, tx, n); err != nil {
					return err
				}
			}
			if state == "live" && in.At != nil {
				return conflict("The article is online already. Changes go online at once.")
			}
			for _, x := range []struct{ from, to *string }{{in.Title, &b.Name}, {in.HTML, &b.Body}, {in.Summary, &b.Summary}, {in.Slug, &b.Slug}, {in.Picture, &b.Picture}, {in.PictureAlt, &b.Alt}, {in.Word, &b.Word}, {in.Lang, &b.Lang}, {in.SeoTitle, &b.SeoTitle}, {in.SeoAbout, &b.SeoAbout}} {
				if x.from != nil {
					*x.to = *x.from
				}
			}
			b.Picture = strings.TrimPrefix(b.Picture, s.site(k.Company)+"/m/")
			if len(b.Picture) == 64 && !strings.Contains(b.Picture, "/") {
				b.Picture = "/m/" + b.Picture
			}
			if in.Tags != nil {
				b.Tags = in.Tags
			}
			for _, x := range []struct {
				name  *string
				to    **int64
				table string
			}{{in.Topic, &b.Topic, "blog_topics"}, {in.Author, &b.Author, "blog_authors"}} {
				if x.name != nil {
					if *x.to, err = blogNamed(ctx, tx, k.Company, x.table, *x.name); err != nil {
						return err
					}
				}
			}
			n, out, err = s.blogKeep(ctx, tx, id, n, b, "", in.Slug != nil && *in.Slug != "")
			if err == nil && (in.Publish || in.At != nil) {
				if err = b.ready(); err == nil {
					_, err = tx.Exec(ctx, "UPDATE blog_posts SET publish_at=$2 WHERE id=$1", n, in.At)
				}
			}
			return err
		})
		if err != nil {
			return nil, err
		}
		if in.Publish || in.At != nil {
			wait, err := s.askFirst(r, id, "article", n)
			if err != nil {
				return nil, err
			}
			if wait {
				out["waiting"] = true
			} else if err = s.blogGo(ctx, k.Company, n); err != nil {
				return nil, err
			} else {
				out["state"], out["changed"] = map[bool]string{true: "planned", false: "live"}[in.At != nil], false
			}
		}
		s.audit(r, id, "saved", "blog_posts", n, nil)
		s.changed("blog_posts", k.Company)
		delete(out, "updated_at")
		out["url"] = s.blogAt(set) + "/" + fmt.Sprint(out["slug"])
		return M{"article": out}, nil
	}
	s.v1("POST /v1/blog/articles", "articles", write)
	s.v1("PUT /v1/blog/articles/{id}", "articles", write)
}

// blogNamed finds a topic or an author by the name, and adds a new one when there is none.
func blogNamed(ctx context.Context, tx pgx.Tx, company int64, table, name string) (*int64, error) {
	if name = cutRunes(strings.TrimSpace(name), 200); name == "" {
		return nil, nil
	}
	var id int64
	err := tx.QueryRow(ctx, "SELECT id FROM "+table+" WHERE lower(name)=lower($1) OR slug=$1 ORDER BY id LIMIT 1", name).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		slug := first(article.Slug(name), "n"+itoa(time.Now().UnixNano()%1e9))
		err = tx.QueryRow(ctx, "INSERT INTO "+table+"(company_id,name,slug) VALUES($1,$2,CASE WHEN EXISTS (SELECT 1 FROM "+table+" WHERE slug=$3) THEN $3||'-'||floor(random()*10000)::text ELSE $3 END) RETURNING id", company, name, slug).Scan(&id)
	}
	return &id, err
}

// ── articles from another blog ──

func (s *Server) blogBring(r *http.Request, id *Ident) (any, error) {
	var in struct {
		URL  string
		Live bool
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	in.URL = strings.TrimSpace(in.URL)
	if in.URL != "" && !strings.Contains(in.URL, "://") {
		in.URL = "https://" + in.URL
	}
	if u, err := url.Parse(in.URL); err != nil || !httpAddr.MatchString(in.URL) || !strings.Contains(u.Hostname(), ".") || len(in.URL) > 500 {
		return nil, badField("url", "Write the address of the blog, for example www.example.com/blog.")
	}
	if m, err := s.mktSetupOf(r.Context(), id.Company); err != nil {
		return nil, err
	} else if in.Live && slices.Contains(m.Approve, "article") && !(id.Can("marketing.approve") && !m.Two) {
		return nil, badField("live", "Articles need an approval in your company. Bring them in as drafts.")
	}
	var n int64
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), "INSERT INTO blog_imports(company_id,url,live,user_id) VALUES($1,$2,$3,$4) RETURNING id", id.Company, in.URL, in.Live, null(id.User)).Scan(&n)
	})
	if dup(err) {
		return nil, conflict("Another import is still running. Wait until it is done.")
	} else if err != nil {
		return nil, err
	}
	s.audit(r, id, "create", "blog_imports", n, M{"url": in.URL})
	select {
	case s.blogWake <- struct{}{}:
	default:
	}
	return M{"id": n}, nil
}

type oldPost struct {
	Title, Link, About, Body, Picture, By, Topic string
	Tags                                         []string
	At                                           time.Time
}

func (s *Server) blogBringTick(ctx context.Context) {
	for ctx.Err() == nil {
		var id, company, user int64
		var from string
		var live bool
		err := s.DB.Sys.QueryRow(ctx, `UPDATE blog_imports SET state='working',beat_at=now() WHERE id=(SELECT id FROM blog_imports WHERE state='waiting' OR state='working' AND beat_at<now()-interval '5 minutes' ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING id,company_id,coalesce(user_id,0),url,live`).Scan(&id, &company, &user, &from, &live)
		if errors.Is(err, pgx.ErrNoRows) {
			return
		} else if err != nil {
			slog.Error("blog import", "err", err)
			return
		}
		problem := ""
		if err = s.blogCopy(ctx, id, company, user, from, live); err != nil {
			var no *Err
			if errors.As(err, &no) {
				problem = no.Message
			} else {
				slog.Error("blog import", "id", id, "err", err)
				problem = "Something went wrong on our side. Start it again; what is here already stays."
			}
		}
		s.DB.Sys.Exec(ctx, "UPDATE blog_imports SET state=CASE WHEN $2='' THEN 'done' ELSE 'failed' END,problem=$2,done_at=now() WHERE id=$1", id, problem)
		s.changed("blog_posts", company)
		s.changed("blog_imports", company)
	}
}

func (s *Server) blogCopy(ctx context.Context, id, company, user int64, from string, live bool) error {
	base := strings.TrimRight(from, "/")
	u, err := url.Parse(base)
	if err != nil {
		return bad("This address cannot be read.")
	}
	root := u.Scheme + "://" + u.Host
	who := &Ident{User: user, Company: company, system: true}
	seen := 0
	take := func(l []oldPost) error {
		for _, p := range l {
			if seen >= 1000 {
				return nil
			}
			seen++
			if err := s.blogCopyOne(ctx, id, who, p, root, live); err != nil {
				return err
			}
		}
		s.changed("blog_imports", company)
		return nil
	}
	// WordPress gives everything page by page. It may live in a folder.
	for _, at := range slices.Compact([]string{base, root}) {
		for page := 1; page <= 50; page++ {
			code, b, err := s.Out.Get(ctx, fmt.Sprintf("%s/wp-json/wp/v2/posts?per_page=20&page=%d&_embed=1", at, page), 20<<20)
			var l []wpPost
			if err != nil || code != 200 || json.Unmarshal(b, &l) != nil {
				if page > 1 && code == 400 { // after the last page
					return s.blogLinks(ctx, company)
				}
				if page > 1 {
					return bad("The website stopped answering in the middle. Start it again; what is here already stays.")
				}
				break
			}
			if page == 1 {
				s.DB.Sys.Exec(ctx, "UPDATE blog_imports SET kind='WordPress' WHERE id=$1", id)
			}
			posts := []oldPost{}
			for _, x := range l {
				posts = append(posts, x.plain())
			}
			if err = take(posts); err != nil {
				return err
			}
			if len(l) < 20 {
				return s.blogLinks(ctx, company)
			}
		}
	}
	// Every other blog: the feed. The page itself says where it is.
	try := []string{from}
	if code, b, err := s.Out.Get(ctx, from, 5<<20); err == nil && code == 200 {
		if l := feedPosts(b); len(l) > 0 {
			try = nil
			s.DB.Sys.Exec(ctx, "UPDATE blog_imports SET kind='Feed' WHERE id=$1", id)
			if err := take(l); err != nil {
				return err
			}
			return s.blogLinks(ctx, company)
		}
		for _, m := range feedLink.FindAllString(string(b), 10) {
			if h := hrefIn.FindStringSubmatch(m); h != nil && !strings.Contains(m, "comments") {
				if v, err := u.Parse(html.UnescapeString(h[1])); err == nil {
					try = append(try, v.String())
				}
			}
		}
	}
	try = append(try, base+"/feed", base+"/rss.xml", base+"/feed.xml", base+"/atom.xml", root+"/feed", root+"/rss.xml")
	for i, a := range try[1:] {
		if slices.Contains(try[:i+1], a) {
			continue
		}
		if code, b, err := s.Out.Get(ctx, a, 20<<20); err == nil && code == 200 {
			if l := feedPosts(b); len(l) > 0 {
				s.DB.Sys.Exec(ctx, "UPDATE blog_imports SET kind='Feed' WHERE id=$1", id)
				if err := take(l); err != nil {
					return err
				}
				return s.blogLinks(ctx, company)
			}
		}
	}
	return bad("We found no articles there. The website has to be WordPress or have a feed (RSS). Try the address of the feed itself.")
}

var (
	feedLink = regexp.MustCompile(`(?i)<link[^>]+application/(?:rss|atom)\+xml[^>]*>`)
	hrefIn   = regexp.MustCompile(`(?i)href=["']([^"']+)["']`)
	tagsIn   = regexp.MustCompile(`<[^>]*>`)
	picIn    = regexp.MustCompile(`src="(https?://[^"]+)"`)
	moreMark = regexp.MustCompile(`\s*(\[(…|&hellip;|\.\.\.)\]|…|\.\.\.)\s*$`)
)

func onlyText(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(tagsIn.ReplaceAllString(s, " "))), " ")
}

type wpText struct{ Rendered string }
type wpPost struct {
	Link    string `json:"link"`
	Date    string `json:"date_gmt"`
	Title   wpText `json:"title"`
	Content wpText `json:"content"`
	Excerpt wpText `json:"excerpt"`
	More    struct {
		Author []struct{ Name string } `json:"author"`
		Media  []struct {
			Source string `json:"source_url"`
		} `json:"wp:featuredmedia"`
		Terms [][]struct{ Name, Taxonomy string } `json:"wp:term"`
	} `json:"_embedded"`
}

func (x *wpPost) plain() oldPost {
	p := oldPost{Title: onlyText(x.Title.Rendered), Link: x.Link, About: moreMark.ReplaceAllString(onlyText(x.Excerpt.Rendered), ""), Body: x.Content.Rendered}
	p.At, _ = time.Parse("2006-01-02T15:04:05", x.Date)
	if len(x.More.Author) > 0 {
		p.By = x.More.Author[0].Name
	}
	if len(x.More.Media) > 0 {
		p.Picture = x.More.Media[0].Source
	}
	for _, l := range x.More.Terms {
		for _, t := range l {
			switch name := html.UnescapeString(t.Name); {
			case t.Taxonomy == "category" && p.Topic == "" && !strings.EqualFold(name, "Uncategorized"):
				p.Topic = name
			case t.Taxonomy == "post_tag":
				p.Tags = append(p.Tags, name)
			}
		}
	}
	return p
}

// feedPosts reads RSS and Atom.
func feedPosts(b []byte) (l []oldPost) {
	var f struct {
		Items []struct {
			Title  string   `xml:"title"`
			Link   string   `xml:"link"`
			Date   string   `xml:"pubDate"`
			About  string   `xml:"description"`
			Full   string   `xml:"http://purl.org/rss/1.0/modules/content/ encoded"`
			By     string   `xml:"http://purl.org/dc/elements/1.1/ creator"`
			Groups []string `xml:"category"`
			Media  []struct {
				URL string `xml:"url,attr"`
			} `xml:"http://search.yahoo.com/mrss/ content"`
			File struct {
				URL  string `xml:"url,attr"`
				Type string `xml:"type,attr"`
			} `xml:"enclosure"`
		} `xml:"channel>item"`
		Entries []struct {
			Title string `xml:"title"`
			Links []struct {
				Href string `xml:"href,attr"`
				Rel  string `xml:"rel,attr"`
			} `xml:"link"`
			Date    string `xml:"published"`
			Changed string `xml:"updated"`
			About   string `xml:"summary"`
			Full    string `xml:"content"`
			By      string `xml:"author>name"`
			Groups  []struct {
				Term string `xml:"term,attr"`
			} `xml:"category"`
		} `xml:"entry"`
	}
	d := xml.NewDecoder(bytes.NewReader(b))
	d.Strict = false
	if !bytes.Contains(b[:min(len(b), 2000)], []byte("<rss")) && !bytes.Contains(b[:min(len(b), 2000)], []byte("<feed")) || d.Decode(&f) != nil {
		return nil
	}
	for _, x := range f.Items {
		p := oldPost{Title: onlyText(x.Title), Link: strings.TrimSpace(x.Link), Body: first(x.Full, x.About), By: strings.TrimSpace(x.By)}
		if x.Full != "" {
			p.About = moreMark.ReplaceAllString(onlyText(x.About), "")
		}
		for _, form := range []string{time.RFC1123Z, time.RFC1123, "Mon, 2 Jan 2006 15:04:05 -0700", time.RFC3339} {
			if t, err := time.Parse(form, strings.TrimSpace(x.Date)); err == nil {
				p.At = t
				break
			}
		}
		if strings.HasPrefix(x.File.Type, "image/") {
			p.Picture = x.File.URL
		} else if len(x.Media) > 0 {
			p.Picture = x.Media[0].URL
		}
		for i, g := range x.Groups {
			if i == 0 {
				p.Topic = strings.TrimSpace(g)
			} else {
				p.Tags = append(p.Tags, strings.TrimSpace(g))
			}
		}
		l = append(l, p)
	}
	for _, x := range f.Entries {
		p := oldPost{Title: onlyText(x.Title), Body: first(x.Full, x.About), By: strings.TrimSpace(x.By)}
		if x.Full != "" {
			p.About = onlyText(x.About)
		}
		for _, k := range x.Links {
			if k.Rel == "" || k.Rel == "alternate" {
				p.Link = k.Href
			}
		}
		p.At, _ = time.Parse(time.RFC3339, strings.TrimSpace(first(x.Date, x.Changed)))
		for _, g := range x.Groups {
			p.Tags = append(p.Tags, g.Term)
		}
		l = append(l, p)
	}
	return slices.DeleteFunc(l, func(p oldPost) bool { return p.Title == "" || p.Link == "" })
}

func (s *Server) blogCopyOne(ctx context.Context, imp int64, id *Ident, p oldPost, root string, live bool) error {
	count := func(col string, n int) {
		s.DB.Sys.Exec(ctx, "UPDATE blog_imports SET total=total+$2,"+col+"="+col+"+1,beat_at=now() WHERE id=$1", imp, n)
	}
	u, err := url.Parse(p.Link)
	if err != nil || p.Title == "" {
		return nil
	}
	if !u.IsAbs() {
		if v, err := url.Parse(root); err == nil {
			u = v.ResolveReference(u)
		}
	}
	p.Link = u.String()
	var there bool
	if err = s.DB.Sys.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM blog_posts WHERE company_id=$1 AND came_from=$2)", id.Company, p.Link).Scan(&there); err != nil {
		return err
	} else if there {
		count("known", 1)
		return nil
	}
	// The pictures come along, because the old website may end one day.
	got := map[string]string{}
	bring := func(from string) string {
		from = html.UnescapeString(from)
		if v, ok := got[from]; ok {
			return first(v, from)
		}
		if len(got) >= 40 {
			return from
		}
		got[from] = s.blogPicture(ctx, id.Company, from)
		if got[from] != "" {
			count("pictures", 0)
		}
		return first(got[from], from)
	}
	text := article.Clean(p.Body)
	text = picIn.ReplaceAllStringFunc(text, func(m string) string {
		return `src="` + html.EscapeString(bring(picIn.FindStringSubmatch(m)[1])) + `"`
	})
	tags := []string{}
	for _, t := range p.Tags {
		if t != "" && len(tags) < 20 {
			tags = append(tags, cutRunes(t, 40))
		}
	}
	b := &blogText{Name: cutRunes(p.Title, 200), Summary: cutRunes(p.About, 600), Body: text, Tags: tags}
	if v := strings.ToLower(path.Base(strings.TrimSuffix(u.Path, "/"))); blogSlug.MatchString(v) && len(v) <= 80 && !slices.Contains(blogOwn, v) {
		b.Slug = v
	}
	if p.Picture != "" {
		b.Picture = bring(p.Picture)
		if !isPicture(b.Picture) {
			b.Picture = ""
		}
	}
	if p.At.IsZero() || p.At.After(time.Now()) {
		p.At = time.Now()
	}
	err = s.DB.Tenant(ctx, id.Company, func(tx pgx.Tx) error {
		var err error
		if b.Topic, err = blogNamed(ctx, tx, id.Company, "blog_topics", p.Topic); err != nil {
			return err
		}
		if b.Author, err = blogNamed(ctx, tx, id.Company, "blog_authors", p.By); err != nil {
			return err
		}
		n, _, err := s.blogKeep(ctx, tx, id, 0, b, "", false)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "UPDATE blog_posts SET came_from=$2,live_at=$3,created_at=least(created_at,$3),mailed_at=now(),state=CASE WHEN $4 AND words>0 THEN 'live' ELSE 'draft' END WHERE id=$1", n, p.Link, p.At, live); err != nil {
			return err
		}
		// On the own domain the old address may have been /blog/2024/05/title.
		if old := strings.Trim(strings.ToLower(u.Path), "/"); strings.HasPrefix(old, "blog/") && strings.TrimPrefix(old, "blog/") != b.Slug {
			_, err = tx.Exec(ctx, "INSERT INTO blog_moves(company_id,slug,post_id) VALUES($1,$2,$3) ON CONFLICT DO NOTHING", id.Company, cutRunes(strings.TrimPrefix(old, "blog/"), 200), n)
		}
		return err
	})
	var no *Err
	if errors.As(err, &no) && no.Status < 500 { // one strange article does not stop the others
		slog.Warn("blog import", "url", p.Link, "err", err)
		count("total", 0)
		return nil
	} else if err != nil {
		return err
	}
	count("made", 1)
	return nil
}

func (s *Server) blogPicture(ctx context.Context, company int64, from string) string {
	code, b, err := s.Out.Get(ctx, from, 12<<20)
	if err != nil || code != 200 || len(b) < 40 {
		return ""
	}
	mime := http.DetectContentType(b)
	if !slices.Contains([]string{"image/jpeg", "image/png", "image/webp", "image/gif"}, mime) {
		return ""
	}
	name := "Picture"
	if u, err := url.Parse(from); err == nil {
		name = cutRunes(clean(path.Base(u.Path)), 150)
	}
	var token string
	if s.DB.Sys.QueryRow(ctx, "INSERT INTO media_files(company_id,name,mime,size,library) VALUES($1,$2,$3,$4,false) RETURNING token", company, name, mime, len(b)).Scan(&token) != nil {
		return ""
	}
	if os.MkdirAll(s.Cfg.MediaDir, 0o750) != nil || os.WriteFile(s.mediaPath(token), b, 0o640) != nil {
		s.DB.Sys.Exec(ctx, "DELETE FROM media_files WHERE token=$1", token)
		return ""
	}
	return "/m/" + token
}

// blogLinks lets links between the articles that came over lead to their new places.
func (s *Server) blogLinks(ctx context.Context, company int64) error {
	set, err := s.blogOf(ctx, company)
	if err != nil {
		return err
	}
	rows, err := s.DB.Sys.Query(ctx, "SELECT id,came_from,slug,body FROM blog_posts WHERE company_id=$1 AND came_from<>'' LIMIT 5000", company)
	if err != nil {
		return err
	}
	type post struct {
		ID               int64
		From, Slug, Body string
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[post])
	if err != nil {
		return err
	}
	to := map[string]string{}
	bareURL := func(u string) string {
		u, _, _ = strings.Cut(html.UnescapeString(u), "#")
		_, u, _ = strings.Cut(u, "://")
		return strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(u), "www."), "/")
	}
	for _, p := range l {
		to[bareURL(p.From)] = s.blogAt(set) + "/" + p.Slug
	}
	link := regexp.MustCompile(`href="(https?://[^"]+)"`)
	for _, p := range l {
		text := link.ReplaceAllStringFunc(p.Body, func(m string) string {
			if v := to[bareURL(link.FindStringSubmatch(m)[1])]; v != "" {
				return `href="` + html.EscapeString(v) + `"`
			}
			return m
		})
		if text != p.Body {
			if _, err = s.DB.Sys.Exec(ctx, "UPDATE blog_posts SET body=$2 WHERE id=$1 AND body=$3", p.ID, text, p.Body); err != nil {
				return err
			}
		}
	}
	return nil
}

// ── report ──

func blogReport(sp span, one, list query) {
	const days = " d.day>=($1::timestamptz AT TIME ZONE $3)::date AND d.day<=(($2::timestamptz-interval '1 second') AT TIME ZONE $3)::date "
	one("totals", `SELECT coalesce(sum(visits),0)::int AS visits,coalesce(sum(reads),0)::int AS reads,coalesce(sum(leads),0)::int AS leads,(SELECT count(*) FROM blog_posts WHERE state='live' AND live_at>=$1 AND live_at<$2) AS fresh,(SELECT count(*) FROM blog_posts WHERE state='live') AS live,
		(SELECT count(DISTINCT l.contact_id) FROM blog_leads l JOIN contacts k ON k.id=l.contact_id WHERE l.at>=$1 AND l.at<$2 AND k.source='blog') AS people FROM blog_days d WHERE`+days, sp.from, sp.to, sp.tz)
	list("series", `SELECT to_char(g,'YYYY-MM-DD') AS t,coalesce(sum(d.visits),0)::int AS visits,coalesce(sum(d.reads),0)::int AS reads,coalesce(sum(d.leads),0)::int AS leads FROM generate_series(($1::timestamptz AT TIME ZONE $3)::date,(($2::timestamptz-interval '1 second') AT TIME ZONE $3)::date,interval '1 day') g LEFT JOIN blog_days d ON d.day=g::date GROUP BY g ORDER BY g`, sp.from, sp.to, sp.tz)
	list("rows", `SELECT p.id,p.name,t.name AS topic,p.live_at,p.score,sum(d.visits)::int AS visits,sum(d.reads)::int AS reads,sum(d.leads)::int AS leads,coalesce(sum(d.visits) FILTER (WHERE d.way='search'),0)::int AS search FROM blog_days d JOIN blog_posts p ON p.id=d.post_id LEFT JOIN blog_topics t ON t.id=p.topic_id WHERE`+days+`GROUP BY p.id,t.name ORDER BY 6 DESC,p.id LIMIT 200`, sp.from, sp.to, sp.tz)
	list("ways", `SELECT way AS name,sum(visits)::int AS n,sum(reads)::int AS reads,sum(leads)::int AS leads FROM blog_days d WHERE`+days+`GROUP BY 1 ORDER BY 2 DESC`, sp.from, sp.to, sp.tz)
	list("sources", `SELECT source AS name,way,sum(visits)::int AS n,sum(leads)::int AS leads FROM blog_days d WHERE source<>'' AND`+days+`GROUP BY 1,2 ORDER BY 3 DESC LIMIT 20`, sp.from, sp.to, sp.tz)
	list("topics", `SELECT coalesce(t.name,'Without a topic') AS name,count(DISTINCT p.id) AS articles,sum(d.visits)::int AS visits,sum(d.reads)::int AS reads,sum(d.leads)::int AS leads FROM blog_days d JOIN blog_posts p ON p.id=d.post_id LEFT JOIN blog_topics t ON t.id=p.topic_id WHERE`+days+`GROUP BY 1 ORDER BY 3 DESC`, sp.from, sp.to, sp.tz)
	list("authors", `SELECT coalesce(a.name,'Without an author') AS name,count(DISTINCT p.id) AS articles,sum(d.visits)::int AS visits,sum(d.reads)::int AS reads,sum(d.leads)::int AS leads FROM blog_days d JOIN blog_posts p ON p.id=d.post_id LEFT JOIN blog_authors a ON a.id=p.author_id WHERE`+days+`GROUP BY 1 ORDER BY 3 DESC`, sp.from, sp.to, sp.tz)
}

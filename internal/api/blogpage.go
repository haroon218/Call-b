package api

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/article"
	"github.com/haroon218/call-b/internal/db"
)

// What readers and search engines see of the blog. On the own address of a company it is at /blog, otherwise at /blog/<name>.

//go:embed blog.html blog.js
var blogFiles embed.FS
var blogTmpl = template.Must(template.New("").Funcs(template.FuncMap{"dict": func(k string, v any) M { return M{k: v} }}).ParseFS(blogFiles, "blog.html"))

// aiReaders are the programs with which AI companies read websites.
var aiReaders = []string{"GPTBot", "OAI-SearchBot", "ChatGPT-User", "ClaudeBot", "Claude-SearchBot", "Claude-User", "PerplexityBot", "Perplexity-User", "Google-Extended", "Applebot-Extended", "CCBot", "Bytespider", "meta-externalagent", "Amazonbot", "cohere-ai"}

type blogCard struct {
	ID                                            int64
	Name, URL, Summary, Picture, Alt, Topic, By   string
	TopicURL, Date, ISO, Minutes, Lang, Slug, Dir string
	Pinned                                        bool
}

const blogCardSQL = `SELECT p.id,p.name,p.slug,p.summary,p.picture,p.picture_alt,coalesce(t.name,''),coalesce(t.slug,''),coalesce(a.name,''),p.live_at,p.words,p.lang,p.pinned FROM blog_posts p LEFT JOIN blog_topics t ON t.id=p.topic_id LEFT JOIN blog_authors a ON a.id=p.author_id WHERE p.company_id=$1 AND p.state='live' `

func (s *Server) blogCards(ctx context.Context, set *blogSetup, loc *time.Location, sql string, args ...any) ([]blogCard, error) {
	rows, err := s.DB.Sys.Query(ctx, blogCardSQL+sql, append([]any{set.company}, args...)...)
	if err != nil {
		return nil, err
	}
	base := s.blogAt(set)
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (c blogCard, err error) {
		var at time.Time
		var words int
		var topic string
		if err = r.Scan(&c.ID, &c.Name, &c.Slug, &c.Summary, &c.Picture, &c.Alt, &c.Topic, &topic, &c.By, &at, &words, &c.Lang, &c.Pinned); err != nil {
			return
		}
		lang := first(c.Lang, set.Lang)
		c.URL, c.ISO, c.Date, c.Minutes = base+"/"+c.Slug, at.In(loc).Format("2006-01-02"), blogDate(at.In(loc), lang), fmt.Sprintf(blogWords[lang]["min"], readMinutes(words))
		if topic != "" {
			c.TopicURL = base + "/topic/" + topic
		}
		if !set.Date {
			c.Date = ""
		}
		if !set.Author {
			c.By = ""
		}
		c.Dir = blogWords[lang]["dir"]
		return
	})
}

func (s *Server) blogZone(ctx context.Context, company int64) *time.Location {
	var z string
	s.DB.Sys.QueryRow(ctx, "SELECT timezone FROM companies WHERE id=$1", company).Scan(&z)
	if l, err := time.LoadLocation(z); err == nil && z != "" {
		return l
	}
	return time.UTC
}

// blogBase is what every page of the blog has.
func (s *Server) blogBase(ctx context.Context, set *blogSetup, lang string) M {
	look := s.brand(ctx, set.company)
	w := blogWords[lang]
	_, host, _ := strings.Cut(strings.TrimRight(set.Home, "/"), "://")
	return M{"GoogleCode": set.google, "BingCode": set.bing, "HomeHost": host, "Set": set, "W": w, "Lang": lang, "Dir": first(w["dir"], "ltr"), "Look": look.page(), "Company": look.Customer, "Title": first(set.Title, w["blog"]), "Base": s.blogAt(set), "Home": set.Home, "Index": set.Found, "Site": s.site(set.company), "Feed": s.blogAt(set) + "/feed"}
}

func (s *Server) absolute(company int64, u string) string {
	if strings.HasPrefix(u, "/") {
		return s.site(company) + u
	}
	return u
}

// blogHTML writes a page of the blog.
func (s *Server) blogHTML(w http.ResponseWriter, d M, code int) error {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "private, no-cache")
	h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' https: data:; script-src 'self'; connect-src 'self'; frame-src https://www.youtube-nocookie.com https://player.vimeo.com; form-action 'self' https:; base-uri 'none'; frame-ancestors 'none'")
	if d["Index"] != true {
		h.Set("X-Robots-Tag", "noindex")
	}
	w.WriteHeader(code)
	return blogTmpl.ExecuteTemplate(w, "page", d)
}

func (s *Server) blogPages() {
	for _, m := range []string{"GET ", "POST "} {
		s.public(m+"/blog", s.blogServe)
		s.public(m+"/blog/{path...}", s.blogServe)
	}
	s.public("GET /blog-read.js", func(w http.ResponseWriter, r *http.Request) error {
		b, _ := blogFiles.ReadFile("blog.js")
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		_, err := w.Write(b)
		return err
	})
	s.public("POST /blog-read/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, q := atoi(r.PathValue("id")), r.URL.Query()
		w.WriteHeader(204)
		if id > 0 && !robotAgent.MatchString(r.UserAgent()) && s.limits.ok("read:"+s.ip(r)+":"+itoa(id), 1, 30*time.Minute) {
			s.DB.Sys.Exec(r.Context(), "WITH d AS (UPDATE blog_days x SET reads=x.reads+1 FROM companies c WHERE c.id=x.company_id AND x.post_id=$1 AND x.day=(now() AT TIME ZONE c.timezone)::date AND x.way=$2 AND x.source=$3 AND x.reads<x.visits RETURNING 1) UPDATE blog_posts SET reads=reads+1 WHERE id=$1 AND EXISTS (SELECT 1 FROM d)", id, cutRunes(clean(q.Get("w")), 20), cutRunes(clean(q.Get("s")), 150))
		}
		return nil
	})
	s.public("GET /robots.txt", s.robotsTxt)
	s.public("GET /sitemap.xml", func(w http.ResponseWriter, r *http.Request) error {
		b := s.lookAtHost(r.Context(), hostOf(r))
		if b == nil || b.Company == 0 || s.site(b.Company) == s.Cfg.PublicURL {
			http.NotFound(w, r)
			return nil
		}
		set, err := s.blogOf(r.Context(), b.Company)
		if err != nil {
			return err
		}
		return s.blogMap(w, r, set, true)
	})
}

// blogServe finds out whose blog it is and what is asked for.
func (s *Server) blogServe(w http.ResponseWriter, r *http.Request) error {
	ctx, path := r.Context(), strings.Trim(r.PathValue("path"), "/")
	gone := func() error { http.Error(w, "This page does not exist.", 404); return nil }
	var set *blogSetup
	var err error
	own := false
	if b := s.lookAtHost(ctx, hostOf(r)); b != nil && b.Company != 0 && s.site(b.Company) != s.Cfg.PublicURL {
		own = true
		if set, err = s.blogOf(ctx, b.Company); err != nil {
			return err
		}
	} else {
		code, rest, _ := strings.Cut(path, "/")
		if set, err = s.blogWhere(ctx, "WHERE b.code=$1", code); errors.Is(err, pgx.ErrNoRows) {
			return gone()
		} else if err != nil {
			return err
		}
		path = rest
	}
	var there bool
	if err = s.DB.Sys.QueryRow(ctx, "SELECT status<>'suspended' AND modules && '{meta,outreach}'::text[] FROM companies WHERE id=$1", set.company).Scan(&there); err != nil || !there {
		return gone()
	}
	if r.Method == http.MethodGet {
		s.seoReader(ctx, set.company, r.UserAgent())
	}
	at := s.blogAt(set)
	move := func(to string, code int) error {
		if r.URL.RawQuery != "" && !strings.Contains(to, "?") {
			to += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, to, code)
		return nil
	}
	if own && (path == set.Code || strings.HasPrefix(path, set.Code+"/")) { // the address on the platform
		return move(strings.TrimSuffix(at+"/"+strings.Trim(strings.TrimPrefix(path, set.Code), "/"), "/"), 301)
	}
	if !own && s.site(set.company) != s.Cfg.PublicURL && r.Method == http.MethodGet {
		return move(strings.TrimSuffix(at+"/"+path, "/"), 301)
	}
	if strings.HasSuffix(r.URL.Path, "/") && r.Method == http.MethodGet { // each page has one address
		return move(strings.TrimSuffix(at+"/"+path, "/"), 301)
	}
	head, rest, deep := strings.Cut(path, "/")
	switch {
	case path == "" || head == "search" && !deep:
		return s.blogList(w, r, set, path, "")
	case (head == "topic" || head == "author") && deep && blogSlug.MatchString(rest):
		return s.blogList(w, r, set, head, rest)
	case set.key != "" && path == set.key+".txt": // Bing and others look here whether our word is really from this blog
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, err = w.Write([]byte(set.key))
		return err
	case path == "feed" || path == "feed.xml":
		return s.blogFeed(w, r, set)
	case path == "sitemap.xml":
		return s.blogMap(w, r, set, false)
	}
	var id int64
	if err = s.DB.Sys.QueryRow(ctx, "SELECT id FROM blog_posts WHERE company_id=$1 AND slug=$2 AND state='live'", set.company, path).Scan(&id); err == nil {
		return s.blogArticle(w, r, set, id)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	var to string
	err = s.DB.Sys.QueryRow(ctx, "UPDATE blog_moves m SET used=used+1 WHERE company_id=$1 AND slug=$2 AND (url<>'' OR EXISTS (SELECT 1 FROM blog_posts p WHERE p.id=m.post_id AND p.state='live')) RETURNING CASE WHEN url<>'' THEN url ELSE (SELECT '*'||slug FROM blog_posts p WHERE p.id=m.post_id) END", set.company, strings.ToLower(path)).Scan(&to)
	if err == nil {
		if v, ok := strings.CutPrefix(to, "*"); ok {
			to = at + "/" + v
		}
		return move(to, 301)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	d := s.blogBase(ctx, set, set.Lang)
	d["Kind"], d["Head"], d["Index"], d["Name"] = "gone", d["W"].(map[string]string)["gone"], false, d["W"].(map[string]string)["gone"]
	if d["Cards"], err = s.blogCards(ctx, set, s.blogZone(ctx, set.company), "ORDER BY p.pinned DESC,p.live_at DESC LIMIT 3"); err != nil {
		return err
	}
	return s.blogHTML(w, d, 404)
}

// blogList is the start, the page of a topic or an author, and the search.
func (s *Server) blogList(w http.ResponseWriter, r *http.Request, set *blogSetup, kind, slug string) error {
	ctx, q := r.Context(), r.URL.Query()
	d := s.blogBase(ctx, set, set.Lang)
	words := blogWords[set.Lang]
	page, _ := strconv.Atoi(q.Get("page"))
	page = max(1, min(page, 1000))
	where, args, order := "", []any{}, "p.pinned DESC,"
	self := s.blogAt(set)
	d["Name"], d["About"] = d["Title"], set.Intro
	crumbs := [][2]string{{d["Title"].(string), self}}
	switch kind {
	case "topic":
		var id int64
		var main *int64
		var name, about string
		if err := s.DB.Sys.QueryRow(ctx, "SELECT id,name,about,main_id FROM blog_topics WHERE company_id=$1 AND slug=$2", set.company, slug).Scan(&id, &name, &about, &main); errors.Is(err, pgx.ErrNoRows) {
			http.Error(w, words["gone"], 404)
			return nil
		} else if err != nil {
			return err
		}
		where, args = "AND p.topic_id=$2 ", append(args, id)
		if main != nil {
			order = "(p.id=" + itoa(*main) + ") DESC,"
			d["First"] = *main
		}
		self += "/topic/" + slug
		d["Name"], d["About"], d["On"] = name, about, slug
		crumbs = append(crumbs, [2]string{name, self})
	case "author":
		a, err := s.blogAuthor(ctx, set, "slug=$2", slug)
		if err != nil {
			return err
		}
		if a == nil || !set.Author {
			http.Error(w, words["gone"], 404)
			return nil
		}
		where, args, order = "AND p.author_id=$2 ", append(args, a["ID"]), ""
		self = a["URL"].(string)
		d["Person"], d["Name"], d["About"] = a, a["Name"], a["About"]
		crumbs = append(crumbs, [2]string{a["Name"].(string), self})
	case "search":
		text := cutRunes(strings.TrimSpace(q.Get("q")), 100)
		if text == "" {
			http.Redirect(w, r, self, http.StatusSeeOther)
			return nil
		}
		for _, x := range strings.Fields(text) {
			args = append(args, "%"+strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(x)+"%")
			n := "$" + strconv.Itoa(len(args)+1)
			where += "AND (p.name ILIKE " + n + " OR p.summary ILIKE " + n + " OR array_to_string(p.tags,' ') ILIKE " + n + " OR regexp_replace(p.body,'<[^>]*>',' ','g') ILIKE " + n + ") "
			if len(args) > 6 {
				break
			}
		}
		args = append(args, "%"+strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(text)+"%")
		order = "(p.name ILIKE $" + strconv.Itoa(len(args)+1) + ") DESC,"
		d["Name"], d["Q"], d["About"], d["Index"] = words["found"]+" “"+text+"”", text, "", false
		self += "/search?q=" + url.QueryEscape(text)
	}
	zone := s.blogZone(ctx, set.company)
	l, err := s.blogCards(ctx, set, zone, where+"ORDER BY "+order+"p.live_at DESC,p.id DESC LIMIT "+strconv.Itoa(set.PerPage+1)+" OFFSET "+strconv.Itoa((page-1)*set.PerPage), args...)
	if err != nil {
		return err
	}
	if page > 1 && len(l) == 0 {
		http.Error(w, words["gone"], 404)
		return nil
	}
	sep := "?"
	if strings.Contains(self, "?") {
		sep = "&"
	}
	link := func(n int) string {
		if n <= 1 {
			return self
		}
		return self + sep + "page=" + strconv.Itoa(n)
	}
	if len(l) > set.PerPage {
		l, d["Older"] = l[:set.PerPage], link(page+1)
	}
	if page > 1 {
		d["Newer"] = link(page - 1)
	}
	d["Cards"], d["Kind"], d["Self"], d["Page"] = l, first(kind, "start"), link(page), page
	d["Head"] = fmt.Sprint(d["Name"]) + ", " + fmt.Sprint(d["Company"])
	if page > 1 {
		d["Head"] = fmt.Sprintf("%s, %s %d", d["Head"], words["page"], page)
	}
	if d["Topics"], err = s.blogTopics(ctx, set); err != nil {
		return err
	}
	for _, c := range l {
		if c.Picture != "" {
			d["Share"] = s.absolute(set.company, c.Picture)
			break
		}
	}
	if kind != "search" {
		ld := M{"@context": "https://schema.org", "@type": map[string]string{"": "Blog", "topic": "CollectionPage", "author": "ProfilePage"}[kind], "name": d["Name"], "url": self, "inLanguage": set.Lang}
		if about := fmt.Sprint(d["About"]); about != "" {
			ld["description"] = about
		}
		if a, ok := d["Person"].(M); ok {
			ld["mainEntity"] = s.blogPerson(set, a)
		}
		d["LD"] = []M{ld, blogCrumbs(crumbs)}
	}
	code := 200
	if set.Form != nil && kind != "search" {
		f, err := s.blogForm(ctx, set, *set.Form, set.FormTitle, set.FormText, set.FormButton, words)
		if err != nil {
			return err
		}
		if r.Method == http.MethodPost {
			if code, err = s.blogEntry(w, r, set, 0, []*blogForm{f}); err != nil || code == http.StatusSeeOther {
				return err
			}
		}
		d["Form"] = f
	} else if r.Method == http.MethodPost {
		return bad("There is no form on this page.")
	}
	d["Count"] = s.blogCounter(ctx, set.company)
	return s.blogHTML(w, d, code)
}

func blogCrumbs(l [][2]string) M {
	items := []M{}
	for i, c := range l {
		items = append(items, M{"@type": "ListItem", "position": i + 1, "name": c[0], "item": c[1]})
	}
	return M{"@context": "https://schema.org", "@type": "BreadcrumbList", "itemListElement": items}
}

func (s *Server) blogTopics(ctx context.Context, set *blogSetup) ([]M, error) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT t.name,t.slug FROM blog_topics t WHERE t.company_id=$1 AND EXISTS (SELECT 1 FROM blog_posts p WHERE p.topic_id=t.id AND p.state='live') ORDER BY t.position,t.name LIMIT 30", set.company)
	if err != nil {
		return nil, err
	}
	base := s.blogAt(set)
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (M, error) {
		var name, slug string
		err := r.Scan(&name, &slug)
		return M{"Name": name, "Slug": slug, "URL": base + "/topic/" + slug}, err
	})
}

func (s *Server) blogAuthor(ctx context.Context, set *blogSetup, where string, arg any) (M, error) {
	var id int64
	var name, slug, role, about, picture, link string
	err := s.DB.Sys.QueryRow(ctx, "SELECT id,name,slug,role,about,picture,url FROM blog_authors WHERE company_id=$1 AND "+where, set.company, arg).Scan(&id, &name, &slug, &role, &about, &picture, &link)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return M{"ID": id, "Name": name, "Role": role, "About": about, "Picture": picture, "Link": link, "URL": s.blogAt(set) + "/author/" + slug}, err
}

func (s *Server) blogPerson(set *blogSetup, a M) M {
	p := M{"@type": "Person", "name": a["Name"], "url": a["URL"]}
	for k, v := range map[string]string{"jobTitle": "Role", "description": "About", "sameAs": "Link"} {
		if x, _ := a[v].(string); x != "" {
			p[k] = x
		}
	}
	if x, _ := a["Picture"].(string); x != "" {
		p["image"] = s.absolute(set.company, x)
	}
	return p
}

// ── forms on the pages ──

type blogForm struct {
	ID                               int64
	Public, Title, Text, Button, Ask string
	Fields                           []landField
	Bad                              string
	Done                             bool
	W                                map[string]string
	Way, Source                      string
}

func (s *Server) blogForm(ctx context.Context, set *blogSetup, id int64, title, text, button string, w map[string]string) (*blogForm, error) {
	f := &blogForm{ID: id, Title: title, Text: text, Button: first(button, w["send"]), W: w}
	var fields []string
	err := s.DB.Sys.QueryRow(ctx, "SELECT public_id,ARRAY(SELECT jsonb_array_elements_text(to_jsonb(fields))),ask,CASE WHEN $3='' THEN name ELSE $3 END FROM web_forms WHERE id=$1 AND company_id=$2 AND enabled", id, set.company, title).Scan(&f.Public, &fields, &f.Ask, &f.Title)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	f.Fields, err = s.formFields(ctx, set.company, fields)
	return f, err
}

// blogEntry takes what somebody sent with one of the forms of the page.
func (s *Server) blogEntry(w http.ResponseWriter, r *http.Request, set *blogSetup, post int64, forms []*blogForm) (int, error) {
	ctx := r.Context()
	if !s.limits.ok("form:"+s.ip(r), 10, time.Minute) {
		return 0, &Err{429, "slow_down", "Too many entries. Try again in a minute.", ""}
	}
	r.Body = http.MaxBytesReader(w, r.Body, 100<<10)
	if r.ParseForm() != nil {
		return 0, bad("The form could not be read.")
	}
	vals := map[string]string{}
	for k := range r.PostForm {
		vals[k] = strings.TrimSpace(r.PostForm.Get(k))
	}
	var f *blogForm
	for _, x := range forms {
		if x != nil && x.Public == vals["_form"] {
			f = x
		}
	}
	if f == nil {
		return 0, bad("The form could not be read.")
	}
	q := r.URL.Query()
	way, source := cutRunes(clean(vals["_way"]), 20), cutRunes(clean(vals["_source"]), 150)
	more := M{"utm_source": cutRunes(q.Get("utm_source"), 100), "utm_medium": cutRunes(q.Get("utm_medium"), 100), "utm_campaign": cutRunes(q.Get("utm_campaign"), 100)}
	if post != 0 {
		var name string
		s.DB.Sys.QueryRow(ctx, "SELECT name FROM blog_posts WHERE id=$1", post).Scan(&name)
		more["page"], more["article_id"] = name, post
	} else {
		more["page"] = first(set.Title, "Blog")
	}
	who, next, err := s.formEntry(r, f.Public, vals, "blog", more)
	var no *Err
	switch {
	case errors.As(err, &no) && no.Status < 500:
		f.Bad = no.Message
		for i, x := range f.Fields {
			f.Fields[i].Value = vals[x.Key]
		}
		return 422, nil
	case err != nil:
		return 0, err
	}
	if who != 0 && post != 0 {
		s.DB.Sys.Exec(ctx, "INSERT INTO blog_leads(company_id,post_id,contact_id) VALUES($1,$2,$3)", set.company, post, who)
		if _, err := s.DB.Sys.Exec(ctx, `WITH p AS (UPDATE blog_posts SET leads=leads+1 WHERE id=$1),d AS (SELECT (now() AT TIME ZONE timezone)::date AS day FROM companies WHERE id=$2),u AS (UPDATE blog_days x SET leads=x.leads+1 FROM d WHERE x.post_id=$1 AND x.day=d.day AND x.way=$3 AND x.source=$4 RETURNING 1)
			INSERT INTO blog_days(company_id,post_id,day,way,leads) SELECT $2,$1,d.day,'direct',1 FROM d WHERE NOT EXISTS (SELECT 1 FROM u) ON CONFLICT (post_id,day,way,source) DO UPDATE SET leads=blog_days.leads+1`, post, set.company, way, source); err != nil {
			return 0, err
		}
		s.changed("blog_posts", set.company)
	}
	if next != "" {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return http.StatusSeeOther, nil
	}
	f.Done = true
	return 200, nil
}

// blogCounter is the number of the website script that counts the pages we make, if the company uses one.
func (s *Server) blogCounter(ctx context.Context, company int64) (code string) {
	s.DB.Sys.QueryRow(ctx, "SELECT public_id FROM sites WHERE company_id=$1 AND landing AND enabled LIMIT 1", company).Scan(&code)
	return
}

// ── one article ──

func (s *Server) blogArticle(w http.ResponseWriter, r *http.Request, set *blogSetup, id int64) error {
	ctx := r.Context()
	b := &blogText{}
	if err := s.DB.Sys.QueryRow(ctx, "SELECT "+blogCols+" FROM blog_posts WHERE id=$1", id).Scan(b.fields()...); err != nil {
		return err
	}
	d, forms, err := s.blogData(ctx, set, b, id)
	if err != nil {
		return err
	}
	from := map[string]string{}
	for k := range r.URL.Query() {
		from[k] = r.URL.Query().Get(k)
	}
	o := whence(from, r.Referer(), &site{})
	if u, err := url.Parse(r.Referer()); err == nil && u.Host != "" && o.way == "link" && (u.Host == r.Host || s.blogOwner(ctx, set.company)(r.Referer())) {
		o = origin{way: "inside"}
	}
	code := 200
	if r.Method == http.MethodPost {
		if code, err = s.blogEntry(w, r, set, id, forms); err != nil || code == http.StatusSeeOther {
			return err
		}
		o.way, o.source = cutRunes(clean(r.PostForm.Get("_way")), 20), cutRunes(clean(r.PostForm.Get("_source")), 150)
	} else if !robotAgent.MatchString(r.UserAgent()) && s.limits.ok("visit:blog:"+s.ip(r)+":"+itoa(id), 1, 30*time.Minute) {
		if _, err = s.DB.Sys.Exec(ctx, `WITH p AS (UPDATE blog_posts SET visits=visits+1 WHERE id=$1) INSERT INTO blog_days(company_id,post_id,day,way,source,visits) SELECT $2,$1,(now() AT TIME ZONE timezone)::date,$3,$4,1 FROM companies WHERE id=$2 ON CONFLICT (post_id,day,way,source) DO UPDATE SET visits=blog_days.visits+1`, id, set.company, o.way, cutRunes(o.source, 150)); err != nil {
			return err
		}
	}
	for _, f := range forms {
		if f != nil {
			f.Way, f.Source = o.way, o.source
		}
	}
	d["ID"], d["Way"], d["Source"], d["Count"] = id, o.way, o.source, s.blogCounter(ctx, set.company)
	if err = s.blogFill(d, forms); err != nil {
		return err
	}
	return s.blogHTML(w, d, code)
}

// blogFill puts the forms into the text. It waits until it is clear what became of an entry.
func (s *Server) blogFill(d M, forms []*blogForm) error {
	text := string(d["Body"].(template.HTML))
	for _, f := range forms {
		mark := fmt.Sprintf("<!--form %d-->", f.ID)
		if !strings.Contains(text, mark) {
			continue
		}
		var b strings.Builder
		if err := blogTmpl.ExecuteTemplate(&b, "form", f); err != nil {
			return err
		}
		text = strings.Replace(text, mark, b.String(), 1)
		text = strings.ReplaceAll(text, mark, "")
	}
	d["Body"] = template.HTML(text)
	return nil
}

// blogDraw is an article as a page, for the preview.
func (s *Server) blogDraw(ctx context.Context, set *blogSetup, b *blogText, id int64) (string, error) {
	d, forms, err := s.blogData(ctx, set, b, id)
	if err != nil {
		return "", err
	}
	if err = s.blogFill(d, forms); err != nil {
		return "", err
	}
	d["Draft"] = true
	var out strings.Builder
	err = blogTmpl.ExecuteTemplate(&out, "page", d)
	return out.String(), err
}

func (s *Server) blogData(ctx context.Context, set *blogSetup, b *blogText, id int64) (M, []*blogForm, error) {
	lang := first(b.Lang, set.Lang)
	w := blogWords[lang]
	d, base, zone := s.blogBase(ctx, set, lang), s.blogAt(set), s.blogZone(ctx, set.company)
	self := base + "/" + b.Slug
	var live, fresh *time.Time
	s.DB.Sys.QueryRow(ctx, "SELECT live_at,fresh_at FROM blog_posts WHERE id=$1 AND company_id=$2", id, set.company).Scan(&live, &fresh)
	at := time.Now()
	if live != nil {
		at = *live
	}
	d["Kind"], d["Self"], d["Name"], d["P"] = "article", self, b.Name, b
	d["Head"] = first(b.SeoTitle, b.Name)
	if len([]rune(d["Head"].(string)))+len([]rune(d["Company"].(string))) < 60 {
		d["Head"] = d["Head"].(string) + ", " + d["Company"].(string)
	}
	d["About"], d["Index"] = first(b.SeoAbout, b.Summary), set.Found && !b.Hidden
	d["Canonical"] = first(b.First, self)
	if b.Picture != "" {
		d["Share"] = s.absolute(set.company, b.Picture)
	}
	forms := []*blogForm{}
	var bad error
	body, facts := article.Show(b.Body, func(kind string, get func(string) string, f *article.Facts) string {
		v, form, err := s.blogPart(ctx, set, kind, get, f, w, b.Slug)
		if err != nil {
			bad = err
		}
		if form != nil {
			forms = append(forms, form)
		}
		return v
	}, s.blogOwner(ctx, set.company))
	if bad != nil {
		return nil, nil, bad
	}
	d["Body"], d["Minutes"] = template.HTML(body), fmt.Sprintf(w["min"], readMinutes(facts.Words))
	top := []article.Heading{}
	for _, h := range facts.Headings {
		if h.Level == 2 {
			top = append(top, h)
		}
	}
	if len(top) > 2 && facts.Parts["contents"] == 0 {
		d["Contents"] = top
	}
	d["Date"], d["ISO"] = blogDate(at.In(zone), lang), at.In(zone).Format(time.RFC3339)
	if fresh != nil && live != nil && fresh.Sub(*live) > 24*time.Hour {
		d["Fresh"], d["FreshISO"] = blogDate(fresh.In(zone), lang), fresh.In(zone).Format(time.RFC3339)
	}
	crumbs := [][2]string{{d["Title"].(string), base}}
	var err error
	if b.Topic != nil {
		var name, slug, main, mainSlug string
		var mainID int64
		err = s.DB.Sys.QueryRow(ctx, "SELECT t.name,t.slug,coalesce(m.id,0),coalesce(m.name,''),coalesce(m.slug,'') FROM blog_topics t LEFT JOIN blog_posts m ON m.id=t.main_id AND m.state='live' WHERE t.id=$1 AND t.company_id=$2", *b.Topic, set.company).Scan(&name, &slug, &mainID, &main, &mainSlug)
		if err == nil {
			d["Topic"] = M{"Name": name, "URL": base + "/topic/" + slug}
			crumbs = append(crumbs, [2]string{name, base + "/topic/" + slug})
			if mainID != 0 && mainID != id {
				d["Main"] = M{"Name": main, "URL": base + "/" + mainSlug}
			}
		} else if !db.NotFound(err) {
			return nil, nil, err
		}
	}
	crumbs = append(crumbs, [2]string{b.Name, self})
	look := s.brand(ctx, set.company)
	org := M{"@type": "Organization", "name": look.Customer}
	if set.Home != "" {
		org["url"] = set.Home
	}
	if look.Logo != "" {
		org["logo"] = M{"@type": "ImageObject", "url": s.site(set.company) + look.Logo}
	}
	ld := M{"@context": "https://schema.org", "@type": "BlogPosting", "headline": b.Name, "mainEntityOfPage": d["Canonical"], "url": self, "datePublished": d["ISO"], "dateModified": first(strOf(d["FreshISO"]), strOf(d["ISO"])), "inLanguage": lang, "publisher": org, "author": org, "wordCount": facts.Words}
	if v := strOf(d["About"]); v != "" {
		ld["description"] = v
	}
	if v := strOf(d["Share"]); v != "" {
		ld["image"] = []string{v}
	}
	if len(b.Tags) > 0 {
		ld["keywords"] = b.Tags
	}
	if b.Author != nil {
		a, err := s.blogAuthor(ctx, set, "id=$2", *b.Author)
		if err != nil {
			return nil, nil, err
		}
		if a != nil {
			ld["author"] = s.blogPerson(set, a)
			if set.Author {
				d["Author"] = a
			}
		}
	}
	all := []M{ld, blogCrumbs(crumbs)}
	if len(facts.Asks) > 0 {
		l := []M{}
		for _, x := range facts.Asks {
			l = append(l, M{"@type": "Question", "name": x.Q, "acceptedAnswer": M{"@type": "Answer", "text": x.A}})
		}
		all = append(all, M{"@context": "https://schema.org", "@type": "FAQPage", "mainEntity": l})
	}
	d["LD"] = all
	// The same article in other languages: all that belong to one original.
	if id != 0 {
		rows, err := s.DB.Sys.Query(ctx, "WITH o AS (SELECT coalesce($3::bigint,$2::bigint) AS id) SELECT slug,coalesce(nullif(lang,''),$4) FROM blog_posts,o WHERE company_id=$1 AND state='live' AND (blog_posts.id=o.id OR twin_id=o.id) AND blog_posts.id<>$2 ORDER BY 2", set.company, id, b.Twin, set.Lang)
		if err != nil {
			return nil, nil, err
		}
		others, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (M, error) {
			var slug, l string
			err := r.Scan(&slug, &l)
			return M{"URL": base + "/" + slug, "Lang": l, "Name": blogWords[l]["name"]}, err
		})
		if err != nil {
			return nil, nil, err
		}
		others = slices.DeleteFunc(others, func(m M) bool { return m["Lang"] == lang })
		d["Others"] = others
	}
	if d["Cards"], err = s.blogCards(ctx, set, zone, "AND p.id<>$2 AND NOT p.hidden AND coalesce(nullif(p.lang,''),$5)=$4 ORDER BY (p.topic_id IS NOT DISTINCT FROM $3::bigint AND p.topic_id IS NOT NULL)::int*3+cardinality(ARRAY(SELECT unnest(p.tags) INTERSECT SELECT unnest($6::text[]))) DESC,p.live_at DESC LIMIT 3", id, b.Topic, lang, set.Lang, b.Tags); err != nil {
		return nil, nil, err
	}
	if n := b.Form; !b.NoForm && (n != nil || set.Form != nil) && facts.Parts["form"] == 0 {
		title, text, button := set.FormTitle, set.FormText, set.FormButton
		if n == nil {
			n = set.Form
		} else if set.Form == nil || *n != *set.Form {
			title, text, button = "", "", ""
		}
		f, err := s.blogForm(ctx, set, *n, title, text, button, w)
		if err != nil {
			return nil, nil, err
		}
		if f != nil {
			d["Form"] = f
			forms = append(forms, f)
		}
	}
	e := url.QueryEscape
	title := b.Name
	if set.Share {
		d["Shares"] = [][2]string{{"WhatsApp", "https://wa.me/?text=" + e(title+" "+self)}, {"Facebook", "https://www.facebook.com/sharer/sharer.php?u=" + e(self)}, {"LinkedIn", "https://www.linkedin.com/sharing/share-offsite/?url=" + e(self)}, {"X", "https://x.com/intent/post?text=" + e(title) + "&url=" + e(self)}, {w["mail"], "mailto:?subject=" + strings.ReplaceAll(e(title), "+", "%20") + "&body=" + e(self)}}
	}
	return d, forms, nil
}

func strOf(v any) string { x, _ := v.(string); return x }

// blogPart fills in what stands in the text as a part.
func (s *Server) blogPart(ctx context.Context, set *blogSetup, kind string, get func(string) string, f *article.Facts, w map[string]string, slug string) (string, *blogForm, error) {
	draw := func(d M) (string, *blogForm, error) {
		var b strings.Builder
		d["W"], d["Part"] = w, kind
		err := blogTmpl.ExecuteTemplate(&b, "part", d)
		return b.String(), nil, err
	}
	switch kind {
	case "form":
		x, err := s.blogForm(ctx, set, atoi(get("id")), get("title"), "", get("button"), w)
		if x == nil || err != nil {
			return "", nil, err
		}
		return fmt.Sprintf("<!--form %d-->", x.ID), x, nil
	case "button":
		if get("url") == "" || get("text") == "" {
			return "", nil, nil
		}
		return draw(M{"Text": get("text"), "URL": get("url")})
	case "contents":
		return draw(M{"List": f.Headings})
	case "video":
		m := article.Video.FindStringSubmatch(get("url"))
		if m == nil {
			return "", nil, nil
		}
		frame := "https://www.youtube-nocookie.com/embed/" + m[1] + "?autoplay=1"
		if strings.Contains(strings.ToLower(get("url")), "vimeo.com") {
			frame = "https://player.vimeo.com/video/" + m[1] + "?autoplay=1&dnt=1"
		}
		return draw(M{"URL": get("url"), "Frame": frame, "Title": get("title")})
	case "event":
		e, err := s.evBy(ctx, "e.id=$1 AND e.company_id=$2 AND e.state IN ('open','closed')", atoi(get("id")), set.company)
		if err != nil {
			if db.NotFound(err) || errors.Is(err, pgx.ErrNoRows) {
				return "", nil, nil
			}
			var no *Err
			if errors.As(err, &no) {
				return "", nil, nil
			}
			return "", nil, err
		}
		return draw(M{"Name": e.Name, "When": when(e.Starts, e.Zone), "Where": e.where(), "URL": s.site(set.company) + "/event/" + e.Code + "?utm_source=blog&utm_medium=article&utm_campaign=" + slug, "Over": e.over()})
	case "products":
		ids := []int64{}
		for _, x := range strings.Split(get("ids"), ",") {
			if n := atoi(strings.TrimSpace(x)); n > 0 && len(ids) < 12 {
				ids = append(ids, n)
			}
		}
		rows, err := s.DB.Sys.Query(ctx, "SELECT name,image,url,price::float8,coalesce(old_price,0)::float8,currency FROM shop_items WHERE id=ANY($1) AND company_id=$2 AND NOT hidden ORDER BY array_position($1::bigint[],id)", ids, set.company)
		if err != nil {
			return "", nil, err
		}
		l, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (M, error) {
			var name, image, link, money string
			var price, old float64
			err := r.Scan(&name, &image, &link, &price, &old, &money)
			m := M{"Name": name, "Image": image, "URL": "", "Price": "", "Old": ""}
			if httpAddr.MatchString(link) {
				if u, err := url.Parse(link); err == nil {
					q := u.Query()
					q.Set("utm_source", "blog")
					q.Set("utm_medium", "article")
					q.Set("utm_campaign", slug)
					u.RawQuery = q.Encode()
					m["URL"] = u.String()
				}
			}
			if price > 0 {
				m["Price"] = cash(price, money)
			}
			if old > price {
				m["Old"] = cash(old, money)
			}
			return m, err
		})
		if err != nil || len(l) == 0 {
			return "", nil, err
		}
		return draw(M{"Items": l})
	}
	return "", nil, nil
}

// ── for programs ──

func (s *Server) blogFeed(w http.ResponseWriter, r *http.Request, set *blogSetup) error {
	ctx := r.Context()
	e, base := html.EscapeString, s.blogAt(set)
	rows, err := s.DB.Sys.Query(ctx, "SELECT p.slug,p.name,p.summary,p.body,p.live_at,coalesce(a.name,''),coalesce(t.name,''),p.picture FROM blog_posts p LEFT JOIN blog_authors a ON a.id=p.author_id LEFT JOIN blog_topics t ON t.id=p.topic_id WHERE p.company_id=$1 AND p.state='live' AND NOT p.hidden ORDER BY p.live_at DESC LIMIT 30", set.company)
	if err != nil {
		return err
	}
	name := s.brand(ctx, set.company).Customer
	own := s.blogOwner(ctx, set.company)
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<rss version="2.0" xmlns:atom="http://www.w3.org/2005/Atom" xmlns:content="http://purl.org/rss/1.0/modules/content/" xmlns:dc="http://purl.org/dc/elements/1.1/"><channel>`)
	fmt.Fprintf(&b, `<title>%s</title><link>%s</link><description>%s</description><language>%s</language><atom:link href="%s/feed" rel="self" type="application/rss+xml"/>`, e(first(set.Title, blogWords[set.Lang]["blog"])+", "+name), e(base), e(first(set.Intro, set.Title, name)), set.Lang, e(base))
	for rows.Next() {
		var slug, title, about, text, by, topic, picture string
		var at time.Time
		if err = rows.Scan(&slug, &title, &about, &text, &at, &by, &topic, &picture); err != nil {
			rows.Close()
			return err
		}
		shown, _ := article.Show(text, func(string, func(string) string, *article.Facts) string { return "" }, own)
		shown = strings.ReplaceAll(shown, `src="/m/`, `src="`+s.site(set.company)+"/m/")
		fmt.Fprintf(&b, `<item><title>%s</title><link>%s</link><guid isPermaLink="true">%s</guid><pubDate>%s</pubDate><description>%s</description>`, e(title), e(base+"/"+slug), e(base+"/"+slug), at.UTC().Format(time.RFC1123Z), e(about))
		if by != "" && set.Author {
			b.WriteString("<dc:creator>" + e(by) + "</dc:creator>")
		}
		if topic != "" {
			b.WriteString("<category>" + e(topic) + "</category>")
		}
		b.WriteString("<content:encoded>" + e(shown) + "</content:encoded></item>")
	}
	if err = rows.Err(); err != nil {
		return err
	}
	b.WriteString("</channel></rss>")
	w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, err = w.Write([]byte(b.String()))
	return err
}

// blogMap lists the pages for search engines. On its own address a company has one list of everything that we make for it.
func (s *Server) blogMap(w http.ResponseWriter, r *http.Request, set *blogSetup, all bool) error {
	ctx := r.Context()
	base, home := s.blogAt(set), s.site(set.company)
	sql := `SELECT $2::text AS loc,max(coalesce(fresh_at,live_at)) AS at,'' AS picture,0 AS n FROM blog_posts WHERE company_id=$1 AND state='live' AND $4::boolean HAVING count(*)>0
		UNION ALL SELECT $2||'/'||slug,coalesce(fresh_at,live_at),picture,2 FROM blog_posts WHERE company_id=$1 AND state='live' AND NOT hidden AND first_url='' AND $4
		UNION ALL SELECT $2||'/topic/'||t.slug,max(coalesce(p.fresh_at,p.live_at)),'',1 FROM blog_topics t JOIN blog_posts p ON p.topic_id=t.id AND p.state='live' WHERE t.company_id=$1 AND $4 GROUP BY t.id
		UNION ALL SELECT $2||'/author/'||a.slug,max(coalesce(p.fresh_at,p.live_at)),'',3 FROM blog_authors a JOIN blog_posts p ON p.author_id=a.id AND p.state='live' WHERE a.company_id=$1 AND $4 AND $5::boolean GROUP BY a.id`
	if all {
		sql += ` UNION ALL SELECT $3::text||'/lp/'||slug,updated_at,'',4 FROM landing_pages WHERE company_id=$1 AND enabled
		UNION ALL SELECT $3||'/event/'||code,created_at,image,5 FROM mkt_events WHERE company_id=$1 AND state='open' AND listed AND ends_at>now()`
	} else {
		sql += " UNION ALL SELECT $3::text,now(),'',9 WHERE false"
	}
	l := []mapPart{{"SELECT loc,at,picture,n FROM (" + sql + ") x ORDER BY n,at DESC", []any{set.company, base, home, set.Found, set.Author}}}
	if all {
		h, err := s.helpOf(ctx, set.company)
		if err != nil {
			return err
		}
		if h.Enabled {
			l = append(l, mapPart{helpMapSQL + " ORDER BY n,at DESC", []any{h.company, s.helpAt(h), h.Found, h.Lang}})
		}
	}
	return s.pageMap(ctx, w, set.company, l...)
}

// mapPart is a question for pages: address, when it changed, a picture, and a number for the order.
type mapPart struct {
	sql  string
	args []any
}

func (s *Server) pageMap(ctx context.Context, w http.ResponseWriter, company int64, parts ...mapPart) error {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:image="http://www.google.com/schemas/sitemap-image/1.1">`)
	for _, p := range parts {
		rows, err := s.DB.Sys.Query(ctx, p.sql+" LIMIT 25000", p.args...)
		if err != nil {
			return err
		}
		var loc, picture string
		var at *time.Time
		var n int
		if _, err = pgx.ForEachRow(rows, []any{&loc, &at, &picture, &n}, func() error {
			b.WriteString("<url><loc>" + html.EscapeString(loc) + "</loc>")
			if at != nil {
				b.WriteString("<lastmod>" + at.UTC().Format("2006-01-02T15:04:05Z") + "</lastmod>")
			}
			if picture != "" {
				b.WriteString("<image:image><image:loc>" + html.EscapeString(s.absolute(company, picture)) + "</image:loc></image:image>")
			}
			b.WriteString("</url>")
			return nil
		}); err != nil {
			return err
		}
	}
	b.WriteString("</urlset>")
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, err := w.Write([]byte(b.String()))
	return err
}

func (s *Server) robotsTxt(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	const shut = "Disallow: /api/\nDisallow: /v1/\nDisallow: /hooks/\nDisallow: /pass/\nDisallow: /pay/\nDisallow: /invoice/\n"
	var b strings.Builder
	b.WriteString("User-agent: *\n" + shut + "\n")
	no := []string{} // what AI companies may not read
	if x := s.lookAtHost(ctx, hostOf(r)); x != nil && x.Company != 0 && s.site(x.Company) != s.Cfg.PublicURL {
		set, err := s.blogOf(ctx, x.Company)
		if err != nil {
			return err
		}
		if !set.AI {
			no = append(no, "/")
		}
		defer func() { fmt.Fprintf(w, "Sitemap: %s/sitemap.xml\n", s.site(x.Company)) }()
	} else {
		rows, err := s.DB.Sys.Query(ctx, "SELECT code FROM blog_setup WHERE NOT ai_read ORDER BY code LIMIT 2000")
		if err != nil {
			return err
		}
		codes, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, c := range codes {
			no = append(no, "/blog/"+c+"/", "/blog/"+c+"$")
		}
	}
	if len(no) > 0 {
		for _, a := range aiReaders {
			b.WriteString("User-agent: " + a + "\n")
		}
		b.WriteString(shut)
		for _, p := range no {
			b.WriteString("Disallow: " + p + "\n")
		}
		b.WriteString("\n")
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=600")
	_, err := w.Write([]byte(b.String()))
	return err
}

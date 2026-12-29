package api

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/article"
	"github.com/haroon218/call-b/internal/secure"
)

// What customers see of the help pages. On the own address of a company they are at /help, otherwise at /help/<name>.

//go:embed help.html help.js
var helpFiles embed.FS
var helpTmpl = template.Must(template.New("").ParseFS(helpFiles, "help.html"))

var helpIconKeys = []string{"book", "bag", "truck", "box", "swap", "card", "tag", "user", "gear", "tool", "phone", "chat", "mail", "shield", "calendar", "store", "house", "star"}

var helpIcons = map[string]string{
	"book": "M5 4h13a1 1 0 0 1 1 1v15H7a2 2 0 0 1-2-2zM5 18a2 2 0 0 1 2-2h12", "bag": "M5 8h14l1 12H4zM9 8V7a3 3 0 0 1 6 0v1", "truck": "M2 6h12v10H2zM14 10h4l4 4v2h-8zM7 16a2 2 0 1 0 0 4 2 2 0 0 0 0-4zM17.5 16a2 2 0 1 0 0 4 2 2 0 0 0 0-4z",
	"box": "M12 3l8 4.500v9L12 21l-8-4.500v-9zM4 7.500l8 4.500 8-4.500M12 12v9", "swap": "M7 7h10l-3-3M17 17H7l3 3", "card": "M3 6h18v12H3zM3 10h18M7 15h3", "tag": "M4 4h8l8 8-8 8-8-8zM8.500 8.500h.01", "user": "M12 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM4.500 21c0-4 3.300-7 7.500-7s7.500 3 7.500 7",
	"gear": "M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6zM12 3v3M12 18v3M3 12h3M18 12h3M5.600 5.600l2.100 2.100M16.300 16.300l2.100 2.100M5.600 18.400l2.100-2.100M16.300 7.700l2.100-2.100", "tool": "M14.500 6.500a4 4 0 0 1 5-1l-3 3 1 2 2 1 .500-.500a4 4 0 0 1-5.500 3L8 20.500 3.500 16l6.500-6.500a4 4 0 0 1 4.500-3z",
	"phone": "M5 4h4l2 5-2.500 1.500a11 11 0 0 0 5 5L15 13l5 2v4a1 1 0 0 1-1 1A15 15 0 0 1 4 5a1 1 0 0 1 1-1z", "chat": "M4 5h16v11H9l-5 4z", "mail": "M3 6h18v12H3zM3 7l9 6 9-6", "shield": "M12 3l8 3v6c0 4.500-3.500 7.500-8 9-4.500-1.500-8-4.500-8-9V6zM9 12l2 2 4-4",
	"calendar": "M4 6h16v14H4zM4 10h16M8 3v4M16 3v4", "store": "M4 10 5.500 4h13L20 10M5.500 13v7h13v-7M4 10h16v1.500a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2z", "house": "M4 11l8-7 8 7v9h-5v-6H9v6H4z", "star": "m12 4 2.400 5 5.600.700-4 3.900 1 5.400-5-2.700L7 19l1-5.400-4-3.900 5.600-.700z",
}

type helpTopic struct {
	ID                     int64
	Name, Slug, Icon, Main string
	Up                     *int64
	Names                  map[string]string
	N                      int
}

// helpBase is what every page has.
func (s *Server) helpBase(ctx context.Context, set *helpSetup, lang string) M {
	look, w := s.brand(ctx, set.company), helpWords[lang]
	_, host, _ := strings.Cut(strings.TrimRight(set.Home, "/"), "://")
	base := s.helpAt(set)
	d := M{"HomeHost": host, "Home": set.Home, "W": w, "Lang": lang, "Dir": first(blogWords[lang]["dir"], "ltr"), "Look": look.page(), "Company": look.Customer, "Title": first(set.Title, w["help"]), "Base": base, "Start": base + helpLang(set, lang, "?"), "Find": base + "/find" + helpLang(set, lang, "?"),
		"Index": set.Found, "Contact": s.contactAt(set), "Chat": set.chat, "Ask": lang != set.Lang, "Still": true, "Q": "", "Self": "", "Others": nil, "Kind": "", "Langs": nil, "ID": int64(0), "Crumbs": nil, "Most": nil, "Topics": nil, "Rows": nil, "Parts": nil, "Contents": nil, "Near": nil, "Draft": false, "Votes": false, "Voted": "", "Key": "", "Fresh": "", "LD": nil, "About": "", "Body": template.HTML("")}
	return d
}

func helpLang(set *helpSetup, lang, sep string) string {
	if lang == set.Lang {
		return ""
	}
	return sep + "lang=" + lang
}

func (s *Server) helpHTML(w http.ResponseWriter, d M, code int) error {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "private, no-cache")
	h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	us := "'self'"
	if d["Chat"] != "" { // the chat window speaks to the address of the platform
		us += " " + s.Cfg.PublicURL
	}
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' https: data:"+strings.TrimPrefix(us, "'self'")+"; media-src "+us+"; script-src 'self'; connect-src "+us+"; frame-src https://www.youtube-nocookie.com https://player.vimeo.com; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	if d["Index"] != true {
		h.Set("X-Robots-Tag", "noindex")
	}
	w.WriteHeader(code)
	return helpTmpl.ExecuteTemplate(w, "page", d)
}

func (s *Server) helpPages() {
	for _, m := range []string{"GET ", "POST "} {
		s.public(m+"/help", s.helpServe)
		s.public(m+"/help/{path...}", s.helpServe)
	}
	s.public("GET /help-page.js", func(w http.ResponseWriter, r *http.Request) error {
		b, _ := helpFiles.ReadFile("help.js")
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		_, err := w.Write(b)
		return err
	})
}

// helpServe finds out whose help pages these are and what is asked for.
func (s *Server) helpServe(w http.ResponseWriter, r *http.Request) error {
	ctx, path := r.Context(), strings.Trim(r.PathValue("path"), "/")
	gone := func() error { http.Error(w, "This page does not exist.", 404); return nil }
	if !s.limits.ok("help:"+s.ip(r), 240, time.Minute) {
		return &Err{429, "slow_down", "Too many requests. Wait a minute.", ""}
	}
	var set *helpSetup
	var err error
	own := false
	if b := s.lookAtHost(ctx, hostOf(r)); b != nil && b.Company != 0 && s.site(b.Company) != s.Cfg.PublicURL {
		own = true
		if set, err = s.helpOf(ctx, b.Company); err != nil {
			return err
		}
	} else {
		code, rest, _ := strings.Cut(path, "/")
		if set, err = s.helpWhere(ctx, "WHERE h.code=$1", code); errors.Is(err, pgx.ErrNoRows) {
			return gone()
		} else if err != nil {
			return err
		}
		path = rest
	}
	var there bool
	if err = s.DB.Sys.QueryRow(ctx, "SELECT status<>'suspended' AND modules && '{crm,webchat}'::text[] FROM companies WHERE id=$1", set.company).Scan(&there); err != nil || !there {
		return gone()
	}
	if path == "find" { // while somebody types, here and on the support page, also when the company has its own address
		return s.helpFound(w, r, set)
	}
	if !set.Enabled {
		return gone()
	}
	at := s.helpAt(set)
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
	if r.Method == http.MethodGet && (!own && s.site(set.company) != s.Cfg.PublicURL || strings.HasSuffix(r.URL.Path, "/")) { // each page has one address
		return move(strings.TrimSuffix(at+"/"+path, "/"), 301)
	}
	lang := set.Lang
	langs, err := s.helpLangs(ctx, set)
	if err != nil {
		return err
	}
	if v := r.URL.Query().Get("lang"); slices.Contains(langs, v) {
		lang = v
	}
	head, rest, deep := strings.Cut(path, "/")
	switch {
	case path == "":
		if from := atoi(r.URL.Query().Get("from")); from != 0 { // another language of the article that was open
			var slug string
			if s.DB.Sys.QueryRow(ctx, "WITH o AS (SELECT coalesce(twin_id,id) AS id FROM help_articles WHERE id=$2 AND company_id=$1) SELECT a.slug FROM help_articles a,o WHERE a.company_id=$1 AND a.state='live' AND a.who='all' AND (a.id=o.id OR a.twin_id=o.id) AND coalesce(nullif(a.lang,''),$3)=$4 LIMIT 1", set.company, from, set.Lang, lang).Scan(&slug) == nil {
				http.Redirect(w, r, at+"/"+slug, http.StatusSeeOther)
				return nil
			}
		}
		return s.helpList(w, r, set, lang, langs, "start", "")
	case head == "search" && !deep:
		return s.helpList(w, r, set, lang, langs, "search", "")
	case head == "topic" && blogSlug.MatchString(rest):
		return s.helpList(w, r, set, lang, langs, "topic", rest)
	case path == "sitemap.xml":
		return s.pageMap(ctx, w, set.company, mapPart{helpMapSQL + " ORDER BY n,at DESC", []any{set.company, at, set.Found, set.Lang}})
	}
	var id int64
	if err = s.DB.Sys.QueryRow(ctx, "SELECT id FROM help_articles WHERE company_id=$1 AND slug=$2 AND state='live' AND who='all'", set.company, path).Scan(&id); err == nil {
		return s.helpArticle(w, r, set, id, langs)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	var to string
	if err = s.DB.Sys.QueryRow(ctx, "SELECT a.slug FROM help_moves m JOIN help_articles a ON a.id=m.article_id AND a.state='live' AND a.who='all' WHERE m.company_id=$1 AND m.slug=$2", set.company, strings.ToLower(path)).Scan(&to); err == nil {
		return move(at+"/"+to, 301)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	return s.helpList(w, r, set, lang, langs, "gone", "")
}

// helpFound answers while somebody types. With POST it keeps what was looked for, once the person stopped typing.
func (s *Server) helpFound(w http.ResponseWriter, r *http.Request, set *helpSetup) error {
	ctx, q := r.Context(), r.URL.Query()
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodPost && q.Get("solved") != "" {
		if s.limits.ok("help-solved:"+s.ip(r), 3, time.Hour) {
			s.helpWay(ctx, set.company, "solved")
		}
		w.WriteHeader(204)
		return nil
	}
	if !set.Enabled {
		writeJSON(w, 200, M{"articles": []helpHit{}})
		return nil
	}
	lang := first(q.Get("lang"), set.Lang)
	l, err := s.helpFind(ctx, set, lang, q.Get("q"), 5, false)
	if err != nil {
		return err
	}
	if r.Method == http.MethodPost {
		if !robotAgent.MatchString(r.UserAgent()) && s.limits.ok("help-asked:"+s.ip(r), 60, time.Hour) {
			s.helpAskedFor(ctx, set, q.Get("q"), len(l))
		}
		w.WriteHeader(204)
		return nil
	}
	writeJSON(w, 200, M{"articles": l})
	return nil
}

// helpLangs are the languages that have an article.
func (s *Server) helpLangs(ctx context.Context, set *helpSetup) ([]string, error) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT DISTINCT coalesce(nullif(lang,''),$2) FROM help_articles WHERE company_id=$1 AND state='live' AND who='all' ORDER BY 1", set.company, set.Lang)
	if err != nil {
		return nil, err
	}
	l, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if !slices.Contains(l, set.Lang) {
		l = append([]string{set.Lang}, l...)
	}
	return l, err
}

func helpNames(langs []string) (l []M) {
	for _, k := range langs {
		if blogWords[k] != nil {
			l = append(l, M{"Key": k, "Name": blogWords[k]["name"]})
		}
	}
	return
}

// helpRows are articles as a list. $1 is the company, $2 the language of the pages, $3 the language that is read.
func (s *Server) helpRows(ctx context.Context, set *helpSetup, lang, sql string, args ...any) ([]M, error) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT a.name,a.slug,a.summary FROM help_articles a WHERE a.company_id=$1 AND a.state='live' AND a.who='all' AND coalesce(nullif(a.lang,''),$2)=$3 "+sql, append([]any{set.company, set.Lang, lang}, args...)...)
	if err != nil {
		return nil, err
	}
	at := s.helpAt(set)
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (M, error) {
		var name, slug, sum string
		err := r.Scan(&name, &slug, &sum)
		return M{"Name": name, "Summary": sum, "URL": at + "/" + slug}, err
	})
}

func (s *Server) helpTopics(ctx context.Context, set *helpSetup, lang string) ([]helpTopic, error) {
	rows, err := s.DB.Sys.Query(ctx, `SELECT t.id,CASE WHEN $2=$3 THEN t.name ELSE coalesce(nullif(t.names->>$3,''),t.name) END,t.slug,t.icon,CASE WHEN $2=$3 THEN t.about ELSE '' END,t.parent_id,t.names,
		(SELECT count(*) FROM help_articles a WHERE a.topic_id=t.id AND a.state='live' AND a.who='all' AND coalesce(nullif(a.lang,''),$2)=$3)::int FROM help_topics t WHERE t.company_id=$1 ORDER BY t.position,t.name`, set.company, set.Lang, lang)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[helpTopic])
}

// helpList is the start, a topic, the search, and the page for an address that does not exist.
func (s *Server) helpList(w http.ResponseWriter, r *http.Request, set *helpSetup, lang string, langs []string, kind, slug string) error {
	ctx := r.Context()
	d := s.helpBase(ctx, set, lang)
	words := helpWords[lang]
	at, more := s.helpAt(set), helpLang(set, lang, "?")
	d["Kind"], d["Langs"], d["Self"], d["Name"], d["About"] = kind, helpNames(langs), at+more, first(set.Title, words["how"]), set.Intro
	if lang != set.Lang {
		d["Name"], d["About"] = words["how"], ""
	}
	start := [2]string{words["start"], at + more}
	code := 200
	topics, err := s.helpTopics(ctx, set, lang)
	if err != nil {
		return err
	}
	const most = "ORDER BY a.pinned DESC,a.visits DESC,a.position,a.id LIMIT 6"
	switch kind {
	case "start":
		l := []M{}
		for _, t := range topics {
			if t.Up != nil {
				continue
			}
			n := t.N
			for _, x := range topics {
				if x.Up != nil && *x.Up == t.ID {
					n += x.N
				}
			}
			if n == 0 {
				continue
			}
			count := words["one"]
			if n > 1 {
				count = fmt.Sprintf(words["many"], n)
			}
			l = append(l, M{"Name": t.Name, "About": t.Main, "Icon": template.HTML(`<path d="` + helpIcons[t.Icon] + `"/>`), "URL": at + "/topic/" + t.Slug + more, "Count": count})
		}
		d["Topics"] = l
		if d["Most"], err = s.helpRows(ctx, set, lang, most); err != nil {
			return err
		}
	case "topic":
		i := slices.IndexFunc(topics, func(t helpTopic) bool { return t.Slug == slug })
		if i < 0 {
			return s.helpList(w, r, set, lang, langs, "gone", "")
		}
		t := topics[i]
		const inside = "AND a.topic_id=$4 ORDER BY a.position,a.pinned DESC,a.visits DESC,a.name LIMIT 200"
		rows, err := s.helpRows(ctx, set, lang, inside, t.ID)
		if err != nil {
			return err
		}
		parts, crumbs := []M{}, [][2]string{start}
		for _, x := range topics {
			if x.Up != nil && *x.Up == t.ID && x.N > 0 {
				l, err := s.helpRows(ctx, set, lang, inside, x.ID)
				if err != nil {
					return err
				}
				parts = append(parts, M{"Name": x.Name, "Rows": l})
			}
			if t.Up != nil && x.ID == *t.Up {
				crumbs = append(crumbs, [2]string{x.Name, at + "/topic/" + x.Slug + more})
			}
		}
		d["Name"], d["About"], d["Rows"], d["Parts"], d["Crumbs"], d["Self"] = t.Name, t.Main, rows, parts, crumbs, at+"/topic/"+t.Slug+more
		d["LD"] = []M{blogCrumbs(append(crumbs, [2]string{t.Name, d["Self"].(string)}))}
		if len(rows)+len(parts) == 0 {
			d["Index"] = false
		}
	case "search":
		q := cutRunes(strings.TrimSpace(r.URL.Query().Get("q")), 100)
		if q == "" {
			http.Redirect(w, r, at+more, http.StatusSeeOther)
			return nil
		}
		hits, err := s.helpFind(ctx, set, lang, q, 30, false)
		if err != nil {
			return err
		}
		rows := []M{}
		for _, h := range hits {
			rows = append(rows, M{"Name": h.Name, "Summary": h.Summary, "URL": h.URL})
		}
		if !robotAgent.MatchString(r.UserAgent()) && s.limits.ok("help-asked:"+s.ip(r), 60, time.Hour) {
			s.helpAskedFor(ctx, set, q, len(rows))
		}
		d["Name"], d["Q"], d["Rows"], d["About"], d["Index"], d["Crumbs"], d["Self"] = words["found"]+" “"+q+"”", q, rows, "", false, [][2]string{start}, at+"/search?q="+url.QueryEscape(q)+helpLang(set, lang, "&")
		if len(rows) == 0 {
			if d["Most"], err = s.helpRows(ctx, set, lang, most); err != nil {
				return err
			}
		}
	default:
		code = 404
		d["Name"], d["About"], d["Index"], d["Self"], d["Crumbs"] = words["gone"], "", false, "", [][2]string{start}
		if d["Most"], err = s.helpRows(ctx, set, lang, most); err != nil {
			return err
		}
	}
	d["Head"] = d["Name"].(string) + ", " + d["Company"].(string)
	return s.helpHTML(w, d, code)
}

// helpBody makes the text of an article ready to be shown.
func (s *Server) helpBody(ctx context.Context, set *helpSetup, b *helpText, words map[string]string) (string, *article.Facts) {
	return article.Show(b.Body, func(kind string, get func(string) string, f *article.Facts) string {
		d := M{"W": words, "Part": kind}
		switch kind {
		case "button":
			if get("url") == "" || get("text") == "" {
				return ""
			}
			d["Text"], d["URL"] = get("text"), get("url")
		case "contents":
			d["List"] = f.Headings
		case "video":
			m := article.Video.FindStringSubmatch(get("url"))
			if m == nil {
				return ""
			}
			d["URL"], d["Title"], d["Frame"] = get("url"), get("title"), "https://www.youtube-nocookie.com/embed/"+m[1]+"?autoplay=1"
			if strings.Contains(strings.ToLower(get("url")), "vimeo.com") {
				d["Frame"] = "https://player.vimeo.com/video/" + m[1] + "?autoplay=1&dnt=1"
			}
		default:
			return ""
		}
		var out strings.Builder
		if helpTmpl.ExecuteTemplate(&out, "part", d) != nil {
			return ""
		}
		return out.String()
	}, s.blogOwner(ctx, set.company))
}

func (s *Server) helpData(ctx context.Context, set *helpSetup, b *helpText, id int64) (M, error) {
	lang := first(b.Lang, set.Lang)
	d, w, at := s.helpBase(ctx, set, lang), helpWords[lang], s.helpAt(set)
	more := helpLang(set, lang, "?")
	self := at + "/" + b.Slug
	text, facts := s.helpBody(ctx, set, b, w)
	d["Kind"], d["ID"], d["Name"], d["About"], d["Self"], d["Body"], d["Votes"] = "article", id, b.Name, b.Summary, self, template.HTML(text), set.Votes
	d["Head"] = b.Name + ", " + d["Company"].(string)
	top := []article.Heading{}
	for _, h := range facts.Headings {
		if h.Level == 2 {
			top = append(top, h)
		}
	}
	if len(top) > 2 && facts.Parts["contents"] == 0 {
		d["Contents"] = top
	}
	crumbs := [][2]string{{w["start"], at + more}}
	if b.Topic != nil {
		topics, err := s.helpTopics(ctx, set, lang)
		if err != nil {
			return nil, err
		}
		for _, t := range topics {
			if t.ID != *b.Topic {
				continue
			}
			for _, x := range topics {
				if t.Up != nil && *t.Up == x.ID {
					crumbs = append(crumbs, [2]string{x.Name, at + "/topic/" + x.Slug + more})
				}
			}
			crumbs = append(crumbs, [2]string{t.Name, at + "/topic/" + t.Slug + more})
		}
		near, err := s.helpRows(ctx, set, lang, "AND a.topic_id=$4 AND a.id<>$5 ORDER BY a.position,a.visits DESC,a.id LIMIT 6", *b.Topic, id)
		if err != nil {
			return nil, err
		}
		if len(near) > 0 {
			d["Near"] = near
		}
	}
	d["Crumbs"] = crumbs
	var fresh, live *time.Time
	s.DB.Sys.QueryRow(ctx, "SELECT coalesce(fresh_at,live_at),live_at FROM help_articles WHERE id=$1 AND company_id=$2", id, set.company).Scan(&fresh, &live)
	ld := M{"@context": "https://schema.org", "@type": "Article", "headline": b.Name, "url": self, "inLanguage": lang, "publisher": M{"@type": "Organization", "name": d["Company"]}}
	if b.Summary != "" {
		ld["description"] = b.Summary
	}
	if fresh != nil {
		zone := s.blogZone(ctx, set.company)
		d["Fresh"] = blogDate(fresh.In(zone), lang)
		ld["dateModified"] = fresh.In(zone).Format(time.RFC3339)
	}
	if live != nil {
		ld["datePublished"] = live.UTC().Format(time.RFC3339)
	}
	all := []M{ld, blogCrumbs(append(slices.Clone(crumbs), [2]string{b.Name, self}))}
	if len(facts.Asks) > 0 {
		l := []M{}
		for _, x := range facts.Asks {
			l = append(l, M{"@type": "Question", "name": x.Q, "acceptedAnswer": M{"@type": "Answer", "text": x.A}})
		}
		all = append(all, M{"@context": "https://schema.org", "@type": "FAQPage", "mainEntity": l})
	}
	d["LD"] = all
	if id != 0 {
		rows, err := s.DB.Sys.Query(ctx, "WITH o AS (SELECT coalesce($3::bigint,$2::bigint) AS id) SELECT a.slug,coalesce(nullif(a.lang,''),$4) FROM help_articles a,o WHERE a.company_id=$1 AND a.state='live' AND a.who='all' AND (a.id=o.id OR a.twin_id=o.id) AND a.id<>$2 ORDER BY 2", set.company, id, b.Twin, set.Lang)
		if err != nil {
			return nil, err
		}
		others, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (M, error) {
			var slug, l string
			err := r.Scan(&slug, &l)
			return M{"URL": at + "/" + slug, "Lang": l}, err
		})
		if err != nil {
			return nil, err
		}
		if len(others) > 0 {
			d["Others"] = others
		}
	}
	return d, nil
}

// helpDraw is the page as it will look, for the editor.
func (s *Server) helpDraw(ctx context.Context, set *helpSetup, b *helpText, id int64) (string, error) {
	d, err := s.helpData(ctx, set, b, id)
	if err != nil {
		return "", err
	}
	d["Draft"], d["Langs"] = true, helpNames(nil)
	var out strings.Builder
	err = helpTmpl.ExecuteTemplate(&out, "page", d)
	return out.String(), err
}

func (s *Server) helpLive(ctx context.Context, company, id int64) (*helpText, error) {
	b := &helpText{}
	return b, s.DB.Sys.QueryRow(ctx, "SELECT "+helpCols+" FROM help_articles WHERE id=$1 AND company_id=$2 AND state='live' AND who='all'", id, company).Scan(b.fields()...)
}

func (s *Server) helpArticle(w http.ResponseWriter, r *http.Request, set *helpSetup, id int64, langs []string) error {
	ctx := r.Context()
	b, err := s.helpLive(ctx, set.company, id)
	if err != nil {
		return err
	}
	d, err := s.helpData(ctx, set, b, id)
	if err != nil {
		return err
	}
	d["Langs"] = helpNames(langs)
	human := !robotAgent.MatchString(r.UserAgent())
	if r.Method == http.MethodPost && set.Votes && human {
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		if r.ParseForm() != nil {
			return bad("This could not be read.")
		}
		if key := r.PostForm.Get("note"); key != "" {
			if secure.Equal(key, s.helpKey(id)) {
				s.helpNote(ctx, set.company, id, s.ip(r), r.PostForm.Get("text"))
			}
			d["Voted"] = "sent"
		} else if good := r.PostForm.Get("good"); good == "1" || good == "0" {
			d["Voted"], d["Key"] = map[string]string{"1": "yes", "0": "no"}[good], s.helpKey(id)
			s.helpVote(ctx, set.company, id, s.ip(r), "page", d["Voted"].(string))
		}
	} else if human && s.limits.ok("visit:help:"+s.ip(r)+":"+itoa(id), 1, 30*time.Minute) {
		s.helpCount(ctx, set.company, id, "page", "visits")
	}
	return s.helpHTML(w, d, 200)
}

func (s *Server) helpKey(id int64) string {
	return secure.HMACHex(string(s.jwtKey), []byte("help:"+itoa(id)))
}

func (s *Server) helpVote(ctx context.Context, company, id int64, ip, place, what string) {
	if s.limits.ok("help-vote:"+ip+":"+itoa(id), 1, 12*time.Hour) {
		s.helpCount(ctx, company, id, place, what)
		s.changed("help_articles", company)
	}
}

func (s *Server) helpNote(ctx context.Context, company, id int64, ip, text string) {
	text = cutRunes(strings.TrimSpace(clean(text)), 2000)
	if text == "" || !s.limits.ok("help-note:"+ip, 5, time.Hour) {
		return
	}
	var name string
	if s.DB.Sys.QueryRow(ctx, "WITH n AS (INSERT INTO help_notes(company_id,article_id,good,text) SELECT company_id,id,false,$3 FROM help_articles WHERE id=$1 AND company_id=$2 RETURNING article_id) SELECT a.name FROM n JOIN help_articles a ON a.id=n.article_id", id, company, text).Scan(&name) != nil {
		return
	}
	s.changed("help_notes", company)
	s.Emit(company, "help.feedback", M{"article_id": id, "title": name, "text": text})
}

const helpMapSQL = `SELECT $2::text AS loc,max(coalesce(fresh_at,live_at)) AS at,'' AS picture,6 AS n FROM help_articles WHERE company_id=$1 AND state='live' AND who='all' AND $3::boolean HAVING count(*)>0
	UNION ALL SELECT $2||'/topic/'||t.slug,max(coalesce(a.fresh_at,a.live_at)),'',7 FROM help_topics t JOIN help_articles a ON a.topic_id=t.id AND a.state='live' AND a.who='all' AND coalesce(nullif(a.lang,''),$4)=$4 WHERE t.company_id=$1 AND $3 GROUP BY t.id
	UNION ALL SELECT $2||'/'||slug,coalesce(fresh_at,live_at),'',8 FROM help_articles WHERE company_id=$1 AND state='live' AND who='all' AND $3`

// ── in the chat window ──

// webHelp looks for answers, opens one and takes an opinion, before anybody writes.
func (s *Server) webHelp(r *http.Request, x *webChat, in *webSaid) (any, error) {
	ctx := r.Context()
	set, err := s.helpOf(ctx, x.Company)
	if err != nil {
		return nil, err
	}
	if !x.Help || !set.Enabled {
		return nil, notFound()
	}
	lang := first(set.Lang)
	if langs, err := s.helpLangs(ctx, set); err == nil && slices.Contains(langs, in.Lang) {
		lang = in.Lang
	}
	if in.Message != 0 {
		b, err := s.helpLive(ctx, x.Company, in.Message)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound()
		} else if err != nil {
			return nil, err
		}
		if in.Rating != 0 {
			s.helpVote(ctx, x.Company, in.Message, s.ip(r), "chat", map[bool]string{true: "yes", false: "no"}[in.Rating > 0])
			return M{"ok": true}, nil
		}
		if s.limits.ok("visit:help:"+s.ip(r)+":"+itoa(in.Message), 1, 30*time.Minute) {
			s.helpCount(ctx, x.Company, in.Message, "chat", "visits")
		}
		text, _ := s.helpBody(ctx, set, b, helpWords[first(b.Lang, set.Lang)])
		text = strings.ReplaceAll(text, `src="/m/`, `src="`+s.Cfg.PublicURL+"/m/")
		return M{"id": in.Message, "name": b.Name, "summary": b.Summary, "html": text, "url": s.helpAt(set) + "/" + b.Slug, "lang": first(b.Lang, set.Lang), "votes": set.Votes}, nil
	}
	if q := strings.TrimSpace(in.Text); q != "" {
		l, err := s.helpFind(ctx, set, lang, q, 6, false)
		if err == nil && in.Kind == "asked" && s.limits.ok("help-asked:"+s.ip(r), 60, time.Hour) {
			s.helpAskedFor(ctx, set, q, len(l))
		}
		return M{"articles": l}, err
	}
	l, err := s.helpTop(ctx, set, lang)
	return M{"articles": l}, err
}

// webHelps says whether the chat window offers answers: only when there is something to read.
func (s *Server) webHelps(ctx context.Context, x *webChat) (yes bool) {
	if x.Help {
		s.DB.Sys.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM help_setup h JOIN help_articles a ON a.company_id=h.company_id AND a.state='live' AND a.who='all' WHERE h.company_id=$1 AND h.enabled)", x.Company).Scan(&yes)
	}
	return
}

// helpTop are the articles for a start without a question.
func (s *Server) helpTop(ctx context.Context, set *helpSetup, lang string) ([]helpHit, error) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT a.id,a.name,a.slug,a.summary,a.who,coalesce(nullif(a.lang,''),$2),'','' FROM help_articles a WHERE a.company_id=$1 AND a.state='live' AND a.who='all' AND coalesce(nullif(a.lang,''),$2)=$3 ORDER BY a.pinned DESC,a.visits DESC,a.id LIMIT 5", set.company, set.Lang, lang)
	if err != nil {
		return nil, err
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[helpHit])
	for i := range l {
		l[i].URL = s.helpAt(set) + "/" + l[i].Slug
	}
	return l, err
}

// ── for programs ──

func (s *Server) helpAPI() {
	const cols = "SELECT t.id,t.name AS title,t.slug,t.summary,t.body AS html,(SELECT name FROM help_topics x WHERE x.id=t.topic_id) AS topic,t.lang AS language,t.who AS readers,t.alike AS other_words,t.state AS status,t.visits,t.yes AS helped,t.no AS did_not_help,t.live_at AS published_at,t.updated_at FROM help_articles t"
	fix := func(r *http.Request, k *apiKey, raw any) []M {
		set, err := s.helpOf(r.Context(), k.Company)
		l := mapsOf(raw.(json.RawMessage))
		for _, m := range l {
			if err == nil && m["status"] == "live" && m["readers"] == "all" && set.Enabled {
				m["url"] = s.helpAt(set) + "/" + fmt.Sprint(m["slug"])
			}
			if m["language"] == "" && err == nil {
				m["language"] = set.Lang
			}
		}
		if l == nil {
			l = []M{}
		}
		return l
	}
	see := func(r *http.Request, k *apiKey, n int64) (any, error) {
		out, err := s.v1List(r, k, "articles", cols+" WHERE t.id=$1", n)
		if err != nil {
			return nil, err
		}
		l := fix(r, k, out["articles"])
		if len(l) == 0 {
			return nil, notFound()
		}
		return M{"article": l[0]}, nil
	}
	s.v1("GET /v1/help/articles", "help", func(r *http.Request, k *apiKey) (any, error) {
		n := max(1, qInt(r, "limit", 50, 200))
		out, err := s.v1List(r, k, "articles", cols+" WHERE t.id>$1 AND ($2='' OR t.state=$2) ORDER BY t.id LIMIT "+itoa(n), qInt(r, "after", 0, 1<<62), r.URL.Query().Get("status"))
		if err != nil {
			return nil, err
		}
		return M{"articles": fix(r, k, out["articles"]), "next": nextOf(out["articles"].(json.RawMessage), n, "id")}, nil
	})
	s.v1("GET /v1/help/articles/{id}", "help", func(r *http.Request, k *apiKey) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return see(r, k, n)
	})
	s.v1("GET /v1/help/search", "help", func(r *http.Request, k *apiKey) (any, error) {
		set, err := s.helpOf(r.Context(), k.Company)
		if err != nil {
			return nil, err
		}
		q := r.URL.Query().Get("q")
		if strings.TrimSpace(q) == "" {
			return nil, badField("q", "Write what to look for.")
		}
		l, err := s.helpFind(r.Context(), set, r.URL.Query().Get("language"), q, int(max(1, qInt(r, "limit", 10, 50))), false)
		if err != nil {
			return nil, err
		}
		out := []M{}
		for _, h := range l {
			out = append(out, M{"id": h.ID, "title": h.Name, "summary": h.Summary, "topic": h.Topic, "language": h.Lang, "url": h.URL})
		}
		return M{"articles": out}, nil
	})
	write := func(r *http.Request, k *apiKey, n int64) (any, error) {
		var in struct {
			Title, Summary, HTML, Topic, Language, Readers, Slug *string
			Words                                                *[]string `json:"other_words"`
			Twin                                                 *int64    `json:"translation_of"`
			Status                                               string
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if !slices.Contains([]string{"", "draft", "live", "off"}, in.Status) {
			return nil, badField("status", "Use draft, live or off.")
		}
		ctx := r.Context()
		b, state := &helpText{}, "draft"
		err := s.DB.Tenant(ctx, k.Company, func(tx pgx.Tx) (err error) {
			if n != 0 {
				if b, state, err = s.helpRead(ctx, tx, n); err != nil {
					return err
				}
			}
			for _, x := range []struct{ to, from *string }{{&b.Name, in.Title}, {&b.Summary, in.Summary}, {&b.Body, in.HTML}, {&b.Lang, in.Language}, {&b.Who, in.Readers}, {&b.Slug, in.Slug}} {
				if x.from != nil {
					*x.to = *x.from
				}
			}
			if in.Words != nil {
				b.Alike = *in.Words
			}
			if in.Twin != nil {
				b.Twin = in.Twin
			}
			if in.Topic != nil {
				if b.Topic = nil; strings.TrimSpace(*in.Topic) != "" {
					name := cutRunes(strings.TrimSpace(*in.Topic), 100)
					var id int64
					if err = tx.QueryRow(ctx, "SELECT id FROM help_topics WHERE lower(name)=lower($1) LIMIT 1", name).Scan(&id); errors.Is(err, pgx.ErrNoRows) {
						slug := first(article.Slug(name), "topic")
						err = tx.QueryRow(ctx, "INSERT INTO help_topics(company_id,name,slug) SELECT $1,$2,$3||CASE WHEN EXISTS (SELECT 1 FROM help_topics WHERE slug=$3) THEN '-'||(SELECT count(*)+1 FROM help_topics) ELSE '' END RETURNING id", k.Company, name, slug).Scan(&id)
					}
					if err != nil {
						return err
					}
					b.Topic = &id
				}
			}
			if n == 0 && strings.TrimSpace(b.Name) == "" {
				return badField("title", "Write a title.")
			}
			n, _, err = s.helpKeep(ctx, tx, k.Company, 0, n, b, "", in.Slug != nil)
			return err
		})
		if err != nil {
			return nil, err
		}
		switch {
		case in.Status == "live" || in.Status == "" && state == "live":
			if err = s.helpGo(ctx, k.Company, n); err != nil {
				return nil, err
			}
		case (in.Status == "off" || in.Status == "draft") && state == "live":
			set, err := s.helpOf(ctx, k.Company)
			if err != nil {
				return nil, err
			}
			if err = s.DB.Tenant(ctx, k.Company, func(tx pgx.Tx) error {
				if err := s.helpPut(ctx, tx, n, b); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, "UPDATE help_articles SET state=$2 WHERE id=$1", n, in.Status); err != nil {
					return err
				}
				return s.helpFeed(ctx, tx, set, n)
			}); err != nil {
				return nil, err
			}
		}
		s.changed("help_articles", k.Company)
		return see(r, k, n)
	}
	s.v1("POST /v1/help/articles", "help", func(r *http.Request, k *apiKey) (any, error) { return write(r, k, 0) })
	s.v1("PUT /v1/help/articles/{id}", "help", func(r *http.Request, k *apiKey) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return write(r, k, n)
	})
}

// ── the report ──

func helpReport(sp span, one, list query) {
	const days = " f.day>=($1::timestamptz AT TIME ZONE $3)::date AND f.day<=(($2::timestamptz-interval '1 second') AT TIME ZONE $3)::date "
	const finds, ways = "coalesce((SELECT sum(n) FROM help_finds f WHERE" + days, "FROM help_ways f WHERE" + days
	one("totals", "SELECT coalesce(sum(visits),0)::int AS visits,coalesce(sum(yes),0)::int AS yes,coalesce(sum(no),0)::int AS no,(SELECT count(*) FROM help_articles WHERE state='live') AS live,"+finds+"),0)::int AS searches,"+finds+"AND found=0),0)::int AS nothing,coalesce((SELECT sum(solved) "+ways+"),0)::int AS solved,coalesce((SELECT sum(wrote) "+ways+"),0)::int AS wrote FROM help_days f WHERE"+days, sp.from, sp.to, sp.tz)
	list("series", "SELECT to_char(g,'YYYY-MM-DD') AS t,coalesce(sum(f.visits),0)::int AS visits,coalesce(sum(f.yes),0)::int AS yes,coalesce(sum(f.no),0)::int AS no FROM generate_series(($1::timestamptz AT TIME ZONE $3)::date,(($2::timestamptz-interval '1 second') AT TIME ZONE $3)::date,interval '1 day') g LEFT JOIN help_days f ON f.day=g::date GROUP BY g ORDER BY g", sp.from, sp.to, sp.tz)
	list("rows", "SELECT a.id,a.name,coalesce((SELECT name FROM help_topics t WHERE t.id=a.topic_id),'') AS topic,sum(f.visits)::int AS visits,sum(f.yes)::int AS yes,sum(f.no)::int AS no FROM help_days f JOIN help_articles a ON a.id=f.article_id WHERE"+days+"GROUP BY a.id ORDER BY 4 DESC,1 LIMIT 100", sp.from, sp.to, sp.tz)
	list("places", "SELECT CASE place WHEN 'page' THEN 'Help pages' WHEN 'chat' THEN 'Website chat' WHEN 'form' THEN 'Support form' ELSE 'Panel' END AS name,sum(visits)::int AS n FROM help_days f WHERE"+days+"GROUP BY 1 HAVING sum(visits)>0 ORDER BY 2 DESC", sp.from, sp.to, sp.tz)
	list("missing", "SELECT q AS name,sum(n)::int AS n,max(day) AS last FROM help_finds f WHERE"+days+"GROUP BY q HAVING (array_agg(found ORDER BY day DESC))[1]=0 ORDER BY 2 DESC,3 DESC LIMIT 30", sp.from, sp.to, sp.tz)
}

package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"

	"github.com/haroon218/call-b/internal/article"
	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/safe"
)

// The check of the website: a small program walks through the pages like Google does, obeys robots.txt, goes slowly,
// and notes what keeps pages from being found.

const (
	checkAgent  = "SwitchyardCheck/1.0 (website check)"
	checkOthers = 150 // links to other websites that we try
)

// checkKinds: how much it matters. The words for people are in the panel.
var checkKinds = map[string]int{
	"down": 14, "broken": 14, "server": 14, "shut": 14, "map_bad": 8, "http": 8, "mixed": 6, "no_title": 8, "empty": 8, "blocked": 0, "hidden": 0,
	"same_title": 5, "long_title": 2, "no_about": 4, "same_about": 3, "long_about": 1, "no_h1": 4, "many_h1": 1, "thin": 3, "same_text": 5, "no_alt": 3, "moved_link": 2, "chain": 3, "slow": 5, "big": 2,
	"no_lang": 1, "no_phone": 6, "other_page": 0, "no_map": 5, "no_robots": 1, "alone": 3, "bad_data": 4, "deep": 2, "broken_out": 3, "no_share": 1,
}

func checkBad(kind string) bool { return checkKinds[kind] >= 6 }

type checkPage struct {
	URL, Title, About, H1, Lang, Canonical, Moved string
	Code, MS, Size, Words, H1s, Deep, NoAlt       int
	Phone, Share, Shell, Hidden, InMap, HTML      bool
	Mixed                                         []string
	BadData                                       int
	Links                                         []checkLink
	Hops                                          int
	Print                                         string
	In                                            int
	id                                            int64
}

type checkLink struct {
	URL, Text string
	Nofollow  bool
}

type checkFind struct {
	Kind, Page, Note, URL string
}

// seoStart tidies the address of a website.
func seoStart(v string) (string, error) {
	if !strings.Contains(v, "://") {
		v = "https://" + v
	}
	u, err := url.Parse(v)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || !strings.Contains(u.Hostname(), ".") || u.User != nil || len(v) > 500 {
		return "", badField("site_url", "Enter the address of your website, for example https://www.example.com")
	}
	u.Fragment = ""
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String(), nil
}

// ── reading ──

var checkOther = regexp.MustCompile(`(?i)\.(jpe?g|png|gif|webp|avif|svg|ico|css|js|mjs|pdf|zip|gz|mp4|webm|mp3|wav|woff2?|ttf|docx?|xlsx?|pptx?|xml|json|txt|csv|dmg|exe|apk)$`)

// checkClean is the address without what does not make another page.
func checkClean(u *url.URL) string {
	x := *u
	x.Fragment, x.RawFragment = "", ""
	x.Host = strings.ToLower(x.Host)
	if x.Path == "" {
		x.Path = "/"
	}
	if x.RawQuery != "" {
		q := x.Query()
		for k := range q {
			if strings.HasPrefix(k, "utm_") || k == "fbclid" || k == "gclid" {
				q.Del(k)
			}
		}
		x.RawQuery = q.Encode()
	}
	return x.String()
}

func htmlAttr(n *html.Node, k string) string {
	for _, a := range n.Attr {
		if a.Key == k {
			return strings.TrimSpace(a.Val)
		}
	}
	return ""
}

func (p *checkPage) read(base *url.URL, top *html.Node) {
	var text strings.Builder
	scripts := 0
	var walk func(n *html.Node, quiet bool)
	inner := func(n *html.Node) string {
		var b strings.Builder
		for x := range n.Descendants() {
			if x.Type == html.TextNode {
				b.WriteString(x.Data)
			}
			if x.Data == "img" {
				b.WriteString(" " + htmlAttr(x, "alt"))
			}
		}
		return strings.Join(strings.Fields(clean(b.String())), " ")
	}
	walk = func(n *html.Node, quiet bool) {
		if n.Type == html.TextNode && !quiet {
			text.WriteString(n.Data)
			text.WriteByte(' ')
		}
		if n.Type == html.ElementNode {
			at := func(k string) *url.URL {
				if v := htmlAttr(n, k); v != "" {
					if u, err := base.Parse(v); err == nil {
						return u
					}
				}
				return nil
			}
			switch n.Data {
			case "html":
				p.Lang = htmlAttr(n, "lang")
			case "base":
				if u := at("href"); u != nil {
					base = u
				}
			case "title":
				if p.Title == "" && n.Parent != nil && n.Parent.Data == "head" {
					p.Title = inner(n)
				}
				quiet = true
			case "meta":
				v := strings.Join(strings.Fields(clean(htmlAttr(n, "content"))), " ")
				switch strings.ToLower(first(htmlAttr(n, "name"), htmlAttr(n, "property"))) {
				case "description":
					p.About = first(p.About, v)
				case "robots", "googlebot":
					if l := strings.ToLower(v); strings.Contains(l, "noindex") || strings.Contains(l, "none") {
						p.Hidden = true
					}
				case "viewport":
					p.Phone = true
				case "og:title", "og:image":
					p.Share = true
				}
			case "link":
				if strings.EqualFold(htmlAttr(n, "rel"), "canonical") && p.Canonical == "" {
					if u := at("href"); u != nil {
						p.Canonical = checkClean(u)
					}
				}
				if u := at("href"); u != nil && u.Scheme == "http" && base.Scheme == "https" && strings.EqualFold(htmlAttr(n, "rel"), "stylesheet") {
					p.Mixed = append(p.Mixed, u.String())
				}
			case "h1":
				p.H1s++
				p.H1 = first(p.H1, inner(n))
			case "img":
				// A picture with an empty alt is meant to be silent; one without has been forgotten.
				if _, ok := func() (string, bool) {
					for _, a := range n.Attr {
						if a.Key == "alt" {
							return a.Val, true
						}
					}
					return "", false
				}(); !ok && htmlAttr(n, "role") != "presentation" && htmlAttr(n, "aria-hidden") != "true" {
					p.NoAlt++
				}
				if u := at("src"); u != nil && u.Scheme == "http" && base.Scheme == "https" {
					p.Mixed = append(p.Mixed, u.String())
				}
			case "iframe":
				if u := at("src"); u != nil && u.Scheme == "http" && base.Scheme == "https" {
					p.Mixed = append(p.Mixed, u.String())
				}
			case "a", "area":
				if u := at("href"); u != nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && len(u.String()) < 1500 && len(p.Links) < 3000 {
					p.Links = append(p.Links, checkLink{checkClean(u), cutRunes(inner(n), 100), strings.Contains(htmlAttr(n, "rel"), "nofollow")})
				}
			case "script":
				quiet = true
				if t := strings.ToLower(htmlAttr(n, "type")); t == "application/ld+json" {
					var x any
					if n.FirstChild == nil || json.Unmarshal([]byte(strings.TrimSpace(n.FirstChild.Data)), &x) != nil {
						p.BadData++
					}
				} else if t == "" || t == "module" || strings.Contains(t, "javascript") {
					scripts++
				}
				if u := at("src"); u != nil && u.Scheme == "http" && base.Scheme == "https" {
					p.Mixed = append(p.Mixed, u.String())
				}
			case "style", "noscript", "template", "svg":
				quiet = true
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, quiet)
		}
	}
	walk(top, false)
	said := strings.Join(strings.Fields(clean(text.String())), " ")
	p.Words = article.Count(said)
	p.Shell = p.Words < 10 && scripts > 0
	if p.Words >= 30 {
		p.Print = fmt.Sprintf("%x", sha256.Sum256([]byte(said)))
	}
	p.Title, p.About, p.H1 = cutRunes(p.Title, 500), cutRunes(p.About, 1000), cutRunes(p.H1, 300)
}

// ── robots.txt ──

type robotsRules struct {
	rules []robotsRule
	maps  []string
	delay time.Duration
}
type robotsRule struct {
	path  string
	allow bool
}

// readRobots takes the rules for our program, or the ones for all. Google reads robots.txt the same way.
func readRobots(t, agent string) *robotsRules {
	x := &robotsRules{}
	groups := map[string]*robotsRules{}
	var now []*robotsRules
	names := true
	for line := range strings.Lines(t) {
		line, _, _ = strings.Cut(line, "#")
		k, v, ok := strings.Cut(line, ":")
		if k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v); !ok {
			continue
		}
		switch k {
		case "user-agent":
			if !names {
				now, names = nil, true
			}
			a := strings.ToLower(v)
			if groups[a] == nil {
				groups[a] = &robotsRules{}
			}
			now = append(now, groups[a])
		case "allow", "disallow":
			names = false
			for _, g := range now {
				if v != "" {
					g.rules = append(g.rules, robotsRule{v, k == "allow"})
				}
			}
		case "crawl-delay":
			names = false
			if n, err := time.ParseDuration(v + "s"); err == nil {
				for _, g := range now {
					g.delay = min(n, 5*time.Second)
				}
			}
		case "sitemap":
			x.maps = append(x.maps, v)
		}
	}
	for _, a := range []string{strings.ToLower(agent), "*"} {
		if g := groups[a]; g != nil {
			x.rules, x.delay = g.rules, g.delay
			break
		}
	}
	return x
}

// may says whether a path is open: the longest rule counts, and between equals the open one.
func (x *robotsRules) may(path string) bool {
	best, open := -1, true
	for _, r := range x.rules {
		if robotsFits(r.path, path) && (len(r.path) > best || len(r.path) == best && r.allow) {
			best, open = len(r.path), r.allow
		}
	}
	return open
}

func robotsFits(rule, path string) bool {
	end := strings.HasSuffix(rule, "$")
	parts := strings.Split(strings.TrimSuffix(rule, "$"), "*")
	if !strings.HasPrefix(path, parts[0]) {
		return false
	}
	rest := path[len(parts[0]):]
	for i, p := range parts[1:] {
		if end && i == len(parts)-2 {
			return strings.HasSuffix(rest, p)
		}
		at := strings.Index(rest, p)
		if at < 0 {
			return false
		}
		rest = rest[at+len(p):]
	}
	return !end || rest == ""
}

// ── walking ──

type checkWalk struct {
	s      *Server
	web    *http.Client
	start  *url.URL
	rules  *robotsRules
	skip   []string
	most   int
	mu     sync.Mutex
	pages  map[string]*checkPage
	order  []string
	finds  []checkFind
	inMap  map[string]bool
	shut   map[string]bool // closed for programs by robots.txt
	gate   chan struct{}
	pause  time.Duration
	more   bool
	mapped bool
}

func (c *checkWalk) get(ctx context.Context, method, u string, most int64) (*http.Response, []byte, int, error) {
	select {
	case c.gate <- struct{}{}: // one request after another, with a pause in between
		go func() { defer safe.Catch(); time.Sleep(c.pause); <-c.gate }()
	case <-ctx.Done():
		return nil, nil, 0, ctx.Err()
	}
	r, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return nil, nil, 0, err
	}
	r.Header.Set("User-Agent", checkAgent)
	r.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.5")
	at := time.Now()
	res, err := c.web.Do(r)
	if err != nil {
		return nil, nil, 0, err
	}
	defer res.Body.Close()
	ms := int(time.Since(at).Milliseconds()) // until the answer starts: that is what we can judge from here
	b, err := io.ReadAll(io.LimitReader(res.Body, most))
	return res, b, ms, err
}

func (c *checkWalk) own(u *url.URL) bool {
	return strings.TrimPrefix(strings.ToLower(u.Host), "www.") == strings.TrimPrefix(strings.ToLower(c.start.Host), "www.")
}

func (c *checkWalk) wanted(u *url.URL) bool {
	if !c.own(u) || checkOther.MatchString(u.Path) {
		return false
	}
	for _, p := range c.skip {
		if strings.HasPrefix(u.Path, p) {
			return false
		}
	}
	return true
}

func pathOf(u *url.URL) string {
	if u.RawQuery != "" {
		return u.EscapedPath() + "?" + u.RawQuery
	}
	return u.EscapedPath()
}

// page reads one address. A page that leads on keeps the address where it ends.
func (c *checkWalk) page(ctx context.Context, at string, deep int) *checkPage {
	p := &checkPage{URL: at, Deep: deep}
	u := at
	for hop := 0; ; hop++ {
		res, b, ms, err := c.get(ctx, "GET", u, 4<<20)
		if err != nil {
			p.Code = 0
			return p
		}
		if hop == 0 {
			p.Code, p.MS, p.Size = res.StatusCode, ms, len(b)
		}
		if res.StatusCode >= 300 && res.StatusCode < 400 && res.Header.Get("Location") != "" {
			base, _ := url.Parse(u)
			to, err := base.Parse(res.Header.Get("Location"))
			if err != nil || hop >= 8 {
				p.Code = 310 // it goes round in circles
				return p
			}
			u = checkClean(to)
			p.Moved, p.Hops = u, hop+1
			if !c.own(to) || !c.rules.may(pathOf(to)) {
				return p
			}
			continue
		}
		if hop > 0 { // the page behind has its own row
			if res.StatusCode >= 400 {
				p.Code = res.StatusCode
			}
			return p
		}
		if strings.Contains(strings.ToLower(res.Header.Get("X-Robots-Tag")), "noindex") {
			p.Hidden = true
		}
		if kind := res.Header.Get("Content-Type"); res.StatusCode != 200 || kind != "" && !strings.Contains(kind, "html") {
			return p
		}
		p.HTML = true
		rd, err := charset.NewReader(strings.NewReader(string(b)), res.Header.Get("Content-Type"))
		if err != nil {
			rd = strings.NewReader(string(b))
		}
		if top, err := html.Parse(rd); err == nil {
			base, _ := url.Parse(u)
			p.read(base, top)
		}
		return p
	}
}

// siteMap collects the addresses of a site map, also of several in one.
func (c *checkWalk) siteMap(ctx context.Context, at string, deep int, left *int) {
	if *left <= 0 || deep > 2 {
		return
	}
	*left--
	res, b, _, err := c.get(ctx, "GET", at, 12<<20)
	if err != nil || res.StatusCode != 200 {
		return
	}
	var x struct {
		XMLName xml.Name
		URLs    []struct {
			Loc string `xml:"loc"`
		} `xml:"url"`
		Maps []struct {
			Loc string `xml:"loc"`
		} `xml:"sitemap"`
	}
	if xml.Unmarshal(b, &x) != nil || x.XMLName.Local != "urlset" && x.XMLName.Local != "sitemapindex" {
		return
	}
	c.mapped = true
	for _, y := range x.URLs {
		if u, err := url.Parse(strings.TrimSpace(y.Loc)); err == nil && c.own(u) && len(c.inMap) < 20000 {
			c.inMap[checkClean(u)] = true
		}
	}
	for _, y := range x.Maps {
		if u, err := url.Parse(strings.TrimSpace(y.Loc)); err == nil && c.own(u) {
			c.siteMap(ctx, u.String(), deep+1, left)
		}
	}
}

func (c *checkWalk) note(kind, page, note, at string) {
	c.finds = append(c.finds, checkFind{kind, page, cutRunes(note, 300), at})
}

// walk goes through the website, page after page, the near ones first.
func (c *checkWalk) walk(ctx context.Context, beat func(int, int)) error {
	c.rules = &robotsRules{}
	root := *c.start
	root.Path, root.RawQuery = "/robots.txt", ""
	res, b, _, err := c.get(ctx, "GET", root.String(), 1<<20)
	if err != nil {
		return errors.New("The website did not answer.")
	}
	robots := res.StatusCode == 200 && !strings.Contains(res.Header.Get("Content-Type"), "html")
	if robots {
		c.rules = readRobots(string(b), "SwitchyardCheck")
		c.pause = max(c.pause, c.rules.delay)
	} else {
		c.note("no_robots", "", "", root.String())
	}
	if g := readRobots(string(b), "Googlebot"); robots && !g.may(pathOf(c.start)) {
		c.note("shut", "", "", root.String())
	}
	if !c.rules.may(pathOf(c.start)) {
		return errors.New("The file robots.txt of the website forbids programs to read it.")
	}
	left := 20
	maps := c.rules.maps
	if len(maps) == 0 {
		root.Path = "/sitemap.xml"
		maps = []string{root.String()}
	}
	for _, m := range maps {
		if u, err := url.Parse(m); err == nil && c.own(u) {
			c.siteMap(ctx, m, 0, &left)
		}
	}
	if !c.mapped {
		c.note("no_map", "", "", maps[0])
	}

	type todo struct {
		url  string
		deep int
	}
	from := checkClean(c.start)
	seen := map[string]bool{from: true}
	round := []todo{{from, 0}}
	add := func(l *[]todo, at string, deep int) {
		u, err := url.Parse(at)
		if err != nil || seen[at] || !c.wanted(u) {
			return
		}
		if !c.rules.may(pathOf(u)) {
			c.shut[at] = true
			return
		}
		seen[at] = true
		*l = append(*l, todo{at, deep})
	}
	mapped := false
	for len(round) > 0 {
		var next []todo
		if len(c.pages)+len(round) > c.most {
			c.more = true
			round = round[:max(0, c.most-len(c.pages))]
		}
		got := make([]*checkPage, len(round))
		jobs := make(chan int)
		var wait sync.WaitGroup
		for range 3 {
			wait.Add(1)
			go func() {
				defer safe.Catch()
				defer wait.Done()
				for i := range jobs {
					got[i] = c.page(ctx, round[i].url, round[i].deep)
				}
			}()
		}
		for i := range round {
			if ctx.Err() != nil {
				break
			}
			jobs <- i
			if i%5 == 0 {
				beat(len(c.pages)+i, len(c.pages)+len(round))
			}
		}
		close(jobs)
		wait.Wait()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		for _, p := range got {
			if p == nil {
				continue
			}
			c.pages[p.URL], c.order = p, append(c.order, p.URL)
			if p.Moved != "" {
				add(&next, p.Moved, p.Deep)
			}
			for _, l := range p.Links {
				add(&next, l.URL, p.Deep+1)
			}
		}
		if len(c.order) == 1 && c.pages[from].Code == 0 {
			return errors.New("The website did not answer.")
		}
		if len(next) == 0 && !mapped { // pages that nothing leads to, only the site map
			mapped = true
			l := []string{}
			for u := range c.inMap {
				l = append(l, u)
			}
			slices.Sort(l)
			for _, u := range l {
				add(&next, u, 99)
			}
		}
		if len(c.pages) >= c.most {
			c.more = c.more || len(next) > 0
			break
		}
		round = next
	}
	return nil
}

func cutList(l []string) string {
	if len(l) > 3 {
		return strings.Join(l[:3], ", ") + fmt.Sprintf(" and %d more", len(l)-3)
	}
	return strings.Join(l, ", ")
}

// judge finds what is wrong. A page that no search engine may show is only checked for broken links.
func (c *checkWalk) judge(ctx context.Context, beat func(int, int)) {
	titles, abouts, prints := map[string][]string{}, map[string][]string{}, map[string][]string{}
	outs := map[string]string{} // links to other websites, and the page where each stands first
	outText := map[string]string{}
	for _, at := range c.order {
		p := c.pages[at]
		said := map[string]bool{}
		for _, l := range p.Links {
			if said[l.URL] {
				continue
			}
			said[l.URL] = true
			if to := c.pages[l.URL]; to != nil {
				if l.URL != at {
					to.In++
				}
				switch {
				case to.Code >= 400 && to.Code < 500 && to.Code != 401 && to.Code != 403 && to.Code != 429:
					c.note("broken", at, l.Text, l.URL)
				case to.Code >= 300 && to.Code < 400 && to.Hops == 1 && !sameButSlash(l.URL, to.Moved):
					c.note("moved_link", at, l.Text, l.URL)
				}
			} else if u, err := url.Parse(l.URL); err == nil && !c.own(u) && !l.Nofollow && len(outs) < checkOthers && outs[l.URL] == "" {
				outs[l.URL], outText[l.URL] = at, l.Text
			}
		}
		p.InMap = c.inMap[at]
	}
	for _, at := range c.order {
		p := c.pages[at]
		u, _ := url.Parse(at)
		switch {
		case p.Code == 0:
			c.note("down", at, "", "")
		case p.Code >= 500:
			c.note("server", at, fmt.Sprint(p.Code), "")
		case p.Code == 310:
			c.note("chain", at, "", p.Moved)
		case p.Hops > 1:
			c.note("chain", at, fmt.Sprint(p.Hops), p.Moved)
		}
		if p.InMap && (p.Code != 200 || p.Hidden || p.HTML && p.Canonical != "" && p.Canonical != at && !sameButSlash(p.Canonical, at)) {
			why := fmt.Sprint(p.Code)
			if p.Code == 200 {
				why = map[bool]string{true: "hidden", false: "other"}[p.Hidden]
			}
			c.note("map_bad", at, why, "")
		}
		if p.Code != 200 || !p.HTML {
			continue
		}
		if u.Scheme == "http" {
			c.note("http", at, "", "")
		}
		if len(p.Mixed) > 0 {
			c.note("mixed", at, cutList(p.Mixed), "")
		}
		if p.Hidden {
			c.note("hidden", at, "", "")
			continue
		}
		if p.Canonical != "" && p.Canonical != at && !sameButSlash(p.Canonical, at) {
			c.note("other_page", at, "", p.Canonical)
			continue
		}
		if p.Shell {
			c.note("empty", at, "", "")
		} else if p.Words < 100 {
			c.note("thin", at, fmt.Sprint(p.Words), "")
		}
		if p.Title == "" {
			c.note("no_title", at, "", "")
		} else {
			titles[p.Title] = append(titles[p.Title], at)
			if n := len([]rune(p.Title)); n > 70 {
				c.note("long_title", at, fmt.Sprint(n), "")
			}
		}
		if p.About == "" {
			c.note("no_about", at, "", "")
		} else {
			abouts[p.About] = append(abouts[p.About], at)
			if n := len([]rune(p.About)); n > 200 {
				c.note("long_about", at, fmt.Sprint(n), "")
			}
		}
		if p.Print != "" {
			prints[p.Print] = append(prints[p.Print], at)
		}
		if p.H1s == 0 && !p.Shell {
			c.note("no_h1", at, "", "")
		} else if p.H1s > 1 {
			c.note("many_h1", at, fmt.Sprint(p.H1s), "")
		}
		if p.NoAlt > 0 {
			c.note("no_alt", at, fmt.Sprint(p.NoAlt), "")
		}
		if p.MS > 1500 {
			c.note("slow", at, fmt.Sprintf("%.1f", float64(p.MS)/1000), "")
		}
		if p.Size > 2<<20 {
			c.note("big", at, fmt.Sprintf("%.1f", float64(p.Size)/(1<<20)), "")
		}
		if p.Lang == "" {
			c.note("no_lang", at, "", "")
		}
		if !p.Phone {
			c.note("no_phone", at, "", "")
		}
		if !p.Share {
			c.note("no_share", at, "", "")
		}
		if p.BadData > 0 {
			c.note("bad_data", at, fmt.Sprint(p.BadData), "")
		}
		if p.Deep == 99 {
			c.note("alone", at, "", "")
		} else if p.Deep > 4 {
			c.note("deep", at, fmt.Sprint(p.Deep), "")
		}
	}
	for k, m := range map[string]map[string][]string{"same_title": titles, "same_about": abouts, "same_text": prints} {
		for v, l := range m {
			if len(l) < 2 {
				continue
			}
			for _, at := range l {
				other := l[0]
				if other == at {
					other = l[1]
				}
				note := v
				if k == "same_text" {
					note = ""
				}
				c.note(k, at, note, other)
			}
		}
	}
	shut := []string{}
	for u := range c.shut {
		shut = append(shut, u)
	}
	slices.Sort(shut)
	for _, u := range shut[:min(len(shut), 200)] {
		c.note("blocked", "", "", u)
	}
	// Other websites: only a clear answer counts. Many of them refuse programs.
	l := []string{}
	for u := range outs {
		l = append(l, u)
	}
	slices.Sort(l)
	c.pause = 120 * time.Millisecond
	jobs, bad := make(chan string), sync.Map{}
	var wait sync.WaitGroup
	for range 4 {
		wait.Add(1)
		go func() {
			defer safe.Catch()
			defer wait.Done()
			for u := range jobs {
				one, stop := context.WithTimeout(ctx, 12*time.Second)
				res, _, _, err := c.get(one, "GET", u, 1<<10)
				stop()
				if err == nil && (res.StatusCode == 404 || res.StatusCode == 410) {
					bad.Store(u, true)
				}
			}
		}()
	}
	for i, u := range l {
		if ctx.Err() != nil {
			break
		}
		jobs <- u
		if i%10 == 0 {
			beat(len(c.pages), len(c.pages))
		}
	}
	close(jobs)
	wait.Wait()
	for _, u := range l {
		if _, ok := bad.Load(u); ok {
			c.note("broken_out", outs[u], outText[u], u)
		}
	}
}

func sameButSlash(a, b string) bool { return strings.TrimSuffix(a, "/") == strings.TrimSuffix(b, "/") }

// checkScore: each kind of mistake takes away points, more when more pages have it.
func checkScore(finds []checkFind, pages int) int {
	on := map[string]map[string]bool{}
	for _, f := range finds {
		if on[f.Kind] == nil {
			on[f.Kind] = map[string]bool{}
		}
		on[f.Kind][first(f.Page, f.URL)] = true
	}
	lost := 0.0
	for k, l := range on {
		lost += float64(checkKinds[k]) * (0.35 + 0.65*math.Sqrt(min(1, float64(len(l))/float64(max(pages, 1)))))
	}
	return int(math.Round(max(0, 100-lost)))
}

// checkTick starts checks that are due and does the next one.
func (s *Server) checkTick(ctx context.Context) {
	if _, err := s.DB.Sys.Exec(ctx, `INSERT INTO seo_checks(company_id,url,most) SELECT b.company_id,b.site_url,b.most FROM seo_setup b JOIN companies c ON c.id=b.company_id AND c.status<>'suspended' AND c.modules && '{meta,outreach}'::text[]
		WHERE b.every<>'off' AND b.site_url<>'' AND extract(hour FROM now() AT TIME ZONE c.timezone) BETWEEN 1 AND 5 AND NOT EXISTS (SELECT 1 FROM seo_checks k WHERE k.company_id=b.company_id AND (k.state IN ('waiting','working') OR k.at>now()-CASE b.every WHEN 'week' THEN interval '6 days 12 hours' ELSE interval '29 days 12 hours' END)) ON CONFLICT DO NOTHING`); err != nil {
		slog.Error("website check", "err", err)
		return
	}
	for {
		var id, company int64
		var at string
		var most int
		var user *int64
		var skip []string
		err := s.DB.Sys.QueryRow(ctx, `UPDATE seo_checks k SET state='working',beat_at=now(),pages=0,seen=0 WHERE id=(SELECT x.id FROM seo_checks x JOIN companies c ON c.id=x.company_id AND c.status<>'suspended' WHERE x.state='waiting' OR x.state='working' AND x.beat_at<now()-interval '3 minutes' ORDER BY x.id LIMIT 1 FOR UPDATE OF x SKIP LOCKED)
			RETURNING id,company_id,url,most,user_id,coalesce((SELECT skip FROM seo_setup b WHERE b.company_id=k.company_id),'{}')`).Scan(&id, &company, &at, &most, &user, &skip)
		if db.NotFound(err) {
			return
		} else if err != nil {
			slog.Error("website check", "err", err)
			return
		}
		s.changed("seo", company)
		if err = s.checkDo(ctx, id, company, at, most, user, skip); err != nil {
			slog.Warn("website check", "id", id, "err", err)
			s.DB.Sys.Exec(ctx, "UPDATE seo_checks SET state='failed',problem=$2,done_at=now() WHERE id=$1 AND state='working'", id, cutRunes(err.Error(), 300))
		}
		s.changed("seo", company)
	}
}

func (s *Server) checkDo(ctx context.Context, id, company int64, at string, most int, user *int64, skip []string) error {
	u, err := url.Parse(at)
	if err != nil {
		return err
	}
	ctx, stop := context.WithTimeout(ctx, 40*time.Minute)
	defer stop()
	web := s.Out.HTTP(20 * time.Second)
	web.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c := &checkWalk{s: s, web: web, start: u, skip: skip, most: most, pages: map[string]*checkPage{}, inMap: map[string]bool{}, shut: map[string]bool{}, gate: make(chan struct{}, 1), pause: 150 * time.Millisecond}
	if s.Cfg.NetTestHost != "" {
		c.pause = 5 * time.Millisecond
	}
	beat := func(done, seen int) {
		var state string
		if s.DB.Sys.QueryRow(ctx, "UPDATE seo_checks SET beat_at=now(),pages=$2,seen=$3 WHERE id=$1 RETURNING state", id, done, seen).Scan(&state) == nil && state == "stopped" {
			stop()
		}
		s.changed("seo", company)
	}
	if err = c.walk(ctx, beat); err != nil {
		return checkEnd(ctx, err)
	}
	c.judge(ctx, beat)
	if ctx.Err() != nil {
		return checkEnd(ctx, ctx.Err())
	}
	return s.checkKeep(ctx, id, company, user, c)
}

func checkEnd(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return errors.New("The website is so slow that the check took too long. Check fewer pages.")
	}
	return err
}

// checkKeep writes the result and tells people about new mistakes.
func (s *Server) checkKeep(ctx context.Context, id, company int64, user *int64, c *checkWalk) error {
	many := map[string]int{}
	for _, f := range c.finds {
		many[f.Page]++
	}
	score := checkScore(c.finds, len(c.pages))
	fresh := 0
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		for _, at := range c.order {
			p := c.pages[at]
			if err := tx.QueryRow(ctx, `INSERT INTO seo_check_pages(company_id,check_id,url,code,ms,size,title,about,h1,words,deep,links_in,links_out,in_map,found,moved_to,problems) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17) RETURNING id`,
				company, id, at, p.Code, p.MS, p.Size, p.Title, p.About, p.H1, p.Words, p.Deep, p.In, len(p.Links), p.InMap, !p.Hidden && (p.Canonical == "" || sameButSlash(p.Canonical, at)), p.Moved, many[at]).Scan(&p.id); err != nil {
				return err
			}
		}
		rows := [][]any{}
		for _, f := range c.finds {
			var page any
			if p := c.pages[f.Page]; p != nil {
				page = p.id
			}
			rows = append(rows, []any{company, id, f.Kind, page, f.Note, cutRunes(f.URL, 1500)})
		}
		if err := seoPut(ctx, tx, "INSERT INTO seo_check_finds(company_id,check_id,kind,page_id,note,url) SELECT (x->>0)::bigint,(x->>1)::bigint,x->>2,(x->>3)::bigint,x->>4,x->>5", rows); err != nil {
			return err
		}
		bad := []string{}
		for k := range checkKinds {
			if checkBad(k) {
				bad = append(bad, k)
			}
		}
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM ("+checkFresh+") a WHERE kind=ANY($2)", id, bad).Scan(&fresh); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE seo_checks SET state='done',done_at=now(),pages=$2,seen=$2,score=$3,more=$4 WHERE id=$1", id, len(c.pages), score, c.more); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "DELETE FROM seo_checks WHERE company_id=$1 AND state NOT IN ('waiting','working') AND id NOT IN (SELECT id FROM seo_checks WHERE company_id=$1 ORDER BY id DESC LIMIT 6)", company)
		return err
	})
	if err == nil && user == nil && fresh > 0 {
		s.seoWarn(ctx, company, "The check of your website found "+itoa(int64(fresh))+" new "+map[bool]string{true: "mistake", false: "mistakes"}[fresh == 1], "Look at them", "/website-check?only=fresh")
	}
	return err
}

// checkFresh: what the check before this one ($1) of the same website did not have.
const checkFresh = `SELECT f.id,f.kind,f.page_id,f.note,f.url FROM seo_check_finds f LEFT JOIN seo_check_pages p ON p.id=f.page_id WHERE f.check_id=$1 AND EXISTS (SELECT 1 FROM seo_checks x JOIN seo_checks n ON n.id=$1 AND n.company_id=x.company_id AND n.url=x.url WHERE x.id<$1 AND x.state='done') AND NOT EXISTS (SELECT 1 FROM seo_check_finds o LEFT JOIN seo_check_pages q ON q.id=o.page_id
	WHERE o.check_id=(SELECT max(x.id) FROM seo_checks x JOIN seo_checks n ON n.id=$1 AND n.company_id=x.company_id AND n.url=x.url WHERE x.id<$1 AND x.state='done') AND o.kind=f.kind AND q.url IS NOT DISTINCT FROM p.url AND (o.url=f.url OR f.kind LIKE 'same%'))`

func (s *Server) siteCheckRoutes() {
	h := s.handle
	h("GET /api/site-check", blogSee, func(r *http.Request, id *Ident) (any, error) {
		ctx, out := r.Context(), M{}
		b, err := s.blogOf(ctx, id.Company)
		if err != nil {
			return nil, err
		}
		k, err := s.seoSetupOf(ctx, id.Company)
		if err != nil {
			return nil, err
		}
		out["site_url"], out["most"], out["every"], out["skip"], out["blog"] = first(k.Site, b.Home), k.Most, k.Every, k.Skip, s.blogAt(b)
		return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
			if out["checks"], err = db.List(ctx, tx, "SELECT id,url,state,problem,pages,seen,score,more,at,done_at,(SELECT name FROM users u WHERE u.id=user_id) AS by FROM seo_checks ORDER BY id DESC LIMIT 6"); err != nil {
				return
			}
			var n *int64
			if err = tx.QueryRow(ctx, "SELECT max(id) FROM seo_checks WHERE state='done' AND ($1=0 OR id=$1)", qInt(r, "id", 0, 1<<62)).Scan(&n); err != nil || n == nil {
				return
			}
			if out["check"], err = db.One(ctx, tx, "SELECT id,url,pages,score,more,at,done_at,(SELECT count(*) FROM seo_check_pages p WHERE p.check_id=k.id AND p.code=200 AND p.found) AS fine,(SELECT percentile_cont(0.5) WITHIN GROUP (ORDER BY ms) FROM seo_check_pages p WHERE p.check_id=k.id AND p.code=200)::int AS ms FROM seo_checks k WHERE id=$1", *n); err != nil {
				return
			}
			rows, err := db.List(ctx, tx, "SELECT f.kind,count(*) AS n,count(DISTINCT f.page_id) AS pages,count(*) FILTER (WHERE f.id IN (SELECT id FROM ("+checkFresh+") a)) AS fresh FROM seo_check_finds f WHERE f.check_id=$1 GROUP BY 1", *n)
			if err != nil {
				return err
			}
			l := mapsOf(rows)
			for _, x := range l {
				w := checkKinds[strOf(x["kind"])]
				x["weight"], x["level"] = w, map[bool]string{true: "bad", false: "better"}[checkBad(strOf(x["kind"]))]
				if w == 0 {
					x["level"] = "info"
				}
			}
			slices.SortFunc(l, func(a, b M) int {
				if d := b["weight"].(int) - a["weight"].(int); d != 0 {
					return d
				}
				return strings.Compare(strOf(a["kind"]), strOf(b["kind"]))
			})
			if l == nil {
				l = []M{}
			}
			out["finds"] = l
			// How many mistakes of the check before are gone.
			out["solved"], err = db.One(ctx, tx, `WITH w AS (SELECT max(x.id) AS was FROM seo_checks x JOIN seo_checks n ON n.id=$1 AND n.url=x.url WHERE x.id<$1 AND x.state='done') SELECT count(*) AS n,(SELECT score FROM seo_checks WHERE id=(SELECT was FROM w)) AS score FROM (SELECT 1 FROM seo_check_finds o LEFT JOIN seo_check_pages q ON q.id=o.page_id WHERE o.check_id=(SELECT was FROM w)
				AND NOT EXISTS (SELECT 1 FROM seo_check_finds f LEFT JOIN seo_check_pages p ON p.id=f.page_id WHERE f.check_id=$1 AND f.kind=o.kind AND p.url IS NOT DISTINCT FROM q.url AND (o.url=f.url OR f.kind LIKE 'same%'))) b`, *n)
			return
		})
	})
	h("GET /api/site-check/{id}/finds", blogSee, func(r *http.Request, id *Ident) (any, error) {
		var out json.RawMessage
		only := ""
		if r.URL.Query().Get("only") == "fresh" {
			only = " AND f.id IN (SELECT id FROM (" + checkFresh + ") a)"
		}
		err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
			out, err = db.List(r.Context(), tx, "SELECT f.id,f.note,f.url,p.url AS page,p.title,p.links_in FROM seo_check_finds f LEFT JOIN seo_check_pages p ON p.id=f.page_id WHERE f.check_id=$1 AND f.kind=$2"+only+" ORDER BY p.links_in DESC NULLS LAST,p.url,f.id LIMIT 300", atoi(r.PathValue("id")), r.URL.Query().Get("kind"))
			return
		})
		return M{"rows": out}, err
	})
	h("GET /api/site-check/{id}/pages", blogSee, func(r *http.Request, id *Ident) (any, error) {
		out, q, n := M{}, r.URL.Query(), atoi(r.PathValue("id"))
		sort := first(map[string]string{"problems": "problems DESC,url", "slow": "ms DESC", "words": "words", "links": "links_in", "url": "url"}[q.Get("sort")], "problems DESC,url")
		return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
			var total int64
			if err = tx.QueryRow(r.Context(), "SELECT count(*) FROM seo_check_pages WHERE check_id=$1 AND (lower(url) LIKE $2 OR lower(title) LIKE $2)", n, likeOf(q.Get("q"))).Scan(&total); err != nil {
				return
			}
			out["total"] = total
			out["rows"], err = db.List(r.Context(), tx, "SELECT id,url,code,ms,size,title,about,h1,words,deep,links_in,links_out,in_map,found,moved_to,problems,(SELECT array_agg(DISTINCT kind) FROM seo_check_finds f WHERE f.page_id=p.id) AS kinds FROM seo_check_pages p WHERE check_id=$1 AND (lower(url) LIKE $2 OR lower(title) LIKE $2) ORDER BY "+sort+" LIMIT 50 OFFSET "+itoa((max(qInt(r, "page", 1, 1000), 1)-1)*50), n, likeOf(q.Get("q")))
			return
		})
	})
	h("POST /api/site-check", blogEdit, func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			URL string `json:"url"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		ctx := r.Context()
		at, err := seoStart(strings.TrimSpace(in.URL))
		if err != nil {
			return nil, err
		}
		k, err := s.seoSetupOf(ctx, id.Company)
		if err != nil {
			return nil, err
		}
		if !s.limits.ok("sitecheck:"+itoa(id.Company), 12, time.Hour) {
			return nil, conflict("Enough checks for this hour.")
		}
		var n int64
		if err = s.tenant(r, id, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "UPDATE seo_setup SET site_url=$2 WHERE company_id=$1 AND site_url=''", id.Company, at); err != nil {
				return err
			}
			err := tx.QueryRow(ctx, "INSERT INTO seo_checks(company_id,url,most,user_id) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING RETURNING id", id.Company, at, k.Most, id.User).Scan(&n)
			if db.NotFound(err) {
				return conflict("A check is running already.")
			}
			return err
		}); err != nil {
			return nil, err
		}
		s.audit(r, id, "started", "seo_checks", n, M{"name": at})
		s.changed("seo", id.Company)
		wake(s.checkWake)
		return M{"id": n}, nil
	})
	h("POST /api/site-check/{id}/stop", blogEdit, func(r *http.Request, id *Ident) (any, error) {
		return M{"ok": true}, s.tenant(r, id, func(tx pgx.Tx) error {
			t, err := tx.Exec(r.Context(), "UPDATE seo_checks SET state='stopped',done_at=now() WHERE id=$1 AND state IN ('waiting','working')", atoi(r.PathValue("id")))
			if err == nil && t.RowsAffected() == 0 {
				return conflict("The check is over.")
			}
			return err
		})
	})
}

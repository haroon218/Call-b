// Package article reads, cleans and shows the text of a blog article. What somebody pastes from Word, Google Docs or another
// website becomes a small set of plain elements; everything else, scripts first of all, is left out.
package article

import (
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Parts are the things in a text that are filled in when somebody reads it.
var Parts = map[string][]string{
	"form": {"id", "title", "button"}, "button": {"text", "url"}, "products": {"ids"}, "video": {"url", "title"}, "event": {"id"}, "contents": {},
}

var (
	rename  = map[string]string{"b": "strong", "i": "em", "strike": "s", "del": "s", "ins": "u", "h1": "h2", "h5": "h4", "h6": "h4", "dl": "ul", "dt": "li", "dd": "li"}
	blocks  = words("p h2 h3 h4 ul ol blockquote figure table pre hr details aside div")
	inline  = words("strong em u s a code sub sup mark br img cite")
	inner   = words("li thead tbody tfoot tr th td figcaption summary")
	gone    = words("script style head title meta link object embed form input button select textarea svg math noscript template canvas audio dialog base frame frameset applet map")
	unwrap  = words("html body span font center section article main header footer nav small big label picture time abbr address div o:p")
	safeURL = regexp.MustCompile(`(?i)^(https?://[^\s<>"]+|mailto:[^\s<>"]+|tel:[+0-9() -]+|/[^\s<>"]*|#[^\s<>"]*)$`)
	picture = regexp.MustCompile(`(?i)^(https?://[^\s<>"]+|/m/[A-Za-z0-9_./-]+)$`)
	bold    = regexp.MustCompile(`font-weight:\s*(bold|[6-9]00)`)
	slanted = regexp.MustCompile(`font-style:\s*italic`)
	Video   = regexp.MustCompile(`(?i)^https?://(?:www\.|m\.)?(?:youtube\.com/(?:watch\?(?:[^#\s]*&)?v=|embed/|shorts/)|youtube-nocookie\.com/embed/|youtu\.be/|(?:player\.)?vimeo\.com/(?:video/)?)([A-Za-z0-9_-]{5,20})`)
)

func words(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

func attr(n *html.Node, k string) string {
	for _, a := range n.Attr {
		if a.Key == k {
			return a.Val
		}
	}
	return ""
}

func el(tag string, attrs ...string) *html.Node {
	n := &html.Node{Type: html.ElementNode, Data: tag, DataAtom: atom.Lookup([]byte(tag))}
	for i := 0; i+1 < len(attrs); i += 2 {
		if attrs[i+1] != "" {
			n.Attr = append(n.Attr, html.Attribute{Key: attrs[i], Val: attrs[i+1]})
		}
	}
	return n
}

func parse(in string) *html.Node {
	top := el("body")
	l, err := html.ParseFragment(strings.NewReader(in), &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body})
	if err != nil {
		return top
	}
	for _, n := range l {
		top.AppendChild(n)
	}
	return top
}

func inside(n *html.Node) string {
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		html.Render(&b, c)
	}
	return b.String()
}

// Clean gives the text as it is saved. Clean(Clean(x)) is the same as Clean(x).
func Clean(in string) string {
	from, to := parse(in), el("body")
	kids(from, to, 0, false)
	lay(to)
	return strings.TrimSpace(inside(to))
}

func number(v string, most int) string {
	n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(v), "px"))
	if err != nil || n < 1 || n > most {
		return ""
	}
	return strconv.Itoa(n)
}

func kids(from, to *html.Node, deep int, pre bool) {
	if deep > 60 {
		return
	}
	var list *html.Node // a list that Word wrote as paragraphs
	for c := from.FirstChild; c != nil; c = c.NextSibling {
		if style := attr(c, "style"); c.Type == html.ElementNode && c.Data == "p" && strings.Contains(style, "mso-list") {
			mark := ""
			for x := range c.Descendants() {
				if strings.Contains(strings.ReplaceAll(attr(x, "style"), " ", ""), "mso-list:Ignore") {
					mark = strings.TrimSpace(plain(x))
				}
			}
			tag := "ul"
			if mark != "" && (mark[0] >= '0' && mark[0] <= '9') {
				tag = "ol"
			}
			if list == nil || list.Data != tag {
				list = el(tag)
				to.AppendChild(list)
			}
			li := el("li")
			kids(c, li, deep+1, false)
			list.AppendChild(li)
			continue
		}
		if c.Type != html.TextNode || strings.TrimSpace(c.Data) != "" {
			list = nil
		}
		node(c, to, deep, pre)
	}
}

func node(c, to *html.Node, deep int, pre bool) {
	if c.Type == html.TextNode {
		t := c.Data
		if !pre {
			t = strings.Map(func(r rune) rune {
				switch r {
				case '\n', '\r', '\t', '\u00a0':
					return ' '
				case '\u200b', '\ufeff', '\u00ad':
					return -1
				}
				return r
			}, t)
			if last := to.LastChild; last != nil && last.Type == html.TextNode {
				t = last.Data + t
				to.RemoveChild(last)
			}
			for strings.Contains(t, "  ") {
				t = strings.ReplaceAll(t, "  ", " ")
			}
		}
		if t != "" {
			to.AppendChild(&html.Node{Type: html.TextNode, Data: t})
		}
		return
	}
	if c.Type != html.ElementNode {
		return
	}
	tag, style := strings.ToLower(c.Data), attr(c, "style")
	if strings.Contains(strings.ReplaceAll(style, " ", ""), "mso-list:Ignore") || gone[tag] {
		return
	}
	if k := attr(c, "data-part"); k != "" {
		if keep, ok := Parts[k]; ok {
			n := el("div", "data-part", k)
			for _, a := range keep {
				v := strings.TrimSpace(attr(c, "data-"+a))
				if a == "url" && v != "" && !safeURL.MatchString(v) {
					v = ""
				}
				if v != "" && len(v) <= 500 {
					n.Attr = append(n.Attr, html.Attribute{Key: "data-" + a, Val: v})
				}
			}
			to.AppendChild(n)
		}
		return
	}
	if tag == "iframe" || tag == "video" {
		if src := attr(c, "src"); Video.MatchString(src) || strings.HasPrefix(src, "//") && Video.MatchString("https:"+src) {
			if strings.HasPrefix(src, "//") {
				src = "https:" + src
			}
			to.AppendChild(el("div", "data-part", "video", "data-url", src, "data-title", attr(c, "title")))
		}
		return
	}
	if t := rename[tag]; t != "" && !(tag == "b" && strings.HasPrefix(attr(c, "id"), "docs-internal")) {
		tag = t
	} else if tag == "b" {
		tag = "span"
	}
	var n *html.Node
	switch {
	case tag == "a":
		href := strings.TrimSpace(attr(c, "href"))
		if !safeURL.MatchString(href) {
			kids(c, to, deep+1, pre)
			return
		}
		rel := []string{}
		for _, r := range strings.Fields(strings.ToLower(attr(c, "rel"))) {
			if r == "nofollow" || r == "sponsored" || r == "ugc" {
				rel = append(rel, r)
			}
		}
		n = el("a", "href", href, "title", attr(c, "title"), "rel", strings.Join(rel, " "))
	case tag == "img":
		src := first(attr(c, "src"), attr(c, "data-src"))
		if strings.HasPrefix(src, "//") {
			src = "https:" + src
		}
		if picture.MatchString(src) {
			n = el("img", "src", src)
			n.Attr = append(n.Attr, html.Attribute{Key: "alt", Val: strings.TrimSpace(attr(c, "alt"))})
			if w, h := number(attr(c, "width"), 10000), number(attr(c, "height"), 10000); w != "" && h != "" {
				n.Attr = append(n.Attr, html.Attribute{Key: "width", Val: w}, html.Attribute{Key: "height", Val: h})
			}
			to.AppendChild(n)
		}
		return
	case tag == "br" || tag == "hr":
		to.AppendChild(el(tag))
		return
	case tag == "th" || tag == "td":
		n = el(tag, "colspan", number(attr(c, "colspan"), 50), "rowspan", number(attr(c, "rowspan"), 200))
	case tag == "ol":
		n = el("ol", "start", number(attr(c, "start"), 10000))
	case unwrap[tag] || !blocks[tag] && !inline[tag] && !inner[tag]:
		if tag == "div" || tag == "section" || tag == "article" || tag == "address" { // a row of its own
			p := el("div")
			kids(c, p, deep+1, pre)
			if solid(p) {
				move(p, to)
			} else if p.FirstChild != nil {
				p.Data, p.DataAtom = "p", atom.P
				to.AppendChild(p)
			}
			return
		}
		at := to
		if bold.MatchString(style) && !under(to, "strong") && !heading(to) {
			n := el("strong")
			at.AppendChild(n)
			at = n
		}
		if slanted.MatchString(style) && !under(to, "em") {
			n := el("em")
			at.AppendChild(n)
			at = n
		}
		kids(c, at, deep+1, pre)
		return
	default:
		if (tag == "strong" || tag == "em") && under(to, tag) || tag == "strong" && heading(to) {
			kids(c, to, deep+1, pre)
			return
		}
		n = el(tag)
	}
	kids(c, n, deep+1, pre || tag == "pre")
	if n.FirstChild == nil && tag != "td" && tag != "th" {
		return
	}
	to.AppendChild(n)
}

func first(l ...string) string {
	for _, v := range l {
		if v != "" {
			return v
		}
	}
	return ""
}

func under(n *html.Node, tag string) bool {
	for ; n != nil; n = n.Parent {
		if n.Data == tag {
			return true
		}
	}
	return false
}

func heading(n *html.Node) bool { return under(n, "h2") || under(n, "h3") || under(n, "h4") }

func solid(n *html.Node) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && (blocks[c.Data] || inner[c.Data]) {
			return true
		}
	}
	return false
}

func move(from, to *html.Node) {
	for from.FirstChild != nil {
		c := from.FirstChild
		from.RemoveChild(c)
		to.AppendChild(c)
	}
}

// lay puts words that stand alone into paragraphs, gives pictures a line of their own and takes empty lines out.
func lay(top *html.Node) {
	var list []*html.Node
	for top.FirstChild != nil {
		c := top.FirstChild
		top.RemoveChild(c)
		list = append(list, c)
	}
	var p *html.Node
	put := func(n *html.Node) { p = nil; top.AppendChild(n) }
	for _, c := range list {
		switch {
		case c.Type == html.TextNode && strings.TrimSpace(c.Data) == "" && p == nil:
		case c.Data == "img" || c.Data == "a" && alone(c) != nil:
			f := el("figure")
			f.AppendChild(c)
			put(f)
		case c.Type == html.TextNode || inline[c.Data] && c.Data != "img":
			if p == nil {
				p = el("p")
				top.AppendChild(p)
			}
			p.AppendChild(c)
		case inner[c.Data]: // a piece of a list or table without the rest
			p = el("p")
			move(c, p)
			top.AppendChild(p)
			p = nil
		case c.Data == "p":
			split(c, put)
		default:
			put(c)
		}
	}
	for c := top.FirstChild; c != nil; {
		next := c.NextSibling
		if c.Data == "p" {
			trim(c)
			if c.FirstChild == nil {
				top.RemoveChild(c)
			}
		}
		c = next
	}
}

// split takes pictures and blocks out of a paragraph.
func split(p *html.Node, put func(*html.Node)) {
	var l []*html.Node
	for p.FirstChild != nil {
		c := p.FirstChild
		p.RemoveChild(c)
		l = append(l, c)
	}
	at := el("p")
	flush := func() {
		if at.FirstChild != nil {
			put(at)
		}
		at = el("p")
	}
	for _, c := range l {
		if c.Type == html.ElementNode && (c.Data == "img" || blocks[c.Data] || c.Data == "a" && alone(c) != nil) {
			flush()
			if !blocks[c.Data] {
				f := el("figure")
				f.AppendChild(c)
				c = f
			}
			put(c)
			continue
		}
		at.AppendChild(c)
	}
	flush()
}

// alone gives the picture of a link that has nothing else in it.
func alone(a *html.Node) *html.Node {
	if a.FirstChild != nil && a.FirstChild == a.LastChild && a.FirstChild.Data == "img" {
		return a.FirstChild
	}
	return nil
}

func trim(p *html.Node) {
	void := func(n *html.Node) bool {
		return n != nil && (n.Type == html.TextNode && strings.TrimSpace(n.Data) == "" || n.Data == "br")
	}
	for void(p.FirstChild) {
		p.RemoveChild(p.FirstChild)
	}
	for void(p.LastChild) {
		p.RemoveChild(p.LastChild)
	}
	if f := p.FirstChild; f != nil && f.Type == html.TextNode {
		f.Data = strings.TrimLeft(f.Data, " ")
	}
	if f := p.LastChild; f != nil && f.Type == html.TextNode {
		f.Data = strings.TrimRight(f.Data, " ")
	}
}

func plain(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		b.WriteString(plain(c))
		if c.Type == html.ElementNode && (blocks[c.Data] || inner[c.Data] || c.Data == "br") {
			b.WriteByte(' ')
		}
	}
	return b.String()
}

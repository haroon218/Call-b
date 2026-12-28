package article

import (
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/text/unicode/norm"
)

type Heading struct {
	Level int    `json:"level"`
	Text  string `json:"text"`
	ID    string `json:"id"`
	Words int    `json:"words"` // that stand below it, until the next one
}
type Image struct{ Src, Alt string }
type Link struct{ Href, Text string }
type Ask struct{ Q, A string }

// Facts is what there is to know about a text.
type Facts struct {
	Words    int
	Text     string
	Start    string // the first hundred words
	Headings []Heading
	Images   []Image
	Links    []Link
	Asks     []Ask // questions with answers that fold out
	Parts    map[string]int
	Long     int     // paragraphs of more than 120 words
	Sentence float64 // words in a sentence, on average
}

// Count counts words, also in scripts that do not use spaces.
func Count(s string) int {
	n := 0
	in := false
	for _, r := range s {
		switch {
		case unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Thai, unicode.Lao, unicode.Khmer):
			n++ // each sign counts as one
			in = false
		case unicode.IsLetter(r) || unicode.IsNumber(r):
			if !in {
				n++
			}
			in = true
		case r == '\'' || r == '’' || r == '-' || unicode.IsMark(r):
		default:
			in = false
		}
	}
	return n
}

func tidy(s string) string { return strings.Join(strings.Fields(s), " ") }

// Slug makes an address out of a title. Letters with marks lose them; other scripts give nothing.
func Slug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range norm.NFKD.String(strings.ToLower(strings.NewReplacer("ß", "ss", "æ", "ae", "ø", "o", "ł", "l", "ı", "i", "&", " and ", "'", "", "’", "").Replace(s))) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		case unicode.IsMark(r):
		default:
			dash = true
		}
	}
	v := b.String()
	if len(v) > 80 {
		v = v[:80]
		if i := strings.LastIndexByte(v, '-'); i > 30 {
			v = v[:i]
		}
	}
	return strings.Trim(v, "-")
}

func Read(in string) *Facts {
	f := &Facts{Parts: map[string]int{}}
	top := parse(in)
	f.Text = tidy(plain(top))
	f.Words = Count(f.Text)
	if w := strings.Fields(f.Text); len(w) > 100 {
		f.Start = strings.Join(w[:100], " ")
	} else {
		f.Start = f.Text
	}
	used := map[string]bool{}
	sentences, said := 0, 0
	for n := range top.Descendants() {
		if n.Type != html.ElementNode {
			continue
		}
		t := func() string { return tidy(plain(n)) }
		switch n.Data {
		case "h2", "h3", "h4":
			f.Headings = append(f.Headings, Heading{Level: int(n.Data[1] - '0'), Text: t(), ID: anchor(t(), used)})
		case "img":
			f.Images = append(f.Images, Image{attr(n, "src"), attr(n, "alt")})
		case "a":
			f.Links = append(f.Links, Link{attr(n, "href"), t()})
		case "p", "li":
			w := t()
			if c := Count(w); c > 120 && n.Data == "p" {
				f.Long++
			} else if c == 0 {
				continue
			}
			if n.Data == "p" {
				said += Count(w)
				sentences += max(1, ends(w))
			}
		case "details":
			q, a := "", el("div")
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Data == "summary" {
					q = tidy(plain(c))
				} else {
					a.AppendChild(copyOf(c))
				}
			}
			if w := tidy(plain(a)); q != "" && w != "" {
				f.Asks = append(f.Asks, Ask{q, w})
			}
		case "div":
			if k := attr(n, "data-part"); k != "" {
				f.Parts[k]++
				if k == "button" {
					f.Links = append(f.Links, Link{attr(n, "data-url"), attr(n, "data-text")})
				}
			}
		}
	}
	if sentences > 0 {
		f.Sentence = float64(said) / float64(sentences)
	}
	at := -1
	for c := top.FirstChild; c != nil; c = c.NextSibling {
		if len(c.Data) == 2 && c.Data[0] == 'h' && c.Data != "hr" {
			at++
		} else if at >= 0 && at < len(f.Headings) {
			f.Headings[at].Words += Count(plain(c))
		}
	}
	return f
}

func ends(s string) (n int) {
	r := []rune(s)
	for i, c := range r {
		if strings.ContainsRune(".!?؟۔。！？।", c) && (i == len(r)-1 || unicode.IsSpace(r[i+1]) || c > 0x2000) {
			n++
		}
	}
	if n == 0 && len(r) > 0 {
		n = 1
	}
	return
}

func copyOf(n *html.Node) *html.Node {
	c := &html.Node{Type: n.Type, Data: n.Data, DataAtom: n.DataAtom, Attr: n.Attr}
	for x := n.FirstChild; x != nil; x = x.NextSibling {
		c.AppendChild(copyOf(x))
	}
	return c
}

func anchor(t string, used map[string]bool) string {
	id := first(Slug(t), "part")
	for n, base := 2, id; used[id]; n++ {
		id = base + "-" + strconv.Itoa(n)
	}
	used[id] = true
	return id
}

// Show gives the text as readers see it. part gives the inside of what is filled in; own says whether a link stays on this blog.
func Show(in string, part func(kind string, get func(string) string, f *Facts) string, own func(string) bool) (string, *Facts) {
	f, top := Read(in), parse(in)
	used, pics := map[string]bool{}, 0
	var all []*html.Node
	for n := range top.Descendants() {
		all = append(all, n)
	}
	for _, n := range all {
		if n.Type != html.ElementNode {
			continue
		}
		switch n.Data {
		case "h2", "h3", "h4":
			n.Attr = []html.Attribute{{Key: "id", Val: anchor(tidy(plain(n)), used)}}
		case "img":
			if pics++; pics > 1 {
				n.Attr = append(n.Attr, html.Attribute{Key: "loading", Val: "lazy"})
			}
			n.Attr = append(n.Attr, html.Attribute{Key: "decoding", Val: "async"})
		case "a":
			if h := attr(n, "href"); strings.HasPrefix(h, "http") && !own(h) {
				rel := strings.TrimSpace(attr(n, "rel") + " noopener")
				l := []html.Attribute{}
				for _, a := range n.Attr {
					if a.Key != "rel" {
						l = append(l, a)
					}
				}
				n.Attr = append(l, html.Attribute{Key: "rel", Val: rel})
			}
		case "table":
			if n.Parent != nil {
				w := el("div", "class", "wide")
				n.Parent.InsertBefore(w, n)
				n.Parent.RemoveChild(n)
				w.AppendChild(n)
			}
		case "div":
			if k := attr(n, "data-part"); k != "" {
				was := el("div")
				was.Attr = n.Attr
				n.Attr, n.FirstChild, n.LastChild = nil, nil, nil
				n.Type, n.Data = html.RawNode, part(k, func(a string) string { return attr(was, "data-"+a) }, f)
			}
		}
	}
	return inside(top), f
}

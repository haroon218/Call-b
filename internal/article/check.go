package article

import (
	"fmt"
	"math"
	"strings"
	"unicode/utf8"
)

// Tip is one thing about an article that is fine or that could be better.
type Tip struct {
	Key   string `json:"key"`
	State string `json:"state"` // good, better, bad
	Text  string `json:"text"`
	Why   string `json:"why,omitempty"`
}

// Page is what the tips look at.
type Page struct {
	Title, Summary, SeoTitle, SeoAbout, Slug, Word string
	Picture, PictureAlt                            string
	Hidden, Author, Topic                          bool
	Same                                           string   // another article for the same search word
	Twice                                          string   // another article with the same description
	Broken                                         []string // links that lead nowhere
	Own                                            func(string) bool
	F                                              *Facts
}

// Has says whether every word of a search stands somewhere in a text.
func Has(text, search string) bool {
	t := whole(text)
	for _, w := range strings.Fields(whole(search)) {
		if !strings.Contains(t, " "+w) {
			return false
		}
	}
	return true
}

// has is Has for texts that may be empty. The words do not need to stand side by side: Google does not ask for that either.
func has(text, word string) bool { return text != "" && Has(text, word) }

// flat compares words without looking at signs, marks and capital letters.
func flat(s string) string {
	if v := Slug(s); v != "" && v != "-" {
		return " " + strings.ReplaceAll(v, "-", " ") + " "
	}
	return strings.ToLower(tidy(s))
}

// whole is flat without the limit of an address.
func whole(s string) string {
	var b strings.Builder
	b.WriteByte(' ')
	for _, w := range strings.Fields(s) {
		b.WriteString(strings.TrimSpace(flat(w)))
		b.WriteByte(' ')
	}
	return b.String()
}

func short(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:n])) + "…"
}

// Check gives the tips and a number from 0 to 100.
func Check(p *Page) ([]Tip, int) {
	l := []Tip{}
	points, all := 0.0, 0.0
	tip := func(weight float64, state, key, text, why string) {
		all += weight
		points += weight * map[string]float64{"good": 1, "better": 0.45}[state]
		l = append(l, Tip{key, state, text, why})
	}
	f, title, about := p.F, first(p.SeoTitle, p.Title), first(p.SeoAbout, p.Summary)
	if p.Hidden {
		tip(20, "bad", "hidden", "Search engines are told not to show this article.", "Switch this off under Found by search engines if people should find it.")
	}
	switch n := utf8.RuneCountInString(title); {
	case n == 0:
		tip(10, "bad", "title", "The article has no title.", "")
	case n < 20:
		tip(10, "better", "title", fmt.Sprintf("The title is short: %d letters.", n), "Say what people learn. There is room for about 60 letters.")
	case n > 65:
		tip(10, "better", "title", fmt.Sprintf("The title has %d letters. Google cuts off what does not fit, often after about 60.", n), "Put the important words first, or write a shorter title for search engines.")
	default:
		tip(10, "good", "title", "The title has a good length.", "")
	}
	switch n := utf8.RuneCountInString(about); {
	case n == 0:
		tip(9, "bad", "about", "There is no short description.", "Without one, Google takes any sentence from the text.")
	case n < 70:
		tip(9, "better", "about", fmt.Sprintf("The description is short: %d letters.", n), "Up to about 155 letters are shown. Say why this is worth reading.")
	case n > 165:
		tip(9, "better", "about", fmt.Sprintf("The description has %d letters. After about 155 it is cut off.", n), "")
	default:
		tip(9, "good", "about", "The description has a good length.", "")
	}
	if p.Twice != "" {
		tip(4, "better", "twice", "“"+p.Twice+"” has the same description.", "Each article needs its own.")
	}
	if w := strings.TrimSpace(p.Word); w == "" {
		tip(12, "bad", "word", "You did not say what people search for.", "Write the words that somebody would type to find this. Then we check whether the article is really about them.")
	} else {
		if has(title, w) {
			tip(7, "good", "word-title", "The search words are in the title.", "")
		} else {
			tip(7, "better", "word-title", "The search words are not in the title.", "People click on what they searched for.")
		}
		if has(about, w) {
			tip(3, "good", "word-about", "The search words are in the description.", "")
		} else {
			tip(3, "better", "word-about", "The search words are not in the description.", "Google shows them in bold there.")
		}
		text := whole(f.Text)
		if strings.Contains(whole(f.Start), whole(w)) {
			tip(4, "good", "word-start", "The article comes to the point at the start.", "")
		} else if f.Words > 0 {
			tip(4, "better", "word-start", "The search words are not in the first hundred words.", "Say early that people are in the right place.")
		}
		in := false
		for _, h := range f.Headings {
			in = in || has(h.Text, w)
		}
		if len(f.Headings) > 0 && !in {
			tip(2, "better", "word-heading", "No heading has the search words.", "One is enough.")
		}
		if n, size := strings.Count(text, whole(w)), max(1, len(strings.Fields(w))); f.Words > 80 && float64(n*size)/float64(f.Words) > 0.035 && n > 5 {
			tip(5, "bad", "word-often", fmt.Sprintf("The search words come up %d times. That reads like it was written for a machine.", n), "Google calls this keyword stuffing and ranks such pages lower.")
		}
		if v := Slug(w); v != "" && !strings.Contains("-"+p.Slug+"-", "-"+strings.SplitN(v, "-", 2)[0]+"-") {
			tip(2, "better", "word-address", "The address says nothing about the search words.", "")
		}
		if p.Same != "" {
			tip(5, "better", "same", "“"+p.Same+"” wants to be found for the same words.", "Two articles take readers from each other. Give each its own words, or make one good article of both.")
		}
	}
	switch {
	case f.Words == 0:
		tip(12, "bad", "words", "The article has no text yet.", "")
	case f.Words < 250:
		tip(12, "better", "words", fmt.Sprintf("The article has %d words.", f.Words), "Google has no fixed number. But check whether every question of a reader is answered.")
	default:
		tip(12, "good", "words", fmt.Sprintf("The article has %d words.", f.Words), "")
	}
	if f.Words > 350 {
		if n := len(f.Headings); n == 0 {
			tip(7, "bad", "headings", "There are no headings.", "Most people look over the headings first. They also become the table of contents.")
		} else {
			long := ""
			for _, h := range f.Headings {
				if h.Words > 400 {
					long = h.Text
				}
			}
			if long != "" {
				tip(7, "better", "headings", "The part “"+short(long, 60)+"” is long.", "Break it up with another heading.")
			} else {
				tip(7, "good", "headings", "Headings divide the text well.", "")
			}
		}
	}
	for i, h := range f.Headings {
		if was := map[bool]int{true: 1}[i == 0]; h.Level > max(was, func() int {
			if i > 0 {
				return f.Headings[i-1].Level
			}
			return 1
		}())+1 {
			tip(2, "better", "levels", "The heading “"+short(h.Text, 60)+"” skips a level.", "A small heading belongs below a bigger one.")
			break
		}
	}
	if f.Sentence > 24 {
		tip(4, "better", "sentences", fmt.Sprintf("The sentences are long: %d words on average.", int(math.Round(f.Sentence))), "Under 20 is easier to read, above all on a phone.")
	} else if f.Words > 100 {
		tip(4, "good", "sentences", "The sentences are easy to read.", "")
	}
	if f.Long > 0 {
		tip(3, "better", "paragraphs", fmt.Sprintf("%d %s longer than 120 words.", f.Long, map[bool]string{true: "paragraph is", false: "paragraphs are"}[f.Long == 1]), "Two or three sentences are enough for one paragraph.")
	}
	if p.Picture == "" {
		tip(6, "better", "picture", "There is no main picture.", "It is shown on the page of the blog and when somebody shares the article.")
	} else {
		tip(6, "good", "picture", "There is a main picture.", "")
	}
	dumb := 0
	for _, x := range f.Images {
		if x.Alt == "" {
			dumb++
		}
	}
	if p.Picture != "" && p.PictureAlt == "" {
		dumb++
	}
	if dumb > 0 {
		tip(5, "better", "alt", fmt.Sprintf("%d %s no words that say what it shows.", dumb, map[bool]string{true: "picture has", false: "pictures have"}[dumb == 1]), "People who do not see it have them read out, and Google uses them for the search for pictures.")
	} else if len(f.Images) > 0 || p.Picture != "" {
		tip(5, "good", "alt", "Every picture says what it shows.", "")
	}
	own, other, empty := 0, 0, 0
	for _, x := range f.Links {
		switch {
		case x.Href == "" || strings.HasPrefix(x.Href, "#"):
		case strings.HasPrefix(x.Href, "http") && !p.Own(x.Href):
			other++
		case !strings.HasPrefix(x.Href, "mailto:") && !strings.HasPrefix(x.Href, "tel:"):
			own++
		}
		if t := strings.ToLower(x.Text); t == "here" || t == "click here" || t == "this" || t == "link" || t == "read more" {
			empty++
		}
	}
	if own == 0 && f.Words > 100 {
		tip(6, "better", "links", "No link leads to another page of yours.", "Link to related articles, products or your contact page. Google finds pages through links.")
	} else if own > 0 {
		tip(6, "good", "links", fmt.Sprintf("%d %s to your own pages.", own, map[bool]string{true: "link leads", false: "links lead"}[own == 1]), "")
	}
	if empty > 0 {
		tip(2, "better", "link-words", "A link only says “here” or “read more”.", "Let the words of the link say where it leads.")
	}
	if n := len(p.Broken); n > 0 {
		tip(8, "bad", "broken", fmt.Sprintf("%d %s nowhere: %s", n, map[bool]string{true: "link leads", false: "links lead"}[n == 1], short(strings.Join(p.Broken, ", "), 200)), "")
	}
	if !p.Author {
		tip(3, "better", "author", "Nobody is named as the author.", "Readers and Google want to know who says this and why they know it.")
	}
	if !p.Topic {
		tip(2, "better", "topic", "The article has no topic.", "Topics keep related articles together.")
	}
	order := map[string]int{"bad": 0, "better": 1, "good": 2}
	sorted := []Tip{}
	for n := range 3 {
		for _, t := range l {
			if order[t.State] == n {
				sorted = append(sorted, t)
			}
		}
	}
	return sorted, int(math.Round(100 * points / all))
}

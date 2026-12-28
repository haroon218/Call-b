package article

import (
	"strings"
	"testing"
)

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"hello":                      "<p>hello</p>",
		"<p>a</p><script>x</script>": "<p>a</p>",
		`<p onclick="x()" style="color:red" class=y>a <b>b</b></p>`:       "<p>a <strong>b</strong></p>",
		`<a href="javascript:alert(1)">x</a>`:                             "<p>x</p>",
		`<a href=" JaVaScript:alert(1)">x</a>`:                            "<p>x</p>",
		`<a href="https://a.example/x" onmouseover=1 target=_blank>x</a>`: `<p><a href="https://a.example/x">x</a></p>`,
		`<p>a<img src="https://a.example/x.png" onerror="alert(1)">b</p>`: `<p>a</p><figure><img src="https://a.example/x.png" alt=""/></figure><p>b</p>`,
		`<img src="data:image/png;base64,AAAA">`:                          "",
		`<div>one</div><div>two</div>`:                                    "<p>one</p><p>two</p>",
		`<div><div><p>deep</p></div></div>`:                               "<p>deep</p>",
		`<h1>T</h1><h5>U</h5>`:                                            "<h2>T</h2><h4>U</h4>",
		`<p> </p><p><br></p><p>&nbsp;</p><p>x</p>`:                        "<p>x</p>",
		`<b style="font-weight:normal" id="docs-internal-guid-1"><p><span style="font-weight:700">B</span> n</p></b>`:   "<p><strong>B</strong> n</p>",
		`<iframe src="https://www.youtube.com/embed/dQw4w9WgXcQ"></iframe><iframe src="https://evil.example"></iframe>`: `<div data-part="video" data-url="https://www.youtube.com/embed/dQw4w9WgXcQ"></div>`,
		`<div data-part="form" data-id="7" data-evil="1" onclick="x"><b>label</b></div>`:                                `<div data-part="form" data-id="7"></div>`,
		`<div data-part="script" data-id="7">x</div>`:                                                                   "",
		`<div data-part="button" data-text="Go" data-url="javascript:x"></div>`:                                         `<div data-part="button" data-text="Go"></div>`,
		`<p class="MsoListParagraph" style="text-indent:-18pt;mso-list:l0 level1 lfo1"><span style="mso-list:Ignore">·<span>&nbsp; </span></span>One</p><p class="MsoListParagraph" style="mso-list:l0 level1 lfo1"><span style="mso-list:Ignore">·</span>Two</p>`: "<ul><li>One</li><li>Two</li></ul>",
		`<svg><a xlink:href="javascript:x">y</a></svg><math><mi>z</mi></math>`: "",
		`<table><tr><td colspan="2" style="x">a</td></tr></table>`:             `<table><tbody><tr><td colspan="2">a</td></tr></tbody></table>`,
		`<details open><summary>Q?</summary><p>A</p></details>`:                "<details><summary>Q?</summary><p>A</p></details>",
		`<a href="https://a.example"><img src="/m/abc.png"></a>`:               `<figure><a href="https://a.example"><img src="/m/abc.png" alt=""/></a></figure>`,
		"<p>a\n   b</p>": "<p>a b</p>",
	} {
		got := Clean(in)
		if got != want {
			t.Errorf("%s\n got %s\nwant %s", in, got, want)
		}
		if again := Clean(got); again != got {
			t.Errorf("not stable: %s\n then %s", got, again)
		}
	}
	if got := Clean(strings.Repeat("<blockquote>", 5000) + "x"); strings.Contains(got, "script") || len(got) > 5000 {
		t.Error("deep text", len(got))
	}
}

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{"How to light a room": "how-to-light-a-room", "Größe & Maß": "grosse-and-mass", "L'été à Paris!": "lete-a-paris", "اردو": "", "  --x--  ": "x"} {
		if got := Slug(in); got != want {
			t.Errorf("%q: %q, not %q", in, got, want)
		}
	}
	if n := len(Slug(strings.Repeat("word ", 60))); n > 80 {
		t.Error(n)
	}
}

func TestReadAndShow(t *testing.T) {
	in := Clean(`<p>Light makes a room. It really does.</p><h2>Three lamps</h2><p>One two three four.</p><h2>Three lamps</h2><p><a href="https://other.example/x" rel="nofollow">There</a> and <a href="/blog/y">here</a></p><details><summary>How many?</summary><p>Three.</p></details><div data-part="form" data-id="3"></div><img src="/m/a"><img src="/m/b" alt="B">`)
	f := Read(in)
	if len(f.Headings) != 2 || f.Headings[0].ID != "three-lamps" || f.Headings[1].ID != "three-lamps-2" || f.Headings[0].Words != 4 {
		t.Error(f.Headings)
	}
	if len(f.Asks) != 1 || f.Asks[0].A != "Three." || f.Parts["form"] != 1 || len(f.Images) != 2 || len(f.Links) != 2 {
		t.Errorf("%+v", f)
	}
	out, _ := Show(in, func(k string, get func(string) string, f *Facts) string { return "[" + k + get("id") + "]" }, func(u string) bool { return false })
	for _, w := range []string{`<h2 id="three-lamps-2">`, `rel="nofollow noopener"`, "[form3]", `<img src="/m/b" alt="B" loading="lazy" decoding="async"/>`} {
		if !strings.Contains(out, w) {
			t.Errorf("%s is missing in %s", w, out)
		}
	}
	if Count("Don't stop – it's well-known, 24 times") != 6 || Count("یہ ایک سادہ جملہ ہے") != 5 {
		t.Error("words", Count("Don't stop – it's well-known, 24 times"), Count("یہ ایک سادہ جملہ ہے"))
	}
}

func TestCheck(t *testing.T) {
	own := func(string) bool { return true }
	body := "<p>A reading lamp needs a warm light. " + strings.Repeat("It stands next to the chair and is easy to reach. ", 60) + "</p><h2>Choose a reading lamp</h2><p>Look at the <a href=\"/blog/shades\">shades</a> first.</p>"
	tips, n := Check(&Page{Title: "How to choose a reading lamp", Summary: "Warm light, the right height and a shade that does not blind you: how to find a reading lamp that you will use every evening.", Slug: "choose-a-reading-lamp", Word: "reading lamp", Picture: "/m/x", PictureAlt: "A lamp", Author: true, Topic: true, Own: own, F: Read(body)})
	if n < 90 {
		t.Error(n, tips)
	}
	_, low := Check(&Page{Title: "Lamps", Own: own, F: Read("")})
	if low > 30 {
		t.Error("an empty article gets", low)
	}
	tips, _ = Check(&Page{Title: "Lamp", Word: "lamp", Own: own, F: Read("<p>" + strings.Repeat("Buy a lamp now lamp. ", 40) + "</p>")})
	if tips[0].State != "bad" {
		t.Error(tips)
	}
	found := false
	for _, x := range tips {
		found = found || x.Key == "word-often"
	}
	if !found {
		t.Error("too many words are not seen")
	}
}

package papers

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"

	"github.com/go-pdf/fpdf"
)

func init() {
	Plain, _ = os.ReadFile("../api/fonts/DejaVuSans.ttf")
	Bold, _ = os.ReadFile("../api/fonts/DejaVuSans-Bold.ttf")
}

func pic() []byte {
	m := image.NewNRGBA(image.Rect(0, 0, 300, 90))
	for x := range 300 {
		for y := range 8 {
			m.Set(x, 80-x/4+y, color.NRGBA{20, 40, 160, 255})
		}
	}
	var b bytes.Buffer
	png.Encode(&b, m)
	return b.Bytes()
}

// keep writes a file for the eye when PAPERS is set to a folder.
func keep(name string, b []byte) {
	if d := os.Getenv("PAPERS"); d != "" {
		os.WriteFile(d+"/"+name+".pdf", b, 0o600)
	}
}

func TestWrite(t *testing.T) {
	who := func(s string) int { return map[string]int{"Customer": 1, "Us": 2}[s] }
	body := "# Service agreement\n\nBetween **Northwind** and Omar.\n\n## 1. What we do\nWe clean.\n- one\n- two with **bold** words that go on and on and on and on and on until they need a second line of their own\n1. first\n2.1 second\n\n| Item | Price |\n|---|---|\n| Lamp | 20 |\n\n---\n" +
		strings.Repeat("A long line of text that fills the page with words. ", 70) + "\n[[text: Customer | Passport number]] [[date: Customer]]\n[[tick: Customer | I have read the rules?]]\n[[choice: Customer | Paid by | Card / Cash]]\n[[signature: Customer]] [[signature: Us]]\n====\nLast"
	b, m, n, err := Write(Head{Name: "Northwind", Line: "Lahore", Foot: "Northwind", Title: "x", Words: map[string]string{"sign": "Signature", "date": "Date"}}, body, who)
	if err != nil || n != 3 || len(m) != 6 {
		t.Fatal(err, n, len(m))
	}
	if m[0].Label != "Passport number" || m[1].Label != "Date, Customer" || m[2].Need || !m[0].Need || len(m[3].Options) != 2 || m[5].Who != 2 || m[5].X <= m[4].X || m[5].Y != m[4].Y || m[4].Page != 2 {
		t.Fatalf("%+v", m)
	}
	s := pic()
	proof, err := Proof{Title: "Signed", About: "All did.", Facts: [][2]string{{"Number", "1"}}, People: []Entry{{"Omar", s, [][2]string{{"Email", "o@x.test"}, {"Signed", "today"}}}, {"Sana", nil, [][2]string{{"Email", "s@x.test"}}}}, LogTitle: "What happened", Log: [][2]string{{"10:00", "Sent"}}, Color: [3]int{29, 78, 216}}.PDF()
	if err != nil {
		t.Fatal(err)
	}
	out, err := Stamp(b, m, map[string]Answer{m[0].ID: {Text: "AB 123"}, m[1].ID: {Text: "3 May 2026"}, m[2].ID: {Text: "yes"}, m[3].ID: {Text: "Card"}, m[4].ID: {Pic: s}, m[5].ID: {Pic: s}}, "Document 1", proof)
	if err != nil {
		t.Fatal(err)
	}
	keep("write", out)
	if _, l, err := Clean(out); err != nil || len(l) != 4 {
		t.Fatal(err, len(l))
	}
}

func TestPagesOfAllSizes(t *testing.T) {
	p := fpdf.New("P", "pt", "A4", "")
	for i, s := range [][2]float64{{595, 842}, {842, 595}, {300, 200}, {595, 842}} {
		p.AddPageFormat("P", fpdf.SizeType{Wd: s[0], Ht: s[1]})
		p.SetFont("Helvetica", "", 14)
		p.Rect(s[0]*.5, s[1]*.5, s[0]*.3, s[1]*.1, "D")
		p.Text(20, 30, string(rune('A'+i)))
	}
	var b bytes.Buffer
	p.Output(&b)
	c, l, err := Clean(b.Bytes())
	if err != nil || len(l) != 4 {
		t.Fatal(err, l)
	}
	if l[1].W != 842 || l[2].W != 300 || l[3].W != 595 {
		t.Fatal(l)
	}
	m, a := []Mark{}, map[string]Answer{}
	for i := range 4 {
		id := string(rune('a' + i))
		m = append(m, Mark{ID: id, Page: i + 1, X: .5, Y: .5, W: .3, H: .1, Kind: "text"})
		a[id] = Answer{Text: "a text that is too long for one line in here"}
	}
	out, err := Stamp(c, m, a, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	keep("sizes", out)
}

func TestBadFiles(t *testing.T) {
	for _, b := range [][]byte{nil, []byte("%PDF-1.4 nothing"), []byte("hello"), bytes.Repeat([]byte{0}, 5000)} {
		if _, _, err := Clean(b); !errors.Is(err, ErrBroken) {
			t.Error(err)
		}
	}
	p := fpdf.New("P", "pt", "A4", "")
	p.SetProtection(0, "a", "b")
	p.AddPage()
	var b bytes.Buffer
	p.Output(&b)
	if _, _, err := Clean(b.Bytes()); !errors.Is(err, ErrLocked) {
		t.Error(err)
	}
	if Fits("محمد") || !Fits("Zoë Müller") || Fits("李") {
		t.Error("letters")
	}
}

// A page can be turned or cut in the file. A place stays where people saw it.
func TestSharedPages(t *testing.T) {
	b, err := os.ReadFile("testdata/shared.pdf")
	if err != nil {
		t.Fatal(err)
	}
	c, l, err := Clean(b)
	if err != nil || len(l) != 4 {
		t.Fatal(err, l)
	}
	out, err := Stamp(c, []Mark{{ID: "a", Page: 2, X: .5, Y: .8, W: .3, H: .05, Kind: "text"}, {ID: "b", Page: 4, X: .1, Y: .8, W: .3, H: .05, Kind: "text"}}, map[string]Answer{"a": {Text: "only on page two"}, "b": {Text: "only on page four"}}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	keep("shared-out", out)
}

func TestTurnedPages(t *testing.T) {
	b, err := os.ReadFile("testdata/turned.pdf")
	if err != nil {
		t.Fatal(err)
	}
	c, l, err := Clean(b)
	if err != nil || len(l) != 6 {
		t.Fatal(err, l)
	}
	if l[0].W < l[0].H || l[1].W > l[1].H || l[2].W < l[2].H || l[3].W != 400 || l[3].H != 600 || l[4].W != 600 || l[5].H != 600 {
		t.Fatal(l)
	}
	m, a := []Mark{}, map[string]Answer{}
	for i := range 6 {
		id := string(rune('a' + i))
		m = append(m, Mark{ID: id, Page: i + 1, X: .1, Y: .1, W: .3, H: .1, Kind: "sign"})
		a[id] = Answer{Pic: pic()}
	}
	out, err := Stamp(c, m, a, "Document 7", nil)
	if err != nil {
		t.Fatal(err)
	}
	keep("turned-out", out)
}

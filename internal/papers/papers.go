// Package papers makes and marks PDF files: a written text becomes pages with places to sign, answers are put into those places,
// and a last page says who did what and when.
package papers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode"

	"github.com/go-pdf/fpdf"
	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

func init() { model.ConfigPath = "disable" } // nothing is written into the home folder

// Fonts are set once by the server.
var Plain, Bold []byte

const (
	MostPages = 200
	MostMarks = 300
)

// Mark is a place where somebody signs or writes. All measures are parts of the page, from its top left corner as people see it.
type Mark struct {
	ID      string   `json:"id"`
	Page    int      `json:"page"`
	X       float64  `json:"x"`
	Y       float64  `json:"y"`
	W       float64  `json:"w"`
	H       float64  `json:"h"`
	Kind    string   `json:"kind"`
	Who     int      `json:"who"`
	Label   string   `json:"label,omitempty"`
	Need    bool     `json:"need,omitempty"`
	Options []string `json:"options,omitempty"`
}

var Kinds = []string{"sign", "initials", "date", "name", "text", "check", "choice"}

// Size is a page as people see it, in points.
type Size struct{ W, H float64 }

func conf() *model.Configuration {
	c := model.NewDefaultConfiguration()
	c.ValidationMode = model.ValidationRelaxed
	return c
}

var (
	ErrLocked = errors.New("the file is protected with a password")
	ErrBroken = errors.New("the file cannot be read")
	ErrLong   = errors.New("the file has too many pages")
)

func open(b []byte) (c *model.Context, err error) {
	defer func() {
		if recover() != nil { // a broken file must not stop the server
			c, err = nil, ErrBroken
		}
	}()
	if c, err = api.ReadValidateAndOptimize(context.Background(), bytes.NewReader(b), conf(), nil); err != nil {
		if bytes.Contains(b, []byte("/Encrypt")) {
			return nil, ErrLocked
		}
		return nil, fmt.Errorf("%w: %v", ErrBroken, err)
	}
	if c.Encrypt != nil {
		return nil, ErrLocked
	}
	return c, nil
}

type page struct {
	Size
	turn int
	box  *types.Rectangle
}

func pages(c *model.Context) (l []page, err error) {
	for n := 1; n <= c.PageCount; n++ {
		d, _, a, err := c.PageDict(context.Background(), n, false)
		if err != nil || d == nil {
			return nil, ErrBroken
		}
		r := a.CropBox
		if r == nil {
			r = a.MediaBox
		}
		if r == nil || r.Width() < 10 || r.Height() < 10 {
			return nil, ErrBroken
		}
		p := page{Size{r.Width(), r.Height()}, ((a.Rotate % 360) + 360) % 360, r}
		if p.turn%180 != 0 {
			p.W, p.H = p.H, p.W
		}
		l = append(l, p)
	}
	return l, nil
}

// Clean checks a file from outside, takes out what would run by itself, and says how its pages look.
func Clean(b []byte) (out []byte, sizes []Size, err error) {
	c, err := open(b)
	if err != nil {
		return nil, nil, err
	}
	if c.PageCount > MostPages {
		return nil, nil, ErrLong
	}
	l, err := pages(c)
	if err != nil {
		return nil, nil, err
	}
	for _, p := range l {
		sizes = append(sizes, p.Size)
	}
	if root, e := c.Catalog(); e == nil {
		delete(root, "OpenAction")
		delete(root, "AA")
		if names, e := c.DereferenceDict(root["Names"]); e == nil && names != nil {
			delete(names, "JavaScript")
		}
	}
	var w bytes.Buffer
	if err = api.WriteContext(context.Background(), c, &w); err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrBroken, err)
	}
	return w.Bytes(), sizes, nil
}

func Hash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// Fits says whether our letters can write a text. What they cannot, comes as a picture.
func Fits(t string) bool {
	return !strings.ContainsFunc(t, func(c rune) bool { return c >= 0x590 && c < 0x1E00 || c >= 0x2E80 })
}

// Answer is what somebody put into a place. A signature has a picture, and so does a text that our letters cannot write.
type Answer struct {
	Text string `json:"text"`
	Pic  []byte `json:"pic,omitempty"`
}

func newPDF(unit string) *fpdf.Fpdf {
	p := fpdf.NewCustom(&fpdf.InitType{UnitStr: unit, SizeStr: "A4"})
	p.AddUTF8FontFromBytes("d", "", Plain)
	p.AddUTF8FontFromBytes("d", "B", Bold)
	p.SetMargins(0, 0, 0)
	p.SetAutoPageBreak(false, 0)
	return p
}

// Stamp writes the answers into the file, a small line on every page if there is one, and puts more pages behind it.
func Stamp(b []byte, marks []Mark, answers map[string]Answer, line string, more []byte) (out []byte, err error) {
	defer func() {
		if x := recover(); x != nil {
			out, err = nil, fmt.Errorf("stamp: %v", x)
		}
	}()
	c, err := open(b)
	if err != nil {
		return nil, err
	}
	l, err := pages(c)
	if err != nil {
		return nil, err
	}
	p := newPDF("pt")
	// Each page of the layer looks like the page as people see it, so a place is where they saw it. The library turns the layer with the page.
	any := map[int]bool{}
	for n, g := range l {
		p.AddPageFormat("P", fpdf.SizeType{Wd: g.W, Ht: g.H})
		if g.W > g.H { // the library turns wide pages by itself
			p.SetPageBoxRec("trim", fpdf.PageBox{SizeType: fpdf.SizeType{Wd: g.W, Ht: g.H}})
		}
		if line != "" {
			any[n+1] = true
			p.SetFont("d", "", 6.5)
			p.SetTextColor(102, 113, 138)
			p.Text(18, g.H-10, line)
		}
		for i, m := range marks {
			if a, ok := answers[m.ID]; ok && m.Page == n+1 {
				any[n+1] = true
				put(p, m, a, m.X*g.W, m.Y*g.H, m.W*g.W, m.H*g.H, "m"+strconv.Itoa(i))
			}
		}
	}
	var over bytes.Buffer
	if err = p.Output(&over); err != nil {
		return nil, err
	}
	stamps := map[int]*model.Watermark{}
	for n := range l {
		if !any[n+1] {
			continue
		}
		w, err := api.PDFWatermarkForReadSeeker(context.Background(), bytes.NewReader(over.Bytes()), n+1, "scale:1 abs, pos:c, off:0 0, rot:0", true, false, types.POINTS)
		if err != nil {
			return nil, err
		}
		stamps[n+1] = w
	}
	if len(stamps) > 0 {
		var w bytes.Buffer
		if err = api.AddWatermarksMap(context.Background(), bytes.NewReader(b), &w, stamps, conf()); err != nil {
			return nil, err
		}
		b = w.Bytes()
	}
	if more != nil {
		var w bytes.Buffer
		if err = api.MergeRaw(context.Background(), []io.ReadSeeker{bytes.NewReader(b), bytes.NewReader(more)}, &w, false, conf()); err != nil {
			return nil, err
		}
		b = w.Bytes()
	}
	return b, nil
}

func put(p *fpdf.Fpdf, m Mark, a Answer, x, y, w, h float64, name string) {
	p.SetTextColor(15, 23, 42)
	p.SetDrawColor(15, 23, 42)
	if m.Kind == "check" {
		if a.Text != "" {
			s := math.Min(w, h) * .62
			cx, cy := x+w/2, y+h/2
			p.SetLineWidth(math.Max(1, s/8))
			p.SetLineCapStyle("round")
			p.Line(cx-s*.42, cy+s*.02, cx-s*.1, cy+s*.36)
			p.Line(cx-s*.1, cy+s*.36, cx+s*.46, cy-s*.36)
		}
		return
	}
	if a.Pic != nil {
		i := p.RegisterImageOptionsReader(name, fpdf.ImageOptions{ImageType: "PNG"}, bytes.NewReader(a.Pic))
		if p.Err() { // a picture that cannot be read must not stop the file; the text stands in for it
			p.ClearError()
		} else if i != nil && i.Height() > 0 {
			iw, ih := i.Width(), i.Height()
			k := math.Min(w/iw, h/ih)
			iw, ih = iw*k, ih*k
			px := x
			if m.Kind == "sign" || m.Kind == "initials" {
				px = x + math.Min(4, (w-iw)/2)
			}
			p.ImageOptions(name, px, y+(h-ih), iw, ih, false, fpdf.ImageOptions{ImageType: "PNG"}, 0, "")
			return
		}
	}
	if a.Text == "" {
		return
	}
	// The text is as large as the place allows, on several lines if the place is high.
	size := math.Min(11, h*.72)
	lines := []string{a.Text}
	for ; size > 4; size -= .5 {
		p.SetFont("d", "", size)
		lines = p.SplitText(a.Text, w-2)
		if float64(len(lines))*size*1.25 <= h+1 && widest(p, lines) <= w {
			break
		}
	}
	for n, t := range lines {
		p.Text(x+1, y+h-size*.3-float64(len(lines)-1-n)*size*1.25, t)
	}
}

func widest(p *fpdf.Fpdf, l []string) (w float64) {
	for _, t := range l {
		w = math.Max(w, p.GetStringWidth(t))
	}
	return
}

// Head is the top of a written document.
type Head struct {
	Name  string // of the company
	Logo  []byte
	Type  string // PNG or JPG
	Line  string // under the name
	Color [3]int
	Foot  string
	Title string
	Words map[string]string // the kinds of places in the language of the document
}

// Write makes the pages of a written text. The text has simple marks: # and ## for headings, - and 1. for lists, **bold**, --- for a line,
// | a | b | for a table, ==== for a new page, and [[kind: person | label | a / b]] for places, up to three in one row.
func Write(h Head, body string, who func(string) int) (b []byte, marks []Mark, n int, err error) {
	defer func() {
		if x := recover(); x != nil {
			b, err = nil, fmt.Errorf("write: %v", x)
		}
	}()
	const left, right, low = 22.0, 22.0, 24.0
	p := newPDF("mm")
	p.SetMargins(left, 20, right)
	p.SetAutoPageBreak(true, low)
	p.SetTitle(h.Title, true)
	pw, ph := p.GetPageSize()
	wide := pw - left - right
	p.SetFooterFunc(func() {
		p.SetY(-15)
		p.SetFont("d", "", 7.5)
		p.SetTextColor(102, 113, 138)
		p.CellFormat(wide-20, 5, h.Foot, "", 0, "L", false, 0, "")
		p.CellFormat(20, 5, strconv.Itoa(p.PageNo()), "", 0, "R", false, 0, "")
	})
	p.AddPage()
	top := 18.0
	drawn := false
	if len(h.Logo) > 0 {
		i := p.RegisterImageOptionsReader("logo", fpdf.ImageOptions{ImageType: h.Type}, bytes.NewReader(h.Logo))
		if p.Err() {
			p.ClearError()
		} else if i != nil && i.Height() > 0 {
			w, t := i.Width()*13/i.Height(), 13.0
			if w > 65 {
				w, t = 65, i.Height()*65/i.Width()
			}
			p.ImageOptions("logo", left, top, w, t, false, fpdf.ImageOptions{ImageType: h.Type}, 0, "")
			drawn = true
		}
	}
	if !drawn {
		p.SetXY(left, top+2)
		p.SetFont("d", "B", 14)
		p.SetTextColor(19, 28, 46)
		p.CellFormat(90, 8, h.Name, "", 0, "L", false, 0, "")
	}
	p.SetFont("d", "", 8)
	p.SetTextColor(74, 86, 110)
	p.SetXY(left+wide-80, top+2)
	p.MultiCell(80, 4.2, h.Line, "", "R", false)
	p.SetXY(left, max(p.GetY(), top+15)+9)
	room := func(mm float64) {
		if p.GetY()+mm > ph-low {
			p.AddPage()
		}
	}
	rich := func(t string, size, lh float64) {
		for i, s := range strings.Split(t, "**") {
			style := ""
			if i%2 == 1 {
				style = "B"
			}
			p.SetFont("d", style, size)
			if s != "" {
				p.Write(lh, s)
			}
		}
		p.Ln(lh)
	}
	ink := func() { p.SetTextColor(19, 28, 46) }
	ink()
	count := 0
	lines := strings.Split(strings.ReplaceAll(body, "\r", ""), "\n")
	tall := map[string]float64{"sign": 17, "initials": 11, "check": 5.5}
	// block is the height of the rows with places that stand together: a signature is not torn away from its name and date.
	block := func(at int) (sum float64) {
		for ; at < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[at]), "[["); at++ {
			high := 6.5
			for _, x := range strings.Split(lines[at], "[[")[1:] {
				kind, _, _ := strings.Cut(x, ":")
				high = max(high, tall[KindOf(kind)])
			}
			sum += high + 9
		}
		return min(sum, 200)
	}
	for at := 0; at < len(lines); at++ {
		t := strings.TrimRight(lines[at], " \t")
		s := strings.TrimSpace(t)
		switch {
		case s == "":
			p.Ln(3.4)
		case strings.Trim(s, "=") == "" && len(s) > 3:
			p.AddPage()
		case strings.Trim(s, "-") == "" && len(s) > 2:
			room(6 + block(at+1))
			p.Ln(2)
			p.SetDrawColor(205, 212, 224)
			p.SetLineWidth(.25)
			p.Line(left, p.GetY(), left+wide, p.GetY())
			p.Ln(4)
		case strings.HasPrefix(s, "## "):
			room(18)
			p.Ln(2.5)
			rich("**"+strings.TrimPrefix(s, "## ")+"**", 11.5, 6)
			p.Ln(1)
		case strings.HasPrefix(s, "# "):
			room(24)
			p.SetFont("d", "B", 18)
			p.MultiCell(wide, 8.2, strings.TrimPrefix(s, "# "), "", "L", false)
			p.Ln(3)
		case strings.HasPrefix(s, "|") && strings.HasSuffix(s, "|") && len(s) > 2:
			var rows [][]string
			for ; at < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[at]), "|"); at++ {
				r := strings.Split(strings.Trim(strings.TrimSpace(lines[at]), "|"), "|")
				if strings.Trim(strings.Join(r, ""), " -:") == "" {
					continue
				}
				rows = append(rows, r)
			}
			at--
			table(p, rows, left, wide, room)
			ink()
		case strings.HasPrefix(s, "[["):
			var row []Mark
			for _, x := range strings.Split(s, "[[")[1:] {
				in, _, _ := strings.Cut(x, "]]")
				kind, rest, _ := strings.Cut(in, ":")
				part := strings.Split(rest, "|")
				m := Mark{Kind: KindOf(kind), Need: true}
				if m.Kind == "" || len(row) == 3 {
					continue
				}
				m.Who = who(strings.TrimSpace(part[0]))
				if len(part) > 1 {
					m.Label = strings.TrimSpace(part[1])
					if l := strings.TrimSuffix(m.Label, "?"); l != m.Label { // with a question mark it may stay empty
						m.Label, m.Need = strings.TrimSpace(l), false
					}
				}
				if len(part) > 2 {
					for _, o := range strings.Split(part[2], "/") {
						if o = strings.TrimSpace(o); o != "" {
							m.Options = append(m.Options, o)
						}
					}
				}
				if m.Label == "" {
					m.Label = strings.TrimSpace(h.Words[m.Kind] + ", " + strings.TrimSpace(part[0]))
				}
				row = append(row, m)
			}
			if len(row) == 0 {
				continue
			}
			high := 0.0
			for _, m := range row {
				high = max(high, tall[m.Kind], 6.5)
			}
			room(max(high+9, block(at)))
			y := p.GetY() + 2
			w := (wide - 8*float64(len(row)-1)) / float64(len(row))
			for i, m := range row {
				count++
				x := left + float64(i)*(w+8)
				fw := w
				if len(row) == 1 {
					fw = map[string]float64{"sign": 75, "initials": 30, "date": 45, "name": 90}[m.Kind]
					if fw == 0 {
						fw = wide
					}
				}
				bx, by, bw, bh := x, y, fw, high
				p.SetDrawColor(148, 160, 182)
				p.SetLineWidth(.25)
				p.SetFont("d", "", 7.5)
				if m.Kind == "check" {
					bw, bh = 5.5, 5.5
					p.Rect(bx, by, bw, bh, "D")
					p.SetXY(bx+8, by+.2)
					p.SetFont("d", "", 9.5)
					ink()
					p.MultiCell(fw-8, 5, m.Label, "", "L", false)
				} else {
					p.Line(bx, by+bh, bx+bw, by+bh)
					p.SetTextColor(74, 86, 110)
					p.SetXY(bx, by+bh+.8)
					p.CellFormat(bw, 4, cut(p, m.Label, bw), "", 0, "L", false, 0, "")
				}
				m.ID, m.Page = "t"+strconv.Itoa(count), p.PageNo()
				m.X, m.Y, m.W, m.H = bx/pw, by/ph, bw/pw, bh/ph
				marks = append(marks, m)
			}
			ink()
			p.SetXY(left, y+high+7)
		default:
			p.SetLeftMargin(left)
			if x, ok := strings.CutPrefix(s, "- "); ok {
				item(p, "•", x, left, rich)
			} else if i := strings.IndexAny(s, ".)"); i > 0 && i < 6 && i+1 < len(s) && s[i+1] == ' ' && strings.Trim(s[:i], "0123456789.abcdefgh") == "" && unicode.IsDigit(rune(s[0])) {
				item(p, s[:i+1], strings.TrimSpace(s[i+1:]), left, rich)
			} else {
				rich(s, 10, 5.3)
			}
			p.Ln(.8)
		}
	}
	n = p.PageNo()
	var w bytes.Buffer
	if err = p.Output(&w); err != nil {
		return nil, nil, 0, err
	}
	return w.Bytes(), marks, n, nil
}

func item(p *fpdf.Fpdf, dot, t string, left float64, rich func(string, float64, float64)) {
	p.SetFont("d", "", 10)
	p.SetX(left + 2)
	p.CellFormat(7, 5.3, dot, "", 0, "L", false, 0, "")
	p.SetLeftMargin(left + 9)
	p.SetX(left + 9)
	rich(t, 10, 5.3)
	p.SetLeftMargin(left)
	p.SetX(left)
}

func table(p *fpdf.Fpdf, rows [][]string, left, wide float64, room func(float64)) {
	n := 0
	for _, r := range rows {
		n = max(n, len(r))
	}
	if n == 0 || n > 8 {
		return
	}
	w := wide / float64(n)
	p.SetDrawColor(205, 212, 224)
	p.SetLineWidth(.25)
	for i, r := range rows {
		style := ""
		if i == 0 && len(rows) > 1 {
			style = "B"
		}
		p.SetFont("d", style, 9)
		lines := make([][]string, n)
		high := 1
		for k := range r {
			lines[k] = p.SplitText(strings.ReplaceAll(strings.TrimSpace(r[k]), "**", ""), w-4)
			high = max(high, len(lines[k]))
		}
		room(float64(high)*4.6 + 4)
		p.SetFont("d", style, 9)
		p.SetTextColor(19, 28, 46)
		y := p.GetY()
		for k := range lines {
			for j, t := range lines[k] {
				p.SetXY(left+float64(k)*w+1, y+1.6+float64(j)*4.6)
				p.CellFormat(w-2, 4.6, t, "", 0, "L", false, 0, "")
			}
		}
		y += float64(high)*4.6 + 3.2
		p.Line(left, y, left+wide, y)
		p.SetXY(left, y)
	}
	p.Ln(4)
}

func cut(p *fpdf.Fpdf, t string, w float64) string {
	r := []rune(t)
	for len(r) > 1 && p.GetStringWidth(string(r)) > w {
		r = r[:len(r)-1]
	}
	return string(r)
}

// KindOf reads the word before the colon of a place.
func KindOf(w string) string {
	switch strings.ToLower(strings.TrimSpace(w)) {
	case "signature", "sign":
		return "sign"
	case "initials":
		return "initials"
	case "date":
		return "date"
	case "name":
		return "name"
	case "text":
		return "text"
	case "tick", "check":
		return "check"
	case "choice":
		return "choice"
	}
	return ""
}

// Entry is one person on the last page.
type Entry struct {
	Name  string
	Pic   []byte
	Facts [][2]string
}

// Proof is the last page of a signed document.
type Proof struct {
	Title, About string
	Facts        [][2]string
	People       []Entry
	LogTitle     string
	Log          [][2]string
	Foot         string
	Color        [3]int
}

func (x Proof) PDF() ([]byte, error) {
	p := newPDF("mm")
	const left, wide = 20.0, 170.0
	p.SetMargins(left, 18, left)
	p.SetAutoPageBreak(true, 20)
	p.SetFooterFunc(func() {
		p.SetY(-14)
		p.SetFont("d", "", 7)
		p.SetTextColor(102, 113, 138)
		p.CellFormat(wide, 4, x.Foot, "", 0, "L", false, 0, "")
	})
	p.AddPage()
	p.SetFillColor(x.Color[0], x.Color[1], x.Color[2])
	p.Rect(0, 0, 210, 3, "F")
	p.SetTextColor(19, 28, 46)
	p.SetFont("d", "B", 16)
	p.MultiCell(wide, 7.5, x.Title, "", "L", false)
	p.SetFont("d", "", 9)
	p.SetTextColor(74, 86, 110)
	p.Ln(1)
	p.MultiCell(wide, 4.8, x.About, "", "L", false)
	p.Ln(3)
	facts := func(l [][2]string, x, w float64, size float64) {
		for _, f := range l {
			if f[1] == "" {
				continue
			}
			p.SetX(x)
			p.SetFont("d", "", size)
			p.SetTextColor(102, 113, 138)
			p.CellFormat(36, 4.8, f[0], "", 0, "L", false, 0, "")
			p.SetTextColor(19, 28, 46)
			p.MultiCell(w-36, 4.8, f[1], "", "L", false)
		}
	}
	facts(x.Facts, left, wide, 8.5)
	for i, e := range x.People {
		if p.GetY() > 225 {
			p.AddPage()
		}
		p.Ln(5)
		y := p.GetY()
		p.SetXY(left+5, y)
		p.SetFont("d", "B", 11)
		p.SetTextColor(19, 28, 46)
		p.MultiCell(105, 5.6, e.Name, "", "L", false)
		p.Ln(.6)
		facts(e.Facts, left+5, 105, 8)
		end := p.GetY()
		if e.Pic != nil {
			name := "s" + strconv.Itoa(i)
			g := p.RegisterImageOptionsReader(name, fpdf.ImageOptions{ImageType: "PNG"}, bytes.NewReader(e.Pic))
			if p.Err() {
				p.ClearError()
			} else if g != nil && g.Height() > 0 {
				k := math.Min(48/g.Width(), 18/g.Height())
				p.ImageOptions(name, left+118, y+1, g.Width()*k, g.Height()*k, false, fpdf.ImageOptions{ImageType: "PNG"}, 0, "")
				end = max(end, y+21)
			}
		}
		if end > y { // not over the end of a page
			p.SetFillColor(x.Color[0], x.Color[1], x.Color[2])
			p.Rect(left, y+.4, .8, end-y-.4, "F")
		}
		p.SetY(end)
	}
	if len(x.Log) > 0 {
		if p.GetY() > 245 {
			p.AddPage()
		}
		p.Ln(8)
		p.SetFont("d", "B", 11)
		p.SetTextColor(19, 28, 46)
		p.CellFormat(wide, 6, x.LogTitle, "", 1, "L", false, 0, "")
		p.Ln(1)
		facts(x.Log, left, wide, 8)
	}
	var w bytes.Buffer
	err := p.Output(&w)
	return w.Bytes(), err
}

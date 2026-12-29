package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/go-pdf/fpdf"
)

// plain says if our fonts have the letters of a quote. Urdu, Arabic or Chinese is printed by the browser.
func (d *quoteDoc) plain() bool {
	b, _ := json.Marshal(d)
	return !rtlLang(d.Lang) && !strings.ContainsFunc(string(b), func(c rune) bool { return c >= 0x590 && c < 0x1E00 || c >= 0x2E80 })
}

func (s *Server) quoteFile(w http.ResponseWriter, r *http.Request, q *salesQuote, d *quoteDoc) error {
	b, err := s.quotePDF(r.Context(), q, d)
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", "application/pdf")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("Content-Disposition", `attachment; filename="`+fileWord(d.Number)+`.pdf"`)
	_, err = w.Write(b)
	return err
}

// letterHead puts the logo or the name of a brand at the top left.
func (s *Server) letterHead(ctx context.Context, p *fpdf.Fpdf, look *look, name string, top float64) {
	if look.Logo != "" {
		var pic []byte
		var mime string
		if s.DB.Sys.QueryRow(ctx, "SELECT logo,logo_mime FROM brands WHERE id=$1", look.ID).Scan(&pic, &mime) == nil {
			kind := map[string]string{"image/png": "PNG", "image/jpeg": "JPG"}[mime]
			i := p.RegisterImageOptionsReader("logo", fpdf.ImageOptions{ImageType: kind}, bytes.NewReader(pic))
			if p.Err() { // the file must come out without a picture too
				p.ClearError()
			} else if i != nil && i.Height() > 0 {
				w, h := i.Width()*14/i.Height(), 14.0
				if w > 70 {
					w, h = 70, i.Height()*70/i.Width()
				}
				p.ImageOptions("logo", 20, top, w, h, false, fpdf.ImageOptions{ImageType: kind}, 0, "")
				return
			}
		}
	}
	p.SetXY(20, top+2)
	p.SetFont("d", "B", 14)
	p.SetTextColor(rgb("#131c2e"))
	p.CellFormat(90, 8, name, "", 0, "L", false, 0, "")
}

// paperBits are the parts of the file that differ between a quote and an invoice.
type paperBits struct {
	Name, Now, Link, LinkText string
	Facts                     [][2]string
	Rows                      [][3]string // under the total; the third says if it is the last sum
	Done                      bool        // what was not chosen is no part of it
	End                       func(p *fpdf.Fpdf, look *look, font func(string, float64), ink func(string))
}

func (s *Server) quotePDF(ctx context.Context, q *salesQuote, d *quoteDoc) ([]byte, error) {
	v := d.view()
	b := paperBits{Name: d.t("quote"), Facts: [][2]string{{d.t("date"), v["Date"].(string)}, {d.t("valid"), v["Valid"].(string)}, {d.t("from"), d.Sender.Name}}, Done: q.Status == "accepted"}
	if t, ok := v["Now"].(string); ok && !b.Done {
		b.Now = t
	}
	if q.Status == "sent" {
		b.Link, b.LinkText = s.quoteURL(q), d.t("accept")+": "+s.quoteURL(q)
	}
	if b.Done && q.AnsweredAt != nil {
		b.End = func(p *fpdf.Fpdf, look *look, font func(string, float64), ink func(string)) {
			quoteSigned(p, look, font, ink, q, d)
		}
	}
	return s.paperPDF(ctx, q.Company, d, v, b)
}

func (s *Server) paperPDF(ctx context.Context, company int64, d *quoteDoc, v M, bits paperBits) ([]byte, error) {
	look := s.brand(ctx, company)
	p := fpdf.New("P", "mm", "A4", "")
	p.AddUTF8FontFromBytes("d", "", fontPlain)
	p.AddUTF8FontFromBytes("d", "B", fontBold)
	p.SetTitle(d.Number, true)
	p.SetMargins(20, 18, 20)
	p.SetAutoPageBreak(true, 26)
	ink := func(c string) { p.SetTextColor(rgb(c)) }
	font := func(style string, size float64) { p.SetFont("d", style, size) }
	p.SetFooterFunc(func() {
		p.SetY(-17)
		font("", 7.5)
		ink("#66718a")
		p.CellFormat(130, 5, strings.Join(notEmpty(d.Seller.Name, d.Seller.Email, d.Seller.Phone), "   "), "", 0, "L", false, 0, "")
		p.CellFormat(40, 5, d.Number+"   "+itoa(int64(p.PageNo())), "", 0, "R", false, 0, "")
	})
	p.AddPage()
	top := 18.0
	s.letterHead(ctx, p, look, d.Seller.Name, top)
	p.SetXY(110, top)
	font("B", 9)
	ink("#131c2e")
	p.MultiCell(80, 4.6, d.Seller.Name, "", "R", false)
	font("", 8.5)
	ink("#4a566e")
	for _, t := range notEmpty(append(strings.Split(d.Seller.Address, "\n"), d.Seller.Tax, d.Seller.Email, d.Seller.Phone)...) {
		p.SetX(110)
		p.MultiCell(80, 4.4, t, "", "R", false)
	}
	p.SetXY(20, max(p.GetY(), top+16)+10)
	font("B", 18)
	ink("#131c2e")
	p.MultiCell(170, 8, d.Title, "", "L", false)
	font("", 10)
	ink("#4a566e")
	p.CellFormat(170, 6, bits.Name+" "+d.Number, "", 1, "L", false, 0, "")
	y := p.GetY() + 5
	p.SetXY(20, y)
	font("", 8)
	ink("#66718a")
	p.CellFormat(85, 4.5, d.t("for"), "", 2, "L", false, 0, "")
	for i, t := range notEmpty(d.To.Org, d.To.Name, d.To.Address, d.To.Email) {
		if i == 0 {
			font("B", 10)
			ink("#131c2e")
		} else {
			font("", 9)
			ink("#4a566e")
		}
		p.SetX(20)
		p.MultiCell(85, 4.9, t, "", "L", false)
	}
	low := p.GetY()
	for i, f := range bits.Facts {
		if f[1] == "" {
			continue
		}
		p.SetXY(112, y+4.5+float64(i)*6)
		font("", 9)
		ink("#66718a")
		p.CellFormat(30, 5, f[0], "", 0, "L", false, 0, "")
		ink("#131c2e")
		p.CellFormat(48, 5, f[1], "", 0, "R", false, 0, "")
		low = max(low, y+10+float64(i)*6)
	}
	p.SetY(low + 7)
	if d.Intro != "" {
		font("", 9.5)
		ink("#131c2e")
		p.MultiCell(170, 5, d.Intro, "", "L", false)
		p.Ln(5)
	}
	r, g, b := rgb("#dbe1eb")
	p.SetDrawColor(r, g, b)
	w := []float64{84, 24, 30, 32}
	font("B", 8.5)
	ink("#4a566e")
	for i, t := range []string{d.t("item"), d.t("qty"), d.t("price"), d.t("sum")} {
		p.CellFormat(w[i], 7, t, "B", 0, map[bool]string{true: "L", false: "R"}[i == 0], false, 0, "")
	}
	p.Ln(8.5)
	for _, l := range v["Lines"].([]quoteLine) {
		if l.Kind == "head" {
			if p.GetY() > 250 {
				p.AddPage()
			}
			font("B", 10)
			ink("#131c2e")
			p.Ln(1.5)
			p.MultiCell(170, 5.4, l.Name, "", "L", false)
			p.Ln(1.5)
			continue
		}
		off := l.Option && !l.On
		if off && bits.Done { // what was not chosen is no part of the agreement
			continue
		}
		name := l.Name
		if off {
			name += " (" + strings.ToLower(d.t("option")) + ")"
		}
		font("B", 9)
		n := len(p.SplitText(name, w[0]-3))
		font("", 8.5)
		small := strings.Join(notEmpty(l.Text, l.OffT), "\n")
		m := 0
		if small != "" {
			for _, t := range strings.Split(small, "\n") {
				m += max(1, len(p.SplitText(t, w[0]-3)))
			}
		}
		if p.GetY()+float64(n)*4.8+float64(m)*4.4+6 > 268 && m < 40 {
			p.AddPage()
		}
		y, page := p.GetY(), p.PageNo()
		ink(map[bool]string{true: "#66718a", false: "#131c2e"}[off])
		font("", 9)
		p.SetXY(20+w[0], y)
		p.CellFormat(w[1], 4.8, l.QtyT+map[bool]string{true: " " + l.Unit}[l.Unit != ""], "", 0, "R", false, 0, "")
		p.CellFormat(w[2], 4.8, l.PriceT, "", 0, "R", false, 0, "")
		p.CellFormat(w[3], 4.8, map[bool]string{true: "(" + l.SumT + ")", false: l.SumT}[off], "", 0, "R", false, 0, "")
		if l.EveryT != "" {
			font("", 7.5)
			p.SetXY(20+w[0]+w[1]+w[2], y+4.6)
			p.CellFormat(w[3], 4, l.EveryT, "", 0, "R", false, 0, "")
		}
		p.SetXY(20, y)
		font("B", 9)
		p.MultiCell(w[0]-3, 4.8, name, "", "L", false)
		if small != "" {
			font("", 8.5)
			ink("#4a566e")
			p.MultiCell(w[0]-3, 4.4, small, "", "L", false)
		}
		end := p.GetY()
		if page == p.PageNo() {
			end = max(end, y+map[bool]float64{true: 8.8, false: 4.8}[l.EveryT != ""])
		}
		p.Line(20, end+2.2, 190, end+2.2)
		p.SetXY(20, end+4.4)
	}
	sum := func(a, b string, strong bool) {
		p.SetX(102)
		font(map[bool]string{true: "B"}[strong], map[bool]float64{true: 11, false: 9}[strong])
		ink(map[bool]string{true: "#131c2e", false: "#4a566e"}[strong])
		p.CellFormat(50, 6.4, a, "", 0, "L", false, 0, "")
		p.CellFormat(38, 6.4, b, "", 1, "R", false, 0, "")
	}
	for _, g := range v["Groups"].([]M) {
		rows := g["Rows"].([][2]string)
		if p.GetY()+float64(len(rows)+1)*6.4 > 262 {
			p.AddPage()
		}
		p.Ln(1.5)
		for _, r := range rows {
			sum(r[0], r[1], false)
		}
		sum(g["Name"].(string), g["Total"].(string), true)
		p.Line(102, p.GetY()+0.6, 190, p.GetY()+0.6)
	}
	for _, r := range bits.Rows {
		if p.GetY() > 262 {
			p.AddPage()
		}
		p.Ln(1.2)
		sum(r[0], r[1], r[2] != "")
	}
	if bits.Now != "" {
		p.Ln(3)
		p.SetX(102)
		font("", 8.5)
		ink("#4a566e")
		p.MultiCell(88, 4.6, bits.Now, "", "R", false)
	}
	if d.Terms != "" {
		p.Ln(8)
		font("B", 10)
		ink("#131c2e")
		p.MultiCell(170, 5.4, d.t("terms"), "", "L", false)
		p.Ln(1)
		font("", 8.5)
		ink("#4a566e")
		p.MultiCell(170, 4.6, d.Terms, "", "L", false)
	}
	if bits.End != nil {
		bits.End(p, look, font, ink)
	} else if bits.Link != "" {
		p.Ln(8)
		font("B", 9.5)
		ink(look.onLight())
		p.WriteLinkString(5.2, bits.LinkText, bits.Link)
	}
	p.SetCreationDate(time.Now())
	var out bytes.Buffer
	err := p.Output(&out)
	return out.Bytes(), err
}

// quoteSigned is the box with the signature.
func quoteSigned(p *fpdf.Fpdf, look *look, font func(string, float64), ink func(string), q *salesQuote, d *quoteDoc) {
	if p.GetY() > 205 {
		p.AddPage()
	}
	p.Ln(9)
	y := p.GetY()
	ar, ag, ab := rgb(look.onLight())
	p.SetFillColor(ar, ag, ab)
	p.Rect(20, y, 0.9, 40, "F")
	p.SetXY(25, y)
	font("B", 11)
	ink("#131c2e")
	p.CellFormat(160, 6, d.t("signed")+" "+strings.Join(notEmpty(q.Signer, q.Role), ", "), "", 2, "L", false, 0, "")
	font("", 9)
	ink("#4a566e")
	p.CellFormat(160, 5, d.t("signed_on")+" "+dateIn(*q.AnsweredAt, d.Lang)+", "+q.AnsweredAt.UTC().Format("15:04")+" UTC"+map[bool]string{true: "   IP " + q.IP}[q.IP != ""], "", 2, "L", false, 0, "")
	if q.Signature != nil {
		i := p.RegisterImageOptionsReader("sign", fpdf.ImageOptions{ImageType: "PNG"}, bytes.NewReader(q.Signature))
		if p.Err() {
			p.ClearError()
		} else if i != nil && i.Height() > 0 {
			w, h := i.Width()*20/i.Height(), 20.0
			if w > 80 {
				w, h = 80, i.Height()*80/i.Width()
			}
			p.ImageOptions("sign", 25, y+12, w, h, false, fpdf.ImageOptions{ImageType: "PNG"}, 0, "")
		}
	}
	p.SetXY(25, y+34)
	font("", 6.5)
	ink("#66718a")
	p.CellFormat(160, 4, d.t("print_id")+": "+q.Seal, "", 1, "L", false, 0, "")
}

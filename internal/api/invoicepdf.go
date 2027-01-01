package api

import (
	"bytes"
	"context"
	_ "embed"
	"strconv"
	"strings"

	"github.com/go-pdf/fpdf"
)

// The file of an invoice. DejaVu Sans is free to include (fonts/LICENSE) and knows Latin, Greek and Cyrillic letters.

//go:embed fonts/DejaVuSans.ttf
var fontPlain []byte

//go:embed fonts/DejaVuSans-Bold.ttf
var fontBold []byte

func rgb(c string) (int, int, int) {
	n, _ := strconv.ParseUint(strings.TrimPrefix(c, "#"), 16, 32)
	return int(n >> 16 & 255), int(n >> 8 & 255), int(n & 255)
}

func (s *Server) invoicePDF(ctx context.Context, in *invoice) ([]byte, error) {
	look := s.brand(ctx, deref(in.Reseller))
	p := fpdf.New("P", "mm", "A4", "")
	p.AddUTF8FontFromBytes("d", "", fontPlain)
	p.AddUTF8FontFromBytes("d", "B", fontBold)
	p.SetTitle(in.no(), true)
	p.SetMargins(20, 18, 20)
	p.SetAutoPageBreak(true, 28)
	ink := func(c string) { p.SetTextColor(rgb(c)) }
	font := func(style string, size float64) { p.SetFont("d", style, size) }
	p.SetFooterFunc(func() {
		p.SetY(-18)
		font("", 7.5)
		ink("#66718a")
		t := strings.Join(notEmpty(in.Seller.Name, in.Seller.Website, in.Seller.Email, in.Seller.Phone), "   ")
		p.CellFormat(120, 5, t, "", 0, "L", false, 0, "")
		p.CellFormat(50, 5, in.no()+", page "+strconv.Itoa(p.PageNo()), "", 0, "R", false, 0, "")
	})
	p.AddPage()
	// Head
	top := 18.0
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
			}
		}
	} else {
		p.SetXY(20, top+2)
		font("B", 14)
		ink("#131c2e")
		p.CellFormat(90, 8, look.Name, "", 0, "L", false, 0, "")
	}
	p.SetXY(110, top)
	font("B", 9)
	ink("#131c2e")
	p.MultiCell(80, 4.6, in.Seller.Name, "", "R", false)
	font("", 8.5)
	ink("#4a566e")
	for _, t := range notEmpty(in.Seller.Address, map[bool]string{true: "Tax number " + in.Seller.Tax}[in.Seller.Tax != ""]) {
		p.SetX(110)
		p.MultiCell(80, 4.4, t, "", "R", false)
	}
	y := max(p.GetY(), top+16) + 12
	// To whom, and the facts
	p.SetXY(20, y)
	font("B", 20)
	ink("#131c2e")
	p.CellFormat(170, 9, map[bool]string{true: "Draft", false: "Invoice"}[in.Status == "draft"], "", 2, "L", false, 0, "")
	font("", 10)
	ink("#4a566e")
	p.CellFormat(170, 6, in.Number, "", 1, "L", false, 0, "")
	y = p.GetY() + 6
	p.SetXY(20, y)
	font("", 8)
	ink("#66718a")
	p.CellFormat(85, 4.5, "Invoice to", "", 2, "L", false, 0, "")
	font("B", 10)
	ink("#131c2e")
	p.MultiCell(85, 5, in.BillName, "", "L", false)
	font("", 9)
	ink("#4a566e")
	for _, t := range notEmpty(in.BillAddress, map[bool]string{true: "Tax number " + in.BillTax}[in.BillTax != ""]) {
		p.MultiCell(85, 4.7, t, "", "L", false)
	}
	low := p.GetY()
	facts := [][2]string{}
	if in.Issued != nil {
		facts = append(facts, [2]string{"Date", dateText(*in.Issued)})
	}
	if in.Due != nil {
		facts = append(facts, [2]string{"Due", dateText(*in.Due)})
	}
	if in.From != nil && in.To != nil {
		facts = append(facts, [2]string{"Period", in.From.Format("2 Jan 2006") + " to " + in.To.AddDate(0, 0, -1).Format("2 Jan 2006")})
	}
	if in.PaidAt != nil {
		facts = append(facts, [2]string{"Paid", dateText(*in.PaidAt)})
	}
	for i, f := range facts {
		p.SetXY(115, y+4.5+float64(i)*6)
		font("", 9)
		ink("#66718a")
		p.CellFormat(20, 5, f[0], "", 0, "L", false, 0, "")
		ink("#131c2e")
		p.CellFormat(55, 5, f[1], "", 0, "R", false, 0, "")
		low = max(low, y+10+float64(i)*6)
	}
	// Lines
	p.SetXY(20, low+10)
	r, g, b := rgb("#dbe1eb")
	p.SetDrawColor(r, g, b)
	font("B", 8.5)
	ink("#4a566e")
	w := []float64{92, 14, 30, 34}
	for i, t := range []string{"For", "Qty", "Price", "Amount"} {
		p.CellFormat(w[i], 7, t, "B", 0, map[bool]string{true: "L", false: "R"}[i == 0], false, 0, "")
	}
	p.Ln(8.5)
	ink("#131c2e")
	for _, l := range in.rows() {
		font("", 9)
		parts := p.SplitText(l["Name"].(string), w[0]-3)
		if p.GetY()+float64(len(parts))*4.8+6 > 268 {
			p.AddPage()
		}
		y := p.GetY()
		p.MultiCell(w[0]-3, 4.8, strings.Join(parts, "\n"), "", "L", false)
		end := p.GetY()
		p.SetXY(20+w[0], y)
		p.CellFormat(w[1], 4.8, l["Qty"].(string), "", 0, "R", false, 0, "")
		p.CellFormat(w[2], 4.8, l["Price"].(string), "", 0, "R", false, 0, "")
		p.CellFormat(w[3], 4.8, l["Sum"].(string), "", 0, "R", false, 0, "")
		p.Line(20, end+2.2, 190, end+2.2)
		p.SetXY(20, end+4.4)
	}
	if p.GetY() > 235 {
		p.AddPage()
	}
	sum := func(a, b string, strong bool) {
		p.SetX(112)
		font(map[bool]string{true: "B"}[strong], map[bool]float64{true: 11, false: 9}[strong])
		p.CellFormat(40, 6.4, a, "", 0, "L", false, 0, "")
		p.CellFormat(38, 6.4, b, "", 1, "R", false, 0, "")
	}
	p.Ln(2)
	if in.Tax > 0 || in.TaxRate > 0 {
		sum("Before "+first(in.TaxName, "tax"), cash(in.Subtotal, in.Currency), false)
		sum(first(in.TaxName, "Tax")+" "+strconv.FormatFloat(in.TaxRate, 'f', -1, 64)+"%", cash(in.Tax, in.Currency), false)
		p.Line(112, p.GetY()+0.6, 190, p.GetY()+0.6)
		p.Ln(1.6)
	}
	sum("Total", in.sum(), true)
	// State and words
	p.Ln(8)
	state := ""
	switch in.Status {
	case "paid":
		state = "Paid" + map[bool]string{true: " with " + in.PaidBy}[in.PaidBy != ""] + map[bool]string{true: ", " + in.Reference}[in.Reference != ""] + ". Thank you!"
	case "void":
		state = "This invoice was cancelled. Please do not pay it."
	case "returned":
		state = "The money of this invoice was given back."
	case "open":
		state = "Please pay " + in.sum() + " by " + dateText(*in.Due) + "."
	}
	font("B", 9.5)
	ink(look.onLight())
	p.MultiCell(170, 5.2, state, "", "L", false)
	if in.Status == "open" {
		font("", 9)
		p.WriteLinkString(5.2, "Pay it here", s.invoiceURL(in))
		p.Ln(6)
	}
	if in.Note != "" {
		p.Ln(3)
		font("", 9)
		ink("#4a566e")
		p.MultiCell(170, 4.8, in.Note, "", "L", false)
	}
	var out bytes.Buffer
	err := p.Output(&out)
	return out.Bytes(), err
}

func notEmpty(l ...string) (out []string) {
	for _, t := range l {
		if strings.TrimSpace(t) != "" {
			out = append(out, strings.TrimSpace(t))
		}
	}
	return
}

package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"image/png"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/mail"
	"github.com/haroon218/call-b/internal/pricing"
	"github.com/haroon218/call-b/internal/secure"
)

// Quotes that a customer opens, chooses from, signs and pays. The team works on the row of the table. The customer sees "doc", which is
// written when the quote is sent, so nothing changes under their eyes, and a signature belongs to exactly one text.

type quoteItem struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind,omitempty"` // head: a heading between the lines
	Product int64    `json:"product_id,omitempty"`
	Name    string   `json:"name"`
	Text    string   `json:"text,omitempty"`
	Qty     float64  `json:"qty"`
	Unit    string   `json:"unit,omitempty"`
	Price   float64  `json:"price"`
	Off     float64  `json:"off,omitempty"`
	Tax     *float64 `json:"tax,omitempty"`   // empty: the tax of the quote
	Every   string   `json:"every,omitempty"` // month, year
	Option  bool     `json:"option,omitempty"`
	On      bool     `json:"on,omitempty"` // an option that is chosen
	Change  bool     `json:"change,omitempty"`
	Min     float64  `json:"min,omitempty"`
	Max     float64  `json:"max,omitempty"`

	// What the price lists say, written down when the line is saved.
	List   *float64       `json:"list,omitempty"`
	ListID int64          `json:"list_id,omitempty"`
	Steps  []pricing.Step `json:"steps,omitempty"` // the customer pays these when the quantity changes
}

func (i *quoteItem) counts() bool { return i.Kind == "" && (!i.Option || i.On) }

type quoteSide struct {
	Name    string `json:"name"`
	Org     string `json:"org,omitempty"`
	Address string `json:"address,omitempty"`
	Tax     string `json:"tax,omitempty"`
	Email   string `json:"email,omitempty"`
	Phone   string `json:"phone,omitempty"`
}

type quoteDoc struct {
	Number   string      `json:"number"`
	Title    string      `json:"title"`
	Lang     string      `json:"lang"`
	Currency string      `json:"currency"`
	Intro    string      `json:"intro,omitempty"`
	Terms    string      `json:"terms,omitempty"`
	Items    []quoteItem `json:"items"`
	Discount float64     `json:"discount"`
	Tax      float64     `json:"tax"`
	TaxIn    bool        `json:"tax_in"`
	TaxName  string      `json:"tax_name,omitempty"`
	Valid    string      `json:"valid_until,omitempty"`
	Date     string      `json:"date"`
	Pay      string      `json:"pay"`
	Share    float64     `json:"pay_share"`
	Sign     bool        `json:"sign"`
	Agree    string      `json:"agree,omitempty"`
	Seller   quoteSide   `json:"seller"`
	To       quoteSide   `json:"to"`
	Sender   quoteSide   `json:"sender"`
	Due      string      `json:"due,omitempty"` // invoices only
	Of       string      `json:"of,omitempty"`  // the invoice that a credit note belongs to
	Ref      string      `json:"ref,omitempty"` // the number of the order of the customer
	Period   string      `json:"period,omitempty"`
	Bill     string      `json:"bill,omitempty"` // invoice or credit
}

func (d *quoteDoc) t(k string) string {
	if d.Bill != "" {
		if w := first(billWords[d.Lang][k], billWords["en"][k]); w != "" {
			return w
		}
	}
	return first(quoteWords[d.Lang][k], quoteWords["en"][k])
}

// ── the numbers ──

type quoteTax struct {
	Rate float64 `json:"rate"`
	Sum  float64 `json:"sum"`
}
type quoteGroup struct {
	Every string     `json:"every"`
	Net   float64    `json:"net"`
	Off   float64    `json:"off"`
	Taxes []quoteTax `json:"taxes"`
	Total float64    `json:"total"`
	List  float64    `json:"-"` // before any discount
}
type quoteSums struct {
	Groups []quoteGroup       `json:"groups"`
	Lines  map[string]float64 `json:"lines"`
	Total  float64            `json:"total"` // to begin: one time, the first month and the first year
	Value  float64            `json:"value"` // of the first year
	Month  float64            `json:"monthly"`
	Year   float64            `json:"yearly"`
	Off    float64            `json:"off"` // all discounts together, in percent
}

func roundIn(v float64, cur string) float64 {
	u := units(cur)
	return math.Round(v*u+math.Copysign(1e-7, v)) / u
}

func (d *quoteDoc) sums() (x quoteSums) {
	x.Lines, x.Groups = map[string]float64{}, []quoteGroup{}
	var list, off float64
	for _, every := range []string{"", "month", "year"} {
		g, by, n := quoteGroup{Every: every, Taxes: []quoteTax{}}, map[float64]float64{}, 0
		for k := range d.Items {
			i := &d.Items[k]
			if i.Kind != "" || i.Every != every {
				continue
			}
			line := roundIn(i.Qty*i.Price*(1-i.Off/100), d.Currency)
			if x.Lines[i.ID] = line; !i.counts() {
				continue
			}
			n++
			g.Net += line
			g.List += i.Qty * i.Price
			more := i.Price
			if i.List != nil && *i.List > more { // a price below the list is a discount too
				more = *i.List
			}
			list += i.Qty * more
			rate := d.Tax
			if i.Tax != nil {
				rate = *i.Tax
			}
			by[rate] += line
		}
		if n == 0 && (every != "year" || len(x.Groups) > 0) {
			continue
		} else if n == 0 {
			g.Every = ""
		}
		g.Net = roundIn(g.Net, d.Currency)
		g.Off = roundIn(g.Net*d.Discount/100, d.Currency)
		g.Total = g.Net - g.Off
		for rate, base := range by {
			if rate == 0 {
				continue
			}
			base *= 1 - d.Discount/100
			t := base * rate / 100
			if d.TaxIn {
				t = base - base/(1+rate/100)
			}
			if t = roundIn(t, d.Currency); !d.TaxIn {
				g.Total += t
			}
			g.Taxes = append(g.Taxes, quoteTax{rate, t})
		}
		slices.SortFunc(g.Taxes, func(a, b quoteTax) int { return int(math.Copysign(1, a.Rate-b.Rate)) })
		g.Total = roundIn(g.Total, d.Currency)
		off -= g.Net - g.Off
		x.Total += g.Total
		switch g.Every {
		case "month":
			x.Month = g.Total
			x.Value += 12 * g.Total
		case "year":
			x.Year = g.Total
			x.Value += g.Total
		default:
			x.Value += g.Total
		}
		x.Groups = append(x.Groups, g)
	}
	x.Total, x.Value = roundIn(x.Total, d.Currency), roundIn(x.Value, d.Currency)
	if off += list; list > 0 && off > 0 {
		x.Off = math.Round(off/list*10000) / 100
	}
	return x
}

// now is what the customer pays after accepting.
func (d *quoteDoc) now(x quoteSums) float64 {
	switch d.Pay {
	case "full":
		return x.Total
	case "part":
		return roundIn(x.Total*d.Share/100, d.Currency)
	}
	return 0
}

// check cleans the lines of a quote.
func (d *quoteDoc) check() error {
	if d.Currency = strings.ToUpper(strings.TrimSpace(d.Currency)); !curCode.MatchString(d.Currency) {
		return badField("currency", "Use the three letters, for example PKR.")
	}
	if len(d.Items) > 200 {
		return badField("items", "At most 200 lines.")
	}
	seen := map[string]bool{}
	for k := range d.Items {
		i := &d.Items[k]
		if i.Name = cutRunes(strings.TrimSpace(clean(i.Name)), 300); i.ID == "" || len(i.ID) > 20 || seen[i.ID] {
			i.ID = secure.Token(5)
		}
		seen[i.ID] = true
		where := fmt.Sprintf("Line %d: ", k+1)
		if i.Kind == "head" {
			if *i = (quoteItem{ID: i.ID, Kind: "head", Name: i.Name}); i.Name == "" {
				return badField("items", where+"write the heading.")
			}
			continue
		}
		i.Kind, i.Unit, i.Text = "", cutRunes(strings.TrimSpace(i.Unit), 30), cutRunes(strings.TrimSpace(i.Text), 2000)
		switch {
		case i.Name == "":
			return badField("items", where+"it needs a name.")
		case !(i.Qty > 0) || i.Qty > 1e7:
			return badField("items", where+"enter a quantity above 0.")
		case !(math.Abs(i.Price) <= 1e11):
			return badField("items", where+"enter a price.")
		case !(i.Off >= 0 && i.Off <= 100):
			return badField("items", where+"the discount is from 0 to 100%.")
		case i.Tax != nil && !(*i.Tax >= 0 && *i.Tax <= 100):
			return badField("items", where+"the tax is from 0 to 100%.")
		case i.Every != "" && i.Every != "month" && i.Every != "year":
			return badField("items", where+"choose one time, every month or every year.")
		case i.Min < 0 || i.Max < 0 || i.Max > 0 && i.Max < i.Min:
			return badField("items", where+"the largest quantity is smaller than the smallest.")
		}
		if i.Option {
			// what the customer may leave out
		} else {
			i.On = false
		}
		if !i.Change {
			i.Min, i.Max = 0, 0
		}
	}
	if x := d.sums(); x.Total < 0 {
		return badField("items", "The total is below 0.")
	} else if x.Value > 1e11 {
		return badField("items", "The total is too high.")
	}
	return nil
}

// choose writes down what the customer picked.
func (d *quoteDoc) choose(f url.Values) {
	d.Items = slices.Clone(d.Items)
	for k := range d.Items {
		i := &d.Items[k]
		if i.Kind != "" {
			continue
		}
		if i.Option {
			i.On = f.Get("on_"+i.ID) != ""
		}
		if v, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(f.Get("qty_"+i.ID)), ",", "."), 64); i.Change && err == nil && !math.IsNaN(v) {
			lo, hi := i.Min, i.Max
			if lo <= 0 {
				lo = math.Min(1, i.Qty)
			}
			if hi <= 0 {
				hi = 1e6
			}
			i.Qty = math.Round(math.Max(lo, math.Min(hi, v))*1000) / 1000
			if p, ok := pricing.At(i.Steps, i.Qty); ok {
				i.Price, i.List = p, &p
			}
		}
	}
}

func (d *quoteDoc) fill(t string, x quoteSums, link, company string) string {
	valid := d.Valid
	if v, err := time.Parse("2006-01-02", d.Valid); err == nil {
		valid = dateIn(v, d.Lang)
	}
	if valid == "" { // the sentence about the last day goes away with its day
		for _, s := range []string{" It is valid until {{valid}}.", " یہ {{valid}} تک قابل قبول ہے۔", " وهو صالح حتى {{valid}}.", " Es válido hasta el {{valid}}.", " Il est valable jusqu’au {{valid}}."} {
			t = strings.ReplaceAll(t, s, "")
		}
	}
	name := d.To.Name
	if d.To.Name == "" {
		name = d.To.Org
	}
	return strings.TrimSpace(strings.NewReplacer("{{number}}", d.Number, "{{title}}", d.Title, "{{total}}", cash(x.Total, d.Currency), "{{valid}}", valid, "{{name}}", name, "{{sender}}", first(d.Sender.Name, d.Seller.Name), "{{company}}", first(company, d.Seller.Name), "{{link}}", link).Replace(t))
}

func (d *quoteDoc) hash() string {
	b, _ := json.Marshal(d)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// print is what an approval and "changed since it was sent" look at: everything that is part of the offer.
func (d *quoteDoc) print() string {
	c := *d
	c.Date, c.Number, c.Agree, c.Seller, c.To, c.Sender = "", "", "", quoteSide{}, quoteSide{}, quoteSide{}
	c.Items = slices.Clone(d.Items)
	for k := range c.Items {
		c.Items[k].List, c.Items[k].ListID = nil, 0
	}
	return c.hash()[:32]
}

// ── reading ──

type salesQuote struct {
	ID, Company                                            int64
	Code, Title, Status, Currency, Lang, Intro, Terms, Pay string
	Number, Version                                        int
	Contact, Deal, Owner                                   *int64
	Items, Doc                                             []byte
	Discount, Tax, Share, Total, Paid                      float64
	TaxIn, Sign                                            bool
	Valid                                                  *time.Time
	ToEmail, Approved, Reason, ReasonNote                  string
	Signer, Role, IP, Device, Seal                         string
	Signature                                              []byte
	SentAt, OpenedAt, AnsweredAt                           *time.Time
	ByHand                                                 bool
	Today                                                  time.Time
}

const quoteCols = `SELECT q.id,q.company_id,q.code,q.title,q.status,q.currency,q.lang,q.intro,q.terms,q.pay,q.number,q.version,q.contact_id,q.deal_id,q.owner_id,q.items,q.doc,q.discount::float8,q.tax::float8,q.pay_share::float8,q.total::float8,q.paid::float8,q.tax_in,q.sign,q.valid_until::timestamp,
	q.to_email,q.approved_hash,q.reason,q.reason_note,q.signer,q.signer_role,q.signer_ip,q.signer_device,q.seal,q.signature,q.sent_at,q.opened_at,q.answered_at,q.by_hand,(now() AT TIME ZONE c.timezone)::date::timestamp FROM quotes q JOIN companies c ON c.id=q.company_id WHERE `

func readQuote(ctx context.Context, q db.Querier, where string, args ...any) (*salesQuote, error) {
	rows, err := q.Query(ctx, quoteCols+where, args...)
	if err != nil {
		return nil, err
	}
	x, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[salesQuote])
	return &x, err
}

func (s *Server) ownQuote(r *http.Request, id *Ident) (*salesQuote, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	q, err := readQuote(r.Context(), s.DB.Sys, "q.id=$1 AND q.company_id=$2", n, id.Company)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound()
	}
	return q, err
}

func (q *salesQuote) late() bool { return q.Valid != nil && q.Valid.Before(q.Today) }

func (s *Server) quoteURL(q *salesQuote) string { return s.site(q.Company) + "/quote/" + q.Code }

// lookKey opens a quote for the team: also a draft, and without counting as a visit.
func (s *Server) lookKey(q *salesQuote) string {
	return secure.HMACHex(hex.EncodeToString(s.Box.Derive("quote-look")), []byte(q.Code))[:24]
}

type quoteSetup struct {
	Prefix      string   `json:"prefix"`
	ValidDays   int      `json:"valid_days"`
	Lang        string   `json:"lang"`
	Currency    string   `json:"currency"`
	Intro       string   `json:"intro"`
	Terms       string   `json:"terms"`
	Tax         float64  `json:"tax"`
	TaxIn       bool     `json:"tax_in"`
	TaxName     string   `json:"tax_name"`
	Pay         string   `json:"pay"`
	Share       float64  `json:"pay_share"`
	Sign        bool     `json:"sign"`
	Agree       string   `json:"agree"`
	MaxOff      *float64 `json:"max_discount"`
	Remind      []int32  `json:"remind_days"`
	Before      int      `json:"remind_before"`
	WinDeal     bool     `json:"win_deal"`
	SellName    string   `json:"seller_name"`
	SellAddress string   `json:"seller_address"`
	SellTax     string   `json:"seller_tax"`
	SellEmail   string   `json:"seller_email"`
	SellPhone   string   `json:"seller_phone"`
}

func (s *Server) quoteSetup(ctx context.Context, company int64) (*quoteSetup, error) {
	q := `SELECT prefix,valid_days,lang,coalesce(nullif(currency,''),nullif(c.settings->>'currency',''),'USD'),intro,terms,tax::float8,tax_in,tax_name,pay,pay_share::float8,sign,agree,max_discount::float8,remind_days,remind_before,win_deal,seller_name,seller_address,seller_tax,seller_email,seller_phone
		FROM quote_setup u JOIN companies c ON c.id=u.company_id WHERE u.company_id=$1`
	for range 2 {
		rows, err := s.DB.Sys.Query(ctx, q, company)
		if err != nil {
			return nil, err
		}
		u, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[quoteSetup])
		if !errors.Is(err, pgx.ErrNoRows) {
			return &u, err
		}
		if _, err = s.DB.Sys.Exec(ctx, "INSERT INTO quote_setup(company_id) VALUES($1) ON CONFLICT DO NOTHING", company); err != nil {
			return nil, err
		}
	}
	return nil, notFound()
}

func (s *Server) quoteNo(u *quoteSetup, n int) string { return u.Prefix + strconv.Itoa(n) }

// build makes the text of a quote from the row, the contact and the settings.
func (s *Server) buildQuote(ctx context.Context, q *salesQuote) (*quoteDoc, *quoteSetup, error) {
	u, err := s.quoteSetup(ctx, q.Company)
	if err != nil {
		return nil, nil, err
	}
	d := &quoteDoc{Number: s.quoteNo(u, q.Number), Title: q.Title, Lang: q.Lang, Currency: q.Currency, Intro: q.Intro, Terms: q.Terms, Discount: q.Discount, Tax: q.Tax, TaxIn: q.TaxIn, TaxName: u.TaxName, Date: q.Today.Format("2006-01-02"),
		Pay: q.Pay, Share: q.Share, Sign: q.Sign, Agree: u.Agree, Seller: quoteSide{Name: first(u.SellName, s.brand(ctx, q.Company).Customer), Address: u.SellAddress, Tax: u.SellTax, Email: u.SellEmail, Phone: u.SellPhone}}
	if q.Number == 0 {
		d.Number = u.Prefix + "…"
	}
	if q.Valid != nil {
		d.Valid = q.Valid.Format("2006-01-02")
	}
	if err = json.Unmarshal(q.Items, &d.Items); err != nil {
		return nil, nil, badField("items", "The items are not in the right format.")
	}
	if d.Items == nil {
		d.Items = []quoteItem{}
	}
	return d, u, s.sides(ctx, d, q.Company, q.Contact, q.Owner)
}

// sides fills in for whom the paper is and who wrote it.
func (s *Server) sides(ctx context.Context, d *quoteDoc, company int64, contact, owner *int64) error {
	if contact != nil {
		if err := s.DB.Sys.QueryRow(ctx, "SELECT k.name,coalesce(o.name,k.organization),coalesce(nullif(concat_ws(', ',nullif(k.address,''),nullif(k.city,'')),''),concat_ws(', ',nullif(o.address,''),nullif(o.city,'')),''),k.email,k.phone FROM contacts k LEFT JOIN organizations o ON o.id=k.org_id WHERE k.id=$1 AND k.company_id=$2", *contact, company).
			Scan(&d.To.Name, &d.To.Org, &d.To.Address, &d.To.Email, &d.To.Phone); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	if owner != nil {
		s.DB.Sys.QueryRow(ctx, "SELECT name,email FROM users WHERE id=$1 AND company_id=$2", *owner, company).Scan(&d.Sender.Name, &d.Sender.Email)
	}
	return nil
}

// shown is what the customer sees: the text that was sent.
func (q *salesQuote) shown() (*quoteDoc, error) {
	d := &quoteDoc{}
	if q.Doc == nil {
		return nil, notFound()
	}
	return d, json.Unmarshal(q.Doc, d)
}

func (s *Server) quoteLog(ctx context.Context, q interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, x *salesQuote, kind string, user int64, who, note string) error {
	_, err := q.Exec(ctx, "INSERT INTO quote_events(company_id,quote_id,kind,user_id,who,note,version) VALUES($1,$2,$3,$4,$5,$6,$7)", x.Company, x.ID, kind, null(user), cutRunes(who, 200), cutRunes(note, 3000), x.Version)
	return err
}

func (s *Server) quoteEmit(ctx context.Context, q *salesQuote, ev string, more M) {
	d, err := q.shown()
	if err != nil {
		return
	}
	x := d.sums()
	m := M{"id": q.ID, "quote_id": q.ID, "number": d.Number, "title": d.Title, "total": x.Total, "monthly": x.Month, "yearly": x.Year, "currency": d.Currency, "contact_id": q.Contact, "deal_id": q.Deal, "name": d.To.Name, "email": first(q.ToEmail, d.To.Email), "phone": d.To.Phone, "url": s.quoteURL(q)}
	for k, v := range more {
		m[k] = v
	}
	s.Emit(q.Company, ev, m)
}

// tellQuote writes to the person who looks after the quote, or to everybody who may change quotes.
func (s *Server) tellQuote(ctx context.Context, q *salesQuote, text string) {
	s.changed("quotes", q.Company)
	path := "/quotes/" + itoa(q.ID)
	if q.Owner != nil {
		s.tellPeople(ctx, q.Company, []int64{*q.Owner}, "quote", text, "Open the quote", path)
		return
	}
	s.Hub.ToPerm(q.Company, "deals.edit", "notice", M{"text": text, "path": path})
}

// ── sending ──

type quoteSend struct {
	Way     string `json:"way"` // email, sms, chat, link
	To      string `json:"to"`
	CC      string `json:"cc"`
	Subject string `json:"subject"`
	Text    string `json:"text"`
}

func (s *Server) quoteNeeds(u *quoteSetup, q *salesQuote, d *quoteDoc, may bool) bool {
	return u.MaxOff != nil && !may && d.sums().Off > *u.MaxOff && q.Approved != d.print()
}

func (s *Server) sendQuote(ctx context.Context, q *salesQuote, in quoteSend, user int64, name string, may bool) error {
	if q.Status == "accepted" {
		return conflict("The customer has accepted this quote. Make a copy to offer something new.")
	}
	d, u, err := s.buildQuote(ctx, q)
	if err != nil {
		return err
	}
	if err = d.check(); err != nil {
		return err
	}
	if !slices.ContainsFunc(d.Items, func(i quoteItem) bool { return i.Kind == "" }) {
		return badField("items", "Add at least one line.")
	}
	if q.late() {
		return badField("valid_until", "The last day is over. Choose a later one.")
	}
	if s.quoteNeeds(u, q, d, may) {
		return &Err{409, "approval", fmt.Sprintf("Discounts above %s%% need an approval. This quote has %s%%.", num2(*u.MaxOff), num2(d.sums().Off)), ""}
	}
	link, company := s.quoteURL(q), s.brand(ctx, q.Company).Customer
	x := d.sums()
	var chat int64
	switch in.Way {
	case "email":
		if in.To = first(strings.TrimSpace(in.To), d.To.Email); !goodMail(in.To) {
			return badField("to", "Enter a full email address.")
		}
		if in.Subject = d.fill(first(strings.TrimSpace(in.Subject), d.t("m_send")), x, link, company); len(in.Subject) > 300 || len(in.Text) > 10000 {
			return badField("text", "The text is too long.")
		}
		in.Text = d.fill(first(strings.TrimSpace(in.Text), d.t("m_send_t")), x, link, company)
	case "sms":
		in.To = first(strings.TrimSpace(in.To), d.To.Phone)
		if in.Text = d.fill(first(strings.TrimSpace(in.Text), d.t("sms")), x, link, company); !strings.Contains(in.Text, link) {
			in.Text += "\n" + link
		}
	case "chat":
		if q.Contact == nil || s.DB.Sys.QueryRow(ctx, "SELECT id FROM conversations WHERE company_id=$1 AND contact_id=$2 AND kind='dm' ORDER BY last_at DESC LIMIT 1", q.Company, *q.Contact).Scan(&chat) != nil {
			return conflict("This contact has no conversation yet.")
		}
		if in.Text = d.fill(first(strings.TrimSpace(in.Text), d.t("sms")), x, link, company); !strings.Contains(in.Text, link) {
			in.Text += "\n" + link
		}
	case "link", "api":
	default:
		return badField("way", "Choose email, sms, chat or link.")
	}
	// First the text that the customer will see, then the message. A message that fails puts the old text back.
	same := q.Doc != nil && q.Status == "sent"
	if same {
		old, e := q.shown()
		same = e == nil && old.print() == d.print()
		if same {
			d.Date = old.Date
		}
	}
	v := q.Version
	if !same {
		v++
	}
	b, _ := json.Marshal(d)
	err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		t, err := tx.Exec(ctx, `UPDATE quotes SET doc=$2,doc_hash=$3,version=$4,status='sent',sent_at=now(),sent_by=$5,to_email=CASE WHEN $6<>'' THEN $6 ELSE to_email END,reminded=0,reminded_at=NULL,end_told=false,asked_at=NULL,asked_by=NULL,answered_at=NULL,reason='',reason_note='',updated_at=now(),opened_at=CASE WHEN $7 THEN opened_at END
			WHERE id=$1 AND status<>'accepted'`, q.ID, string(b), d.print(), v, null(user), map[bool]string{true: in.To}[in.Way == "email"], same)
		if err != nil {
			return err
		} else if t.RowsAffected() == 0 {
			return conflict("The customer has accepted this quote in the meantime.")
		}
		if !same {
			if _, err = tx.Exec(ctx, "INSERT INTO quote_versions(quote_id,version,company_id,doc,total,user_id) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT (quote_id,version) DO NOTHING", q.ID, v, q.Company, string(b), x.Total, null(user)); err != nil {
				return err
			}
		}
		if _, err = tx.Exec(ctx, "UPDATE quotes SET total=$2,value=$3,monthly=$4,yearly=$5 WHERE id=$1", q.ID, x.Total, x.Value, x.Month, x.Year); err != nil {
			return err
		}
		switch in.Way {
		case "email":
			m := outMail{Company: q.Company, Kind: "quote", To: in.To, By: user, Contact: deref(q.Contact), Deal: deref(q.Deal), Subject: in.Subject, Text: in.Text, Button: d.t("m_open"), Link: link, Reply: d.Sender.Email, FromName: d.Sender.Name}
			for _, c := range strings.FieldsFunc(in.CC, func(c rune) bool { return c == ',' || c == ';' || c == ' ' }) {
				if !goodMail(c) || len(m.CC) >= 5 {
					return badField("cc", "Enter at most 5 full email addresses.")
				}
				m.CC = append(m.CC, c)
			}
			err = s.mail(ctx, m)
			if errors.Is(err, errNoMail) {
				return conflict("Your company cannot send email yet. Connect an email account, or copy the link.")
			} else if errors.Is(err, errBlocked) {
				return badField("to", upper(err.Error())+".")
			}
		case "sms":
			_, err = s.sendSMS(ctx, outSMS{Company: q.Company, Phone: in.To, Text: in.Text, Source: "quote", Contact: deref(q.Contact), User: user})
			if errors.Is(err, errNoSMS) {
				return conflict("Your company has no SMS service yet.")
			}
		case "chat":
			err = s.chatSay(ctx, chat, in.Text)
		}
		return err
	})
	if err != nil {
		return err
	}
	if q, err = readQuote(ctx, s.DB.Sys, "q.id=$1", q.ID); err != nil {
		return err
	}
	note := map[string]string{"email": in.To, "sms": in.To}[in.Way]
	s.quoteLog(ctx, s.DB.Sys, q, "sent_"+in.Way, user, name, note)
	s.quoteEmit(ctx, q, "quote.sent", M{"way": in.Way})
	s.changed("quotes", q.Company)
	return nil
}

func num2(v float64) string { return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64) }

// ── the answer of the customer ──

type quoteYes struct {
	Name, Role, IP, Device string
	Signature              []byte
	Version                int
	ByHand                 bool
	User                   int64
	Note                   string
	Choice                 url.Values
}

func (s *Server) acceptQuote(ctx context.Context, id int64, in quoteYes) (*salesQuote, error) {
	var q *salesQuote
	var won M
	var u *quoteSetup
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) (err error) {
		if _, err = tx.Exec(ctx, "SELECT 1 FROM quotes WHERE id=$1 FOR UPDATE", id); err != nil {
			return err
		}
		if q, err = readQuote(ctx, tx, "q.id=$1", id); err != nil {
			return err
		}
		if q.Status != "sent" {
			return &Err{409, "closed", "This quote cannot be accepted any more.", ""}
		}
		if q.late() && !in.ByHand {
			return &Err{409, "late", "This quote is no longer valid.", ""}
		}
		d, err := q.shown()
		if err != nil {
			return err
		}
		if in.Version != q.Version && !in.ByHand {
			return &Err{409, "changed", d.t("changed"), ""}
		}
		if u, err = s.quoteSetup(ctx, q.Company); err != nil {
			return err
		}
		if in.Choice != nil {
			d.choose(in.Choice)
		}
		x := d.sums()
		b, _ := json.Marshal(d)
		at := time.Now().UTC().Truncate(time.Second)
		pic := sha256.Sum256(in.Signature)
		seal := sha256.Sum256([]byte(string(b) + "\n" + in.Name + "\n" + in.Role + "\n" + at.Format(time.RFC3339) + "\n" + in.IP + "\n" + hex.EncodeToString(pic[:])))
		if _, err = tx.Exec(ctx, `UPDATE quotes SET status='accepted',doc=$2,items=$3,total=$4,value=$5,monthly=$6,yearly=$7,answered_at=$8,signer=$9,signer_role=$10,signature=$11,signer_ip=$12,signer_device=$13,seal=$14,by_hand=$15,opened_at=CASE WHEN $15 THEN opened_at ELSE coalesce(opened_at,now()) END,updated_at=now() WHERE id=$1`,
			id, string(b), mustJSON(d.Items), x.Total, x.Value, x.Month, x.Year, at, cutRunes(in.Name, 200), cutRunes(in.Role, 200), in.Signature, in.IP, cutRunes(in.Device, 300), hex.EncodeToString(seal[:]), in.ByHand); err != nil {
			return err
		}
		if q.Deal != nil {
			var title string
			var contact *int64
			e := tx.QueryRow(ctx, `UPDATE deals d SET amount=$2,currency=$3,updated_at=now(),stage_id=CASE WHEN $4 AND s.kind='open' THEN coalesce((SELECT w.id FROM stages w WHERE w.pipeline_id=s.pipeline_id AND w.company_id=d.company_id AND w.kind='won' ORDER BY w.position LIMIT 1),d.stage_id) ELSE d.stage_id END
				FROM stages s WHERE d.id=$1 AND s.id=d.stage_id RETURNING d.title,d.contact_id`, *q.Deal, x.Value, d.Currency, u.WinDeal).Scan(&title, &contact)
			if e != nil && !errors.Is(e, pgx.ErrNoRows) {
				return e
			}
			if e == nil && u.WinDeal {
				won = M{"id": *q.Deal, "title": title, "amount": x.Value, "contact_id": contact}
			}
		}
		return s.quoteLog(ctx, tx, q, map[bool]string{true: "accepted_hand", false: "accepted"}[in.ByHand], in.User, in.Name, in.Note)
	})
	if err != nil {
		return nil, err
	}
	if q, err = readQuote(ctx, s.DB.Sys, "q.id=$1", id); err != nil {
		return nil, err
	}
	d, err := q.shown()
	if err != nil {
		return nil, err
	}
	s.quoteEmit(ctx, q, "quote.accepted", M{"signer": q.Signer, "by_hand": q.ByHand})
	if won != nil {
		s.Emit(q.Company, "deal.won", won)
		s.changed("deals", q.Company)
	}
	if !in.ByHand {
		s.tellQuote(ctx, q, fmt.Sprintf("%s accepted the quote %s: %s", first(q.Signer, d.To.Name, "The customer"), d.Number, cash(q.Total, d.Currency)))
	}
	s.changed("quotes", q.Company)
	s.billsOfQuote(ctx, q, d, in.User)
	if to := first(q.ToEmail, d.To.Email); to != "" && !in.ByHand {
		x, link := d.sums(), s.quoteURL(q)
		m := outMail{Company: q.Company, Kind: "quote", To: to, Contact: deref(q.Contact), Deal: deref(q.Deal), Once: fmt.Sprintf("quote-done-%d-%d", q.ID, q.Version), Subject: d.fill(d.t("m_done"), x, link, ""), Text: d.fill(d.t("m_done_t"), x, link, ""), Button: d.t("m_open"), Link: link, Reply: d.Sender.Email}
		if d.plain() {
			if f, e := s.quotePDF(ctx, q, d); e == nil {
				m.Attach = []mailData{{fileWord(d.Number) + ".pdf", "application/pdf", f}}
			} else {
				slog.Error("quote file", "quote", q.ID, "err", e)
			}
		}
		if e := s.mail(ctx, m); e != nil && !errors.Is(e, errNoMail) {
			slog.Info("quote copy", "quote", q.ID, "err", e)
		}
	}
	return q, nil
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func fileWord(t string) string {
	return strings.Map(func(c rune) rune {
		if c < 33 || c > 126 || strings.ContainsRune(`"\/`, c) {
			return '-'
		}
		return c
	}, t)
}

var quoteReasons = []string{"price", "time", "other", "need", "else"}

func (s *Server) declineQuote(ctx context.Context, q *salesQuote, reason, note string, user int64, who string) error {
	if !slices.Contains(quoteReasons, reason) {
		reason = "else"
	}
	t, err := s.DB.Sys.Exec(ctx, "UPDATE quotes SET status='declined',answered_at=now(),reason=$2,reason_note=$3,by_hand=$4,updated_at=now() WHERE id=$1 AND status='sent'", q.ID, reason, cutRunes(strings.TrimSpace(note), 2000), user != 0)
	if err != nil {
		return err
	} else if t.RowsAffected() == 0 {
		return conflict("This quote has an answer already.")
	}
	s.quoteLog(ctx, s.DB.Sys, q, "declined", user, who, note)
	s.quoteEmit(ctx, q, "quote.declined", M{"reason": reason, "note": note})
	if d, e := q.shown(); e == nil && user == 0 {
		s.tellQuote(ctx, q, fmt.Sprintf("%s declined the quote %s (%s)", first(d.To.Name, "The customer"), d.Number, strings.ToLower(quoteWords["en"]["r_"+reason])))
	}
	s.changed("quotes", q.Company)
	return nil
}

// quotePayment finds the open payment of an accepted quote, or makes it.
func (s *Server) quotePayment(ctx context.Context, q *salesQuote, d *quoteDoc) (*payment, error) {
	left := roundIn(d.now(d.sums())-q.Paid, d.Currency)
	if q.Status != "accepted" || left <= 0 {
		return nil, conflict("There is nothing to pay.")
	}
	if p, err := s.paymentBy(ctx, "p.quote_id=$1 AND p.status IN ('open','check') ORDER BY p.id DESC LIMIT 1", q.ID); err == nil && (p.Status == "check" || sameSum(p.Amount, left)) {
		return p, nil
	}
	s.DB.Sys.Exec(ctx, "UPDATE payments SET status='cancelled' WHERE quote_id=$1 AND status='open'", q.ID)
	return s.newPayment(ctx, q.Company, deref(q.Owner), payAsk{Quote: q.ID, Contact: deref(q.Contact), Amount: left, Currency: d.Currency, About: d.Number + ", " + d.Title, Name: first(d.To.Name, q.Signer), Phone: d.To.Phone, Email: first(q.ToEmail, d.To.Email)})
}

func (s *Server) quotePaid(ctx context.Context, id int64, p *payment) {
	if _, err := s.DB.Sys.Exec(ctx, "UPDATE quotes SET paid=paid+$2,updated_at=now() WHERE id=$1", id, p.Amount); err != nil {
		slog.Error("quote paid", "quote", id, "err", err)
		return
	}
	q, err := readQuote(ctx, s.DB.Sys, "q.id=$1", id)
	if err != nil {
		return
	}
	s.quoteLog(ctx, s.DB.Sys, q, "paid", 0, p.Name, p.sum())
	s.billOfQuotePaid(ctx, id, p, p.Amount)
	s.quoteEmit(ctx, q, "quote.paid", M{"paid": p.Amount})
	if d, e := q.shown(); e == nil {
		s.tellQuote(ctx, q, "The quote "+d.Number+" is paid: "+p.sum())
	}
}

// ── what happens with time ──

func (s *Server) quoteTick(ctx context.Context) {
	take := func(q string) (l []int64) {
		rows, err := s.DB.Sys.Query(ctx, q)
		if err == nil {
			l, err = pgx.CollectRows(rows, pgx.RowTo[int64])
		}
		if err != nil && ctx.Err() == nil {
			slog.Error("quotes", "err", err)
		}
		return l
	}
	const live = " AND c.status<>'suspended' AND 'crm'=ANY(c.modules)"
	for _, n := range take("UPDATE quotes q SET status='expired',updated_at=now() FROM companies c WHERE c.id=q.company_id AND q.status='sent' AND q.valid_until<(now() AT TIME ZONE c.timezone)::date RETURNING q.id") {
		if q, err := readQuote(ctx, s.DB.Sys, "q.id=$1", n); err == nil {
			s.quoteLog(ctx, s.DB.Sys, q, "expired", 0, "", "")
			s.quoteEmit(ctx, q, "quote.expired", nil)
			if d, e := q.shown(); e == nil {
				s.tellQuote(ctx, q, "The quote "+d.Number+" for "+first(d.To.Name, "a customer")+" ran out without an answer")
			}
		}
	}
	// Reminders go out in the daytime of the company, one a day at most, and stop as soon as there is an answer.
	const day = " AND q.status='sent' AND q.to_email<>'' AND extract(hour FROM now() AT TIME ZONE c.timezone) BETWEEN 9 AND 18 AND (q.reminded_at IS NULL OR q.reminded_at<now()-interval '20 hours')" + live
	remind := func(l []int64, kind string) {
		for _, n := range l {
			q, err := readQuote(ctx, s.DB.Sys, "q.id=$1", n)
			if err != nil {
				continue
			}
			d, err := q.shown()
			if err != nil {
				continue
			}
			x, link := d.sums(), s.quoteURL(q)
			if err = s.mail(ctx, outMail{Company: q.Company, Kind: "quote", To: q.ToEmail, Contact: deref(q.Contact), Deal: deref(q.Deal), Subject: d.fill(d.t(kind), x, link, ""), Text: d.fill(d.t(kind+"_t"), x, link, ""), Button: d.t("m_open"), Link: link, Reply: d.Sender.Email, FromName: d.Sender.Name}); err != nil {
				slog.Info("quote reminder", "quote", n, "err", err)
				continue
			}
			s.quoteLog(ctx, s.DB.Sys, q, "reminded", 0, "", q.ToEmail)
			s.changed("quotes", q.Company)
		}
	}
	remind(take("UPDATE quotes q SET end_told=true,reminded_at=now() FROM companies c,quote_setup u WHERE c.id=q.company_id AND u.company_id=c.id AND u.remind_before>0 AND NOT q.end_told AND q.valid_until-(now() AT TIME ZONE c.timezone)::date<=u.remind_before AND q.sent_at<now()-interval '20 hours'"+day+" RETURNING q.id"), "m_end")
	remind(take("UPDATE quotes q SET reminded=q.reminded+1,reminded_at=now() FROM companies c,quote_setup u WHERE c.id=q.company_id AND u.company_id=c.id AND q.sent_at+make_interval(days=>u.remind_days[q.reminded+1])<now()"+day+" RETURNING q.id"), "m_remind")
}

// ── the page of the customer ──

//go:embed quote.html bill.html
var quoteFiles embed.FS

//go:embed paper.css
var paperCSS string // quotes and invoices look like the same paper
var billTmpl = template.Must(template.New("bill.html").ParseFS(quoteFiles, "bill.html"))
var quoteTmpl = template.Must(template.New("quote.html").ParseFS(quoteFiles, "quote.html"))

type quoteLine struct {
	quoteItem
	PriceT, SumT, QtyT, OffT, EveryT string
	StepsT                           []string
}

// quoteView is what the page and the file show.
func (d *quoteDoc) view() M {
	x := d.sums()
	lines := []quoteLine{}
	for _, i := range d.Items {
		l := quoteLine{quoteItem: i}
		if i.Kind == "" {
			l.PriceT, l.SumT, l.QtyT = cash(i.Price, d.Currency), cash(x.Lines[i.ID], d.Currency), num2(i.Qty)
			if i.Off > 0 {
				l.OffT = num2(i.Off) + "% " + d.t("off")
			}
			if i.Every != "" {
				l.EveryT = d.t(i.Every)
			}
			for _, x := range i.Steps {
				l.StepsT = append(l.StepsT, num2(max(x.From, 1))+"+ : "+cash(x.Price, d.Currency))
			}
		}
		lines = append(lines, l)
	}
	groups := []M{}
	for _, g := range x.Groups {
		m := M{"Name": map[string]string{"month": d.t("m_total"), "year": d.t("y_total")}[g.Every], "Total": cash(g.Total, d.Currency), "Every": g.Every}
		if m["Name"] == "" {
			m["Name"] = d.t("total")
		}
		rows := [][2]string{}
		if g.Off > 0 || len(g.Taxes) > 0 && !d.TaxIn {
			rows = append(rows, [2]string{d.t("subtotal"), cash(g.Net, d.Currency)})
		}
		if g.Off > 0 {
			rows = append(rows, [2]string{d.t("discount") + " " + num2(d.Discount) + "%", "−" + cash(g.Off, d.Currency)})
		}
		for _, t := range g.Taxes {
			n := first(d.TaxName, d.t("tax")) + " " + num2(t.Rate) + "%"
			if d.TaxIn {
				n = d.t("tax_in") + " " + n
			}
			rows = append(rows, [2]string{n, cash(t.Sum, d.Currency)})
		}
		m["Rows"] = rows
		groups = append(groups, m)
	}
	v := M{"D": d, "Lines": lines, "Groups": groups, "Sums": x, "Total": cash(x.Total, d.Currency), "Many": len(groups) > 1, "CSS": template.CSS(paperCSS), "RTL": rtlLang(d.Lang), "Date": d.Date, "Valid": ""}
	for k, f := range map[string]string{"Date": d.Date, "Valid": d.Valid} {
		if t, err := time.Parse("2006-01-02", f); err == nil {
			v[k] = dateIn(t, d.Lang)
		}
	}
	if n := d.now(x); n > 0 {
		k := "pay"
		if d.Pay == "part" {
			k = "pay_part"
		}
		v["Now"] = strings.ReplaceAll(d.t(k), "{{sum}}", cash(n, d.Currency))
	}
	return v
}

func (s *Server) quoteHTML(ctx context.Context, q *salesQuote, d *quoteDoc, more M) (M, error) {
	v := d.view()
	v["Q"], v["T"], v["Look"], v["Preview"], v["Open"], v["Bad"], v["Done"] = q, quoteWords[first(d.Lang, "en")], s.brand(ctx, q.Company).page(), false, q.Status == "sent" && !q.late(), "", ""
	v["Late"] = q.Status == "expired" || q.Status == "sent" && q.late()
	v["Reasons"], v["Plain"], v["Act"], v["LookKey"] = quoteReasons, d.plain(), "", s.lookKey(q)
	if len(d.Items) == 0 {
		v["Open"] = false
	}
	if q.Status == "accepted" {
		if q.Signature != nil {
			v["Signature"] = template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(q.Signature))
		}
		if q.AnsweredAt != nil {
			v["SignedOn"] = dateIn(*q.AnsweredAt, d.Lang) + ", " + q.AnsweredAt.UTC().Format("15:04") + " UTC"
		}
		if n := roundIn(d.now(d.sums())-q.Paid, d.Currency); n > 0 {
			if l, err := s.ways(ctx, q.Company, []int64{}, d.Currency); err == nil && len(l) > 0 {
				k := "pay"
				if d.Pay == "part" {
					k = "pay_part"
				}
				v["PayNow"] = strings.ReplaceAll(d.t(k), "{{sum}}", cash(n, d.Currency))
			}
		}
		if q.Paid > 0 {
			v["Paid"] = cash(q.Paid, d.Currency)
		}
	}
	if q.ID != 0 {
		rows, err := s.maps(ctx, "SELECT kind,who,note FROM quote_events WHERE quote_id=$1 AND kind IN ('question','answer') ORDER BY id", q.ID)
		if err != nil {
			return nil, err
		}
		v["Talk"] = rows
	}
	for k, x := range more {
		v[k] = x
	}
	return v, nil
}

func (s *Server) quoteShow(w http.ResponseWriter, r *http.Request, q *salesQuote, d *quoteDoc, more M) error {
	v, err := s.quoteHTML(r.Context(), q, d, more)
	if err != nil {
		return err
	}
	nonce, h := secure.Token(16), w.Header()
	v["Nonce"] = nonce
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; script-src 'nonce-"+nonce+"'; connect-src 'self'; form-action 'self'; frame-ancestors 'self'; base-uri 'none'")
	var b bytes.Buffer
	if err = quoteTmpl.Execute(&b, v); err != nil {
		return err
	}
	if v["Bad"] != "" {
		w.WriteHeader(409)
	}
	_, err = w.Write(b.Bytes())
	return err
}

func (s *Server) quotePublic() {
	open := func(f func(w http.ResponseWriter, r *http.Request, q *salesQuote, d *quoteDoc, look bool) error) func(http.ResponseWriter, *http.Request) error {
		return func(w http.ResponseWriter, r *http.Request) error {
			ctx := r.Context()
			q, err := readQuote(ctx, s.DB.Sys, "q.code=$1 AND c.status<>'suspended' AND 'crm'=ANY(c.modules)", r.PathValue("code"))
			gone := func() error {
				w.Header().Set("X-Robots-Tag", "noindex")
				http.Error(w, "This link does not exist.", 404)
				return nil
			}
			if err != nil {
				return gone()
			}
			look := secure.Equal(r.URL.Query().Get("look"), s.lookKey(q))
			d, err := q.shown()
			if look && q.Status != "accepted" { // the team sees the newest text
				d, _, err = s.buildQuote(ctx, q)
			}
			if err != nil {
				return gone()
			}
			r.Body = http.MaxBytesReader(w, r.Body, 1<<19)
			return f(w, r, q, d, look)
		}
	}
	s.public("GET /quote/{code}", open(func(w http.ResponseWriter, r *http.Request, q *salesQuote, d *quoteDoc, look bool) error {
		m := M{"Preview": look}
		if !look {
			m["My"], _ = s.acctOf(r, q.Company)
		}
		if look {
			m["Open"] = q.Status != "accepted" && len(d.Items) > 0
			m["Late"] = false
		} else if k := r.URL.Query().Get("ok"); k == "asked" {
			m["Done"] = d.t("asked")
		}
		return s.quoteShow(w, r, q, d, m)
	}))
	s.public("GET /quote/{code}/file.pdf", open(func(w http.ResponseWriter, r *http.Request, q *salesQuote, d *quoteDoc, look bool) error {
		if !d.plain() { // the browser prints these letters better than we can
			http.Redirect(w, r, "/quote/"+q.Code+map[bool]string{true: "?look=" + r.URL.Query().Get("look")}[look], http.StatusSeeOther)
			return nil
		}
		return s.quoteFile(w, r, q, d)
	}))
	// A page that is really looked at says so. Programs that open every link of an email do not.
	s.public("POST /quote/{code}/seen", open(func(w http.ResponseWriter, r *http.Request, q *salesQuote, d *quoteDoc, look bool) error {
		if look || !s.limits.ok("quote-seen:"+q.Code+s.ip(r), 30, time.Minute) {
			w.WriteHeader(204)
			return nil
		}
		ctx, n := r.Context(), min(60, max(0, atoi(r.URL.Query().Get("s"))))
		var fresh bool
		if n == 0 {
			err := s.DB.Sys.QueryRow(ctx, "WITH was AS (SELECT opened_at IS NULL AS f FROM quotes WHERE id=$1 FOR UPDATE) UPDATE quotes SET opened_at=coalesce(opened_at,now()),opens=opens+1,seen_at=now() FROM was WHERE id=$1 RETURNING was.f", q.ID).Scan(&fresh)
			if err != nil {
				return err
			}
		} else {
			s.DB.Sys.Exec(ctx, "UPDATE quotes SET read_seconds=least(read_seconds+$2,86400),seen_at=now() WHERE id=$1", q.ID, n)
		}
		if fresh && q.Status == "sent" {
			s.quoteLog(ctx, s.DB.Sys, q, "opened", 0, d.To.Name, "")
			s.quoteEmit(ctx, q, "quote.opened", nil)
			s.tellQuote(ctx, q, first(d.To.Name, "The customer")+" is looking at the quote "+d.Number)
		} else if n == 0 {
			s.changed("quotes", q.Company)
		}
		w.WriteHeader(204)
		return nil
	}))
	s.public("POST /quote/{code}/sum", open(func(w http.ResponseWriter, r *http.Request, q *salesQuote, d *quoteDoc, look bool) error {
		if err := r.ParseForm(); err != nil {
			return bad("The choice could not be read.")
		}
		d.choose(r.PostForm)
		v := d.view()
		qty := M{}
		lines, prices := M{}, M{}
		for _, l := range v["Lines"].([]quoteLine) {
			if l.Kind == "" {
				lines[l.ID], qty[l.ID], prices[l.ID] = l.SumT, l.Qty, l.PriceT
			}
		}
		writeJSON(w, 200, M{"lines": lines, "prices": prices, "qty": qty, "groups": v["Groups"], "total": v["Total"], "now": v["Now"]})
		return nil
	}))
	s.public("POST /quote/{code}", open(func(w http.ResponseWriter, r *http.Request, q *salesQuote, d *quoteDoc, look bool) error {
		ctx := r.Context()
		if look {
			return s.quoteShow(w, r, q, d, M{"Preview": true, "Open": q.Status != "accepted" && len(d.Items) > 0})
		}
		if err := r.ParseForm(); err != nil {
			return bad("The form is too large.")
		}
		if !s.limits.ok("quote:"+q.Code, 40, time.Hour) {
			return &Err{429, "slow_down", "Too many tries. Wait a little.", ""}
		}
		again := func(k, act string) error {
			d.choose(r.PostForm)
			return s.quoteShow(w, r, q, d, M{"Bad": first(d.t(k), k), "Act": act, "In": M{"name": r.PostForm.Get("name"), "role": r.PostForm.Get("role"), "text": r.PostForm.Get("text"), "note": r.PostForm.Get("note")}})
		}
		back := func(x string) error {
			http.Redirect(w, r, "/quote/"+q.Code+x, http.StatusSeeOther)
			return nil
		}
		f := r.PostForm
		switch f.Get("act") {
		case "accept":
			if q.Status != "sent" || q.late() {
				return back("")
			}
			y := quoteYes{Name: strings.TrimSpace(clean(f.Get("name"))), Role: strings.TrimSpace(clean(f.Get("role"))), IP: s.ip(r), Device: r.UserAgent(), Version: int(atoi(f.Get("version"))), Choice: f}
			if len([]rune(y.Name)) < 2 {
				return again("need_name", "accept")
			}
			if f.Get("agree") == "" {
				return again("need_agree", "accept")
			}
			if d.Sign {
				if pic, ok := strings.CutPrefix(f.Get("signature"), "data:image/png;base64,"); ok {
					b, err := base64.StdEncoding.DecodeString(pic)
					if err == nil && len(b) < 200<<10 {
						if c, e := png.DecodeConfig(bytes.NewReader(b)); e == nil && c.Width <= 2000 && c.Height <= 1000 {
							y.Signature = b
						}
					}
				}
			}
			if _, err := s.acceptQuote(ctx, q.ID, y); err != nil {
				var e *Err
				if errors.As(err, &e) && e.Code == "changed" {
					return again("changed", "accept")
				} else if errors.As(err, &e) && e.Status == 409 {
					return back("")
				}
				return err
			}
			return back("#done")
		case "decline":
			if q.Status == "sent" && !q.late() {
				if err := s.declineQuote(ctx, q, f.Get("reason"), clean(f.Get("note")), 0, d.To.Name); err != nil {
					slog.Info("quote decline", "err", err)
				}
			}
			return back("")
		case "ask":
			t := strings.TrimSpace(clean(f.Get("text")))
			if t == "" {
				return again("need_text", "ask")
			}
			if q.Status == "withdrawn" || !s.limits.ok("quote-ask:"+q.Code, 10, time.Hour) {
				return back("")
			}
			if err := s.quoteLog(ctx, s.DB.Sys, q, "question", 0, d.To.Name, t); err != nil {
				return err
			}
			s.quoteEmit(ctx, q, "quote.question", M{"text": cutRunes(t, 3000)})
			s.tellQuote(ctx, q, first(d.To.Name, "The customer")+" asks about the quote "+d.Number+": "+cutRunes(t, 120))
			return back("?ok=asked#talk")
		case "sum": // without scripts in the browser
			d.choose(f)
			return s.quoteShow(w, r, q, d, nil)
		case "pay":
			p, err := s.quotePayment(ctx, q, d)
			if err != nil {
				var e *Err
				if errors.As(err, &e) {
					return back("")
				}
				return err
			}
			http.Redirect(w, r, "/pay/"+p.Code, http.StatusSeeOther)
			return nil
		}
		return back("")
	}))
}

func goodMail(a string) bool {
	x, err := mail.Address(a)
	return err == nil && x != "" && !strings.ContainsAny(a, " <>,")
}

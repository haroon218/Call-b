package pbx

import (
	"context"
	"errors"

	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Rate is a price per minute, charged in blocks: the first block is always paid in full, then every block that begins.
type Rate struct {
	PerMinute, Fee float64
	First, Next    int
}

// Billed rounds a duration up to whole blocks.
func (r Rate) Billed(secs int) int {
	if secs <= 0 {
		return 0
	}
	first, next := max(r.First, 1), max(r.Next, 1)
	if secs <= first {
		return first
	}
	return first + (secs-first+next-1)/next*next
}

// Amount is what a call of this length costs.
func (r Rate) Amount(secs int) float64 {
	b := r.Billed(secs)
	if b == 0 {
		return 0
	}
	return math.Round((r.Fee+float64(b)/60*r.PerMinute)*1e6) / 1e6
}

var (
	ErrBalance = errors.New("The balance is used up. Calls start again after a top-up.")
	ErrNoPrice = errors.New("There is no price for this destination yet. Ask your provider to add it.")
	errSeller  = sellerErr{}
)

// bill follows one outside leg from dialing to its charge.
type bill struct {
	company, client, call, trunk int64
	fax                          int64
	module, dir, number          string
	dest, prefix                 string
	price, cost, sub             Rate // sub is what the company charges its own customer
	hasPrice, hasCost            bool
	seller                       int64 // the reseller of this company, when it pays for the call
	whole                        Rate  // at this price
	sellerCharged                bool
	currency, costCurrency       string
	charged, clientCharged       bool // taken from a balance
	mu                           sync.Mutex
	id                           int64
	up                           time.Time
}

// running is the price at this moment. A ringing call already counts with its first block, so that many calls at once cannot overdraw.
func (b *bill) running(r Rate, ahead time.Duration) float64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.up.IsZero() {
		return r.Amount(1)
	}
	return r.Amount(int(math.Ceil((time.Since(b.up) + ahead).Seconds())))
}

// module says which part of the product a call belongs to. Preview calls are started by hand but belong to the dialer.
func (c *Call) module() string {
	switch {
	case c.Source == "order" || c.Source == "code":
		return "orders"
	case c.Source == "robo":
		return "robo"
	case c.Source == "campaign" || c.Campaign != 0:
		return "dialer"
	}
	return "calls"
}

// FindRate looks up the longest prefix of a number in a price list.
func FindRate(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, deck int64, dir, number string) (r Rate, prefix, dest, currency string, ok bool) {
	ps := []string{""}
	for i := 1; i <= len(number) && i <= 15; i++ {
		ps = append(ps, number[:i])
	}
	err := q.QueryRow(ctx, `SELECT r.per_minute::float8,r.connect_fee::float8,r.first_block,r.next_block,r.prefix,r.destination,d.currency FROM rates r JOIN rate_decks d ON d.id=r.deck_id
		WHERE r.deck_id=$1 AND r.direction=$2 AND r.prefix=ANY($3) ORDER BY length(r.prefix) DESC LIMIT 1`, deck, dir, ps).Scan(&r.PerMinute, &r.Fee, &r.First, &r.Next, &prefix, &dest, &currency)
	return r, prefix, dest, currency, err == nil
}

// account is what a company or a customer can still spend.
type account struct {
	on              bool
	balance, credit float64
}

func (e *Engine) spent(company, client int64) (sum float64) {
	e.mu.Lock()
	list := []*bill{}
	for _, l := range e.legs {
		if b := l.bill; b != nil && (b.company == company && (client == 0 || b.client == client) || client == 0 && b.seller == company) {
			list = append(list, b)
		}
	}
	e.mu.Unlock()
	for _, b := range list {
		if b.company != company {
			sum += b.running(b.whole, 0)
		} else if client != 0 {
			sum += b.running(b.sub, 0)
		} else {
			sum += b.running(b.price, 0)
		}
	}
	return
}

func (e *Engine) account(company, client int64) (a account) {
	if client != 0 {
		e.DB.Sys.QueryRow(e.ctx, "SELECT billing_on,balance::float8 FROM clients WHERE id=$1 AND company_id=$2", client, company).Scan(&a.on, &a.balance)
		return
	}
	e.DB.Sys.QueryRow(e.ctx, "SELECT billing_on,balance::float8,credit_limit::float8 FROM companies WHERE id=$1", company).Scan(&a.on, &a.balance, &a.credit)
	return
}

func (e *Engine) left(company, client int64) (float64, bool) {
	a := e.account(company, client)
	return a.balance + a.credit - e.spent(company, client), a.on
}

// sellerErr is an empty balance of the reseller: everything waits as it does for the company's own balance.
type sellerErr struct{}

func (sellerErr) Error() string { return "Calls are not possible at the moment. Ask your provider." }
func (sellerErr) Unwrap() error { return ErrBalance }

// quote prices a call over a trunk. The error tells why the call may not start.
func (e *Engine) quote(company, client, trunk int64, mod, dir, number string) (*bill, error) {
	co, err := e.company(company)
	if err != nil {
		return nil, err
	}
	b := &bill{company: company, client: client, trunk: trunk, module: mod, dir: dir, number: number}
	n := Norm(number, co.Country)
	if dir == "out" && co.Status == "suspended" && !emergency(number) {
		return nil, ErrClosed
	}
	if dir == "out" && e.barred(company, n) {
		return nil, ErrBarred
	}
	var costDeck, base, orders, dialer, own *int64
	var isOwn, on bool
	if err = e.DB.Sys.QueryRow(e.ctx, `SELECT t.cost_deck_id,t.company_id IS NOT NULL,c.price_deck_id,c.order_deck_id,c.dialer_deck_id,c.own_trunk_deck_id,c.billing_on,c.billing_currency FROM companies c, trunks t WHERE c.id=$1 AND t.id=$2`, company, trunk).
		Scan(&costDeck, &isOwn, &base, &orders, &dialer, &own, &on, &b.currency); err != nil {
		return nil, err
	}
	b.costCurrency = b.currency
	if costDeck != nil {
		if r, p, d, cur, ok := FindRate(e.ctx, e.DB.Sys, *costDeck, dir, n); ok {
			b.cost, b.hasCost, b.costCurrency, b.prefix, b.dest = r, true, cur, p, d
		}
	}
	deck := base
	switch {
	case isOwn:
		deck = own
	case mod == "orders" && orders != nil:
		deck = orders
	case (mod == "dialer" || mod == "robo") && dialer != nil:
		deck = dialer
	}
	if deck != nil {
		if r, p, d, _, ok := FindRate(e.ctx, e.DB.Sys, *deck, dir, n); ok {
			b.price, b.hasPrice, b.prefix, b.dest = r, true, p, d
		}
	}
	if !isOwn { // the customer of a reseller pays the wholesale price and what the reseller puts on top
		if err = e.resale(b, n); err != nil {
			return nil, err
		}
	}
	if on && !b.hasPrice && dir == "out" && !(isOwn && own == nil) { // calls over the company's own trunk are free unless a price list says otherwise
		return nil, ErrNoPrice
	}
	b.charged = on
	if on && b.hasPrice && b.price.Amount(1) > 0 {
		if left, _ := e.left(company, 0); left < b.price.Amount(1) {
			return nil, ErrBalance
		}
	}
	if b.sellerCharged && dir == "out" && b.whole.Amount(1) > 0 {
		if left, _ := e.left(b.seller, 0); left < b.whole.Amount(1) {
			return nil, errSeller
		}
	}
	if client != 0 {
		var con bool
		if e.DB.Sys.QueryRow(e.ctx, "SELECT billing_on,per_minute::float8,connect_fee::float8,first_block,next_block FROM clients WHERE id=$1 AND company_id=$2", client, company).Scan(&con, &b.sub.PerMinute, &b.sub.Fee, &b.sub.First, &b.sub.Next) == nil && con {
			b.clientCharged = true
			if left, _ := e.left(company, client); b.sub.Amount(1) > 0 && left < b.sub.Amount(1) {
				return nil, ErrBalance
			}
		}
	}
	return b, nil
}

// opened writes the charge when the line is answered, so that a crash cannot lose it.
func (e *Engine) opened(b *bill) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.up = time.Now()
	id := func(n int64) any {
		if n == 0 {
			return nil
		}
		return n
	}
	if err := e.DB.Sys.QueryRow(e.ctx, `INSERT INTO call_charges(company_id,client_id,call_id,module,direction,number,trunk_id,destination,prefix,per_minute,connect_fee,first_block,next_block,currency,has_cost,has_price,cost_currency,reseller_id,whole_minute,whole_fee,fax_id)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21) RETURNING id`, b.company, id(b.client), id(b.call), b.module, b.dir, b.number, id(b.trunk), b.dest, b.prefix, b.price.PerMinute, b.price.Fee, max(b.price.First, 1), max(b.price.Next, 1), b.currency, b.hasCost, b.hasPrice, b.costCurrency, id(b.seller), b.whole.PerMinute, b.whole.Fee, id(b.fax)).Scan(&b.id); err != nil {
		slog.Error("open charge", "call", b.call, "err", err)
	}
}

// closed settles a leg after it ended.
func (e *Engine) closed(b *bill) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.id == 0 {
		return
	}
	ctx, stop := context.WithTimeout(context.WithoutCancel(e.ctx), 10*time.Second)
	defer stop()
	secs := int(math.Ceil(time.Since(b.up).Seconds()))
	err := pgx.BeginFunc(ctx, e.DB.Sys, func(tx pgx.Tx) error {
		return e.settleCharge(ctx, tx, b, secs)
	})
	if err != nil {
		slog.Error("settle charge", "charge", b.id, "err", err)
		return
	}
	charge := b.id
	b.id = 0
	e.Hub.ToPerm(b.company, "billing.view", "balance", map[string]any{})
	if b.charged && b.hasPrice {
		e.warnBalance(b.company, charge)
	}
	if b.sellerCharged {
		e.Hub.ToPerm(b.seller, "billing.view", "balance", map[string]any{})
		e.warnBalance(b.seller, charge)
	}
}

// warnBalance tells the company once, when a call takes the balance under a line.
func (e *Engine) warnBalance(company, charge int64) {
	var bal, credit, low, last float64
	var cur string
	if e.DB.Sys.QueryRow(e.ctx, "SELECT l.balance::float8,c.credit_limit::float8,c.low_balance::float8,-l.amount::float8,c.billing_currency FROM ledger l JOIN companies c ON c.id=l.company_id WHERE l.company_id=$1 AND l.client_id IS NULL AND l.charge_id=$2", company, charge).Scan(&bal, &credit, &low, &last, &cur) != nil {
		return
	}
	crossed := func(line float64) bool { return bal <= line && bal+last > line }
	switch {
	case crossed(-credit):
		e.Emit(company, "balance.empty", map[string]any{"balance": bal, "currency": cur})
		e.Hub.ToPerm(company, "billing.view", "notice", map[string]any{"text": "The balance is used up. Calls stop until it is topped up.", "kind": "error"})
	case low > 0 && crossed(low):
		e.Emit(company, "balance.low", map[string]any{"balance": bal, "currency": cur})
		e.Hub.ToPerm(company, "billing.view", "notice", map[string]any{"text": "The balance is low. Top up soon to keep calls going.", "kind": "warn"})
	}
}

func (e *Engine) settleCharge(ctx context.Context, tx pgx.Tx, b *bill, secs int) error {
	price, cost, sub, whole := b.price.Amount(secs), b.cost.Amount(secs), 0.0, 0.0
	if b.seller != 0 {
		whole = b.whole.Amount(secs)
	}
	if b.clientCharged {
		sub = b.sub.Amount(secs)
	}
	tag, err := tx.Exec(ctx, `UPDATE call_charges SET status='done',seen_at=now(),seconds=$2,billed_seconds=$3,price=$4,client_price=$5,client_billed_seconds=$6,cost_billed_seconds=$7,cost=$8,
		cost_base=$8::numeric/coalesce((SELECT per_base FROM currencies WHERE code=cost_currency),1), whole=$9,
		price_base=CASE WHEN $10::bool THEN $9::numeric ELSE $4::numeric END/coalesce((SELECT per_base FROM currencies WHERE code=currency),1) WHERE id=$1 AND status='open'`,
		b.id, secs, b.price.Billed(secs), price, sub, map[bool]int{true: b.sub.Billed(secs)}[b.clientCharged], b.cost.Billed(secs), cost, whole, b.seller != 0)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	if b.charged && price > 0 {
		if _, err = Post(ctx, tx, Entry{Company: b.company, Kind: "call", Amount: -price, Charge: b.id, Note: b.number}); err != nil {
			return err
		}
	}
	if b.seller != 0 {
		if err = Resell(ctx, tx, Sale{Customer: b.company, Kind: "call", Cost: whole, Sold: map[bool]float64{true: price}[b.charged], Currency: b.currency, Note: b.number, Charge: b.id}); err != nil {
			return err
		}
	}
	if sub > 0 {
		_, err = Post(ctx, tx, Entry{Company: b.company, Client: b.client, Kind: "call", Amount: -sub, Charge: b.id, Note: b.number})
	}
	return err
}

// Entry is one movement of money.
type Entry struct {
	Company, Client, Charge int64
	Kind                    string
	Amount                  float64
	Reference, Note, By     string
}

// Post changes a balance and writes the ledger in one step. It is the only way a balance changes.
func Post(ctx context.Context, tx pgx.Tx, x Entry) (balance float64, err error) {
	sql, args := "UPDATE companies SET balance=balance+$2::numeric(16,6) WHERE id=$1 RETURNING balance::float8", []any{x.Company, x.Amount}
	if x.Client != 0 {
		sql, args = "UPDATE clients SET balance=balance+$2::numeric(16,6) WHERE id=$1 AND company_id=$3 RETURNING balance::float8", []any{x.Client, x.Amount, x.Company}
	}
	if err = tx.QueryRow(ctx, sql, args...).Scan(&balance); err != nil {
		return
	}
	_, err = tx.Exec(ctx, `INSERT INTO ledger(company_id,client_id,kind,amount,balance,charge_id,reference,note,user_name) VALUES($1,nullif($2::bigint,0),$3,$4,CASE WHEN $2::bigint=0 THEN (SELECT balance FROM companies WHERE id=$1) ELSE (SELECT balance FROM clients WHERE id=$2) END,nullif($5::bigint,0),$6,$7,$8)`,
		x.Company, x.Client, x.Kind, x.Amount, x.Charge, x.Reference, x.Note, x.By)
	if err == nil && x.Client == 0 && (x.Kind == "sms" || x.Kind == "ai") { // calls and numbers have a wholesale price of their own
		var off float64
		var cur string
		if e := tx.QueryRow(ctx, "SELECT r.usage_off::float8,c.billing_currency FROM companies c JOIN resellers r ON r.company_id=c.reseller_id WHERE c.id=$1", x.Company).Scan(&off, &cur); e == nil {
			err = Resell(ctx, tx, Sale{Customer: x.Company, Kind: x.Kind, Cost: -x.Amount * (1 - off/100), Sold: -x.Amount, Currency: cur, Note: x.Note})
		} else if !errors.Is(e, pgx.ErrNoRows) {
			err = e
		}
	}
	return
}

// Sale is something that the customer of a reseller used: what the reseller pays the platform for it, and what the customer paid.
type Sale struct {
	Customer         int64
	Kind, What, Note string
	Cost, Sold       float64
	Currency         string
	Charge           int64
	Day              time.Time // today when empty
	Days             int
}

// Resell takes the wholesale price of a sale from the balance of the reseller, or keeps it for its next invoice. Plans always stand on the invoice.
func Resell(ctx context.Context, tx pgx.Tx, x Sale) error {
	var seller int64
	var name, cur string
	var on bool
	var rate, usd float64
	err := tx.QueryRow(ctx, `SELECT c.reseller_id,c.name,r.billing_on,r.billing_currency,coalesce((SELECT per_base FROM currencies WHERE code=r.billing_currency),1)::float8,coalesce((SELECT per_base FROM currencies WHERE code=$2),1)::float8
		FROM companies c JOIN companies r ON r.id=c.reseller_id JOIN resellers s ON s.company_id=r.id WHERE c.id=$1`, x.Customer, x.Currency).Scan(&seller, &name, &on, &cur, &rate, &usd)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil || x.Cost == 0 && x.Sold == 0 {
		return err
	}
	var day any
	if !x.Day.IsZero() {
		day = x.Day
	}
	cost := x.Cost / usd * rate
	if _, err = tx.Exec(ctx, `INSERT INTO reseller_costs AS o(company_id,customer_id,day,kind,amount,usd,sold) VALUES($1,$2,coalesce($3::date,platform_day()),$4,$5,$6,$7)
		ON CONFLICT (company_id,customer_id,day,kind) DO UPDATE SET amount=o.amount+excluded.amount,usd=o.usd+excluded.usd,sold=o.sold+excluded.sold`, seller, x.Customer, day, x.Kind, cost, x.Cost/usd, x.Sold/usd*rate); err != nil || x.Cost == 0 {
		return err
	}
	if on && x.Kind != "plan" && x.Kind != "setup" {
		_, err = Post(ctx, tx, Entry{Company: seller, Kind: "customer", Amount: -cost, Charge: x.Charge, Reference: name, Note: x.Note})
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO reseller_items AS o(company_id,customer_id,customer,kind,what,month,days,amount,currency) VALUES($1,$2,$3,$4,$5,date_trunc('month',coalesce($6::date,platform_day())),$7,$8,$9)
		ON CONFLICT (company_id,customer_id,kind,what,month) WHERE billed_id IS NULL DO UPDATE SET amount=o.amount+excluded.amount,days=o.days+excluded.days,customer=excluded.customer`, seller, x.Customer, name, x.Kind, x.What, day, x.Days, cost, cur)
	return err
}

// resale finds the wholesale price of a call of a reseller's customer, in the currency of the customer, and makes the customer's price from it:
// from the wholesale list of the reseller, or from the list that the reseller pays itself, with its discount.
func (e *Engine) resale(b *bill, number string) error {
	var seller int64
	var deck *int64
	var up, off, mine float64
	var on bool
	err := e.DB.Sys.QueryRow(e.ctx, `SELECT c.reseller_id,coalesce(s.deck_id,r.price_deck_id),coalesce(c.call_up,s.call_up)::float8,CASE WHEN s.deck_id IS NULL THEN s.usage_off ELSE 0 END::float8,r.billing_on,coalesce((SELECT per_base FROM currencies WHERE code=c.billing_currency),1)::float8
		FROM companies c JOIN companies r ON r.id=c.reseller_id JOIN resellers s ON s.company_id=r.id WHERE c.id=$1`, b.company).Scan(&seller, &deck, &up, &off, &on, &mine)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	b.seller, b.sellerCharged, b.hasPrice = seller, on, false
	if deck == nil {
		return nil
	}
	r, p, d, cur, ok := FindRate(e.ctx, e.DB.Sys, *deck, b.dir, number)
	if !ok {
		return nil
	}
	var theirs float64
	if err = e.DB.Sys.QueryRow(e.ctx, "SELECT coalesce((SELECT per_base FROM currencies WHERE code=$1),1)::float8", cur).Scan(&theirs); err != nil {
		return err
	}
	to := (1 - off/100) / theirs * mine
	r.PerMinute, r.Fee = r.PerMinute*to, r.Fee*to
	b.whole, b.price, b.hasPrice, b.prefix, b.dest = r, r, true, p, d
	b.price.PerMinute, b.price.Fee = r.PerMinute*(1+up/100), r.Fee*(1+up/100)
	return nil
}

// settleOld closes charges of calls that were open when the server stopped. seen_at is at most a few seconds old at that moment.
func (e *Engine) settleOld() {
	rows, err := e.DB.Sys.Query(e.ctx, `SELECT x.id,x.company_id,coalesce(x.client_id,0),x.direction,x.number,coalesce(x.trunk_id,0),x.per_minute::float8,x.connect_fee::float8,x.first_block,x.next_block,greatest(1,ceil(extract(epoch FROM x.seen_at-x.started_at)))::int,x.has_price,c.billing_on,
		coalesce(t.cost_deck_id,0),coalesce(k.billing_on,false),coalesce(k.per_minute,0)::float8,coalesce(k.connect_fee,0)::float8,coalesce(k.first_block,30),coalesce(k.next_block,30),c.country_code,coalesce(x.reseller_id,0),coalesce(x.whole_minute,0)::float8,coalesce(x.whole_fee,0)::float8,x.currency
		FROM call_charges x JOIN companies c ON c.id=x.company_id LEFT JOIN trunks t ON t.id=x.trunk_id LEFT JOIN clients k ON k.id=x.client_id WHERE x.status='open'`)
	if err != nil {
		slog.Error("open charges", "err", err)
		return
	}
	type old struct {
		b       bill
		secs    int
		deck    int64
		country string
	}
	list := []*old{}
	for rows.Next() {
		o := &old{}
		b := &o.b
		if err = rows.Scan(&b.id, &b.company, &b.client, &b.dir, &b.number, &b.trunk, &b.price.PerMinute, &b.price.Fee, &b.price.First, &b.price.Next, &o.secs, &b.hasPrice, &b.charged, &o.deck, &b.clientCharged, &b.sub.PerMinute, &b.sub.Fee, &b.sub.First, &b.sub.Next, &o.country, &b.seller, &b.whole.PerMinute, &b.whole.Fee, &b.currency); err == nil {
			b.whole.First, b.whole.Next = b.price.First, b.price.Next
			list = append(list, o)
		}
	}
	rows.Close()
	for _, o := range list {
		if o.deck != 0 {
			o.b.cost, _, _, _, _ = FindRate(e.ctx, e.DB.Sys, o.deck, o.b.dir, Norm(o.b.number, o.country))
		}
		if err := pgx.BeginFunc(e.ctx, e.DB.Sys, func(tx pgx.Tx) error { return e.settleCharge(e.ctx, tx, &o.b, o.secs) }); err != nil {
			slog.Error("settle old charge", "charge", o.b.id, "err", err)
		}
	}
}

// billingLoop marks open charges as alive and ends calls whose balance runs out.
func (e *Engine) billingLoop() {
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
		e.guard(e.billingTick)
	}
}

func (e *Engine) billingTick() {
	type key struct{ company, client int64 }
	type live struct {
		l *Leg
		b *bill
	}
	by := map[key][]live{}
	ids := []int64{}
	e.mu.Lock()
	all := []live{}
	for _, l := range e.legs {
		if l.bill != nil {
			all = append(all, live{l, l.bill})
		}
	}
	e.mu.Unlock()
	for _, x := range all {
		x.b.mu.Lock()
		if x.b.id != 0 {
			ids = append(ids, x.b.id)
		}
		x.b.mu.Unlock()
		if x.b.charged && x.b.hasPrice {
			by[key{x.b.company, 0}] = append(by[key{x.b.company, 0}], x)
		}
		if x.b.sellerCharged {
			by[key{x.b.seller, 0}] = append(by[key{x.b.seller, 0}], x)
		}
		if x.b.clientCharged {
			by[key{x.b.company, x.b.client}] = append(by[key{x.b.company, x.b.client}], x)
		}
	}
	if len(ids) == 0 {
		return
	}
	e.DB.Sys.Exec(e.ctx, "UPDATE call_charges SET seen_at=now() WHERE id=ANY($1) AND status='open'", ids)
	for k, list := range by {
		a := e.account(k.company, k.client)
		if !a.on {
			continue
		}
		left := a.balance + a.credit
		for _, x := range list {
			r := x.b.price
			if k.client != 0 {
				r = x.b.sub
			} else if k.company != x.b.company {
				r = x.b.whole
			}
			left -= x.b.running(r, 2*time.Second) // the next look is two seconds away
		}
		if left >= 0 {
			continue
		}
		for _, x := range list {
			e.mu.Lock()
			c := e.calls[x.b.call]
			e.mu.Unlock()
			if c != nil {
				c.log(e, "balance_empty", nil)
				c.by("system")
				c.mu.Lock()
				u := c.user
				c.mu.Unlock()
				if u != 0 {
					e.Hub.ToUser(u, "notice", map[string]any{"text": "The call ended because the balance is used up.", "kind": "error"})
				}
			}
			e.hangup(x.l)
		}
	}
}

// Blocked tells whether automatic calls of a company, or of one of its customers, have to wait for a top-up.
func (e *Engine) Blocked(company, client int64) bool {
	if left, on := e.left(company, 0); on && left <= 0 {
		return true
	}
	var seller int64
	if e.DB.Sys.QueryRow(e.ctx, "SELECT reseller_id FROM companies WHERE id=$1 AND reseller_id IS NOT NULL", company).Scan(&seller) == nil {
		if left, on := e.left(seller, 0); on && left <= 0 {
			return true
		}
	}
	if client != 0 {
		if left, on := e.left(company, client); on && left <= 0 {
			return true
		}
	}
	return false
}

package api

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/secure"
)

// Magento 2 and Adobe Commerce. The paths come from the webapi.xml files of Magento 2.4.

type magento struct{ shopCall }

func (c magento) root() string {
	b := strings.TrimRight(c.x.Base, "/")
	if !strings.Contains(b, "/rest") { // somebody may enter https://shop.example.com/rest/ur for one store view
		b += "/rest"
	}
	return b + "/V1/"
}

// call sends one request. The key is an access token, or all four values of the integration, which are then used to sign.
func (c magento) call(ctx context.Context, method, path string, q url.Values, in, out any) (int, error) {
	u := c.root() + path
	h := flow.Header{Name: "Authorization", Value: "Bearer " + strings.TrimSpace(c.x.Creds)}
	if k := strings.Split(strings.TrimSpace(c.x.Creds), ":"); len(k) == 4 {
		h.Value = oauth1(method, u, q, k, strconv.FormatInt(time.Now().Unix(), 10), secure.Token(12))
	}
	if len(q) > 0 {
		u += "?" + strings.ReplaceAll(q.Encode(), "+", "%20")
	}
	return c.do(ctx, method, u, []flow.Header{h}, in, out)
}

func enc3986(v string) string { return strings.ReplaceAll(url.QueryEscape(v), "+", "%20") }

// oauth1 signs a request as RFC 5849 says, with HMAC-SHA256. k: consumer key, consumer secret, token, token secret.
func oauth1(method, u string, q url.Values, k []string, at, nonce string) string {
	own := [][2]string{{"oauth_consumer_key", strings.TrimSpace(k[0])}, {"oauth_nonce", nonce}, {"oauth_signature_method", "HMAC-SHA256"}, {"oauth_timestamp", at}, {"oauth_token", strings.TrimSpace(k[2])}, {"oauth_version", "1.0"}}
	l := []string{}
	for _, p := range own {
		l = append(l, enc3986(p[0])+"="+enc3986(p[1]))
	}
	for n, v := range q {
		for _, x := range v {
			l = append(l, enc3986(n)+"="+enc3986(x))
		}
	}
	slices.Sort(l)
	m := hmac.New(sha256.New, []byte(enc3986(strings.TrimSpace(k[1]))+"&"+enc3986(strings.TrimSpace(k[3]))))
	m.Write([]byte(method + "&" + enc3986(u) + "&" + enc3986(strings.Join(l, "&"))))
	own = append(own, [2]string{"oauth_signature", base64.StdEncoding.EncodeToString(m.Sum(nil))})
	t := []string{}
	for _, p := range own {
		t = append(t, p[0]+`="`+enc3986(p[1])+`"`)
	}
	return "OAuth " + strings.Join(t, ", ")
}

// dialISO names the country of a dialling code, for shops that want two letters.
var dialISO = map[string]string{"1": "US", "7": "RU", "20": "EG", "27": "ZA", "30": "GR", "31": "NL", "32": "BE", "33": "FR", "34": "ES", "36": "HU", "39": "IT", "40": "RO", "41": "CH", "43": "AT", "44": "GB", "45": "DK", "46": "SE", "47": "NO", "48": "PL", "49": "DE", "51": "PE", "52": "MX", "54": "AR", "55": "BR", "56": "CL", "57": "CO", "58": "VE",
	"60": "MY", "61": "AU", "62": "ID", "63": "PH", "64": "NZ", "65": "SG", "66": "TH", "81": "JP", "82": "KR", "84": "VN", "86": "CN", "90": "TR", "91": "IN", "92": "PK", "93": "AF", "94": "LK", "95": "MM", "98": "IR", "212": "MA", "213": "DZ", "216": "TN", "218": "LY", "221": "SN", "225": "CI", "233": "GH", "234": "NG", "237": "CM", "249": "SD", "250": "RW", "251": "ET", "254": "KE", "255": "TZ", "256": "UG", "260": "ZM", "263": "ZW",
	"351": "PT", "353": "IE", "355": "AL", "358": "FI", "359": "BG", "370": "LT", "371": "LV", "372": "EE", "380": "UA", "381": "RS", "385": "HR", "386": "SI", "420": "CZ", "421": "SK", "852": "HK", "855": "KH", "880": "BD", "886": "TW", "960": "MV", "961": "LB", "962": "JO", "963": "SY", "964": "IQ", "965": "KW", "966": "SA", "967": "YE", "968": "OM", "970": "PS", "971": "AE", "972": "IL", "973": "BH", "974": "QA", "975": "BT", "977": "NP", "992": "TJ", "994": "AZ", "995": "GE", "996": "KG", "998": "UZ"}

// where builds the search of Magento: every filter must fit.
func where(f ...[3]string) url.Values {
	q := url.Values{}
	for i, x := range f {
		p := fmt.Sprintf("searchCriteria[filter_groups][%d][filters][0]", i)
		q.Set(p+"[field]", x[0])
		q.Set(p+"[condition_type]", x[1])
		q.Set(p+"[value]", x[2])
	}
	return q
}

func paged(q url.Values, page, size int, sort, dir string) url.Values {
	q.Set("searchCriteria[pageSize]", strconv.Itoa(size))
	q.Set("searchCriteria[currentPage]", strconv.Itoa(page))
	q.Set("searchCriteria[sortOrders][0][field]", sort)
	q.Set("searchCriteria[sortOrders][0][direction]", dir)
	return q
}

type mageProduct struct {
	ID         int64 `json:"id"`
	SKU        string
	Name       string
	Price      float64
	Status     int
	Visibility int
	Type       string `json:"type_id"`
	Custom     []struct {
		Code  string `json:"attribute_code"`
		Value any
	} `json:"custom_attributes"`
	Ext struct {
		Cats []struct {
			ID string `json:"category_id"`
		} `json:"category_links"`
	} `json:"extension_attributes"`
}

func (p *mageProduct) attr(k string) string {
	for _, a := range p.Custom {
		if a.Code == k {
			if v, ok := a.Value.(string); ok {
				return v
			}
		}
	}
	return ""
}

// cost is the price of today, and the usual price when it is lower than that.
func (p *mageProduct) cost(now time.Time) (float64, *float64) {
	s := p.attr("special_price")
	if s == "" {
		return p.Price, nil
	}
	day := now.Format("2006-01-02")
	from, to := p.attr("special_from_date"), p.attr("special_to_date")
	if v := num(s); v > 0 && v < p.Price && (from == "" || from[:min(len(from), 10)] <= day) && (to == "" || to[:min(len(to), 10)] >= day) {
		old := p.Price
		return v, &old
	}
	return p.Price, nil
}

const mageFields = "id,sku,name,price,status,visibility,type_id,custom_attributes,extension_attributes[category_links]"

func (c magento) stock(ctx context.Context, sku string) (bool, *int, error) {
	var x struct {
		Qty       *float64
		In        bool `json:"is_in_stock"`
		Manage    bool `json:"manage_stock"`
		UseConfig bool `json:"use_config_manage_stock"`
		Back      int  `json:"backorders"`
	}
	code, err := c.call(ctx, "GET", "stockItems/"+url.PathEscape(sku), nil, nil, &x)
	if code == 404 {
		return false, nil, nil
	}
	if err == nil && !x.In && (x.Manage || x.UseConfig) {
		return false, new(int), nil
	}
	if err != nil || !x.Manage && !x.UseConfig || x.Back > 0 || x.Qty == nil {
		return x.In, nil, err
	}
	n := *x.Qty
	// Shops with several warehouses keep what is ordered but not yet sent apart, so ask what can still be sold.
	var can float64
	if _, e := c.call(ctx, "GET", "inventory/get-product-salable-quantity/"+url.PathEscape(sku)+"/1", nil, nil, &can); e == nil {
		n = can
	}
	k := max(int(math.Floor(n)), 0)
	return k > 0, &k, nil
}

func (c magento) make(ctx context.Context, p *mageProduct, cats map[string]string, media string) (*shopItem, error) {
	now := time.Now()
	i := &shopItem{External: p.SKU, SKU: p.SKU, Name: noHTML(p.Name), Description: noHTML(first(p.attr("short_description"), p.attr("description")))}
	i.Price, i.Old = p.cost(now)
	if k := p.attr("url_key"); k != "" {
		b, _, _ := strings.Cut(c.x.Base, "/rest")
		i.URL = b + "/" + k + ".html"
	}
	if m := first(p.attr("image"), p.attr("small_image")); m != "" && m != "no_selection" {
		i.Image = strings.TrimRight(media, "/") + "/catalog/product/" + strings.TrimLeft(m, "/")
	}
	names := []string{}
	for _, k := range p.Ext.Cats {
		if n := cats[k.ID]; n != "" {
			names = append(names, n)
		}
	}
	i.Category = strings.Join(names, ", ")
	var err error
	if p.Type != "configurable" {
		i.Available, i.Stock, err = c.stock(ctx, p.SKU)
		return i, err
	}
	var kids []mageProduct
	if _, err = c.call(ctx, "GET", "configurable-products/"+url.PathEscape(p.SKU)+"/children", nil, nil, &kids); err != nil {
		return nil, err
	}
	for k := range kids[:min(len(kids), 100)] {
		v := &kids[k]
		if v.Status != 1 {
			continue
		}
		name := strings.Trim(strings.TrimPrefix(noHTML(v.Name), i.Name), " -/")
		w := variant{ID: v.SKU, SKU: v.SKU, Name: first(name, v.SKU)}
		w.Price, _ = v.cost(now)
		if w.Available, w.Stock, err = c.stock(ctx, v.SKU); err != nil {
			return nil, err
		}
		if i.Available = i.Available || w.Available; w.Price > 0 && (i.Price == 0 || w.Price < i.Price) {
			i.Price = w.Price
		}
		i.Variants = append(i.Variants, w)
	}
	return i, nil
}

func (c magento) shopData(ctx context.Context) (name, cur, media string, err error) {
	var l []struct {
		Code, Locale string
		Base         string `json:"base_currency_code"`
		Show         string `json:"default_display_currency_code"`
		Media        string `json:"base_media_url"`
		Secure       string `json:"secure_base_media_url"`
		URL          string `json:"secure_base_url"`
	}
	if _, err = c.call(ctx, "GET", "store/storeConfigs", nil, nil, &l); err == nil && len(l) > 0 {
		host := ""
		if u, e := url.Parse(l[0].URL); e == nil {
			host = u.Host
		}
		name, cur, media = host, first(l[0].Show, l[0].Base), first(l[0].Secure, l[0].Media)
	}
	return
}

func (c magento) names(ctx context.Context, l []mageProduct) map[string]string {
	ids := []string{}
	for _, p := range l {
		for _, k := range p.Ext.Cats {
			if !slices.Contains(ids, k.ID) {
				ids = append(ids, k.ID)
			}
		}
	}
	m := map[string]string{}
	if len(ids) == 0 {
		return m
	}
	q := paged(where([3]string{"entity_id", "in", strings.Join(ids, ",")}), 1, 300, "entity_id", "ASC")
	q.Set("fields", "items[id,name]")
	var out struct {
		Items []struct {
			ID   int64
			Name string
		}
	}
	c.call(ctx, "GET", "categories/list", q, nil, &out) // without the right for categories the products come without them
	for _, x := range out.Items {
		m[itoa(x.ID)] = noHTML(x.Name)
	}
	return m
}

func (c magento) page(ctx context.Context, cursor string) ([]shopItem, string, error) {
	n := max(int(atoi(cursor)), 1)
	q := paged(where([3]string{"status", "eq", "1"}, [3]string{"visibility", "in", "2,3,4"}, [3]string{"type_id", "in", "simple,configurable,virtual,downloadable"}), n, 50, "entity_id", "ASC")
	q.Set("fields", "items["+mageFields+"],total_count")
	var l struct {
		Items []mageProduct
		Total int `json:"total_count"`
	}
	if _, err := c.call(ctx, "GET", "products", q, nil, &l); err != nil {
		return nil, "", err
	}
	_, _, media, _ := c.shopData(ctx)
	cats, out := c.names(ctx, l.Items), []shopItem{}
	for k := range l.Items {
		i, err := c.make(ctx, &l.Items[k], cats, media)
		if err != nil {
			return nil, "", err
		}
		out = append(out, *i)
	}
	if n*50 >= l.Total || len(l.Items) == 0 { // asked for a page after the last one, Magento sends the last one again
		return out, "", nil
	}
	return out, strconv.Itoa(n + 1), nil
}

func (c magento) item(ctx context.Context, ext string) (*shopItem, error) {
	var p mageProduct
	code, err := c.call(ctx, "GET", "products/"+url.PathEscape(ext), url.Values{"fields": {mageFields}}, nil, &p)
	if code == 404 || err == nil && (p.Status != 1 || p.Visibility == 1) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_, _, media, _ := c.shopData(ctx)
	return c.make(ctx, &p, c.names(ctx, []mageProduct{p}), media)
}

type mageAddress struct {
	First   string   `json:"firstname"`
	Last    string   `json:"lastname"`
	Company string   `json:"company"`
	Phone   string   `json:"telephone"`
	Street  []string `json:"street"`
	City    string   `json:"city"`
	Region  string   `json:"region"`
	Country string   `json:"country_id"`
}

type mageOrder struct {
	ID       int64  `json:"entity_id"`
	Number   string `json:"increment_id"`
	State    string
	Status   string
	Total    float64      `json:"grand_total"`
	Currency string       `json:"order_currency_code"`
	Email    string       `json:"customer_email"`
	Coupon   string       `json:"coupon_code"`
	Created  string       `json:"created_at"`
	Updated  string       `json:"updated_at"`
	Bill     *mageAddress `json:"billing_address"`
	Payment  struct{ Method string }
	Items    []struct {
		Name   string
		SKU    string
		Qty    float64 `json:"qty_ordered"`
		Price  float64
		Parent int64 `json:"parent_item_id"`
	}
	Ext struct {
		Ship []struct {
			Shipping struct {
				Address map[string]any
			}
		} `json:"shipping_assignments"`
	} `json:"extension_attributes"`
}

func (o *mageOrder) ship() *mageAddress {
	if len(o.Ext.Ship) > 0 && o.Ext.Ship[0].Shipping.Address != nil {
		b, _ := json.Marshal(o.Ext.Ship[0].Shipping.Address)
		var a mageAddress
		if json.Unmarshal(b, &a) == nil {
			return &a
		}
	}
	if o.Bill != nil {
		return o.Bill
	}
	return &mageAddress{}
}

func (o *mageOrder) placed() *placed {
	return &placed{ID: itoa(o.ID), Number: first(o.Number, itoa(o.ID)), Status: map[string]string{"processing": "accepted", "holded": "accepted", "complete": "sent", "closed": "cancelled", "canceled": "cancelled"}[o.State]}
}

func (c magento) order(ctx context.Context, o *chatOrder) (*placed, error) {
	var cart string
	if _, err := c.call(ctx, "POST", "guest-carts", nil, M{}, &cart); err != nil {
		return nil, err
	}
	if cart == "" {
		return nil, &shopErr{"Magento did not open a cart", false}
	}
	at := "guest-carts/" + url.PathEscape(cart)
	for _, l := range o.Items {
		if _, err := c.call(ctx, "POST", at+"/items", nil, M{"cartItem": M{"quote_id": cart, "sku": first(l.Variant, l.Product), "qty": l.Qty}}, nil); err != nil {
			return nil, err
		}
	}
	first_, last, _ := strings.Cut(o.Name, " ")
	street := splitWords(o.Address, 250)
	country := first(dialISO[c.s.countryOf(ctx, c.x.Company)], "PK")
	addr := M{"firstname": first(first_, "Customer"), "lastname": first(last, first_, "Customer"), "telephone": plus(o.Phone), "street": street, "city": first(o.City, "-"), "country_id": country, "postcode": "00000", "same_as_billing": 1}
	var ways []struct {
		Carrier   string `json:"carrier_code"`
		Method    string `json:"method_code"`
		Amount    float64
		Available bool
	}
	if _, err := c.call(ctx, "POST", at+"/estimate-shipping-methods", nil, M{"address": addr}, &ways); err != nil {
		return nil, err
	}
	best := -1
	for i, w := range ways { // the way of delivery whose price is nearest to what the customer was told
		if w.Available && (best < 0 || math.Abs(w.Amount-o.Delivery) < math.Abs(ways[best].Amount-o.Delivery)) {
			best = i
		}
	}
	if best < 0 {
		return nil, &shopErr{"Magento has no delivery to " + first(o.City, "this address"), true}
	}
	bill := M{}
	for k, v := range addr {
		bill[k] = v
	}
	delete(bill, "same_as_billing")
	bill["company"] = "Order " + o.Ref // this is how the order is found again when an answer is lost
	if _, err := c.call(ctx, "POST", at+"/shipping-information", nil, M{"addressInformation": M{"shipping_address": addr, "billing_address": bill, "shipping_carrier_code": ways[best].Carrier, "shipping_method_code": ways[best].Method}}, nil); err != nil {
		return nil, err
	}
	var pays []struct{ Code, Title string }
	if _, err := c.call(ctx, "GET", at+"/payment-methods", nil, nil, &pays); err != nil {
		return nil, err
	}
	want := []string{"banktransfer", "checkmo", "purchaseorder", "cashondelivery"}
	if o.Payment == "" || strings.Contains(strings.ToLower(o.Payment), "cash") {
		want = []string{"cashondelivery", "checkmo", "banktransfer"}
	}
	pay := ""
	for _, w := range append([]string{"free"}, want...) {
		if pay == "" && slices.ContainsFunc(pays, func(p struct{ Code, Title string }) bool { return p.Code == w }) {
			pay = w
		}
	}
	if pay == "" {
		return nil, &shopErr{"Magento offers no payment that works without a checkout page. Switch on “Cash On Delivery Payment” or “Bank Transfer Payment”", true}
	}
	mail := o.Email
	if mail == "" { // Magento wants an address for every order
		host := "example.com"
		if u, err := url.Parse(c.x.Base); err == nil && strings.Contains(u.Hostname(), ".") {
			host = u.Hostname()
		}
		mail = "no-email-" + digits(o.Phone) + "@" + host
	}
	var id anyID
	if _, err := c.call(ctx, "POST", at+"/payment-information", nil, M{"email": mail, "paymentMethod": M{"method": pay}, "billingAddress": bill}, &id); err != nil {
		return nil, err
	}
	if id.String() == "" {
		return nil, &shopErr{"Magento did not say if the order was made", false}
	}
	p := &placed{ID: id.String(), Number: id.String()}
	if now, err := c.status(ctx, p.ID); err == nil {
		p = now
	}
	note := "From a chat, " + o.Ref + "."
	if o.Note != "" {
		note += "\n" + o.Note
	}
	if o.Paid > 0 {
		note += "\nPaid in advance: " + cash(o.Paid, o.Currency)
	}
	c.note(ctx, p.ID, note)
	if o.allPaid() {
		c.paid(ctx, p.ID, o.Paid, o.Currency)
	}
	return p, nil
}

func (c magento) note(ctx context.Context, ext, text string) error {
	_, err := c.call(ctx, "POST", "orders/"+url.PathEscape(ext)+"/comments", nil, M{"statusHistory": M{"comment": text, "is_customer_notified": 0, "is_visible_on_front": 0, "parent_id": atoi(ext)}}, nil)
	return err
}

func (c magento) orders(ctx context.Context, field string, since time.Time, page int) ([]mageOrder, bool, error) {
	var l struct {
		Items []mageOrder
		Total int `json:"total_count"`
	}
	_, err := c.call(ctx, "GET", "orders", paged(where([3]string{field, "gteq", since.UTC().Format("2006-01-02 15:04:05")}), page, 50, field, "ASC"), nil, &l)
	return l.Items, page*50 < l.Total && len(l.Items) > 0, err
}

func (c magento) find(ctx context.Context, ref string, since time.Time) (*placed, error) {
	for page, more := 1, true; more && page <= 20; page++ {
		var l []mageOrder
		var err error
		if l, more, err = c.orders(ctx, "created_at", since.Add(-time.Hour), page); err != nil {
			return nil, err
		}
		for _, o := range l {
			if o.Bill != nil && o.Bill.Company == "Order "+ref {
				return o.placed(), nil
			}
		}
	}
	return nil, nil
}

func (c magento) status(ctx context.Context, ext string) (*placed, error) {
	var o mageOrder
	code, err := c.call(ctx, "GET", "orders/"+url.PathEscape(ext), nil, nil, &o)
	if code == 404 {
		return &placed{ID: ext, Status: "cancelled"}, nil
	}
	if err != nil {
		return nil, err
	}
	p := o.placed()
	if o.State == "processing" || o.State == "complete" {
		q := paged(where([3]string{"order_id", "eq", ext}), 1, 10, "entity_id", "DESC")
		var l struct {
			Items []struct {
				Tracks []struct {
					Number string `json:"track_number"`
				}
			}
		}
		if _, e := c.call(ctx, "GET", "shipments", q, nil, &l); e == nil && len(l.Items) > 0 {
			p.Status = "sent"
			if t := l.Items[0].Tracks; len(t) > 0 {
				p.Tracking = t[len(t)-1].Number
			}
		}
	}
	return p, nil
}

func (c magento) cancel(ctx context.Context, ext string) error {
	var ok bool
	_, err := c.call(ctx, "POST", "orders/"+url.PathEscape(ext)+"/cancel", nil, M{}, &ok)
	if err == nil && !ok {
		err = &shopErr{"Magento does not cancel this order any more. It may be paid or on the way", true}
	}
	return err
}

func (c magento) paid(ctx context.Context, ext string, _ float64, _ string) error {
	_, err := c.call(ctx, "POST", "order/"+url.PathEscape(ext)+"/invoice", nil, M{"capture": true, "notify": false}, nil)
	return err
}

func (c magento) hello(ctx context.Context) (string, string, error) {
	name, cur, _, err := c.shopData(ctx)
	if err != nil {
		return "", "", err
	}
	for path, right := range map[string]string{"products": "Catalog, Products", "orders": "Sales, Orders"} {
		q := paged(url.Values{}, 1, 1, "entity_id", "DESC")
		q.Set("fields", "total_count")
		var x struct{}
		if code, err := c.call(ctx, "GET", path, q, nil, &x); err != nil {
			if code == 401 || code == 403 {
				return "", "", &shopErr{"the integration in Magento may not read " + path + ". Allow “" + right + "”", true}
			}
			return "", "", err
		}
	}
	return name, cur, nil
}

// back writes the result of a call to the order.
func (c magento) back(ctx context.Context, ext, status string) error {
	switch status {
	case "cancelled":
		if err := c.cancel(ctx, ext); err != nil {
			return err
		}
	case "no_answer", "change_requested":
		var ok bool
		c.call(ctx, "POST", "orders/"+url.PathEscape(ext)+"/hold", nil, M{}, &ok) // an order that waits already cannot be held again
	case "confirmed":
		var ok bool
		c.call(ctx, "POST", "orders/"+url.PathEscape(ext)+"/unhold", nil, M{}, &ok)
	}
	return c.note(ctx, ext, "Confirmation call: "+strings.ReplaceAll(status, "_", " "))
}

func (c magento) address(ctx context.Context, ext, address, city string) error {
	var o mageOrder
	if _, err := c.call(ctx, "GET", "orders/"+url.PathEscape(ext), nil, nil, &o); err != nil {
		return err
	}
	if len(o.Ext.Ship) == 0 || o.Ext.Ship[0].Shipping.Address == nil {
		return errors.New("the order has no delivery address")
	}
	a := o.Ext.Ship[0].Shipping.Address
	a["street"] = splitWords(address, 250)
	if city != "" {
		a["city"] = city
	}
	_, err := c.call(ctx, "PUT", "orders/"+url.PathEscape(ext), nil, M{"entity": a}, nil)
	return err
}

// splitWords breaks a text into lines of at most n characters.
func splitWords(t string, n int) []string {
	l, line := []string{}, ""
	for _, w := range strings.Fields(t) {
		if line != "" && len([]rune(line))+len([]rune(w))+1 > n {
			l, line = append(l, line), ""
		}
		line = strings.TrimSpace(line + " " + cutRunes(w, n))
	}
	return append(l, cmp.Or(line, "-"))
}

func (o *mageOrder) in() (x OrderIn, cod bool) {
	a, b := o.ship(), o.Bill
	if b == nil {
		b = a
	}
	x = OrderIn{ID: itoa(o.ID), Number: o.Number, Email: o.Email, Amount: o.Total, Currency: o.Currency, City: a.City, Phone: first(a.Phone, b.Phone), Customer: first(a.First+" "+a.Last, b.First+" "+b.Last),
		Address: strings.Join(slices.DeleteFunc(append(slices.Clone(a.Street), a.City, a.Region, a.Country), func(v string) bool { return strings.TrimSpace(v) == "" }), ", ")}
	for _, l := range o.Items {
		if l.Parent == 0 { // options of a product are in the list a second time
			x.Items = append(x.Items, OrderItem{l.Name, int(math.Round(l.Qty)), l.Price})
		}
	}
	if o.Coupon != "" {
		x.Coupons = []string{o.Coupon}
	}
	return x, o.Payment.Method == "cashondelivery"
}

// ── coupons ──

func (c magento) coupon(ctx context.Context, k *coupon, code string, until *time.Time) (string, error) {
	var sites []struct{ ID int64 }
	if _, err := c.call(ctx, "GET", "store/websites", nil, nil, &sites); err != nil {
		return "", err
	}
	var groups struct{ Items []struct{ ID int64 } }
	if _, err := c.call(ctx, "GET", "customerGroups/search", paged(url.Values{}, 1, 100, "customer_group_id", "ASC"), nil, &groups); err != nil {
		return "", err
	}
	in, who := []int64{}, []int64{}
	for _, x := range sites {
		if x.ID > 0 {
			in = append(in, x.ID)
		}
	}
	for _, x := range groups.Items {
		who = append(who, x.ID)
	}
	// All codes of a coupon that end on the same day share one rule. A shop with a rule for each customer would become slow.
	name := fmt.Sprintf("%s (%d)", cutRunes(k.Name, 200), k.ID)
	if until != nil {
		name += " " + until.UTC().Format("2006-01-02")
	}
	q := paged(where([3]string{"name", "eq", name}), 1, 1, "rule_id", "DESC")
	var had struct {
		Items []struct {
			ID int64 `json:"rule_id"`
		}
	}
	if _, err := c.call(ctx, "GET", "salesRules/search", q, nil, &had); err != nil {
		return "", err
	}
	var rule int64
	if len(had.Items) > 0 {
		rule = had.Items[0].ID
	} else {
		once := 0
		if k.Once || k.Kind == "personal" {
			once = 1
		}
		d := M{"name": name, "description": "Made by the marketing panel", "website_ids": in, "customer_group_ids": who, "from_date": time.Now().UTC().Format("2006-01-02"), "is_active": true, "stop_rules_processing": !k.Combine, "sort_order": 0, "uses_per_customer": once, "uses_per_coupon": 0,
			"coupon_type": "SPECIFIC_COUPON", "use_auto_generation": true, "simple_action": "by_percent", "discount_amount": k.Value, "apply_to_shipping": false, "simple_free_shipping": "NONE", "is_advanced": true}
		if k.Worth == "amount" {
			d["simple_action"] = "cart_fixed"
		}
		if k.Worth == "shipping" {
			d["discount_amount"], d["simple_free_shipping"] = 0, "FREE_WITH_MATCHING_ITEMS"
		}
		if until != nil {
			d["to_date"] = until.UTC().Format("2006-01-02")
		}
		if k.Min > 0 {
			d["condition"] = M{"condition_type": `Magento\SalesRule\Model\Rule\Condition\Combine`, "aggregator_type": "all", "operator": nil, "value": "1", "conditions": []M{{"condition_type": `Magento\SalesRule\Model\Rule\Condition\Address`, "attribute_name": "base_subtotal", "operator": ">=", "value": strconv.FormatFloat(k.Min, 'f', -1, 64)}}}
		}
		var out struct {
			ID int64 `json:"rule_id"`
		}
		if _, err := c.call(ctx, "POST", "salesRules", nil, M{"rule": d}, &out); err != nil {
			return "", err
		}
		rule = out.ID
	}
	d := M{"rule_id": rule, "code": code, "type": 1, "is_primary": false, "times_used": 0, "usage_limit": 0, "usage_per_customer": 0}
	if k.Kind == "personal" {
		d["usage_limit"], d["usage_per_customer"] = 1, 1
	}
	var out struct {
		ID int64 `json:"coupon_id"`
	}
	if _, err := c.call(ctx, "POST", "coupons", nil, M{"coupon": d}, &out); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "already exists") {
			return "", errCodeTaken
		}
		return "", err
	}
	return itoa(out.ID), nil
}

func (c magento) couponUses(ctx context.Context, ids []string) (map[string]int, error) {
	m := map[string]int{}
	for l := range slices.Chunk(ids, 100) {
		var out struct {
			Items []struct {
				ID int64 `json:"coupon_id"`
				N  int   `json:"times_used"`
			}
		}
		if _, err := c.call(ctx, "GET", "coupons/search", paged(where([3]string{"coupon_id", "in", strings.Join(l, ",")}), 1, 100, "coupon_id", "ASC"), nil, &out); err != nil {
			return m, err
		}
		for _, x := range out.Items {
			m[itoa(x.ID)] = x.N
		}
	}
	return m, nil
}

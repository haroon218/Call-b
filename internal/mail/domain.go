package mail

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"
)

// Finding is what the check of one record of a domain said. Host, Type and Value are what belongs into the DNS.
type Finding struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	State string `json:"state"` // ok, warn, bad
	Text  string `json:"text"`
	Now   string `json:"now,omitempty"`
	Host  string `json:"host,omitempty"`
	Type  string `json:"type,omitempty"`
	Value string `json:"value,omitempty"`
}

type service struct {
	host, name, include string
	selectors           []string
}

// What well-known services usually ask for.
var services = []service{{"gmail.com", "Google", "_spf.google.com", []string{"google"}}, {"google.com", "Google", "_spf.google.com", []string{"google"}}, {"office365.com", "Microsoft 365", "spf.protection.outlook.com", []string{"selector1", "selector2"}}, {"outlook.com", "Microsoft 365", "spf.protection.outlook.com", []string{"selector1", "selector2"}},
	{"zoho.com", "Zoho", "zoho.com", []string{"zmail", "zoho"}}, {"zoho.eu", "Zoho", "zoho.eu", []string{"zmail", "zoho"}}, {"sendgrid.net", "SendGrid", "sendgrid.net", []string{"s1", "s2"}}, {"mailgun.org", "Mailgun", "mailgun.org", []string{"mailo", "smtp", "k1", "mx"}}, {"amazonaws.com", "Amazon SES", "amazonses.com", nil},
	{"brevo.com", "Brevo", "spf.brevo.com", []string{"mail", "brevo1", "brevo2"}}, {"sendinblue.com", "Brevo", "spf.brevo.com", []string{"mail", "brevo1", "brevo2"}}, {"postmarkapp.com", "Postmark", "spf.mtasv.net", []string{"pm"}}, {"mandrillapp.com", "Mandrill", "spf.mandrillapp.com", []string{"mandrill", "mte1", "mte2"}}}

var free = []string{"gmail.com", "googlemail.com", "yahoo.com", "ymail.com", "outlook.com", "hotmail.com", "live.com", "msn.com", "icloud.com", "me.com", "aol.com", "gmx.com", "gmx.net", "proton.me", "protonmail.com", "mail.ru", "yandex.ru"}

type Resolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
	LookupMX(ctx context.Context, name string) ([]*net.MX, error)
}

// DNS asks the servers of the machine, or one server when an address is given.
func DNS(server string) *net.Resolver {
	if server == "" {
		return net.DefaultResolver
	}
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, server)
	}}
}

// Asked is what we know about how a domain sends.
type Asked struct {
	Domain, Host     string   // Host: the mail server
	Selectors        []string // names of signatures that the service uses
	Selector, Public string   // our own signature, when we sign
}

var errAsk = errors.New("the DNS did not answer")

func txt(ctx context.Context, r Resolver, name, starts string) (out []string, err error) {
	l, err := r.LookupTXT(ctx, name)
	var e *net.DNSError
	if err != nil && !(errors.As(err, &e) && e.IsNotFound) {
		return nil, errAsk
	}
	for _, x := range l {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(x)), starts) {
			out = append(out, strings.TrimSpace(x))
		}
	}
	return out, nil
}

// lookups counts what a receiver has to ask for one SPF record. More than ten and the record counts as broken.
func lookups(ctx context.Context, r Resolver, rec string, deep int) (n int) {
	for _, t := range strings.Fields(strings.ToLower(rec))[1:] {
		t = strings.TrimLeft(t, "+-~?")
		inc, isInc := strings.CutPrefix(t, "include:")
		if red, ok := strings.CutPrefix(t, "redirect="); ok {
			inc, isInc = red, true
		}
		k := strings.FieldsFunc(t, func(c rune) bool { return c == ':' || c == '/' })
		if isInc || len(k) > 0 && slices.Contains([]string{"a", "mx", "ptr", "exists"}, k[0]) {
			n++
		}
		if isInc && deep < 6 && n <= 12 && !strings.Contains(inc, "%") {
			if l, err := txt(ctx, r, inc, "v=spf1"); err == nil && len(l) == 1 {
				n += lookups(ctx, r, l[0], deep+1)
			}
		}
	}
	return
}

func tag(rec, k string) string {
	for _, p := range strings.Split(rec, ";") {
		if a, b, ok := strings.Cut(p, "="); ok && strings.EqualFold(strings.TrimSpace(a), k) {
			return strings.Join(strings.Fields(b), "")
		}
	}
	return ""
}

// CheckDomain looks at what receivers look at before they trust an email: SPF, DKIM, DMARC and MX.
func CheckDomain(ctx context.Context, r Resolver, a Asked) ([]Finding, error) {
	if slices.Contains(free, a.Domain) {
		return []Finding{{Key: "free", Name: "Own domain", State: "bad", Text: "This is an address of a free mailbox. Its owner tells receivers to refuse such emails from other servers. Send campaigns from an address of your own domain."}}, nil
	}
	var svc service
	for _, x := range services {
		if a.Host == x.host || strings.HasSuffix(a.Host, "."+x.host) {
			svc = x
			break
		}
	}
	out := []Finding{}
	// SPF: which servers may send for the domain
	spf, err := txt(ctx, r, a.Domain, "v=spf1")
	if err != nil {
		return nil, err
	}
	may := "a:" + a.Host
	if svc.include != "" {
		may = "include:" + svc.include
	}
	f := Finding{Key: "spf", Name: "SPF", State: "ok", Host: a.Domain, Type: "TXT"}
	switch {
	case len(spf) == 0:
		f.State, f.Text, f.Value = "bad", "Missing. This record names the servers that may send for your domain.", "v=spf1 "+may+" ~all"
	case len(spf) > 1:
		f.State, f.Text, f.Now = "bad", "There are several SPF records. Only one is allowed: join them into one.", strings.Join(spf, "\n")
	default:
		f.Now = spf[0]
		low := strings.ToLower(spf[0])
		words := strings.Fields(low)
		switch n := lookups(ctx, r, spf[0], 0); {
		case slices.Contains(words, "+all") || slices.Contains(words, "all"):
			f.State, f.Text, f.Value = "bad", "It allows every server in the world to send for you. End it with ~all.", strings.NewReplacer("+all", "~all", " all", " ~all").Replace(spf[0])
		case n > 10:
			f.State, f.Text = "bad", fmt.Sprintf("It asks for %d other records. More than 10 are not allowed and the record then counts as broken. Remove services that you no longer use.", n)
		case svc.include != "" && !strings.Contains(low, svc.include) && !strings.Contains(low, "redirect="):
			at := len(words) - 1
			l := strings.Fields(spf[0])
			if !strings.HasSuffix(words[at], "all") {
				at++
			}
			f.State, f.Text, f.Value = "warn", svc.name+" is not named in it. "+svc.name+" usually asks for this record.", strings.Join(slices.Insert(l, at, may), " ")
		default:
			f.Text = "Found. Your mail service is allowed to send."
			if svc.include == "" {
				f.Text = "Found. Check that it names the servers of your mail service."
			}
		}
	}
	out = append(out, f)
	// DKIM: the signature
	f = Finding{Key: "dkim", Name: "DKIM", State: "bad"}
	if a.Selector != "" {
		f.Host, f.Type, f.Value = a.Selector+"._domainkey."+a.Domain, "TXT", "v=DKIM1; k=rsa; p="+a.Public
		l, err := r.LookupTXT(ctx, f.Host)
		var e *net.DNSError
		if err != nil && !(errors.As(err, &e) && e.IsNotFound) {
			return nil, errAsk
		}
		switch {
		case len(l) == 0:
			f.Text = "Add this record. Your emails are signed as soon as it is found."
		case tag(l[0], "p") != a.Public:
			f.Text, f.Now = "The record holds another key. Copy this one completely.", l[0]
		default:
			f.State, f.Text, f.Value = "ok", "Found. We sign every email of this domain.", ""
		}
	} else {
		for _, s := range append(slices.Clone(a.Selectors), svc.selectors...) {
			if s == "" {
				continue
			}
			l, err := r.LookupTXT(ctx, s+"._domainkey."+a.Domain)
			if err == nil && len(l) > 0 && tag(l[0], "p") != "" {
				f.State, f.Text, f.Host, f.Type = "ok", "Found. Your mail service signs your emails.", s+"._domainkey."+a.Domain, "TXT"
				break
			}
		}
		if f.State != "ok" {
			f.Text = "No signature found. Either your mail service signs, then enter the name (selector) of its signature here, or let us sign."
			if len(a.Selectors) == 0 && svc.name != "" {
				f.State, f.Text = "warn", "No signature found under the usual names of "+svc.name+". Turn it on there and enter its name (selector) here, or let us sign."
			}
		}
	}
	out = append(out, f)
	// DMARC: what receivers do with emails that are not from us. A record of the main domain covers those below it.
	f = Finding{Key: "dmarc", Name: "DMARC", State: "bad", Host: "_dmarc." + a.Domain, Type: "TXT", Value: "v=DMARC1; p=none; rua=mailto:postmaster@" + a.Domain, Text: "Missing. Gmail, Yahoo and Outlook ask for it from everybody who sends much."}
	for d := a.Domain; strings.Contains(d, "."); _, d, _ = strings.Cut(d, ".") {
		l, err := txt(ctx, r, "_dmarc."+d, "v=dmarc1")
		if err != nil {
			return nil, err
		}
		if len(l) == 0 {
			continue
		}
		f.Now, f.Host = l[0], "_dmarc."+d
		p := strings.ToLower(tag(l[0], "p"))
		switch {
		case len(l) > 1:
			f.State, f.Text, f.Value = "bad", "There are several DMARC records. Only one is allowed.", ""
		case p == "none":
			f.State, f.Text, f.Value = "ok", "Found. It only watches. When SPF and DKIM have been fine for some weeks, p=quarantine protects your name better.", ""
		case p == "quarantine" || p == "reject":
			f.State, f.Text, f.Value = "ok", "Found. Forged emails in your name are held back.", ""
		default:
			f.Text = "The record says not what should happen (p=)."
		}
		break
	}
	out = append(out, f)
	mx, err := r.LookupMX(ctx, a.Domain)
	f = Finding{Key: "mx", Name: "MX", State: "ok", Text: "Found. The domain can receive answers."}
	if err != nil || len(mx) == 0 || len(mx) == 1 && mx[0].Host == "." {
		f.State, f.Text = "warn", "This domain cannot receive emails. Some receivers do not trust such senders, and answers get lost."
	}
	return append(out, f), nil
}

// Worst is the state of all findings together.
func Worst(l []Finding) string {
	w := "ok"
	for _, f := range l {
		if f.State == "bad" || f.State == "warn" && w == "ok" {
			w = f.State
		}
	}
	return w
}

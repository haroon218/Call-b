// Package mail writes emails and hands them to a mail server.
package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Account is a mail server and who the emails come from.
type Account struct {
	Host     string
	Port     int
	Security string // tls (from the start), starttls, none
	User     string
	Password string
	Token    string // in place of a password: Google and Microsoft
	From     mail.Address
	ReplyTo  string
	Dial     func(ctx context.Context, network, addr string) (net.Conn, error)
	TLS      *tls.Config // only for tests
	Sign     *Signature
}

type File struct {
	Name string
	Mime string
	Data []byte
}

type Message struct {
	ID         string // without < >
	To, Cc     []string
	Subject    string
	Text, HTML string
	InReplyTo  string
	References []string
	Files      []File
	Headers    map[string]string
}

// Permanent says that trying again does not help.
type Permanent struct{ Err error }

func (p Permanent) Error() string { return p.Err.Error() }
func (p Permanent) Unwrap() error { return p.Err }

// AccountError says that the server or the sign-in is the problem, not this one email.
type AccountError struct{ Err error }

func (a AccountError) Error() string { return a.Err.Error() }
func (a AccountError) Unwrap() error { return a.Err }

// GoneError says that the address does not exist.
type GoneError struct{ Err error }

func (g GoneError) Error() string { return g.Err.Error() }
func (g GoneError) Unwrap() error { return g.Err }

var gone = regexp.MustCompile(`(?i)\b5\.(1\.[0-36]|1\.10|2\.1)\b|user unknown|unknown user|no such (user|recipient|mailbox|address)|(user|recipient|mailbox|address|account) (does not exist|doesn't exist|not found|is disabled)|unknown recipient|invalid recipient`)

// Address checks one address and returns it bare. Anything with a line break or more than one address is refused.
func Address(s string) (string, error) {
	a, err := mail.ParseAddress(strings.TrimSpace(s))
	if err != nil || strings.ContainsAny(a.Address, "\r\n\x00 <>,;") || len(a.Address) > 254 {
		return "", errors.New("this is not an email address")
	}
	at := strings.LastIndex(a.Address, "@")
	if host := a.Address[at+1:]; at < 1 || host == "" || strings.HasPrefix(host, "[") {
		return "", errors.New("this is not an email address")
	}
	return a.Address, nil
}

// NewID makes a Message-ID that belongs to the domain of the sender.
func NewID(from string) string {
	b := make([]byte, 16)
	rand.Read(b)
	host := "localhost"
	if i := strings.LastIndex(from, "@"); i >= 0 {
		host = from[i+1:]
	}
	return hex.EncodeToString(b) + "@" + host
}

func line(s string) string { // a header is one line
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == 0 {
			return ' '
		}
		return r
	}, s))
}

// Build writes the email as it goes over the line.
func Build(a Account, m Message, at time.Time) ([]byte, error) {
	var b bytes.Buffer
	h := func(k, v string) {
		if v != "" {
			fmt.Fprintf(&b, "%s: %s\r\n", k, v)
		}
	}
	h("From", (&mail.Address{Name: line(a.From.Name), Address: a.From.Address}).String())
	h("To", strings.Join(m.To, ", "))
	h("Cc", strings.Join(m.Cc, ", "))
	h("Reply-To", line(a.ReplyTo))
	h("Subject", mime.QEncoding.Encode("utf-8", line(m.Subject)))
	h("Date", at.Format(time.RFC1123Z))
	h("Message-ID", "<"+m.ID+">")
	if m.InReplyTo != "" {
		h("In-Reply-To", "<"+line(m.InReplyTo)+">")
		refs := m.References
		if len(refs) == 0 {
			refs = []string{m.InReplyTo}
		}
		h("References", "<"+line(strings.Join(refs, "> <"))+">")
	}
	for k, v := range m.Headers {
		h(k, line(v))
	}
	h("MIME-Version", "1.0")
	body := func(w io.Writer) (string, func() error) { // text and HTML of the same words
		alt := multipart.NewWriter(w)
		return "multipart/alternative; boundary=" + alt.Boundary(), func() error {
			for _, p := range [][2]string{{"text/plain", m.Text}, {"text/html", m.HTML}} {
				if p[1] == "" {
					continue
				}
				pw, err := alt.CreatePart(textproto.MIMEHeader{"Content-Type": {p[0] + "; charset=utf-8"}, "Content-Transfer-Encoding": {"quoted-printable"}})
				if err != nil {
					return err
				}
				q := quotedprintable.NewWriter(pw)
				if _, err = q.Write([]byte(strings.ReplaceAll(strings.ReplaceAll(p[1], "\r\n", "\n"), "\n", "\r\n"))); err != nil {
					return err
				}
				if err = q.Close(); err != nil {
					return err
				}
			}
			return alt.Close()
		}
	}
	if len(m.Files) == 0 {
		kind, write := body(&b)
		h("Content-Type", kind)
		b.WriteString("\r\n")
		err := write()
		return b.Bytes(), err
	}
	mix := multipart.NewWriter(&b)
	h("Content-Type", "multipart/mixed; boundary="+mix.Boundary())
	b.WriteString("\r\n")
	var inner bytes.Buffer
	kind, write := body(&inner)
	if err := write(); err != nil {
		return nil, err
	}
	pw, err := mix.CreatePart(textproto.MIMEHeader{"Content-Type": {kind}})
	if err != nil {
		return nil, err
	}
	pw.Write(inner.Bytes())
	for _, f := range m.Files {
		typ := f.Mime
		if typ == "" {
			typ = "application/octet-stream"
		}
		pw, err := mix.CreatePart(textproto.MIMEHeader{"Content-Type": {line(typ)}, "Content-Transfer-Encoding": {"base64"}, "Content-Disposition": {mime.FormatMediaType("attachment", map[string]string{"filename": line(f.Name)})}})
		if err != nil {
			return nil, err
		}
		enc := base64.StdEncoding.EncodeToString(f.Data)
		for len(enc) > 76 {
			io.WriteString(pw, enc[:76]+"\r\n")
			enc = enc[76:]
		}
		io.WriteString(pw, enc+"\r\n")
	}
	if err = mix.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// login is the older way to sign in that some servers still ask for. The connection is encrypted before it is used.
type login struct{ user, pass string }

func (l login) Start(*smtp.ServerInfo) (string, []byte, error) { return "LOGIN", nil, nil }
func (l login) Next(from []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	switch q := strings.ToLower(string(from)); {
	case strings.Contains(q, "user"):
		return []byte(l.user), nil
	case strings.Contains(q, "pass"):
		return []byte(l.pass), nil
	}
	return nil, errors.New("the mail server asked something unknown at sign-in")
}

// plain does the usual sign-in. The package net/smtp refuses it without encryption, which the platform may allow in its own network.
type plain struct{ user, pass string }

func (p plain) Start(*smtp.ServerInfo) (string, []byte, error) {
	return "PLAIN", []byte("\x00" + p.user + "\x00" + p.pass), nil
}
func (p plain) Next(_ []byte, more bool) ([]byte, error) {
	if more {
		return nil, errors.New("the mail server did not accept the sign-in")
	}
	return nil, nil
}

// token is the sign-in with Google and Microsoft.
type token struct{ user, token string }

func (t token) Start(*smtp.ServerInfo) (string, []byte, error) {
	return "XOAUTH2", bearer(t.user, t.token), nil
}
func (t token) Next(_ []byte, more bool) ([]byte, error) { // the server says what is wrong and waits for an empty line
	if more {
		return []byte{}, nil
	}
	return nil, nil
}

// open connects and signs in.
func open(ctx context.Context, a Account) (*smtp.Client, error) {
	dial := a.Dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
	}
	conn, err := dial(ctx, "tcp", net.JoinHostPort(a.Host, strconv.Itoa(a.Port)))
	if err != nil {
		return nil, fmt.Errorf("the mail server %s cannot be reached: %w", a.Host, err)
	}
	if at, ok := ctx.Deadline(); ok {
		conn.SetDeadline(at)
	}
	conf := &tls.Config{}
	if a.TLS != nil {
		conf = a.TLS.Clone()
	}
	conf.ServerName, conf.MinVersion = a.Host, tls.VersionTLS12
	if a.Security == "tls" {
		t := tls.Client(conn, conf)
		if err = t.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, fmt.Errorf("no encrypted connection to %s: %w", a.Host, err)
		}
		conn = t
	}
	c, err := smtp.NewClient(conn, a.Host)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("%s does not answer like a mail server: %w", a.Host, err)
	}
	name := "localhost"
	if i := strings.LastIndex(a.From.Address, "@"); i >= 0 {
		name = a.From.Address[i+1:]
	}
	if err = c.Hello(name); err != nil {
		c.Close()
		return nil, err
	}
	if a.Security == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok { // never go on in the clear
			c.Close()
			return nil, Permanent{fmt.Errorf("%s offers no encryption on port %d", a.Host, a.Port)}
		}
		if err = c.StartTLS(conf); err != nil {
			c.Close()
			return nil, fmt.Errorf("no encrypted connection to %s: %w", a.Host, err)
		}
	}
	if a.User != "" {
		ok, ways := c.Extension("AUTH")
		if !ok {
			c.Close()
			return nil, Permanent{errors.New("the mail server offers no sign-in on this port")}
		}
		var auth smtp.Auth = plain{a.User, a.Password}
		if have := strings.Fields(strings.ToUpper(ways)); !has(have, "PLAIN") && has(have, "LOGIN") {
			auth = login{a.User, a.Password}
		}
		if a.Token != "" {
			auth = token{a.User, a.Token}
		}
		if err = c.Auth(auth); err != nil {
			c.Close()
			return nil, sort(fmt.Errorf("the mail server refused the sign-in: %w", err), err)
		}
	}
	return c, nil
}

func has(l []string, x string) bool {
	for _, y := range l {
		if x == y {
			return true
		}
	}
	return false
}

// sort marks answers of the 500 kind as final.
func sort(show, err error) error {
	var e *textproto.Error
	if errors.As(err, &e) && e.Code >= 500 {
		return Permanent{show}
	}
	return show
}

// Check signs in and out again without sending anything.
func Check(ctx context.Context, a Account) error {
	c, err := open(ctx, a)
	if err != nil {
		return AccountError{err}
	}
	return c.Quit()
}

// Send hands over one email to all its receivers.
func Send(ctx context.Context, a Account, m Message, at time.Time) error {
	raw, err := Build(a, m, at)
	if err != nil {
		return Permanent{err}
	}
	if a.Sign != nil {
		if raw, err = a.Sign.Sign(raw, at); err != nil {
			return Permanent{err}
		}
	}
	c, err := open(ctx, a)
	if err != nil {
		return AccountError{err}
	}
	defer c.Close()
	if err = c.Mail(a.From.Address); err != nil {
		return AccountError{fmt.Errorf("the mail server does not let you send as %s: %w", a.From.Address, err)}
	}
	for _, to := range append(append([]string{}, m.To...), m.Cc...) {
		if err = c.Rcpt(to); err != nil {
			var e *textproto.Error
			show := fmt.Errorf("the mail server refused %s: %w", to, err)
			if errors.As(err, &e) && e.Code >= 550 && e.Code <= 554 && gone.MatchString(e.Msg) {
				return Permanent{GoneError{show}}
			}
			return sort(show, err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return sort(fmt.Errorf("the mail server refused the email: %w", err), err)
	}
	if _, err = w.Write(raw); err != nil {
		return err
	}
	if err = w.Close(); err != nil {
		return sort(fmt.Errorf("the mail server refused the email: %w", err), err)
	}
	c.Quit() // it has the email already
	return nil
}

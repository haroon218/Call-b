package mail

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

// Incoming is an email that somebody sent to us.
type Incoming struct {
	ID         string   // without < >
	References []string // the emails before it, the newest last
	From       mail.Address
	ReplyTo    string
	To, Cc     []string
	Subject    string
	At         time.Time
	Text       string // the new words
	Quoted     string // the old email below them
	Files      []File
	// Auto is empty for an email that a person wrote. reply: an absence or the like, bounce: our email did not arrive, list: a newsletter, auto: another program.
	Auto    string
	NoReply bool // the sender does not want automatic answers
	// Returned lists what a report says about our emails.
	Returned []Returned
}

// Returned is one address that an email did not reach, or somebody who called it spam.
type Returned struct {
	Address, Status, Why string
	Hard, Spam           bool // Hard: trying again does not help
}

func report(b []byte, spam bool) (out []Returned) {
	r := textproto.NewReader(bufio.NewReader(bytes.NewReader(append(bytes.TrimLeft(b, "\r\n"), "\r\n\r\n"...))))
	for range 200 {
		h, err := r.ReadMIMEHeader()
		addr := func(k string) string {
			v := h.Get(k)
			if _, x, ok := strings.Cut(v, ";"); ok {
				v = x
			}
			a, _ := Address(strings.Trim(strings.TrimSpace(v), "<>"))
			return strings.ToLower(a)
		}
		switch to := first(addr("Original-Recipient"), addr("Final-Recipient")); {
		case spam:
			if a := addr("Original-Rcpt-To"); a != "" {
				out = append(out, Returned{Address: a, Spam: true, Why: "Marked as spam"})
			} else if h.Get("Feedback-Type") != "" { // the address is often left out; our number in the original email tells who it was
				out = append(out, Returned{Spam: true, Why: "Marked as spam"})
			}
		case to != "" && (strings.EqualFold(h.Get("Action"), "failed") || strings.EqualFold(h.Get("Action"), "delayed")):
			_, why, _ := strings.Cut(h.Get("Diagnostic-Code"), ";")
			st := strings.TrimSpace(h.Get("Status"))
			// 5.1.x: no such address, 5.2.1: closed. A full mailbox or a refusal for other reasons may be over tomorrow.
			out = append(out, Returned{Address: to, Status: st, Why: strings.TrimSpace(why), Hard: strings.EqualFold(h.Get("Action"), "failed") && (gone.MatchString(st) || gone.MatchString(why))})
		}
		if err != nil {
			break
		}
	}
	return
}

// Above stands in emails that we send. Everything below it is old.
const Above = "Please write your answer above this line"

var words = &mime.WordDecoder{CharsetReader: charset.NewReaderLabel}

func header(s string) string {
	if d, err := words.DecodeHeader(s); err == nil {
		s = d
	}
	return line(utf(s))
}

func utf(s string) string {
	if !utf8.ValidString(s) {
		if r, err := charset.NewReaderLabel("windows-1252", strings.NewReader(s)); err == nil {
			if b, err := io.ReadAll(r); err == nil {
				s = string(b)
			}
		}
	}
	return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "")
}

var msgID = regexp.MustCompile(`<([^<>\s]{3,900})>`)

func ids(s string) (out []string) {
	for _, m := range msgID.FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}
	return
}

func addresses(s string) (out []mail.Address) {
	l, err := (&mail.AddressParser{WordDecoder: words}).ParseList(s)
	if err != nil { // take what looks like an address
		for _, m := range regexp.MustCompile(`[^\s<>,;:"'()]+@[^\s<>,;:"'()]+`).FindAllString(s, 50) {
			out = append(out, mail.Address{Address: m})
		}
	}
	for _, a := range l {
		out = append(out, *a)
	}
	return
}

// Read takes an email apart.
func Read(raw []byte) (*Incoming, error) {
	m, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil { // leave out broken lines of the head
		head, rest, _ := bytes.Cut(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n")), []byte("\n\n"))
		var keep []string
		for _, l := range strings.Split(string(head), "\n") {
			i := strings.IndexByte(l, ':')
			if len(l) > 0 && (l[0] == ' ' || l[0] == '\t') && len(keep) > 0 || i > 0 && !strings.ContainsAny(l[:i], " \t") {
				keep = append(keep, l)
			}
		}
		if m, err = mail.ReadMessage(strings.NewReader(strings.Join(keep, "\r\n") + "\r\n\r\n" + string(rest))); err != nil {
			return nil, errors.New("this is not an email")
		}
	}
	h := m.Header
	in := &Incoming{Subject: header(h.Get("Subject"))}
	if l := ids(h.Get("Message-Id")); len(l) > 0 {
		in.ID = l[0]
	}
	in.References = append(ids(h.Get("References")), ids(h.Get("In-Reply-To"))...)
	if len(in.References) > 60 {
		in.References = in.References[len(in.References)-60:]
	}
	from := addresses(h.Get("From"))
	if len(from) == 0 {
		return nil, errors.New("this email has no sender")
	}
	in.From = from[0]
	in.From.Name = header(in.From.Name)
	if in.From.Address, err = Address(in.From.Address); err != nil {
		return nil, errors.New("the sender of this email is not an address")
	}
	list := func(k string) (out []string) {
		for _, a := range addresses(strings.Join(h[textproto.CanonicalMIMEHeaderKey(k)], ", ")) {
			if x, err := Address(a.Address); err == nil && len(out) < 50 {
				out = append(out, x)
			}
		}
		return
	}
	in.To, in.Cc = append(list("To"), list("Delivered-To")...), list("Cc")
	if l := list("Reply-To"); len(l) > 0 {
		in.ReplyTo = l[0]
	}
	if in.At, err = h.Date(); err != nil || in.At.After(time.Now()) {
		in.At = time.Now()
	}
	x := &reader{in: in}
	x.part(textproto.MIMEHeader(h), m.Body, 0)
	auto, prec, user := strings.ToLower(line(h.Get("Auto-Submitted"))), strings.ToLower(line(h.Get("Precedence"))), strings.ToLower(in.From.Address[:strings.LastIndex(in.From.Address, "@")])
	switch {
	case x.report || user == "mailer-daemon" || strings.HasPrefix(line(h.Get("Return-Path")), "<>") && user == "postmaster":
		in.Auto = "bounce"
	case strings.HasPrefix(auto, "auto-replied") || prec == "auto_reply" || h.Get("X-Autoreply") != "" || h.Get("X-Autorespond") != "":
		in.Auto = "reply"
	case h.Get("List-Id") != "" || h.Get("List-Unsubscribe") != "" || prec == "bulk" || prec == "list" || prec == "junk":
		in.Auto = "list"
	case auto != "" && auto != "no" && !strings.HasPrefix(auto, "no ") && !strings.HasPrefix(auto, "no;"):
		in.Auto = "auto"
	}
	in.NoReply = in.Auto != "" || h.Get("X-Auto-Response-Suppress") != "" || strings.HasPrefix(strings.NewReplacer("-", "", "_", "", ".", "").Replace(user), "noreply")
	text := x.text
	if strings.TrimSpace(text) == "" {
		text = x.html
	}
	in.Text, in.Quoted = Split(text)
	return in, nil
}

type reader struct {
	in         *Incoming
	text, html string
	n          int
	report     bool
}

func (x *reader) part(h textproto.MIMEHeader, body io.Reader, deep int) {
	if x.n++; x.n > 300 || deep > 12 {
		return
	}
	kind, p, err := mime.ParseMediaType(h.Get("Content-Type"))
	if kind == "" || err != nil && !strings.Contains(kind, "/") {
		kind = "text/plain"
	}
	switch strings.ToLower(strings.TrimSpace(h.Get("Content-Transfer-Encoding"))) {
	case "quoted-printable":
		body = quotedprintable.NewReader(body)
	case "base64":
		body = base64.NewDecoder(base64.StdEncoding, &onlyBase64{r: body})
	}
	if strings.HasPrefix(kind, "multipart/") && p["boundary"] != "" {
		if kind == "multipart/report" && p["report-type"] != "disposition-notification" {
			x.report = true
		}
		r := multipart.NewReader(body, p["boundary"])
		for {
			q, err := r.NextRawPart()
			if err != nil {
				return
			}
			x.part(q.Header, q, deep+1)
		}
	}
	b, _ := io.ReadAll(io.LimitReader(body, 40<<20)) // what could be read of a broken part still helps
	how, d, _ := mime.ParseMediaType(h.Get("Content-Disposition"))
	name := header(first(d["filename"], p["name"]))
	if x.report && (kind == "message/rfc822" || kind == "text/rfc822-headers") { // which of our emails came back
		x.in.References = append(x.in.References, ids(string(b))...)
		return
	}
	if kind == "message/delivery-status" || kind == "message/global-delivery-status" || kind == "message/feedback-report" {
		x.in.Returned = append(x.in.Returned, report(b, kind == "message/feedback-report")...)
		return
	}
	if how != "attachment" && name == "" && (kind == "text/plain" || kind == "text/html") {
		s := string(b)
		if r, err := charset.NewReaderLabel(first(p["charset"], "utf-8"), bytes.NewReader(b)); err == nil {
			if c, err := io.ReadAll(r); err == nil {
				s = string(c)
			}
		}
		s = strings.ReplaceAll(utf(s), "\r\n", "\n")
		if kind == "text/html" {
			x.html += FromHTML(s)
		} else {
			if x.text != "" {
				x.text += "\n\n"
			}
			x.text += s
		}
		return
	}
	if len(b) == 0 || kind == "application/pgp-signature" || kind == "application/pkcs7-signature" || len(x.in.Files) >= 30 {
		return
	}
	if strings.HasPrefix(kind, "image/") && h.Get("Content-Id") != "" && how != "attachment" && len(b) < 15<<10 { // a logo in the signature
		return
	}
	if name == "" {
		name = "file"
		if kind == "message/rfc822" {
			name = "email.eml"
		} else if e, _ := mime.ExtensionsByType(kind); len(e) > 0 {
			name += e[len(e)-1]
		}
	}
	x.in.Files = append(x.in.Files, File{Name: name, Mime: kind, Data: b})
}

func first(l ...string) string {
	for _, s := range l {
		if s != "" {
			return s
		}
	}
	return ""
}

type onlyBase64 struct{ r io.Reader }

func (o *onlyBase64) Read(p []byte) (int, error) {
	for {
		n, err := o.r.Read(p)
		k := 0
		for _, c := range p[:n] {
			if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/' || c == '=' {
				p[k] = c
				k++
			}
		}
		if k > 0 || err != nil {
			return k, err
		}
	}
}

// ── only the words ──

var blocks = map[string]bool{"p": true, "div": true, "tr": true, "li": true, "ul": true, "ol": true, "table": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true, "blockquote": true, "pre": true, "section": true, "article": true, "header": true, "footer": true, "hr": true}

// FromHTML gives the words of a page as a person would type them. Quotes start with ">".
func FromHTML(s string) string {
	z := html.NewTokenizer(strings.NewReader(s))
	var out strings.Builder
	skip, quote, pre := 0, 0, 0
	start, space := true, false // at the start of a line; a space is due
	nl := func() {
		if !start {
			out.WriteByte('\n')
			start = true
		}
		space = false
	}
	put := func(t string) {
		if start {
			for range quote {
				out.WriteString("> ")
			}
			start = false
		} else if space {
			out.WriteByte(' ')
		}
		space = false
		out.WriteString(t)
	}
	var href, label string
	for {
		switch z.Next() {
		case html.ErrorToken:
			var keep []string // at most one empty line in a row
			empty := 0
			for _, l := range strings.Split(out.String(), "\n") {
				l = strings.TrimRight(l, " \t\u00a0")
				if strings.Trim(l, "> ") == "" {
					empty++
				} else {
					empty = 0
				}
				if empty < 2 {
					keep = append(keep, l)
				}
			}
			return strings.TrimSpace(strings.Join(keep, "\n"))
		case html.TextToken:
			if skip > 0 {
				continue
			}
			t := string(z.Text())
			t = html.UnescapeString(t)
			if pre > 0 {
				for i, l := range strings.Split(t, "\n") {
					if i > 0 {
						out.WriteByte('\n')
						start = true
					}
					if l != "" {
						put(l)
					}
				}
				continue
			}
			f := strings.FieldsFunc(t, func(r rune) bool { return r == ' ' || r == '\n' || r == '\t' || r == '\r' })
			if len(f) == 0 {
				space = space || t != "" && !start
				continue
			}
			if strings.ContainsAny(t[:1], " \n\t\r") && !start {
				space = true
			}
			put(strings.Join(f, " "))
			label += strings.Join(f, " ")
			space = strings.ContainsAny(t[len(t)-1:], " \n\t\r")
		case html.StartTagToken, html.SelfClosingTagToken:
			n, more := z.TagName()
			name := string(n)
			attr := map[string]string{}
			for more {
				var k, v []byte
				k, v, more = z.TagAttr()
				attr[string(k)] = string(v)
			}
			switch name {
			case "style", "script", "title", "head":
				if name != "head" {
					skip++
				}
			case "br":
				if start {
					for range quote {
						out.WriteString("> ")
					}
				}
				out.WriteByte('\n')
				start, space = true, false
			case "a":
				href, label = attr["href"], ""
			case "td", "th":
				space = !start
			case "pre":
				pre++
				nl()
			case "blockquote":
				nl()
				quote = min(quote+1, 20)
			case "li":
				nl()
				put("- ")
			case "p", "h1", "h2", "h3":
				nl()
				if out.Len() > 0 {
					out.WriteByte('\n')
				}
			default:
				if blocks[name] {
					nl()
				}
			}
		case html.EndTagToken:
			n, _ := z.TagName()
			switch name := string(n); name {
			case "style", "script", "title":
				skip = max(0, skip-1)
			case "pre":
				pre = max(0, pre-1)
				nl()
			case "blockquote":
				nl()
				quote = max(0, quote-1)
			case "a":
				if strings.HasPrefix(href, "http") && label != "" && !strings.Contains(href, strings.TrimSuffix(label, "/")) && !strings.Contains(label, "://") && len(href) < 500 {
					out.WriteString(" (" + href + ")")
				}
				href = ""
			case "p":
				nl()
				out.WriteByte('\n')
			default:
				if blocks[name] {
					nl()
				}
			}
		}
	}
}

var (
	wrote    = regexp.MustCompile(`(?i)^>?\s*(on\s.{6,300}\swrote|am\s.{6,300}\sschrieb.{0,200}|le\s.{6,300}\sa écrit|el\s.{6,300}\sescribió|il\s.{6,300}\sha scritto|em\s.{6,300}\sescreveu|op\s.{6,300}\sschreef.{0,200}|.{4,300}tarihinde.{0,200}\syazdı|.{4,300}\sکتب|.{4,300}写道)\s?[:：]\s*$`)
	original = regexp.MustCompile(`(?i)^\s*[-_]{2,}\s*(original message|ursprüngliche nachricht|message d'origine|mensaje original|original-nachricht)\s*[-_]*\s*$`)
	headLine = regexp.MustCompile(`(?i)^\*?(from|von|de|da)\s?:\*?\s+\S`)
	nextLine = regexp.MustCompile(`(?i)^\*?(sent|date|to|subject|cc|gesendet|datum|an|betreff|envoyé|objet|enviado|para|asunto|assunto)\s?:\*?\s`)
)

// Split parts the new words from the email they answer.
func Split(s string) (own, old string) {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	l := strings.Split(s, "\n")
	cut := len(l)
find:
	for i, x := range l {
		t := strings.TrimSpace(x)
		two := t
		if i+1 < len(l) {
			two += " " + strings.TrimSpace(l[i+1])
		}
		switch {
		case strings.Contains(t, Above), original.MatchString(t), wrote.MatchString(t), len(t) > 5 && wrote.MatchString(two) && !wrote.MatchString(strings.TrimSpace(two[len(t):])):
			cut = i
			break find
		case headLine.MatchString(t):
			n := 0
			for _, y := range l[i+1 : min(i+6, len(l))] {
				if nextLine.MatchString(strings.TrimSpace(y)) {
					n++
				}
			}
			if n >= 2 {
				if cut = i; i > 0 && strings.Trim(l[i-1], "_- ") == "" && l[i-1] != "" {
					cut--
				}
				break find
			}
		}
	}
	for cut == len(l) { // quoted lines at the end, without a word before them
		i := cut
		for i > 0 && (strings.HasPrefix(strings.TrimSpace(l[i-1]), ">") || strings.TrimSpace(l[i-1]) == "") {
			i--
		}
		if i < cut && strings.Contains(strings.Join(l[i:], ""), ">") {
			cut = i
		}
		break
	}
	own, old = strings.TrimSpace(strings.Join(l[:cut], "\n")), strings.TrimSpace(strings.Join(l[cut:], "\n"))
	if own == "" { // forwarded without a word: then the old email is what it is about
		return old, ""
	}
	return
}

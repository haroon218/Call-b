package mail

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Box is an open folder of a mailbox, read over IMAP.
type Box struct {
	c        net.Conn
	r        *bufio.Reader
	n        int
	Validity uint32 // changes when the server gives out new numbers
	Next     uint32 // the number of the next email
}

type reply struct {
	text string // with {n} where a literal was
	data [][]byte
}

var literal = regexp.MustCompile(`\{(\d+)\+?\}$`)

func (b *Box) line() (string, error) {
	var s []byte
	for {
		part, more, err := b.r.ReadLine()
		if err != nil {
			return "", err
		}
		if s = append(s, part...); len(s) > 1<<20 {
			return "", errors.New("the mail server sent a line that is too long")
		}
		if !more {
			return string(s), nil
		}
	}
}

func (b *Box) reply(max int64) (r reply, err error) {
	for {
		l, err := b.line()
		if err != nil {
			return r, err
		}
		r.text += l
		m := literal.FindStringSubmatch(l)
		if m == nil {
			return r, nil
		}
		n, _ := strconv.ParseInt(m[1], 10, 64)
		if n > max {
			return r, errors.New("the mail server sent more than it said")
		}
		d := make([]byte, n)
		if _, err = io.ReadFull(b.r, d); err != nil {
			return r, err
		}
		r.data = append(r.data, d)
	}
}

type refused struct{ text string }

func (r refused) Error() string { return r.text }

// do sends one command and gives the lines before its end.
func (b *Box) do(max int64, cmd string) (out []reply, err error) {
	b.n++
	tag := fmt.Sprintf("s%d", b.n)
	b.c.SetDeadline(time.Now().Add(60 * time.Second))
	if _, err = io.WriteString(b.c, tag+" "+cmd+"\r\n"); err != nil {
		return
	}
	for {
		r, err := b.reply(max)
		if err != nil {
			return nil, err
		}
		if rest, ok := strings.CutPrefix(r.text, tag+" "); ok {
			if f := strings.Fields(rest); len(f) > 0 && strings.EqualFold(f[0], "OK") {
				return out, nil
			}
			return nil, refused{line(rest)}
		}
		if len(out) < 10000 {
			out = append(out, r)
		}
	}
}

func quoted(s string) (string, error) {
	for _, c := range []byte(s) {
		if c < 32 || c > 126 {
			return "", errors.New("the name or the password has a sign that this mail server does not take")
		}
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`, nil
}

// OpenBox signs in and opens a folder.
func OpenBox(ctx context.Context, a Account, folder string) (*Box, error) {
	dial := a.Dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: 15 * time.Second}).DialContext
	}
	c, err := dial(ctx, "tcp", net.JoinHostPort(a.Host, strconv.Itoa(a.Port)))
	if err != nil {
		return nil, AccountError{fmt.Errorf("the mail server %s does not answer: %w", a.Host, err)}
	}
	conf := &tls.Config{ServerName: a.Host, MinVersion: tls.VersionTLS12}
	if a.TLS != nil {
		conf = a.TLS
	}
	fail := func(err error) (*Box, error) { c.Close(); return nil, AccountError{err} }
	c.SetDeadline(time.Now().Add(30 * time.Second))
	if a.Security == "tls" {
		t := tls.Client(c, conf)
		if err = t.HandshakeContext(ctx); err != nil {
			return fail(fmt.Errorf("no safe connection: %w", err))
		}
		c = t
	}
	b := &Box{c: c, r: bufio.NewReader(c)}
	hello, err := b.line()
	if err != nil || !strings.HasPrefix(hello, "* OK") && !strings.HasPrefix(hello, "* PREAUTH") {
		return fail(errors.New("this is not an IMAP server. Port 993 usually needs tls, port 143 starttls"))
	}
	if a.Security == "starttls" {
		if _, err = b.do(1000, "STARTTLS"); err != nil {
			return fail(fmt.Errorf("the mail server has no encryption here: %w", err))
		}
		if b.r.Buffered() > 0 { // somebody on the way added words before the encryption
			return fail(errors.New("the mail server sent something before the encryption"))
		}
		t := tls.Client(c, conf)
		if err = t.HandshakeContext(ctx); err != nil {
			return fail(fmt.Errorf("no safe connection: %w", err))
		}
		c = t
		b.c, b.r = c, bufio.NewReader(c)
	}
	user, err := quoted(a.User)
	if err != nil {
		return fail(err)
	}
	pw, err := quoted(a.Password)
	if err != nil {
		return fail(err)
	}
	if _, err = b.do(10000, "LOGIN "+user+" "+pw); err != nil {
		return fail(fmt.Errorf("the sign-in was refused: %w", err))
	}
	if folder == "" {
		folder = "INBOX"
	}
	f, err := quoted(folder)
	if err != nil {
		return fail(errors.New("the folder has a sign that this mail server does not take"))
	}
	l, err := b.do(10000, "SELECT "+f)
	if err != nil {
		return fail(fmt.Errorf("the folder %s does not open: %w", folder, err))
	}
	for _, r := range l {
		b.Validity = max(b.Validity, number(r.text, "UIDVALIDITY"))
		b.Next = max(b.Next, number(r.text, "UIDNEXT"))
	}
	if b.Next == 0 { // some servers do not say it
		b.Next = 1
		all, err := b.Since(1)
		if err != nil {
			return fail(err)
		}
		for _, n := range all {
			b.Next = max(b.Next, n+1)
		}
	}
	return b, nil
}

func number(s, name string) uint32 {
	i := strings.Index(strings.ToUpper(s), "["+name+" ")
	if i < 0 {
		return 0
	}
	s = s[i+len(name)+2:]
	if j := strings.IndexByte(s, ']'); j > 0 {
		s = s[:j]
	}
	n, _ := strconv.ParseUint(strings.TrimSpace(s), 10, 32)
	return uint32(n)
}

// Since lists the numbers of the emails from this one on, the oldest first.
func (b *Box) Since(from uint32) ([]uint32, error) {
	l, err := b.do(1000, fmt.Sprintf("UID SEARCH UID %d:*", from))
	if err != nil {
		return nil, err
	}
	out := []uint32{}
	for _, r := range l {
		f := strings.Fields(r.text)
		if len(f) < 2 || !strings.EqualFold(f[1], "SEARCH") {
			continue
		}
		for _, x := range f[2:] {
			if n, err := strconv.ParseUint(x, 10, 32); err == nil && uint32(n) >= from { // the star always gives the last one
				out = append(out, uint32(n))
			}
		}
	}
	for i := range out {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out, nil
}

// ErrLarge says that an email is larger than wanted.
var ErrLarge = errors.New("this email is too large")

var sizeOf = regexp.MustCompile(`(?i)RFC822\.SIZE (\d+)`)

// Fetch reads one whole email and does not mark it. Nil: it is gone.
func (b *Box) Fetch(uid uint32, max int64) ([]byte, error) {
	l, err := b.do(1000, fmt.Sprintf("UID FETCH %d (RFC822.SIZE)", uid))
	if err != nil {
		return nil, err
	}
	for _, r := range l {
		if m := sizeOf.FindStringSubmatch(r.text); m != nil {
			if n, _ := strconv.ParseInt(m[1], 10, 64); n > max {
				return nil, ErrLarge
			}
		}
	}
	if l, err = b.do(max+1<<20, fmt.Sprintf("UID FETCH %d (BODY.PEEK[])", uid)); err != nil {
		return nil, err
	}
	for _, r := range l {
		if strings.Contains(strings.ToUpper(r.text), "BODY[]") && len(r.data) > 0 {
			return r.data[0], nil
		}
	}
	return nil, nil
}

// Seen marks an email as read.
func (b *Box) Seen(uid uint32) error {
	_, err := b.do(10000, fmt.Sprintf(`UID STORE %d +FLAGS.SILENT (\Seen)`, uid))
	return err
}

func (b *Box) Close() {
	b.c.SetDeadline(time.Now().Add(3 * time.Second))
	io.WriteString(b.c, "bye LOGOUT\r\n")
	b.c.Close()
}

package mail

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/http/httptest"
	"net/mail"
	"strings"
	"testing"
	"time"
)

// server is a small mail server. It keeps what it was told and the last email.
type server struct {
	addr  *net.TCPAddr
	cert  *tls.Config
	trust *tls.Config
	ways  string // for signing in
	tls   bool   // offers STARTTLS
	full  bool   // encrypted from the start
	after string // answer to the email itself
	said  []string
	data  string
}

func start(t *testing.T, s *server) *server {
	h := httptest.NewUnstartedServer(nil)
	h.StartTLS()
	pool := x509.NewCertPool()
	pool.AddCert(h.Certificate())
	s.cert, s.trust = &tls.Config{Certificates: h.TLS.Certificates}, &tls.Config{RootCAs: pool}
	h.Close()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	s.addr = l.Addr().(*net.TCPAddr)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			s.talk(c)
		}
	}()
	return s
}

func (s *server) talk(c net.Conn) {
	defer func() { c.Close() }()
	safe := s.full
	if s.full {
		c = tls.Server(c, s.cert)
	}
	r := bufio.NewReader(c)
	say := func(x string) { io.WriteString(c, x+"\r\n") }
	say("220 test")
	for {
		l, err := r.ReadString('\n')
		if err != nil {
			return
		}
		l = strings.TrimSpace(l)
		s.said = append(s.said, l)
		switch f := strings.ToUpper(strings.Fields(l + " x")[0]); f {
		case "EHLO":
			if s.tls && !safe {
				say("250-test\r\n250 STARTTLS")
			} else {
				say("250-test\r\n250 AUTH " + s.ways)
			}
		case "STARTTLS":
			say("220 go")
			c = tls.Server(c, s.cert)
			r, safe = bufio.NewReader(c), true
		case "AUTH":
			if strings.Contains(l, "LOGIN") {
				for _, q := range []string{"Username:", "Password:"} {
					say("334 " + base64.StdEncoding.EncodeToString([]byte(q)))
					x, _ := r.ReadString('\n')
					b, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(x))
					s.said = append(s.said, string(b))
				}
				say("235 ok")
			} else if b, _ := base64.StdEncoding.DecodeString(strings.Fields(l)[2]); string(b) == "\x00me\x00secret" {
				say("235 ok")
			} else {
				say("535 5.7.8 wrong password")
			}
		case "RCPT":
			if strings.Contains(l, "nobody@") {
				say("550 5.1.1 no such user")
			} else {
				say("250 ok")
			}
		case "DATA":
			say("354 go")
			var b strings.Builder
			for {
				x, err := r.ReadString('\n')
				if err != nil || x == ".\r\n" {
					break
				}
				b.WriteString(strings.TrimPrefix(x, "."))
			}
			s.data = b.String()
			if s.after != "" {
				say(s.after)
			} else {
				say("250 ok")
			}
		case "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

func (s *server) account(sec, pass string) Account {
	return Account{Host: "127.0.0.1", Port: s.addr.Port, Security: sec, User: "me", Password: pass, From: mail.Address{Name: "Harbor & Söhne", Address: "sales@shop.example"}, TLS: s.trust}
}

func TestSend(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	msg := Message{ID: "1@shop.example", To: []string{"a@x.example"}, Cc: []string{"b@x.example"}, Subject: "Your quote\r\nBcc: spy@x.example", Text: "Hello\n.\nPrice: 5 €", HTML: "<p>Hello</p>", InReplyTo: "0@x.example",
		Files: []File{{Name: "quote 1.pdf", Mime: "application/pdf", Data: bytes.Repeat([]byte("PDF"), 100)}}}
	for _, k := range []struct {
		sec string
		s   *server
	}{{"starttls", &server{tls: true, ways: "PLAIN LOGIN"}}, {"tls", &server{full: true, ways: "PLAIN"}}, {"none", &server{ways: "LOGIN"}}} {
		s := start(t, k.s)
		if err := Send(ctx, s.account(k.sec, "secret"), msg, time.Now()); err != nil {
			t.Fatalf("%s: %v", k.sec, err)
		}
		if k.sec == "none" && !strings.Contains(strings.Join(s.said, "|"), "me|secret") {
			t.Errorf("the older sign-in: %q", s.said)
		}
		m, err := mail.ReadMessage(strings.NewReader(s.data))
		if err != nil {
			t.Fatal(err)
		}
		subject, _ := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
		from, _ := m.Header.AddressList("From")
		if m.Header.Get("Bcc") != "" || subject != "Your quote  Bcc: spy@x.example" || from[0].Name != "Harbor & Söhne" || m.Header.Get("In-Reply-To") != "<0@x.example>" || m.Header.Get("References") != "<0@x.example>" {
			t.Errorf("headers: %v", m.Header)
		}
		_, p, _ := mime.ParseMediaType(m.Header.Get("Content-Type"))
		mr := multipart.NewReader(m.Body, p["boundary"])
		one, _ := mr.NextPart()
		_, p, _ = mime.ParseMediaType(one.Header.Get("Content-Type"))
		text, err := multipart.NewReader(one, p["boundary"]).NextPart()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(quotedprintable.NewReader(text))
		if text.Header.Get("Content-Transfer-Encoding") == "" { // the reader took it off already
			b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
		}
		if got := strings.ReplaceAll(string(b), "\r\n", "\n"); got != msg.Text {
			t.Errorf("text: %q", got)
		}
		file, _ := mr.NextPart()
		b, _ = io.ReadAll(base64.NewDecoder(base64.StdEncoding, file))
		if file.FileName() != "quote 1.pdf" || !bytes.Equal(b, msg.Files[0].Data) {
			t.Errorf("file %s, %d bytes", file.FileName(), len(b))
		}
	}
}

func TestRefused(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	final := func(err error) bool { var p Permanent; return errors.As(err, &p) }
	s := start(t, &server{ways: "PLAIN"})
	if err := Check(ctx, s.account("starttls", "secret")); !final(err) || strings.Contains(strings.Join(s.said, " "), "AUTH") {
		t.Errorf("the password must not go over an open line: %v %q", err, s.said)
	}
	if err := Check(ctx, s.account("none", "wrong")); !final(err) || !strings.Contains(err.Error(), "wrong password") {
		t.Errorf("a wrong password: %v", err)
	}
	m := Message{ID: "1@x", To: []string{"nobody@x.example"}, Subject: "x", Text: "x"}
	if err := Send(ctx, s.account("none", "secret"), m, time.Now()); !final(err) || !strings.Contains(err.Error(), "nobody@x.example") {
		t.Errorf("an address that is not there: %v", err)
	}
	busy := start(t, &server{ways: "PLAIN", after: "451 try again later"})
	m.To = []string{"a@x.example"}
	if err := Send(ctx, busy.account("none", "secret"), m, time.Now()); err == nil || final(err) {
		t.Errorf("a busy server is tried again: %v", err)
	}
	safe := start(t, &server{full: true, ways: "PLAIN"})
	a := safe.account("tls", "secret")
	a.TLS = nil
	if err := Check(ctx, a); err == nil || len(safe.said) > 0 {
		t.Errorf("a certificate that nobody knows: %v", err)
	}
}

func TestAddress(t *testing.T) {
	for in, want := range map[string]string{"a@b.example": "a@b.example", " Ali <ali@b.example> ": "ali@b.example", "a@b.example, c@d.example": "", "a@b.example\r\nBcc: x@y.example": "", "nobody": "", "": "", "a@[127.0.0.1]": "", "@b.example": ""} {
		if got, err := Address(in); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
}

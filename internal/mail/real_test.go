package mail

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"strconv"
	"testing"
	"time"
)

// TestRealServer runs against a real IMAP server when one is named: IMAP_TEST=127.0.0.1:9643, user "anna", password "real-pass".
func TestRealServer(t *testing.T) {
	at := os.Getenv("IMAP_TEST")
	if at == "" {
		t.Skip("no server is named")
	}
	host, port, _ := net.SplitHostPort(at)
	a := Account{Host: host, Security: "none", User: "anna" + fmt.Sprint(time.Now().UnixNano()), Password: "real-pass"}
	a.Port, _ = strconv.Atoi(port)
	b, err := OpenBox(context.Background(), a, "")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if b.Next != 1 || b.Validity == 0 {
		t.Fatal("empty box:", b.Next, b.Validity)
	}
	put := func(folder, raw string) {
		q, _ := quoted(folder)
		b.n++
		tag := fmt.Sprintf("s%d", b.n)
		fmt.Fprintf(b.c, "%s APPEND %s {%d+}\r\n%s\r\n", tag, q, len(raw), raw)
		for {
			r, err := b.reply(1000)
			if err != nil {
				t.Fatal(err)
			}
			if len(r.text) > len(tag) && r.text[:len(tag)] == tag {
				if !bytes.Contains([]byte(r.text), []byte(" OK")) {
					t.Fatal(r.text)
				}
				return
			}
		}
	}
	sent, err := b.Sent()
	if err != nil || sent != "Gesendete &ANw-ber" {
		t.Fatal("sent folder:", sent, err)
	}
	for i := range 3 {
		put("INBOX", fmt.Sprintf("From: Ahmed <ahmed%d@x.test>\r\nTo: anna@y.test\r\nMessage-ID: <m%d@x.test>\r\nSubject: Hello\r\n\r\nText %d\r\n", i, i, i))
	}
	put(sent, "From: anna@y.test\r\nTo: ahmed1@x.test\r\nMessage-ID: <s1@y.test>\r\nSubject: Re: Hello\r\n\r\nYes\r\n")
	if err = b.Open("INBOX"); err != nil || b.Next != 4 {
		t.Fatal(b.Next, err)
	}
	if l, err := b.Since(2); err != nil || len(l) != 2 {
		t.Fatal(l, err)
	}
	if l, err := b.Since(4); err != nil || len(l) != 0 {
		t.Fatal(l, err)
	}
	if l, err := b.From(time.Now().AddDate(0, 0, -30)); err != nil || len(l) != 3 {
		t.Fatal(l, err)
	}
	if h, err := b.Head(2); err != nil || !bytes.Contains(h, []byte("ahmed1@x.test")) || bytes.Contains(h, []byte("Text")) {
		t.Fatal(string(h), err)
	}
	if x, err := b.Fetch(2, 1<<20); err != nil || !bytes.Contains(x, []byte("Text 1")) {
		t.Fatal(string(x), err)
	}
	if err = b.Seen(2); err != nil {
		t.Fatal(err)
	}
	if err = b.Open(sent); err != nil || b.Next != 2 {
		t.Fatal(b.Next, err)
	}
	a.Token, a.Password = "no-such-token", ""
	began := time.Now()
	if x, err := OpenBox(context.Background(), a, ""); err == nil {
		x.Close()
		t.Fatal("a wrong token is taken")
	} else if time.Since(began) > 20*time.Second {
		t.Fatal("it waited", err)
	} else {
		t.Log(err)
	}
}

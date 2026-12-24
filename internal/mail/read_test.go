package mail

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

func TestRead(t *testing.T) {
	pic := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", 20000)))
	raw := strings.ReplaceAll(`Return-Path: <sara@shop.test>
From: =?iso-8859-1?Q?Sara_M=FCller?= <Sara@shop.test>
To: "Help, please" <help@x.test>, other@x.test
Cc: boss@shop.test
Subject: =?UTF-8?B?`+base64.StdEncoding.EncodeToString([]byte("Re: Tisch kaputt – wann?"))+`?=
Message-ID: <abc@shop.test>
In-Reply-To: <t1.k.r@x.test>
References: <first@x.test> <t1.k.r@x.test>
Date: Thu, 24 Dec 2026 10:00:00 +0500
Content-Type: multipart/mixed; boundary=A

--A
Content-Type: multipart/alternative; boundary=B

--B
Content-Type: text/plain; charset=iso-8859-1
Content-Transfer-Encoding: quoted-printable

Das Bein ist sch=E4big =3D kaputt.

On Thu, 24 Dec 2026 at 09:00, Northwind Living
<help@x.test> wrote:
> Hello
--B
Content-Type: text/html

<p>no</p>
--B--
--A
Content-Type: image/png; name="photo.png"
Content-Transfer-Encoding: base64

`+pic+`
--A--
`, "\n", "\r\n")
	m, err := Read([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if m.From.Name != "Sara Müller" || m.From.Address != "Sara@shop.test" || m.Subject != "Re: Tisch kaputt – wann?" || m.ID != "abc@shop.test" || m.References[len(m.References)-1] != "t1.k.r@x.test" || len(m.To) != 2 || m.Cc[0] != "boss@shop.test" || m.Auto != "" {
		t.Errorf("head %+v", m)
	}
	if m.Text != "Das Bein ist schäbig = kaputt." || !strings.HasPrefix(m.Quoted, "On Thu") {
		t.Errorf("text %q %q", m.Text, m.Quoted)
	}
	if len(m.Files) != 1 || m.Files[0].Name != "photo.png" || len(m.Files[0].Data) != 20000 {
		t.Error("files", len(m.Files))
	}
}

func TestReadKinds(t *testing.T) {
	for _, c := range []struct{ head, body, auto string }{
		{"", "hi", ""}, {"Auto-Submitted: no\n", "hi", ""}, {"Auto-Submitted: auto-replied (vacation)\n", "away", "reply"}, {"Auto-Submitted: auto-generated\n", "x", "auto"}, {"Precedence: bulk\n", "x", "list"}, {"List-Id: <news.x>\n", "x", "list"},
		{"Content-Type: multipart/report; report-type=delivery-status; boundary=R\n", "--R\n\nNot delivered\n--R\nContent-Type: message/delivery-status\n\nStatus: 5.1.1\n--R\nContent-Type: message/rfc822\n\nMessage-ID: <ours@x.test>\nSubject: a\n\nb\n--R--\n", "bounce"},
	} {
		m, err := Read([]byte("From: a@b.test\nSubject: s\n" + c.head + "\n" + c.body))
		if err != nil || m.Auto != c.auto {
			t.Errorf("%q: %v %+v", c.head, err, m)
		} else if c.auto == "bounce" && (len(m.References) != 1 || m.References[0] != "ours@x.test" || m.Text != "Not delivered") {
			t.Errorf("bounce %+v", m)
		}
	}
	if m, err := Read([]byte("garbage line\nFrom: a@b.test\nbroken\nSubject: s\n\nhello")); err != nil || m.Text != "hello" {
		t.Error("broken head", err, m)
	}
	for _, bad := range []string{"", "Subject: x\n\ny", "From: nobody\n\nx"} {
		if _, err := Read([]byte(bad)); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}

func TestSplit(t *testing.T) {
	for _, c := range [][3]string{
		{"Yes.\n\n> Do you\n> agree?", "Yes.", "> Do you\n> agree?"},
		{"Thanks\n\n--- " + Above + " ---\nold", "Thanks", "--- " + Above + " ---\nold"},
		{"New\n________________________________\nFrom: Help <h@x>\nSent: Monday\nTo: me\nSubject: x\n\nold", "New", "________________________________\nFrom: Help <h@x>\nSent: Monday\nTo: me\nSubject: x\n\nold"},
		{"Ja\n\nAm 24.12.2026 um 10:00 schrieb Help <h@x.test>:\n> alt", "Ja", "Am 24.12.2026 um 10:00 schrieb Help <h@x.test>:\n> alt"},
		{"> quoted\nMy answer in between\n> more\nAnd here", "> quoted\nMy answer in between\n> more\nAnd here", ""},
		{"From: Karachi we need 3 chairs", "From: Karachi we need 3 chairs", ""},
		{"-----Original Message-----\nFrom: x\nall", "-----Original Message-----\nFrom: x\nall", ""},
	} {
		if a, b := Split(c[0]); a != c[1] || b != c[2] {
			t.Errorf("%q\n got %q | %q", c[0], a, b)
		}
	}
}

func TestFromHTML(t *testing.T) {
	got := FromHTML(`<html><head><style>p{color:red}</style><title>t</title></head><body><p>Hello&nbsp;<b>you</b>, see <a href="https://x.test/a">this page</a>.</p><div>Line one<br>line  two</div><ul><li>a</li><li>b</li></ul><script>alert(1)</script><blockquote><div>old<br>words</div></blockquote></body></html>`)
	want := "Hello\u00a0you, see this page (https://x.test/a).\n\nLine one\nline two\n- a\n- b\n> old\n> words"
	if got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

// box is a small IMAP server with two emails.
func box(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				fmt.Fprint(c, "* OK hello\r\n")
				r := bufio.NewScanner(c)
				for r.Scan() {
					tag, cmd, _ := strings.Cut(r.Text(), " ")
					switch {
					case cmd == `LOGIN "me" "a\"b"`:
					case strings.HasPrefix(cmd, "LOGIN"):
						fmt.Fprintf(c, "%s NO [AUTHENTICATIONFAILED] wrong\r\n", tag)
						continue
					case strings.HasPrefix(cmd, "SELECT"):
						fmt.Fprint(c, "* 2 EXISTS\r\n* OK [UIDVALIDITY 77] ok\r\n* OK [UIDNEXT 9] next\r\n")
					case strings.HasPrefix(cmd, "UID SEARCH"):
						fmt.Fprint(c, "* SEARCH 8 5\r\n")
					case strings.Contains(cmd, "RFC822.SIZE"):
						fmt.Fprint(c, "* 1 FETCH (UID 5 RFC822.SIZE 12)\r\n")
					case strings.Contains(cmd, "BODY.PEEK"):
						fmt.Fprint(c, "* 1 FETCH (UID 5 BODY[] {12}\r\nFrom: a\r\n)\r\n FLAGS ())\r\n")
					}
					fmt.Fprintf(c, "%s OK done\r\n", tag)
				}
			}()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

func TestBox(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	a := Account{Host: "127.0.0.1", Port: box(t), Security: "none", User: "me", Password: `a"b`}
	b, err := OpenBox(ctx, a, "")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if b.Validity != 77 || b.Next != 9 {
		t.Error("numbers", b.Validity, b.Next)
	}
	if l, err := b.Since(6); err != nil || len(l) != 1 || l[0] != 8 {
		t.Error("since", l, err)
	}
	if m, err := b.Fetch(5, 100); err != nil || string(m) != "From: a\r\n)\r\n"[:12] {
		t.Errorf("fetch %q %v", m, err)
	}
	if _, err := b.Fetch(5, 5); err != ErrLarge {
		t.Error("a large email was read", err)
	}
	a.Password = "no"
	if _, err := OpenBox(ctx, a, ""); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Error("wrong password", err)
	}
}

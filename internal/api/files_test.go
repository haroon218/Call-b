package api

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A contract ends soon: the owner of the customer hears about it once, and again only when the day was changed.
func TestFileEnds(t *testing.T) {
	e := setup(t)
	ctx, a := context.Background(), e.login(e.tag+"-0@t.test")
	c := e.must(a, "POST", "/api/r/contacts", M{"name": "Hotel Mira", "phone": "+923001112233"})
	n := int64(c["id"].(float64))
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	f, _ := w.CreateFormFile("file", "Lease.pdf")
	f.Write([]byte("%PDF-1.4 x"))
	w.Close()
	r := httptest.NewRequest("POST", "/api/files/of/contacts/"+itoa(n), &b)
	r.Header.Set("Authorization", "Bearer "+a)
	r.Header.Set("Content-Type", w.FormDataContentType())
	rec := httptest.NewRecorder()
	if e.h.ServeHTTP(rec, r); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body)
	}
	var id int64
	if err := e.d.Sys.QueryRow(ctx, "SELECT id FROM record_files WHERE contact_id=$1", n).Scan(&id); err != nil {
		t.Fatal(err)
	}
	e.d.Sys.Exec(ctx, "INSERT INTO webhooks(company_id,name,url,events,enabled) VALUES($1,'All','http://127.0.0.1:1/x','{file.ending}',true)", e.a)
	day := func(add int) string {
		var d string
		e.d.Sys.QueryRow(ctx, "SELECT ((now() AT TIME ZONE timezone)::date+$2::int)::text FROM companies WHERE id=$1", e.a, add).Scan(&d)
		return d
	}
	said := func(want int) (n int) { // it is written in the background
		for i := 0; i < 40; i++ {
			time.Sleep(50 * time.Millisecond)
			e.d.Sys.QueryRow(ctx, "SELECT count(*) FROM webhook_deliveries WHERE company_id=$1 AND event='file.ending'", e.a).Scan(&n)
			if n > want || n == want && i > 5 {
				return
			}
		}
		return
	}
	ends := func(add int) {
		e.must(a, "PUT", "/api/files/"+itoa(id), M{"name": "Lease.pdf", "ends_on": day(add)})
		e.s.fileTick(ctx)
	}
	for i, x := range []struct{ add, want int }{{40, 0}, {9, 1}, {9, 1}, {12, 2}, {-3, 2}} {
		if ends(x.add); said(x.want) != x.want {
			t.Fatalf("step %d: a file that ends in %d days: told %d times, want %d", i, x.add, said(x.want), x.want)
		}
	}
	e.must(a, "PUT", "/api/files-setup", M{"file_days": 0})
	if ends(5); said(2) != 2 {
		t.Fatal("switched off, but told")
	}
	if strings.Contains(cleanName("a/b\\c\x00.txt"), "/") {
		t.Fatal("name")
	}
}

// Who works in a queue has its messages, the owner of an extension theirs, everybody else nothing.
func TestVoicemailRights(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	a := e.login(e.tag + "-0@t.test")
	var admin, call, rec, q int64
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(e.d.Sys.QueryRow(ctx, "SELECT id FROM users WHERE email=$1", e.tag+"-0@t.test").Scan(&admin))
	e.d.Sys.Exec(ctx, "UPDATE companies SET modules='{calls,telephony,flows,crm}' WHERE id=$1", e.a)
	must(e.d.Sys.QueryRow(ctx, "INSERT INTO queues(company_id,name,number) VALUES($1,'Front','300') RETURNING id", e.a).Scan(&q))
	must(e.d.Sys.QueryRow(ctx, "INSERT INTO calls(company_id,direction,source,from_number,to_number,status,result,started_at,ended_at) VALUES($1,'inbound','trunk','923001112233','92','ended','voicemail',now(),now()) RETURNING id", e.a).Scan(&call))
	must(e.d.Sys.QueryRow(ctx, "INSERT INTO recordings(company_id,call_id,kind,path,seconds,queue_id,words,text_state) VALUES($1,$2,'voicemail','x.wav',4,$3,'My lamp is broken','done') RETURNING id", e.a, call, q).Scan(&rec))
	role := e.must(a, "POST", "/api/r/roles", M{"name": "Desk", "permissions": []string{"agent.use"}})
	mail := e.tag + "-desk@t.test"
	u := e.must(a, "POST", "/api/r/users", M{"name": "Desk", "email": mail, "role_id": role["id"], "password": pass})
	_, err := e.d.Sys.Exec(ctx, "UPDATE users SET must_change_password=false WHERE id=$1", int64(u["id"].(float64)))
	_ = err
	d := e.login(mail)
	n := func(tok, q string) int {
		return len(e.must(tok, "GET", "/api/desk/voicemails?show=open"+q, nil)["rows"].([]any))
	}
	if n(a, "") != 1 || n(a, "&q=LAMP") != 1 || n(a, "&q=%25") != 0 || n(d, "") != 0 {
		t.Fatal("the administrator has it, who is not in the queue does not", n(a, ""), n(a, "&q=LAMP"), n(a, "&q=%25"), n(d, ""))
	}
	e.deny(404, d, "POST", "/api/desk/voicemails/"+itoa(rec), M{"done": true})
	_, err = e.d.Sys.Exec(ctx, "INSERT INTO queue_members(company_id,queue_id,user_id) VALUES($1,$2,$3)", e.a, q, int64(u["id"].(float64)))
	must(err)
	if n(d, "") != 1 {
		t.Fatal("who works in the queue has it")
	}
	e.must(d, "POST", "/api/desk/voicemails/"+itoa(rec), M{"done": true})
	if n(a, "") != 0 {
		t.Fatal("it is done")
	}
	e.must(a, "PUT", "/api/voicemail-setup", M{"queue_people": false})
	e.deny(404, d, "POST", "/api/desk/voicemails/"+itoa(rec), M{"done": false})
	e.deny(403, d, "PUT", "/api/voicemail-setup", M{"queue_people": true})
	b := e.login(e.tag + "-1@t.test")
	e.deny(404, b, "POST", "/api/desk/voicemails/"+itoa(rec), M{"done": false})
}

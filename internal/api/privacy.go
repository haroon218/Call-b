package api

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/mail"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/haroon218/call-b/internal/safe"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// Data of one person: requests for a copy, a correction or a deletion, from the first question to the proof.

const privacyEdit = "privacy.edit"

type privacySetup struct {
	Code       string   `json:"code"`
	On         bool     `json:"page_on"`
	Title      string   `json:"title"`
	Words      string   `json:"words"`
	Kinds      []string `json:"kinds"`
	Policy     string   `json:"policy"`
	Days       int      `json:"days"`
	LinkDays   int      `json:"link_days"`
	MoneyYears int      `json:"money_years"`
	MoneyWhy   string   `json:"money_why"`
}

var requestKinds = []string{"copy", "correct", "delete"}

// privacy reads the rules of a company, and makes them the first time.
func (s *Server) privacy(ctx context.Context, company int64) (p privacySetup, err error) {
	const q = "SELECT code,page_on,title,words,kinds,policy,days,link_days,money_years,money_why FROM privacy_setup WHERE company_id=$1"
	scan := func() error {
		return s.DB.Sys.QueryRow(ctx, q, company).Scan(&p.Code, &p.On, &p.Title, &p.Words, &p.Kinds, &p.Policy, &p.Days, &p.LinkDays, &p.MoneyYears, &p.MoneyWhy)
	}
	if err = scan(); db.NotFound(err) {
		if _, err = s.DB.Sys.Exec(ctx, "INSERT INTO privacy_setup(company_id,code) VALUES($1,$2) ON CONFLICT DO NOTHING", company, secure.Token(8)); err == nil {
			err = scan()
		}
	}
	p.Title, p.Words, p.MoneyWhy = first(p.Title, "Your data"), first(p.Words, "Ask what we know about you, have it corrected, or have it deleted. We answer by email."), first(p.MoneyWhy, "The law asks us to keep orders, payments and signed agreements.")
	return
}

type dataRequest struct {
	ID, Company          int64
	Kind, Status, Source string
	Name, Email, Phone   string
	Contacts             []int64
	EmailOK, PhoneOK     bool
	Job, File            string
	Created              time.Time
}

func (s *Server) dataRequest(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, company, id int64) (*dataRequest, error) {
	d := &dataRequest{}
	err := q.QueryRow(ctx, "SELECT id,company_id,kind,status,source,name,email,phone,contacts,email_ok,phone_ok,job,file,created_at FROM data_requests WHERE id=$1 AND company_id=$2 AND status<>'confirm'", id, company).
		Scan(&d.ID, &d.Company, &d.Kind, &d.Status, &d.Source, &d.Name, &d.Email, &d.Phone, &d.Contacts, &d.EmailOK, &d.PhoneOK, &d.Job, &d.File, &d.Created)
	if db.NotFound(err) {
		return nil, notFound()
	}
	return d, err
}

// person collects the contacts, numbers and addresses of a request. What a stranger typed counts only when it is proved.
func (s *Server) person(ctx context.Context, d *dataRequest) (*person, error) {
	p := &person{Company: d.Company, IDs: []int64{}, Phones: []string{}, Emails: []string{}, Rows: []int64{}}
	cc := s.countryOf(ctx, d.Company)
	add := func(phone, mail string) {
		for _, x := range phoneForms(phone, cc) {
			if !slices.Contains(p.Phones, x) {
				p.Phones = append(p.Phones, x)
			}
		}
		if mail = strings.ToLower(strings.TrimSpace(mail)); strings.Contains(mail, "@") && !slices.Contains(p.Emails, mail) {
			p.Emails = append(p.Emails, mail)
		}
	}
	rows, err := s.DB.Sys.Query(ctx, "SELECT id,phone,alt_phone,email FROM contacts WHERE company_id=$1 AND id=ANY($2)", d.Company, d.Contacts)
	if err != nil {
		return nil, err
	}
	var id int64
	var a, b, m string
	if _, err = pgx.ForEachRow(rows, []any{&id, &a, &b, &m}, func() error { p.IDs = append(p.IDs, id); add(a, m); add(b, ""); return nil }); err != nil {
		return nil, err
	}
	if d.EmailOK || d.Source != "page" {
		add("", d.Email)
	}
	if d.PhoneOK || d.Source != "page" {
		add(d.Phone, "")
	}
	return p, nil
}

type partCount struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Group string `json:"group"`
	How   string `json:"how"`
	Money bool   `json:"money"`
	N     int64  `json:"n"`
}

// holdings counts what there is about a person.
func (s *Server) holdings(ctx context.Context, tx pgx.Tx, p *person) ([]partCount, error) {
	out := []partCount{}
	if p.none() {
		return out, nil
	}
	for i := range dataParts {
		x := &dataParts[i]
		c := partCount{x.Key, x.Label, x.Group, x.How, x.Money, 0}
		q, args := p.sql("SELECT count(*) FROM " + x.From)
		if err := tx.QueryRow(ctx, q, args...).Scan(&c.N); err != nil {
			return nil, fmt.Errorf("%s: %w", x.Key, err)
		}
		if c.N > 0 {
			out = append(out, c)
		}
	}
	return out, nil
}

// waits lists what is still going on with a person. A call has to end first; the rest is for somebody to decide.
func (s *Server) waits(ctx context.Context, tx pgx.Tx, p *person) (l []M, call bool, err error) {
	l = []M{}
	if p.none() {
		return
	}
	for _, x := range [][3]string{
		{"call", "%d call is going on right now", "SELECT count(*) FROM calls t WHERE t.ended_at IS NULL AND t.started_at>now()-interval '6 hours' AND " + callsOf},
		{"orders", "%d order waits for its confirmation", "SELECT count(*) FROM orders t WHERE t.status IN ('pending','calling','review','agent','change_requested') AND " + by("t.phone=ANY(:ph) OR lower(t.email)=ANY(:em)")},
		{"chat_orders", "%d order from a chat is not finished", "SELECT count(*) FROM chat_orders t WHERE t.status IN ('new','accepted') AND " + by("t.phone=ANY(:ph)")},
		{"payments", "%d payment is still open", "SELECT count(*) FROM payments t WHERE t.status IN ('open','check') AND " + by("t.phone=ANY(:ph) OR lower(t.email)=ANY(:em)")},
		{"parcels", "%d parcel is on its way", "SELECT count(*) FROM parcels t WHERE t.state IN ('booked','on_way','out','failed') AND t.created_at>now()-interval '60 days' AND " + by("t.phone=ANY(:ph)")},
		{"returns", "%d return is not finished", "SELECT count(*) FROM returns t WHERE t.state IN ('asked','approved','sent','arrived') AND " + by("t.phone=ANY(:ph) OR lower(t.email)=ANY(:em)")},
		{"tickets", "%d ticket is open", "SELECT count(*) FROM tickets t WHERE t.status NOT IN ('resolved','closed') AND " + ticketsOf},
		{"meetings", "%d meeting is planned", "SELECT count(*) FROM meetings t WHERE t.status='planned' AND t.starts_at>now() AND " + theirs},
	} {
		var n int
		q, args := p.sql(x[2])
		if err = tx.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			return
		}
		if n > 0 {
			t := fmt.Sprintf(x[1], n)
			if n > 1 {
				a, b, _ := strings.Cut(t[len(itoa(int64(n)))+1:], " ")
				b = strings.NewReplacer("is ", "are ", "waits ", "wait ", "its ", "their ").Replace(b)
				t = fmt.Sprintf("%d %ss %s", n, a, b)
			}
			call = call || x[0] == "call"
			l = append(l, M{"key": x[0], "text": t, "must": x[0] == "call"})
		}
	}
	return
}

// mark is what stays of a number or an address: it can be compared, but not turned back.
func (s *Server) mark(company int64, v string) string {
	return secure.HMACHex(string(s.Box.Derive("erased-people")), []byte(itoa(company)+":"+v))[:40]
}

func (s *Server) marks(p *person) []string {
	l := []string{}
	for _, x := range p.Phones {
		if x[0] != '+' && x[0] != '0' {
			l = append(l, s.mark(p.Company, x))
		}
	}
	for _, x := range p.Emails {
		l = append(l, s.mark(p.Company, x))
	}
	return l
}

// erasedBefore says who asked to be deleted, so that an old list does not bring them back.
func (s *Server) erasedBefore(ctx context.Context, company int64) (func(phone, mail string) bool, error) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT DISTINCT unnest(marks) FROM erasures WHERE company_id=$1", company)
	if err != nil {
		return nil, err
	}
	l, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	set := make(map[string]bool, len(l))
	for _, x := range l {
		set[x] = true
	}
	return func(phone, mail string) bool {
		if len(set) == 0 {
			return false
		}
		mail = strings.ToLower(strings.TrimSpace(mail))
		return phone != "" && set[s.mark(company, phone)] || mail != "" && set[s.mark(company, mail)]
	}, nil
}

// cameBack counts people that a list wanted to bring back.
func (s *Server) cameBack(ctx context.Context, company int64, marks []string) {
	if len(marks) > 0 {
		s.DB.Sys.Exec(ctx, "UPDATE erasures SET back=back+1,back_at=now() WHERE company_id=$1 AND marks && $2", company, marks)
	}
}

// ── the copy ──

type personFile struct{ name, path string }

// personFiles are the recordings and the files from chats and tickets, with the name that the copy uses for each.
func (s *Server) personFiles(ctx context.Context, tx pgx.Tx, p *person) (recs, media []personFile, err error) {
	q, args := p.sql("SELECT r.id,r.path FROM recordings r JOIN calls t ON t.id=r.call_id WHERE " + callsOf + " ORDER BY r.id")
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return
	}
	var id int64
	var a, b string
	if _, err = pgx.ForEachRow(rows, []any{&id, &a}, func() error {
		recs = append(recs, personFile{fmt.Sprintf("recording-%d.wav", id), s.recordingPath(a)})
		return nil
	}); err != nil {
		return
	}
	clean := func(v string) string {
		return strings.Map(func(r rune) rune {
			if strings.ContainsRune(`/\:*?"<>|`, r) || r < 32 {
				return '-'
			}
			return r
		}, v)
	}
	q, args = p.sql("SELECT t.id,t.token,t.name FROM record_files t WHERE " + filesOf + " ORDER BY t.id")
	if rows, err = tx.Query(ctx, q, args...); err != nil {
		return
	}
	if _, err = pgx.ForEachRow(rows, []any{&id, &a, &b}, func() error {
		media = append(media, personFile{fmt.Sprintf("kept-%d-%s", id, clean(b)), s.mediaPath(a)})
		return nil
	}); err != nil {
		return
	}
	q, args = p.sql("SELECT t.id,coalesce(nullif(t.final_token,''),t.token),t.title FROM papers t WHERE NOT t.template AND t.final_token||t.token<>'' AND " + theirs + " ORDER BY t.id")
	if rows, err = tx.Query(ctx, q, args...); err != nil {
		return
	}
	if _, err = pgx.ForEachRow(rows, []any{&id, &a, &b}, func() error {
		media = append(media, personFile{fmt.Sprintf("document-%d.pdf", id), s.mediaPath(a)})
		return nil
	}); err != nil {
		return
	}
	q, args = p.sql("SELECT t.id,m.token,m.name FROM messages t JOIN conversations c ON c.id=t.conversation_id JOIN media_files m ON m.token=t.media->>'file' AND m.company_id=t.company_id AND NOT m.library WHERE " + chatsOf +
		" UNION ALL SELECT m.id,m.token,m.name FROM media_files m JOIN returns t ON t.company_id=m.company_id AND m.id=ANY(t.photos) WHERE " + by("t.phone=ANY(:ph) OR lower(t.email)=ANY(:em)") +
		" UNION ALL SELECT m.id,m.token,m.name FROM media_files m JOIN tickets t ON t.id=m.ticket_id WHERE " + ticketsOf +
		" UNION ALL SELECT t.id,m.token,CASE WHEN m.id=t.file_id THEN 'fax-.pdf' ELSE 'fax-.tif' END FROM media_files m JOIN faxes t ON m.id IN (t.file_id,t.picture_id) WHERE " + faxesOf)
	if rows, err = tx.Query(ctx, q, args...); err != nil {
		return
	}
	_, err = pgx.ForEachRow(rows, []any{&id, &a, &b}, func() error {
		if strings.HasPrefix(b, "fax-") {
			media = append(media, personFile{fmt.Sprintf("fax-%d%s", id, strings.TrimPrefix(b, "fax-")), s.mediaPath(a)})
			return nil
		}
		media = append(media, personFile{fmt.Sprintf("chat-%d-%s", id, clean(b)), s.mediaPath(a)})
		return nil
	})
	return
}

type copyPart struct {
	Label string
	Key   string
	Cols  []string
	Rows  [][]string
	raw   []json.RawMessage
}

func words(k string) string { return upper(strings.ReplaceAll(k, "_", " ")) }

// shown writes one value the way a person reads it.
func shown(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case bool:
		return map[bool]string{true: "yes", false: "no"}[x]
	case string:
		if t, err := time.Parse(time.RFC3339Nano, x); err == nil && len(x) >= 19 {
			return t.UTC().Format("2 Jan 2006 15:04")
		}
		return x
	case []any:
		l := []string{}
		for _, y := range x {
			l = append(l, shown(y))
		}
		return strings.Join(l, "\n")
	case map[string]any:
		l := []string{}
		for k, y := range x {
			if t := shown(y); t != "" {
				l = append(l, words(k)+": "+t)
			}
		}
		slices.Sort(l)
		return strings.Join(l, "\n")
	}
	return fmt.Sprint(v)
}

var copyPage = template.Must(template.New("copy").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Data about {{.Name}}</title><style>
body{margin:0;background:#eef1f7;color:#0f172a;font:15px/1.5 system-ui,-apple-system,"Segoe UI",Roboto,sans-serif}main{max-width:1080px;margin:32px auto;padding:0 20px}h1{font-size:26px;margin:0 0 6px}h2{font-size:18px;margin:34px 0 10px}p{color:#475569;margin:0 0 6px;max-width:70ch}nav{display:flex;flex-wrap:wrap;gap:6px 18px;margin:22px 0;padding:16px 18px;background:#fff;border:1px solid #dbe1ec;border-radius:10px}a{color:#1d4ed8}
.box{overflow-x:auto;background:#fff;border:1px solid #dbe1ec;border-radius:10px}table{border-collapse:collapse;width:100%;font-size:14px}th,td{text-align:left;vertical-align:top;padding:9px 13px;border-top:1px solid #e3e8f1;white-space:pre-line;min-width:90px;overflow-wrap:anywhere}thead th{border:0;font-weight:600;color:#475569;white-space:nowrap;background:#f6f8fc}tbody th{width:200px;font-weight:600;color:#475569}</style></head><body><main>
<h1>Data about {{.Name}}</h1><p>{{.Company}} made this copy on {{.Day}}. All times are UTC. The same data is in data.json and in the folder “tables”, for other software.</p>
<nav>{{range .Parts}}<a href="#{{.Key}}">{{.Label}} ({{len .Rows}})</a>{{end}}</nav>
{{range .Parts}}{{$c := .Cols}}<h2 id="{{.Key}}">{{.Label}}</h2><div class="box"><table>{{if eq (len .Rows) 1}}<tbody>{{range $r := .Rows}}{{range $i, $v := $r}}{{if $v}}<tr><th>{{index $c $i}}</th><td>{{$v}}</td></tr>{{end}}{{end}}{{end}}</tbody>{{else}}<thead><tr>{{range $c}}<th>{{.}}</th>{{end}}</tr></thead><tbody>{{range .Rows}}<tr>{{range .}}<td>{{.}}</td>{{end}}</tr>{{end}}</tbody>{{end}}</table></div>{{end}}
</main></body></html>`))

// writeCopy makes the ZIP: a page to read, tables, one file for other software, and the recordings and files themselves.
func (s *Server) writeCopy(ctx context.Context, d *dataRequest, to string) (counts M, err error) {
	p, err := s.person(ctx, d)
	if err != nil {
		return nil, err
	}
	if p.none() {
		return nil, errors.New("nobody is chosen yet")
	}
	counts = M{}
	parts := []copyPart{}
	var files []personFile
	var company string
	err = pgx.BeginTxFunc(ctx, s.DB.Sys, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "SELECT name FROM companies WHERE id=$1", d.Company).Scan(&company); err != nil {
			return err
		}
		for i := range dataParts {
			x := &dataParts[i]
			q, args := p.sql("SELECT row_to_json(x) FROM (SELECT " + x.Cols + " FROM " + x.From + " ORDER BY " + x.Order + ") x")
			rows, err := tx.Query(ctx, q, args...)
			if err != nil {
				return fmt.Errorf("%s: %w", x.Key, err)
			}
			c := copyPart{Label: x.Label, Key: x.Key}
			if c.raw, err = pgx.CollectRows(rows, pgx.RowTo[json.RawMessage]); err != nil {
				return fmt.Errorf("%s: %w", x.Key, err)
			}
			if len(c.raw) == 0 {
				continue
			}
			names := []string{}
			for _, r := range c.raw {
				m := map[string]any{}
				if err = json.Unmarshal(r, &m); err != nil {
					return err
				}
				if len(names) == 0 {
					dec := json.NewDecoder(bytes.NewReader(r)) // the order of the columns
					dec.Token()
					for dec.More() {
						k, _ := dec.Token()
						var skip json.RawMessage
						dec.Decode(&skip)
						names = append(names, k.(string))
						c.Cols = append(c.Cols, words(k.(string)))
					}
				}
				line := make([]string, len(names))
				for i, k := range names {
					line[i] = shown(m[k])
				}
				c.Rows = append(c.Rows, line)
			}
			parts = append(parts, c)
			counts[x.Key] = len(c.raw)
		}
		recs, media, err := s.personFiles(ctx, tx, p)
		files = append(recs, media...)
		return err
	})
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	z := zip.NewWriter(f)
	w, err := z.Create("Read me first.html")
	if err != nil {
		return nil, err
	}
	if err = copyPage.Execute(w, M{"Name": first(d.Name, d.Email, d.Phone, "you"), "Company": company, "Day": time.Now().UTC().Format("2 January 2006"), "Parts": parts}); err != nil {
		return nil, err
	}
	all := map[string][]json.RawMessage{}
	for _, c := range parts {
		all[c.Key] = c.raw
		if w, err = z.Create("tables/" + c.Label + ".csv"); err != nil {
			return nil, err
		}
		w.Write([]byte("\xEF\xBB\xBF"))
		cw := csv.NewWriter(w)
		cw.Write(c.Cols)
		for _, r := range c.Rows {
			for i := range r {
				r[i] = csvSafe(r[i])
			}
			cw.Write(r)
		}
		cw.Flush()
	}
	if w, err = z.Create("data.json"); err != nil {
		return nil, err
	}
	e := json.NewEncoder(w)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	if err = e.Encode(all); err != nil {
		return nil, err
	}
	n := 0
	for _, x := range files {
		in, err := os.Open(x.path)
		if err != nil {
			continue // the night before took it, or it never arrived
		}
		w, err := z.CreateHeader(&zip.FileHeader{Name: "files/" + x.name, Method: zip.Store, Modified: time.Now()})
		if err == nil {
			_, err = io.Copy(w, in)
		}
		in.Close()
		if err != nil {
			return nil, err
		}
		n++
	}
	if n > 0 {
		counts["files"] = n
	}
	if err = z.Close(); err != nil {
		return nil, err
	}
	return counts, f.Sync()
}

// job starts the work on a request once, in the background.
func (s *Server) job(company, id int64, what string, fn func(context.Context, *dataRequest) error) error {
	ctx := context.Background()
	tag, err := s.DB.Sys.Exec(ctx, "UPDATE data_requests SET job=$3,job_at=now(),job_error='' WHERE id=$1 AND company_id=$2 AND job='' AND status<>'confirm'", id, company, what)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return conflict("Something is being done for this request already. Wait a moment.")
	}
	s.privacyChanged(company)
	go func() {
		defer safe.Catch()
		ctx, stop := context.WithTimeout(ctx, 20*time.Minute)
		defer stop()
		err := errors.New("it was interrupted")
		defer func() {
			text := ""
			if err != nil {
				slog.Error("data request", "id", id, "job", what, "err", err)
				text = "It did not work. Nothing was changed. Try again."
				var e *Err
				if errors.As(err, &e) {
					text = e.Message
				}
			}
			s.DB.Sys.Exec(context.Background(), "UPDATE data_requests SET job='',job_error=$2 WHERE id=$1", id, text)
			s.privacyChanged(company)
		}()
		var d *dataRequest
		if d, err = s.dataRequest(ctx, s.DB.Sys, company, id); err == nil {
			err = fn(ctx, d)
		}
	}()
	return nil
}

func (s *Server) privacyChanged(company int64) {
	s.Hub.ToPerm(company, privacyEdit, "changed", M{"res": "privacy"})
}

func (s *Server) copyJob(ctx context.Context, d *dataRequest) error {
	name := "person-" + secure.Token(20) + ".zip"
	path := s.mediaPath(name)
	counts, err := s.writeCopy(ctx, d, path)
	if err != nil {
		os.Remove(path)
		return err
	}
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	set, err := s.privacy(ctx, d.Company)
	if err != nil {
		return err
	}
	j, _ := json.Marshal(counts)
	if _, err = s.DB.Sys.Exec(ctx, "UPDATE data_requests SET file=$2,file_bytes=$3,file_at=now(),file_until=now()+make_interval(days=>$4),file_key=NULL,file_sent_at=NULL,file_got_at=NULL,file_counts=$5 WHERE id=$1", d.ID, name, st.Size(), set.LinkDays, j); err != nil {
		os.Remove(path)
		return err
	}
	if d.File != "" {
		os.Remove(s.mediaPath(d.File))
	}
	return nil
}

// ── the deletion ──

type eraseResult struct {
	Gone, Blanked, Kept M
	files               []string
}

// erase takes a person out of every table, in one go: all of it or nothing.
func (s *Server) erase(ctx context.Context, tx pgx.Tx, p *person, keepStops bool, moneyYears int, erasure int64) (*eraseResult, error) {
	out := &eraseResult{Gone: M{}, Blanked: M{}, Kept: M{}, files: []string{}}
	recs, media, err := s.personFiles(ctx, tx, p)
	if err != nil {
		return nil, err
	}
	for _, x := range recs {
		out.files = append(out.files, x.path)
		for _, f := range pbx.SideFiles(x.path) {
			out.files = append(out.files, f)
		}
	}
	tokens := []string{}
	for _, x := range media {
		tokens = append(tokens, filepath.Base(x.path))
	}
	parts := []*dataPart{}
	for i := range dataParts { // what others are found by goes last
		if k := dataParts[i].Key; k != "calls" && k != "profile" {
			parts = append(parts, &dataParts[i])
		}
	}
	for _, k := range []string{"calls", "profile"} {
		parts = append(parts, &dataParts[slices.IndexFunc(dataParts, func(x dataPart) bool { return x.Key == k })])
	}
	if _, err = p.exec(ctx, tx, "UPDATE crm_pairs p SET base='{}' WHERE p.company_id=:co AND p.entity='tickets' AND p.row_id IN (SELECT t.id FROM tickets t WHERE "+ticketsOf+")"); err != nil {
		return nil, err
	}
	if p.Names == nil && len(p.IDs) > 0 { // before the rows are gone
		if err = tx.QueryRow(ctx, "SELECT coalesce(array_agg(name),'{}') FROM contacts WHERE company_id=$1 AND id=ANY($2)", p.Company, p.IDs).Scan(&p.Names); err != nil {
			return nil, err
		}
	}
	for _, x := range parts {
		var n int64
		q, args := p.sql("SELECT count(*) FROM " + x.From)
		if err = tx.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			return nil, fmt.Errorf("%s: %w", x.Key, err)
		}
		if n == 0 && x.How == "stop" {
			continue
		}
		to := out.Gone
		switch {
		case x.How == "stop" && keepStops:
			out.Kept[x.Key] = n
			continue
		case x.How == "blank":
			to = out.Blanked
		}
		if x.Money {
			ids := func(when string) (l []int64, err error) {
				q, args := p.sql("SELECT t.id FROM " + x.From + when)
				rows, err := tx.Query(ctx, q, args...)
				if err != nil {
					return nil, err
				}
				return pgx.CollectRows(rows, pgx.RowTo[int64])
			}
			var stay []int64
			if moneyYears > 0 {
				if stay, err = ids(fmt.Sprintf(" AND t.created_at>=now()-make_interval(years=>%d)", moneyYears)); err != nil {
					return nil, err
				}
				if _, err = tx.Exec(ctx, "INSERT INTO erased_later(company_id,part,row_id,erasure_id,due_on) SELECT company_id,$2,id,$3,(created_at+make_interval(years=>$4))::date FROM "+x.Key+" WHERE id=ANY($1) ON CONFLICT DO NOTHING", stay, x.Key, erasure, moneyYears); err != nil {
					return nil, err
				}
			}
			if p.Rows, err = ids(""); err != nil {
				return nil, err
			}
			p.Rows = slices.DeleteFunc(p.Rows, func(i int64) bool { return slices.Contains(stay, i) })
			if n = int64(len(p.Rows)); len(stay) > 0 {
				out.Kept[x.Key] = len(stay)
			}
			if n == 0 {
				continue
			}
		}
		for _, q := range x.Erase {
			if _, err = p.exec(ctx, tx, q); err != nil {
				return nil, fmt.Errorf("%s: %w", x.Key, err)
			}
		}
		if n > 0 {
			to[x.Key] = n
		}
	}
	for _, q := range alsoErase {
		if _, err = p.exec(ctx, tx, q); err != nil {
			return nil, err
		}
	}
	for _, t := range []string{"records", "organizations", "deals", "tickets"} { // links in own fields
		if _, err = p.exec(ctx, tx, "UPDATE "+t+" t SET custom=t.custom-f.key FROM custom_fields f WHERE t.company_id=:co AND f.company_id=:co AND f.kind='record' AND f.target='contacts' AND t.custom->f.key IN (SELECT to_jsonb(i) FROM unnest(:ids::bigint[]) i)"); err != nil {
			return nil, err
		}
	}
	if len(tokens) > 0 { // a file that another chat shows too stays there
		rows, err := tx.Query(ctx, "DELETE FROM media_files f WHERE f.company_id=$1 AND f.token=ANY($2) AND NOT f.library AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.company_id=$1 AND m.media->>'file'=f.token) AND NOT EXISTS (SELECT 1 FROM faxes x WHERE f.id IN (x.file_id,x.picture_id)) RETURNING f.token", p.Company, tokens)
		if err != nil {
			return nil, err
		}
		l, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return nil, err
		}
		for _, t := range l {
			out.files = append(out.files, s.mediaPath(t))
		}
		tokens = l
	}
	if n := len(recs) + len(tokens); n > 0 {
		out.Gone["files"] = n
	}
	return out, nil
}

type eraseAsk struct {
	Word   string `json:"word"`
	Stops  bool   `json:"keep_stops"`
	Anyway bool   `json:"anyway"`
	Tell   bool   `json:"tell"`
}

// eraseJob deletes the person of a request and writes the proof.
func (s *Server) eraseJob(in eraseAsk, by *Ident, byName string) func(context.Context, *dataRequest) error {
	return func(ctx context.Context, d *dataRequest) error {
		set, err := s.privacy(ctx, d.Company)
		if err != nil {
			return err
		}
		p, err := s.person(ctx, d)
		if err != nil {
			return err
		}
		if p.none() {
			return bad("Choose who this is about first.")
		}
		others := []M{}
		rows, err := s.DB.Sys.Query(ctx, "SELECT l.name,l.provider,p.object,p.remote_id FROM crm_pairs p JOIN crm_links l ON l.id=p.link_id WHERE p.company_id=$1 AND p.entity='contacts' AND p.row_id=ANY($2)", d.Company, p.IDs)
		if err != nil {
			return err
		}
		var a, b, c, e string
		if _, err = pgx.ForEachRow(rows, []any{&a, &b, &c, &e}, func() error { others = append(others, M{"name": a, "kind": b, "object": c, "id": e}); return nil }); err != nil {
			return err
		}
		var res *eraseResult
		var proof int64
		err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
			var hold string
			if err := tx.QueryRow(ctx, "SELECT coalesce(string_agg(hold,'; '),'') FROM (SELECT hold FROM contacts WHERE company_id=$1 AND hold<>'' AND (id=ANY($2) OR phone_norm<>'' AND phone_norm=ANY($3) OR lower(email)=ANY($4)) FOR UPDATE) x", d.Company, p.IDs, p.Phones, p.Emails).Scan(&hold); err != nil {
				return err
			}
			if hold != "" {
				return conflict("This person must not be deleted for now: " + hold)
			}
			wait, call, err := s.waits(ctx, tx, p)
			if err != nil {
				return err
			}
			if call {
				return conflict("A call with this person is going on. Wait until it is over.")
			}
			if len(wait) > 0 && !in.Anyway {
				return conflict("Something with this person is not finished yet.")
			}
			if err = tx.QueryRow(ctx, "INSERT INTO erasures(company_id,request_id,user_name,asked_on,source,marks) VALUES($1,$2,$3,$4,$5,$6) RETURNING id", d.Company, d.ID, byName, d.Created, d.Source, s.marks(p)).Scan(&proof); err != nil {
				return err
			}
			if res, err = s.erase(ctx, tx, p, in.Stops, set.MoneyYears, proof); err != nil {
				return err
			}
			g, _ := json.Marshal(res.Gone)
			k, _ := json.Marshal(res.Blanked)
			l, _ := json.Marshal(res.Kept)
			o, _ := json.Marshal(others)
			why := ""
			if slices.ContainsFunc([]string{"orders", "chat_orders", "payments"}, func(x string) bool { return res.Kept[x] != nil }) {
				why = set.MoneyWhy
			}
			if _, err = tx.Exec(ctx, "UPDATE erasures SET gone=$2,blanked=$3,kept=$4,kept_why=$5,files=$6,files_gone=$7,others=$8 WHERE id=$1", proof, g, k, l, why, res.files, len(res.files), o); err != nil {
				return err
			}
			// Older requests of the same person say who it was too.
			q, args := p.sql("SELECT id,file FROM data_requests t WHERE t.company_id=:co AND (t.contacts && :ids::bigint[] OR t.email=ANY(:em) OR t.phone=ANY(:ph)) AND t.job=''")
			rows, err := tx.Query(ctx, q, args...)
			if err != nil {
				return err
			}
			same, copies := []int64{}, []string{}
			var n int64
			var f string
			if _, err = pgx.ForEachRow(rows, []any{&n, &f}, func() error {
				if same = append(same, n); f != "" {
					copies = append(copies, s.mediaPath(f))
				}
				return nil
			}); err != nil {
				return err
			}
			if d.File != "" {
				copies = append(copies, s.mediaPath(d.File))
			}
			if _, err = tx.Exec(ctx, "UPDATE erasures SET files=files||$2 WHERE id=$1", proof, copies); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE data_requests SET status=CASE WHEN status='refused' THEN status ELSE 'done' END,done_at=coalesce(done_at,now()),done_by=coalesce(done_by,nullif($3,0)),name='',email='',phone='',words='',note='',answer='',contacts='{}',confirm_hash=NULL,file='',file_key=NULL,file_until=NULL WHERE id=ANY($1) AND company_id=$2`, append(same, d.ID), d.Company, map[bool]int64{false: by.User}[by.Super])
			return err
		})
		if err != nil {
			return err
		}
		if in.Tell && d.Email != "" {
			text := "You asked us to delete your data. This is done."
			if len(res.Kept) > 0 && set.MoneyYears > 0 {
				text += "\n\nWe keep your name on orders and payments for now. " + set.MoneyWhy + " After that, it goes by itself."
			}
			if err := s.mail(ctx, outMail{Company: d.Company, Kind: "privacy", To: d.Email, Subject: "Your data is deleted", Text: text}); err != nil {
				slog.Warn("data request", "id", d.ID, "err", err)
			}
		}
		s.dropErased(ctx)
		s.DB.Sys.Exec(ctx, "INSERT INTO audit_logs(company_id,user_id,user_name,action,entity,entity_id,detail) VALUES($1,(SELECT id FROM users WHERE id=$2),$3,'erased a person','data_requests',$4,jsonb_build_object('proof',$5::bigint))", d.Company, by.User, byName, itoa(d.ID), proof)
		s.Emit(d.Company, "person.erased", M{"request_id": d.ID, "proof": proof, "contact_ids": p.IDs, "others": others})
		for _, r := range []string{"contacts", "deals", "tickets", "conversations", "calls", "orders"} {
			s.changed(r, d.Company)
		}
		return nil
	}
}

// dropErased removes the files of deleted people. What does not work now is tried again every minute.
func (s *Server) dropErased(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT id,files FROM erasures WHERE files<>'{}' ORDER BY id LIMIT 100")
	if err != nil {
		slog.Error("erased files", "err", err)
		return
	}
	type job struct {
		id    int64
		files []string
	}
	l, _ := pgx.CollectRows(rows, func(r pgx.CollectableRow) (j job, err error) { err = r.Scan(&j.id, &j.files); return })
	for _, j := range l {
		j.files = slices.DeleteFunc(j.files, func(f string) bool {
			err := os.Remove(f)
			if err != nil && !os.IsNotExist(err) {
				slog.Error("file not deleted", "erasure", j.id, "err", err)
			}
			return err == nil || os.IsNotExist(err)
		})
		if j.files == nil {
			j.files = []string{}
		}
		s.DB.Sys.Exec(ctx, "UPDATE erasures SET files=$2 WHERE id=$1", j.id, j.files)
	}
}

// privacyTick sends reminders, ends files, and finishes what a restart interrupted.
func (s *Server) privacyTick(ctx context.Context) {
	s.dropErased(ctx)
	for _, q := range []string{
		"UPDATE data_requests SET job='',job_error='It was interrupted. Nothing was changed. Try again.' WHERE job<>'' AND job_at<now()-interval '21 minutes'",
		"DELETE FROM data_requests WHERE status='confirm' AND created_at<now()-interval '7 days'",
		"DELETE FROM emails WHERE kind='privacy' AND created_at<now()-interval '7 days'",
	} {
		if _, err := s.DB.Sys.Exec(ctx, q); err != nil {
			slog.Error("data requests", "err", err)
		}
	}
	rows, err := s.DB.Sys.Query(ctx, "UPDATE data_requests d SET file='',file_key=NULL FROM data_requests o WHERE o.id=d.id AND d.file<>'' AND d.file_until<now() AND d.job='' RETURNING o.file")
	if err == nil {
		l, _ := pgx.CollectRows(rows, pgx.RowTo[string])
		for _, f := range l {
			os.Remove(s.mediaPath(f))
		}
	}
	// One reminder a week before the last day, one when it is over.
	rows, err = s.DB.Sys.Query(ctx, `UPDATE data_requests d SET told=CASE WHEN d.due_on<(now() AT TIME ZONE c.timezone)::date THEN 2 ELSE 1 END FROM companies c WHERE c.id=d.company_id AND c.status<>'suspended' AND d.status='open'
		AND (d.told<1 AND d.due_on<=(now() AT TIME ZONE c.timezone)::date+7 AND d.created_at<now()-interval '1 day' OR d.told<2 AND d.due_on<(now() AT TIME ZONE c.timezone)::date) RETURNING d.id,d.company_id,d.told,d.due_on`)
	if err != nil {
		slog.Error("data requests", "err", err)
		return
	}
	var id, company int64
	var told int
	var due time.Time
	type note struct {
		id, company int64
		text        string
	}
	l := []note{}
	pgx.ForEachRow(rows, []any{&id, &company, &told, &due}, func() error {
		l = append(l, note{id, company, map[bool]string{false: "A data request has to be answered by " + due.Format("2 January"), true: "A data request is late. It had to be answered by " + due.Format("2 January")}[told == 2]})
		return nil
	})
	for _, n := range l {
		s.tellPeople(ctx, n.company, s.withPerm(ctx, n.company, privacyEdit), "privacy", n.text, "Open it", "/data-requests/"+itoa(n.id))
	}
}

// withPerm are the active people of a company who hold a permission.
func (s *Server) withPerm(ctx context.Context, company int64, perm string) (l []int64) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT u.id FROM users u JOIN roles r ON r.id=u.role_id WHERE u.company_id=$1 AND u.status='active' AND $2=ANY(r.permissions)", company, perm)
	if err == nil {
		l, _ = pgx.CollectRows(rows, pgx.RowTo[int64])
	}
	return
}

// ── the pages of the panel ──

const requestCols = `d.id,d.kind,d.status,d.source,d.name,d.email,d.phone,d.words,d.contacts,d.email_ok,d.phone_ok,d.note,d.answer,d.created_at,d.due_on,d.longer,d.done_at,(SELECT name FROM users WHERE id=d.made_by) AS made_by,(SELECT name FROM users WHERE id=d.done_by) AS done_by,d.job,d.job_error,
	d.file<>'' AS file,d.file_bytes,d.file_at,d.file_until,d.file_sent_at,d.file_got_at,d.file_counts,(SELECT e.id FROM erasures e WHERE e.request_id=d.id AND e.company_id=d.company_id ORDER BY e.id DESC LIMIT 1) AS proof,
	d.due_on-(now() AT TIME ZONE (SELECT timezone FROM companies WHERE id=d.company_id))::date AS days_left`

func (s *Server) newRequest(ctx context.Context, company int64, d *dataRequest, words, note string, by int64) (int64, error) {
	set, err := s.privacy(ctx, company)
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.DB.Sys.QueryRow(ctx, `INSERT INTO data_requests(company_id,kind,source,name,email,phone,words,note,contacts,made_by,due_on) SELECT $1,$2,$3,$4,$5,$6,$7,$8,ARRAY(SELECT k.id FROM contacts k WHERE k.company_id=$1 AND k.id=ANY($9)),nullif($10,0),(now() AT TIME ZONE c.timezone)::date+$11::int FROM companies c WHERE c.id=$1 RETURNING id`,
		company, d.Kind, d.Source, cutRunes(strings.TrimSpace(d.Name), 160), strings.ToLower(strings.TrimSpace(d.Email)), d.Phone, cutRunes(strings.TrimSpace(words), 4000), cutRunes(strings.TrimSpace(note), 4000), d.Contacts, by, set.Days).Scan(&id)
	return id, err
}

func (s *Server) checkRequest(ctx context.Context, company int64, d *dataRequest) error {
	if !slices.Contains(requestKinds, d.Kind) {
		return badField("kind", "Choose copy, correct or delete.")
	}
	d.Phone, d.Email = NormPhone(d.Phone, s.countryOf(ctx, company)), strings.TrimSpace(d.Email)
	if d.Email != "" {
		a, err := mail.Address(d.Email)
		if err != nil {
			return badField("email", "This is not an email address.")
		}
		d.Email = strings.ToLower(a)
	}
	if d.Phone != "" && (len(d.Phone) < 5 || len(d.Phone) > 16) {
		return badField("phone", "This is not a phone number.")
	}
	if len(d.Contacts) == 0 && d.Email == "" && d.Phone == "" {
		return bad("Choose a contact, or enter a phone number or an email address.")
	}
	return nil
}

// askedNow tells the team and other software about a request.
func (s *Server) askedNow(company, id int64, kind, source string) {
	s.Emit(company, "data_request.created", M{"request_id": id, "kind": kind, "source": source})
	s.privacyChanged(company)
	if source != "team" {
		what := map[string]string{"copy": "wants a copy of their data", "correct": "wants their data corrected", "delete": "wants to be deleted"}[kind]
		s.tellPeople(context.Background(), company, s.withPerm(context.Background(), company, privacyEdit), "privacy", "A customer "+what, "Open the request", "/data-requests/"+itoa(id))
	}
}

func (s *Server) privacyRoutes() {
	h := s.handle
	list := func(ctx context.Context, company int64, where string, args ...any) (json.RawMessage, error) {
		return db.List(ctx, s.DB.Sys, "SELECT "+requestCols+" FROM data_requests d WHERE d.company_id=$1 AND d.status<>'confirm' "+where, append([]any{company}, args...)...)
	}
	h("GET /api/data-requests", privacyEdit, func(r *http.Request, id *Ident) (any, error) {
		ctx, q := r.Context(), r.URL.Query()
		show, kind := q.Get("show"), q.Get("kind")
		rows, err := list(ctx, id.Company, "AND ($2='' OR d.kind=$2) AND CASE $3 WHEN 'open' THEN d.status='open' WHEN 'late' THEN d.status='open' AND d.due_on<(now() AT TIME ZONE (SELECT timezone FROM companies WHERE id=$1))::date WHEN 'done' THEN d.status IN ('done','refused') ELSE true END ORDER BY d.status<>'open',CASE WHEN d.status='open' THEN d.due_on END,d.id DESC LIMIT 500", kind, show)
		if err != nil {
			return nil, err
		}
		n, err := db1(ctx, s, `SELECT count(*) FILTER (WHERE status='open') AS open,count(*) FILTER (WHERE status='open' AND due_on<(now() AT TIME ZONE (SELECT timezone FROM companies WHERE id=$1))::date) AS late,count(*) FILTER (WHERE status IN ('done','refused') AND done_at>now()-interval '365 days') AS done,
			round(avg(extract(epoch FROM done_at-created_at)/86400) FILTER (WHERE done_at>now()-interval '365 days'),1) AS days,count(*) FILTER (WHERE status IN ('done','refused') AND done_at>now()-interval '365 days' AND done_at::date>due_on) AS over FROM data_requests WHERE company_id=$1 AND status<>'confirm'`, id.Company)
		if err != nil {
			return nil, err
		}
		set, err := s.privacy(ctx, id.Company)
		return M{"rows": rows, "totals": n, "days": set.Days, "page_on": set.On}, err
	})
	// find shows who could be meant by a number, an address or a name.
	h("GET /api/data-requests/find", privacyEdit, func(r *http.Request, id *Ident) (any, error) {
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		if len([]rune(q)) < 2 {
			return M{"rows": []M{}}, nil
		}
		phone := NormPhone(q, s.countryOf(r.Context(), id.Company))
		if len(phone) < 5 {
			phone = "-"
		}
		rows, err := db.List(r.Context(), s.DB.Sys, "SELECT id,name,phone,email,organization,created_at FROM contacts WHERE company_id=$1 AND (phone_norm=$2 OR regexp_replace(alt_phone,'\\D','','g')=$2 OR lower(email)=lower($3) OR name ILIKE '%'||replace(replace($3,'%',''),'_','')||'%') ORDER BY phone_norm=$2 DESC,lower(email)=lower($3) DESC,name LIMIT 12", id.Company, phone, q)
		return M{"rows": rows}, err
	})
	h("POST /api/data-requests", privacyEdit, func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			Kind, Name, Email, Phone, Words, Note string
			Contacts                              []int64
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		d := &dataRequest{Kind: in.Kind, Source: "team", Name: in.Name, Email: in.Email, Phone: in.Phone, Contacts: in.Contacts}
		if len(d.Contacts) > 0 && d.Email == "" && d.Phone == "" { // the contact says the rest
			if err := s.DB.Sys.QueryRow(r.Context(), "SELECT coalesce(nullif($3,''),name),email,phone FROM contacts WHERE id=$1 AND company_id=$2", d.Contacts[0], id.Company, d.Name).Scan(&d.Name, &d.Email, &d.Phone); db.NotFound(err) {
				return nil, badField("contacts", "This contact does not exist.")
			} else if err != nil {
				return nil, err
			}
		}
		if err := s.checkRequest(r.Context(), id.Company, d); err != nil {
			return nil, err
		}
		n, err := s.newRequest(r.Context(), id.Company, d, in.Words, in.Note, map[bool]int64{false: id.User}[id.outside()])
		if err != nil {
			return nil, err
		}
		s.audit(r, id, "created", "data_requests", n, M{"kind": in.Kind})
		s.askedNow(id.Company, n, in.Kind, "team")
		return M{"id": n}, nil
	})
	one := func(fn func(r *http.Request, id *Ident, d *dataRequest) (any, error)) handler {
		return func(r *http.Request, id *Ident) (any, error) {
			n, err := pathID(r, "id")
			if err != nil {
				return nil, err
			}
			d, err := s.dataRequest(r.Context(), s.DB.Sys, id.Company, n)
			if err != nil {
				return nil, err
			}
			return fn(r, id, d)
		}
	}
	open := func(fn func(r *http.Request, id *Ident, d *dataRequest) (any, error)) handler {
		return one(func(r *http.Request, id *Ident, d *dataRequest) (any, error) {
			if d.Status != "open" {
				return nil, conflict("This request is finished.")
			}
			if d.Job != "" {
				return nil, conflict("Something is being done for this request already. Wait a moment.")
			}
			return fn(r, id, d)
		})
	}
	h("GET /api/data-requests/{id}", privacyEdit, one(func(r *http.Request, id *Ident, d *dataRequest) (any, error) {
		ctx := r.Context()
		row, err := db1(ctx, s, "SELECT "+requestCols+" FROM data_requests d WHERE d.id=$1", d.ID)
		if err != nil {
			return nil, err
		}
		set, err := s.privacy(ctx, id.Company)
		if err != nil {
			return nil, err
		}
		out := M{"request": row, "money_years": set.MoneyYears, "money_why": set.MoneyWhy, "holds": []partCount{}, "waits": []M{}, "people": []M{}, "maybe": []M{}, "erased_before": false}
		if d.Status != "open" {
			return out, nil
		}
		p, err := s.person(ctx, d)
		if err != nil {
			return nil, err
		}
		const who = "SELECT id,name,phone,email,organization,created_at,hold FROM contacts k WHERE k.company_id=$1 AND "
		if out["people"], err = db.List(ctx, s.DB.Sys, who+"k.id=ANY($2) ORDER BY id", id.Company, p.IDs); err != nil {
			return nil, err
		}
		phones := phoneForms(d.Phone, s.countryOf(ctx, id.Company))
		if out["maybe"], err = db.List(ctx, s.DB.Sys, who+"k.id<>ALL($2) AND (k.phone_norm<>'' AND k.phone_norm=ANY($3) OR k.alt_phone<>'' AND k.alt_phone=ANY($3) OR k.email<>'' AND (lower(k.email)=ANY($4) OR lower(k.email)=$5)) ORDER BY id LIMIT 20", id.Company, p.IDs, append(p.Phones, phones...), p.Emails, d.Email); err != nil {
			return nil, err
		}
		err = pgx.BeginTxFunc(ctx, s.DB.Sys, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) (err error) {
			if out["holds"], err = s.holdings(ctx, tx, p); err != nil {
				return
			}
			out["waits"], _, err = s.waits(ctx, tx, p)
			return
		})
		if err != nil {
			return nil, err
		}
		if m := s.marks(p); len(m) > 0 {
			var was *time.Time
			s.DB.Sys.QueryRow(ctx, "SELECT max(at) FROM erasures WHERE company_id=$1 AND marks && $2", id.Company, m).Scan(&was)
			out["erased_before"] = was
		}
		return out, nil
	}))
	h("PUT /api/data-requests/{id}", privacyEdit, open(func(r *http.Request, id *Ident, d *dataRequest) (any, error) {
		var in struct {
			Contacts    *[]int64
			Phone_ok    *bool
			Note        *string
			Due_on, Why string
			Hold        *string
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		ctx := r.Context()
		if in.Contacts != nil {
			if _, err := s.DB.Sys.Exec(ctx, "UPDATE data_requests SET contacts=ARRAY(SELECT k.id FROM contacts k WHERE k.company_id=$2 AND k.id=ANY($3)) WHERE id=$1", d.ID, id.Company, *in.Contacts); err != nil {
				return nil, err
			}
		}
		if in.Phone_ok != nil {
			if _, err := s.DB.Sys.Exec(ctx, "UPDATE data_requests SET phone_ok=$2 WHERE id=$1", d.ID, *in.Phone_ok); err != nil {
				return nil, err
			}
		}
		if in.Note != nil {
			if _, err := s.DB.Sys.Exec(ctx, "UPDATE data_requests SET note=$2 WHERE id=$1", d.ID, cutRunes(*in.Note, 4000)); err != nil {
				return nil, err
			}
		}
		if in.Hold != nil {
			if _, err := s.DB.Sys.Exec(ctx, "UPDATE contacts SET hold=$3 WHERE company_id=$1 AND id=ANY($2)", id.Company, d.Contacts, cutRunes(strings.TrimSpace(*in.Hold), 300)); err != nil {
				return nil, err
			}
			s.audit(r, id, map[bool]string{true: "must not be deleted for now", false: "may be deleted again"}[*in.Hold != ""], "data_requests", d.ID, nil)
		}
		if in.Due_on != "" {
			day, err := time.Parse("2006-01-02", in.Due_on)
			if err != nil {
				return nil, badField("due_on", "Choose a day.")
			}
			if strings.TrimSpace(in.Why) == "" {
				return nil, badField("why", "Write why it takes longer. The person has a right to know.")
			}
			if day.Before(time.Now().Add(-24*time.Hour)) || day.After(d.Created.AddDate(0, 3, 5)) {
				return nil, badField("due_on", "At most three months after the request.")
			}
			if _, err = s.DB.Sys.Exec(ctx, "UPDATE data_requests SET due_on=$2,longer=$3,told=0 WHERE id=$1", d.ID, day, cutRunes(strings.TrimSpace(in.Why), 1000)); err != nil {
				return nil, err
			}
			if d.Email != "" {
				if err = s.mail(ctx, outMail{Company: id.Company, Kind: "privacy", To: d.Email, Subject: "Your request takes a little longer", Text: "We are working on your request about your data. You get our answer by " + day.Format("2 January 2006") + ".\n\n" + strings.TrimSpace(in.Why)}); err != nil && !errors.Is(err, errNoMail) {
					return nil, err
				}
			}
			s.audit(r, id, "asked for more time", "data_requests", d.ID, M{"until": in.Due_on})
		}
		s.privacyChanged(id.Company)
		return nil, nil
	}))
	h("POST /api/data-requests/{id}/copy", privacyEdit, open(func(r *http.Request, id *Ident, d *dataRequest) (any, error) {
		p, err := s.person(r.Context(), d)
		if err != nil {
			return nil, err
		}
		if p.none() {
			return nil, bad("Choose who this is about first.")
		}
		s.audit(r, id, "made a copy", "data_requests", d.ID, nil)
		return nil, s.job(id.Company, d.ID, "copy", s.copyJob)
	}))
	h("GET /api/data-requests/{id}/file", privacyEdit, one(func(r *http.Request, id *Ident, d *dataRequest) (any, error) {
		if d.File == "" {
			return nil, notFound()
		}
		s.audit(r, id, "downloaded the copy", "data_requests", d.ID, nil)
		return fileReply(func(w http.ResponseWriter, r *http.Request) { s.sendCopy(w, r, d.File) }), nil
	}))
	// A link for the person: by email, or to send over another way that is known to be theirs.
	h("POST /api/data-requests/{id}/link", privacyEdit, open(func(r *http.Request, id *Ident, d *dataRequest) (any, error) {
		var in struct{ Email bool }
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if d.File == "" {
			return nil, bad("Make the copy first.")
		}
		if in.Email && d.Email == "" {
			return nil, bad("This request has no email address.")
		}
		set, err := s.privacy(r.Context(), id.Company)
		if err != nil {
			return nil, err
		}
		key := secure.Token(24)
		sum := sha256.Sum256([]byte(key))
		link := s.site(id.Company) + "/my-data/" + key
		if _, err = s.DB.Sys.Exec(r.Context(), "UPDATE data_requests SET file_key=$2,file_until=now()+make_interval(days=>$3),file_got_at=NULL,file_sent_at=now() WHERE id=$1", d.ID, sum[:], set.LinkDays); err != nil {
			return nil, err
		}
		if in.Email {
			if err = s.mail(r.Context(), outMail{Company: id.Company, Kind: "privacy", To: d.Email, Subject: "The copy of your data is ready", Text: fmt.Sprintf("You asked for a copy of the data that we have about you. You can download it for %d days.\n\nThe file is a ZIP. Open “Read me first” in it.", set.LinkDays), Button: "Get my data", Link: link}); err != nil {
				return nil, err
			}
		}
		s.audit(r, id, "gave out the copy", "data_requests", d.ID, M{"by_email": in.Email})
		s.privacyChanged(id.Company)
		if in.Email {
			return nil, nil
		}
		return M{"link": link}, nil
	}))
	h("POST /api/data-requests/{id}/finish", privacyEdit, open(func(r *http.Request, id *Ident, d *dataRequest) (any, error) {
		var in struct {
			Refuse, Tell bool
			Answer       string
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		in.Answer = cutRunes(strings.TrimSpace(in.Answer), 4000)
		if in.Refuse && in.Answer == "" {
			return nil, badField("answer", "Write why. The person has a right to know.")
		}
		if d.Kind == "delete" && !in.Refuse {
			return nil, bad("A request to be deleted is finished by the deletion.")
		}
		if d.Kind == "copy" && !in.Refuse && d.File == "" {
			return nil, bad("Make the copy first.")
		}
		if in.Tell && d.Email != "" {
			subject, text := "Your data is corrected", first(in.Answer, "You asked us to correct your data. This is done.")
			if in.Refuse {
				subject = "About your request"
			} else if d.Kind == "copy" {
				subject = "Your request is finished"
			}
			if err := s.mail(r.Context(), outMail{Company: id.Company, Kind: "privacy", To: d.Email, Subject: subject, Text: text}); err != nil {
				return nil, err
			}
		}
		_, err := s.DB.Sys.Exec(r.Context(), "UPDATE data_requests SET status=$2,answer=$3,done_at=now(),done_by=nullif($4,0) WHERE id=$1", d.ID, map[bool]string{true: "refused", false: "done"}[in.Refuse], in.Answer, map[bool]int64{false: id.User}[id.outside()])
		s.audit(r, id, map[bool]string{true: "refused", false: "finished"}[in.Refuse], "data_requests", d.ID, nil)
		s.privacyChanged(id.Company)
		return nil, err
	}))
	h("POST /api/data-requests/{id}/erase", privacyEdit, open(func(r *http.Request, id *Ident, d *dataRequest) (any, error) {
		var in eraseAsk
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if strings.ToUpper(strings.TrimSpace(in.Word)) != "DELETE" {
			return nil, badField("word", "Type DELETE.")
		}
		p, err := s.person(r.Context(), d)
		if err != nil {
			return nil, err
		}
		if p.none() {
			return nil, bad("Choose who this is about first.")
		}
		return nil, s.job(id.Company, d.ID, "erase", s.eraseJob(in, id, id.Name))
	}))

	h("GET /api/erasures", privacyEdit, func(r *http.Request, id *Ident) (any, error) {
		rows, err := db.List(r.Context(), s.DB.Sys, "SELECT id,request_id,at,user_name,asked_on,source,cardinality(marks) AS marks,gone,blanked,kept,kept_why,cardinality(files) AS files_left,files_gone,others,back,back_at,(SELECT min(due_on) FROM erased_later l WHERE l.erasure_id=e.id) AS next_on,(SELECT count(*) FROM erased_later l WHERE l.erasure_id=e.id) AS later FROM erasures e WHERE company_id=$1 ORDER BY id DESC LIMIT 500", id.Company)
		names := M{"files": "Files and recordings"}
		for _, x := range dataParts {
			names[x.Key] = x.Label
		}
		return M{"rows": rows, "names": names}, err
	})
	// Was this number or address deleted? Nothing is written down about the question.
	h("POST /api/erasures/check", privacyEdit, func(r *http.Request, id *Ident) (any, error) {
		var in struct{ Q string }
		if err := body(r, &in); err != nil {
			return nil, err
		}
		q := strings.ToLower(strings.TrimSpace(in.Q))
		if !strings.Contains(q, "@") {
			q = NormPhone(q, s.countryOf(r.Context(), id.Company))
		}
		if len(q) < 5 {
			return nil, badField("q", "Enter a phone number or an email address.")
		}
		rows, err := db.List(r.Context(), s.DB.Sys, "SELECT id,at FROM erasures WHERE company_id=$1 AND marks && $2 ORDER BY id DESC", id.Company, []string{s.mark(id.Company, q)})
		return M{"rows": rows}, err
	})

	h("GET /api/privacy-setup", privacyEdit, func(r *http.Request, id *Ident) (any, error) {
		p, err := s.privacy(r.Context(), id.Company)
		return M{"setup": p, "url": s.site(id.Company) + "/your-data/" + p.Code}, err
	})
	h("PUT /api/privacy-setup", privacyEdit, func(r *http.Request, id *Ident) (any, error) {
		p, err := s.privacy(r.Context(), id.Company)
		if err != nil {
			return nil, err
		}
		if err = body(r, &p); err != nil {
			return nil, err
		}
		p.Title, p.Words, p.Policy, p.MoneyWhy = strings.TrimSpace(p.Title), strings.TrimSpace(p.Words), strings.TrimSpace(p.Policy), strings.TrimSpace(p.MoneyWhy)
		p.Kinds = slices.DeleteFunc(slices.Clone(requestKinds), func(k string) bool { return !slices.Contains(p.Kinds, k) })
		switch {
		case len(p.Kinds) == 0 && p.On:
			return nil, badField("kinds", "Choose at least one thing that people can ask for.")
		case p.Days < 1 || p.Days > 90:
			return nil, badField("days", "Between 1 and 90 days.")
		case p.LinkDays < 1 || p.LinkDays > 60:
			return nil, badField("link_days", "Between 1 and 60 days.")
		case p.MoneyYears < 0 || p.MoneyYears > 30:
			return nil, badField("money_years", "Between 0 and 30 years.")
		case len(p.Title) > 200 || len(p.Words) > 3000 || len(p.MoneyWhy) > 500:
			return nil, bad("One of the texts is too long.")
		}
		if p.Policy != "" {
			if u, err := url.Parse(p.Policy); err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || len(p.Policy) > 500 {
				return nil, badField("policy", "Enter a full address that starts with https://")
			}
		}
		_, err = s.DB.Sys.Exec(r.Context(), "UPDATE privacy_setup SET page_on=$2,title=$3,words=$4,kinds=$5,policy=$6,days=$7,link_days=$8,money_years=$9,money_why=$10 WHERE company_id=$1", id.Company, p.On, p.Title, p.Words, p.Kinds, p.Policy, p.Days, p.LinkDays, p.MoneyYears, p.MoneyWhy)
		s.audit(r, id, "changed", "privacy_setup", id.Company, M{"page_on": p.On, "days": p.Days, "money_years": p.MoneyYears})
		return nil, err
	})
	s.keepRoutes()
	s.privacyPages()

	s.v1("POST /v1/data-requests", "privacy", func(r *http.Request, k *apiKey) (any, error) {
		var in struct {
			Kind, Name, Email, Phone, Words string
			Contact_id                      int64
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		d := &dataRequest{Kind: in.Kind, Source: "api", Name: in.Name, Email: in.Email, Phone: in.Phone, Contacts: []int64{}}
		if in.Contact_id != 0 {
			d.Contacts = []int64{in.Contact_id}
			if err := s.DB.Sys.QueryRow(r.Context(), "SELECT coalesce(nullif($3,''),name),coalesce(nullif($4,''),email),coalesce(nullif($5,''),phone) FROM contacts WHERE id=$1 AND company_id=$2", in.Contact_id, k.Company, d.Name, d.Email, d.Phone).Scan(&d.Name, &d.Email, &d.Phone); db.NotFound(err) {
				return nil, badField("contact_id", "This contact does not exist.")
			} else if err != nil {
				return nil, err
			}
		}
		if err := s.checkRequest(r.Context(), k.Company, d); err != nil {
			return nil, err
		}
		n, err := s.newRequest(r.Context(), k.Company, d, in.Words, "", 0)
		if err != nil {
			return nil, err
		}
		s.askedNow(k.Company, n, in.Kind, "api")
		v, err := s.v1Request(r.Context(), k.Company, n)
		return v, err
	})
	s.v1("GET /v1/data-requests/{id}", "privacy", func(r *http.Request, k *apiKey) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.v1Request(r.Context(), k.Company, n)
	})
}

func (s *Server) v1Request(ctx context.Context, company, id int64) (any, error) {
	v, err := db.One(ctx, s.DB.Sys, "SELECT id,kind,status,source,created_at,due_on,done_at,file<>'' AS copy_ready FROM data_requests WHERE id=$1 AND company_id=$2 AND status<>'confirm'", id, company)
	if db.NotFound(err) {
		return nil, notFound()
	}
	return M{"request": v}, err
}

func (s *Server) sendCopy(w http.ResponseWriter, r *http.Request, file string) {
	f, err := os.Open(s.mediaPath(filepath.Base(file)))
	if err != nil {
		writeErr(w, r, notFound())
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="my-data.zip"`)
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, "", time.Time{}, f)
}

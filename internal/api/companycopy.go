package api

import (
	"archive/zip"
	"bufio"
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
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// A copy of everything that a company has: lists to open in Excel, every table for another program, files and recordings.
// It never holds a password, a key or a link that opens something, and never a row of another company.

const copyPerm = "company.copy"

// notInCopy are tables that only the machine needs, or that hold what must stay secret.
var notInCopy = set(strings.Fields(`api_keys api_replies app_devices automation_seen bin blog_imports busy_times chat_drafts company_copies copy_setup crm_queue data_swept
	erased_later erasures flow_tests kb_chunks landing_days lead_waiting list_imports mail_tokens net_logins net_states order_codes portal_keys portal_sessions prov_notes push_people record_feed seo_bots seo_facts
	site_box_people stamps talk_members talk_messages talk_rooms web_invites web_people webhook_deliveries`))

// secretCol finds columns that open something. A new column with such a name stays out until somebody decides (see the test).
var secretCol = regexp.MustCompile(`(_enc|_hash|_token|_nonce|_secret|_pw)$|^(token|old_token|secret|nonce|hash|code|hook|auth|key|sign|private|password.*|totp.*|open_code|page_code|google_code|bing_code|calendar_key|tell_key|file_key|public_key|peer_key|cookie|session|salt|signer_device|device_id|pin)$`)

// openCol are columns with such a name that hold nothing secret.
var openCol = set(strings.Fields(`company_rates.code coupons.code coupon_codes.code phonebook.code schedules.code invoices.code custom_fields.key record_types.key ad_results.key health_events.key
	quotes.sign quote_setup.sign mkt_event_people.code reward_members.code reward_friends.code leave_kinds.private phone_keysets.key signin_rules.password_for signin_rules.password_roles call_texts.code calls.secure`))

// platformCol says what the platform pays and earns. That is not the business of a company.
var platformCol = set(strings.Fields(`call_charges.has_cost call_charges.cost call_charges.cost_currency call_charges.cost_base call_charges.cost_billed_seconds sms.cost_base ai_runs.cost ai_calls.cost trunks.cost_deck_id`))

func inCopy(table, col string) bool {
	k := table + "." + col
	return col != "company_id" && !platformCol[k] && (!secretCol.MatchString(col) || openCol[k])
}

type copyList struct {
	res, label, sql string
}

// copyLists are the pages of the panel as tables with names instead of numbers.
var copyLists = strings.Fields("contacts organizations deals tasks notes products tickets meetings field_visits areas projects project_hours project_templates quotes bills papers orders payments parcels parcel_cases returns campaigns campaign_contacts callbacks dnc blocked_numbers phonebook extensions queues numbers users roles leaves saved_replies coupons segments outreach topics wa_templates kb_sources help_articles surveys")

var copyMore = []copyList{
	{"calls", "Calls", `SELECT t.id,t.started_at,t.direction,t.from_number,t.to_number,t.result,t.wait_seconds,t.talk_seconds,(SELECT name FROM queues q WHERE q.id=t.queue_id) AS queue,(SELECT name FROM users u WHERE u.id=t.agent_id) AS person,(SELECT name FROM contacts k WHERE k.id=t.contact_id) AS contact,(SELECT name FROM dispositions d WHERE d.id=t.disposition_id) AS outcome,t.notes FROM calls t`},
	{"messages", "Messages", `SELECT t.id,t.created_at,t.conversation_id,(SELECT m.channel FROM meta_accounts m WHERE m.id=c.account_id) AS channel,coalesce(nullif(c.peer_name,''),c.peer_id) AS customer,t.direction,(SELECT name FROM users u WHERE u.id=t.user_id) AS person,t.kind,t.body,t.status FROM messages t JOIN conversations c ON c.id=t.conversation_id`},
	{"ticket_items", "Answers in tickets", `SELECT t.id,t.at,(SELECT number FROM tickets x WHERE x.id=t.ticket_id) AS ticket,t.kind,coalesce(nullif(t.who,''),(SELECT name FROM users u WHERE u.id=t.user_id)) AS person,t.address,t.body FROM ticket_items t`},
}

type copyRun struct {
	s                 *Server
	id, company       int64
	files, recordings bool
	since             *time.Time
	name              string
	loc               *time.Location
	z                 *zip.Writer
	step, steps       int
	last              time.Time
	Lists, Tables     []M
	counts            M
	where             map[string]string // the token of a file, and where it lies in the copy
	lost              int
}

func (c *copyRun) beat(ctx context.Context, part string, force bool) error {
	if !force && time.Since(c.last) < 2*time.Second {
		return nil
	}
	c.last = time.Now()
	share := 0
	if c.steps > 0 {
		share = min(99, c.step*100/c.steps)
	}
	tag, err := c.s.DB.Sys.Exec(ctx, "UPDATE company_copies SET beat=now(),part=$2,share=greatest(share,$3) WHERE id=$1 AND status='work'", c.id, part, share)
	if err == nil && tag.RowsAffected() == 0 {
		return errStopped
	}
	c.s.Hub.ToPerm(c.company, copyPerm, "changed", M{"res": "company_copies"})
	return err
}

var errStopped = errors.New("stopped")

func (s *Server) copyTables(ctx context.Context) (map[string][]string, []string, error) {
	rows, err := s.DB.Sys.Query(ctx, `SELECT c.table_name::text,array_agg(c.column_name::text ORDER BY c.ordinal_position) FROM information_schema.columns c JOIN information_schema.tables t USING(table_schema,table_name)
		WHERE c.table_schema='public' AND t.table_type='BASE TABLE' GROUP BY 1 HAVING bool_or(c.column_name='company_id') ORDER BY 1`)
	if err != nil {
		return nil, nil, err
	}
	out, order := map[string][]string{}, []string{}
	var t string
	var cols []string
	_, err = pgx.ForEachRow(rows, []any{&t, &cols}, func() error {
		if !notInCopy[t] {
			out[t] = slices.Clone(cols)
			order = append(order, t)
		}
		return nil
	})
	return out, order, err
}

func copyName(v string) string {
	v = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, r) || r < 32 {
			return '-'
		}
		return r
	}, v)
	return strings.TrimLeft(cutRunes(v, 120), ".")
}

type copyFile struct {
	name, path string
	at         time.Time
	size       int64
}

// copyFiles lists what lies on the disk for a company.
func (s *Server) copyFiles(ctx context.Context, q db.Querier, company int64, files, recordings bool, since *time.Time) (l []copyFile, where map[string]string, err error) {
	where = map[string]string{}
	var id, size int64
	var a, b string
	var at time.Time
	take := func(sql, dir string, find func(string) string, args ...any) error {
		rows, err := q.Query(ctx, sql, append([]any{company}, args...)...)
		if err != nil {
			return err
		}
		_, err = pgx.ForEachRow(rows, []any{&id, &a, &b, &at, &size}, func() error {
			name := dir + "/" + itoa(id) + "-" + copyName(b)
			if dir == "recordings" {
				name = dir + "/" + at.Format("2006-01") + "/" + copyName(b)
			}
			where[a] = name
			l = append(l, copyFile{name, find(a), at, size})
			return nil
		})
		return err
	}
	if files {
		for _, x := range [][2]string{
			{"SELECT id,token,name,created_at,size::bigint FROM media_files WHERE company_id=$1 ORDER BY id", "files/chats-and-library"},
			{"SELECT id,token,name,at,size::bigint FROM record_files WHERE company_id=$1 ORDER BY id", "files/customers-and-deals"},
			{"SELECT id,token,name,at,size::bigint FROM prov_files WHERE company_id=$1 AND message_id IS NOT NULL ORDER BY id", "files/help-from-the-provider"},
			{"SELECT id,coalesce(nullif(final_token,''),token),title||'.pdf',created_at,0::bigint FROM papers WHERE company_id=$1 AND coalesce(final_token,'')||coalesce(token,'')<>'' ORDER BY id", "files/documents"},
		} {
			if err = take(x[0], x[1], s.mediaPath); err != nil {
				return
			}
		}
		if err = take("SELECT id,path,name||'.wav',created_at,0::bigint FROM audio_files WHERE company_id=$1 AND path<>'' ORDER BY id", "files/sounds", func(p string) string { return path.Join(s.Cfg.SoundsDir, path.Clean("/"+p)) + ".wav" }); err != nil {
			return
		}
	}
	if recordings {
		err = take("SELECT id,path,'recording-'||id||'-call-'||coalesce(call_id,0)||'.wav',created_at,coalesce(bytes,0)::bigint FROM recordings WHERE company_id=$1 AND path<>'' AND ($2::date IS NULL OR created_at>=$2::date) ORDER BY id", "recordings", s.recordingPath, since)
	}
	return
}

func (s *Server) freeSpace(dir string) int64 {
	var st syscall.Statfs_t
	if syscall.Statfs(dir, &st) != nil {
		return 0
	}
	return int64(st.Bavail) * int64(st.Bsize)
}

const copyReserve = 1 << 30 // calls and messages must go on

func (c *copyRun) write(ctx context.Context, to string) error {
	s := c.s
	tables, order, err := s.copyTables(ctx)
	if err != nil {
		return err
	}
	types, err := s.recordTypes(ctx, c.company)
	if err != nil {
		return err
	}
	var files []copyFile
	if files, c.where, err = s.copyFiles(ctx, s.DB.Sys, c.company, c.files, c.recordings, c.since); err != nil {
		return err
	}
	need := int64(0)
	for i := range files {
		if st, err := os.Stat(files[i].path); err == nil {
			files[i].size = st.Size()
			need += files[i].size
		}
	}
	if free := s.freeSpace(path.Dir(to)); free > 0 && free < need+copyReserve {
		return conflict(fmt.Sprintf("There is not enough space on the server: the copy needs about %s. Take it without recordings or from a later day, or ask your provider for more space.", sizeText(need)))
	}
	c.steps = len(copyLists) + len(copyMore) + len(types) + len(order) + len(files)/20 + 1
	f, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	buf := bufio.NewWriterSize(f, 1<<20)
	c.z = zip.NewWriter(buf)
	// One moment for everything, so that a deal never points to a contact that is not there.
	err = pgx.BeginTxFunc(ctx, s.DB.App, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := asCompany(ctx, tx, c.company); err != nil {
			return err
		}
		return c.lists(ctx, tx, types)
	})
	if err != nil {
		return err
	}
	err = pgx.BeginTxFunc(ctx, s.DB.Sys, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := c.companyRow(ctx, tx); err != nil {
			return err
		}
		for _, t := range order {
			if err := c.table(ctx, tx, t, tables[t]); err != nil {
				return fmt.Errorf("%s: %w", t, err)
			}
			c.step++
			if err := c.beat(ctx, "Tables", false); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	n, recs := 0, 0
	for i, x := range files {
		if i%20 == 0 {
			c.step++
			if err := c.beat(ctx, fmt.Sprintf("Files: %d of %d", i, len(files)), false); err != nil {
				return err
			}
		}
		in, err := os.Open(x.path)
		if err != nil {
			c.lost++ // cleaned up already, or it never arrived
			continue
		}
		w, err := c.z.CreateHeader(&zip.FileHeader{Name: x.name, Method: zip.Store, Modified: x.at})
		if err == nil {
			_, err = io.Copy(w, in)
		}
		in.Close()
		if err != nil {
			return err
		}
		if strings.HasPrefix(x.name, "recordings/") {
			recs++
		} else {
			n++
		}
	}
	c.counts["files"], c.counts["recordings"], c.counts["lists"], c.counts["tables"] = n, recs, len(c.Lists), len(c.Tables)
	w, err := c.z.Create("Read me first.html")
	if err != nil {
		return err
	}
	if err = companyPage.Execute(w, M{"Company": c.name, "Day": time.Now().In(c.loc).Format("2 January 2006, 15:04"), "Lists": c.Lists, "Tables": c.Tables, "Files": n, "Recs": recs, "WantFiles": c.files, "WantRecs": c.recordings, "Since": c.since, "Lost": c.lost}); err != nil {
		return err
	}
	if err = c.z.Close(); err != nil {
		return err
	}
	if err = buf.Flush(); err != nil {
		return err
	}
	return f.Sync()
}

// lists writes the pages of the panel, the way they look there.
func (c *copyRun) lists(ctx context.Context, tx pgx.Tx, types []recordType) error {
	own, err := c.s.customFields(ctx, tx, c.company)
	if err != nil {
		return err
	}
	id := c.s.engine(ctx, c.company, "copy", 0)
	names := slices.Clone(copyLists)
	for _, t := range types {
		names = append(names, t.Key)
	}
	for _, name := range names {
		c.step++
		if err = c.beat(ctx, "Lists", false); err != nil {
			return err
		}
		res := c.s.resOf(ctx, id, name)
		if res == nil {
			continue
		}
		mine := slices.DeleteFunc(slices.Clone(own), func(x customField) bool { return x.Entity != res.Name })
		cols := []repHead{}
		for _, f := range res.Fields {
			if f.Name != "custom" && f.Label != "" && !slices.Contains([]string{"json", "virtual", "secret", "ints"}, f.Kind) && inCopy(res.Table, f.Name) {
				cols = append(cols, repHead{f.Label, strings.TrimSuffix(f.Name, "_id")})
			}
		}
		for _, x := range mine {
			cols = append(cols, repHead{x.Name, "custom." + x.Key})
		}
		head := []string{"ID"}
		for _, x := range cols {
			head = append(head, x.Label)
		}
		err = c.csv(ctx, tx, res.Label, head, "SELECT row_to_json(x) FROM ("+res.selectWith(mine)+" WHERE "+first(res.Where, "true")+" ORDER BY t.id) x", func(x map[string]any) []string {
			v := res.said(mine, x, c.loc)
			l := []string{v["id"]}
			for _, k := range cols {
				l = append(l, v[k.Kind])
			}
			return l
		})
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	for _, x := range copyMore {
		c.step++
		if err = c.beat(ctx, "Lists", true); err != nil {
			return err
		}
		q := x.sql
		var keys []string
		rows, err := tx.Query(ctx, q+" LIMIT 0")
		if err != nil {
			return fmt.Errorf("%s: %w", x.res, err)
		}
		head := []string{}
		for _, d := range rows.FieldDescriptions() {
			keys, head = append(keys, d.Name), append(head, words(d.Name))
		}
		rows.Close()
		if err = c.csv(ctx, tx, x.label, head, "SELECT row_to_json(x) FROM ("+q+" ORDER BY t.id) x", func(v map[string]any) []string {
			l := []string{}
			for _, k := range keys {
				t := plain(v[k])
				if strings.HasSuffix(k, "_at") || k == "at" {
					if d, err := time.Parse(time.RFC3339Nano, t); err == nil {
						t = d.In(c.loc).Format("2006-01-02 15:04")
					}
				}
				l = append(l, t)
			}
			return l
		}); err != nil {
			return fmt.Errorf("%s: %w", x.res, err)
		}
	}
	return nil
}

func (c *copyRun) csv(ctx context.Context, tx pgx.Tx, label string, head []string, q string, say func(map[string]any) []string) error {
	rows, err := tx.Query(ctx, q)
	if err != nil {
		return err
	}
	defer rows.Close()
	n := 0
	var w *csv.Writer
	file := "lists/" + copyName(label) + ".csv"
	for rows.Next() {
		var x map[string]any
		if err = rows.Scan(&x); err != nil {
			return err
		}
		if n++; n == 1 {
			f, err := c.z.Create(file)
			if err != nil {
				return err
			}
			f.Write([]byte("\xEF\xBB\xBF"))
			w = csv.NewWriter(f)
			w.Write(head)
		}
		l := say(x)
		for i := range l {
			l[i] = csvSafe(l[i])
		}
		if err = w.Write(l); err != nil {
			return err
		}
		if n%500 == 0 {
			if err = c.beat(ctx, label, false); err != nil {
				return err
			}
		}
	}
	if w != nil {
		w.Flush()
		c.Lists = append(c.Lists, M{"Label": label, "File": file, "N": n})
	}
	return rows.Err()
}

func (c *copyRun) companyRow(ctx context.Context, tx pgx.Tx) error {
	x, err := db.One(ctx, tx, "SELECT id,name,slug,timezone,country_code,modules,settings,created_at,bill_name,bill_address,bill_tax_id,bill_email FROM companies WHERE id=$1", c.company)
	if err != nil {
		return err
	}
	w, err := c.z.Create("data/company.json")
	if err == nil {
		_, err = w.Write(x)
	}
	return err
}

// table writes every row of a table, one JSON object in each line.
func (c *copyRun) table(ctx context.Context, tx pgx.Tx, name string, cols []string) error {
	out := []string{}
	for _, k := range cols {
		if !inCopy(name, k) {
			out = append(out, k)
		}
	}
	where, order := "t.company_id=$1", ""
	if slices.Contains(cols, "id") {
		order = " ORDER BY t.id"
	}
	if name == "leaves" { // a private kind of leave stays between the person and the planner
		out = append(out, "note", "answer")
	}
	file := map[string]string{"media_files": "token", "record_files": "token", "prov_files": "token", "papers": "final_token", "recordings": "path", "audio_files": "path"}[name]
	pick := "''::text"
	if file != "" {
		pick = "t." + file + "::text"
	}
	if name == "papers" {
		pick = "coalesce(nullif(t.final_token,''),t.token)::text"
	}
	if name == "messages" {
		pick = "coalesce(t.media->>'file','')"
	}
	rows, err := tx.Query(ctx, "SELECT (to_jsonb(t)-$2::text[])::text,"+pick+" FROM "+pgx.Identifier{name}.Sanitize()+" t WHERE "+where+order, c.company, out)
	if err != nil {
		return err
	}
	defer rows.Close()
	n := 0
	var w io.Writer
	var x, ref string
	for rows.Next() {
		if err = rows.Scan(&x, &ref); err != nil {
			return err
		}
		if n++; n == 1 {
			if w, err = c.z.Create("data/" + name + ".jsonl"); err != nil {
				return err
			}
		}
		if at := c.where[ref]; ref != "" && at != "" {
			b, _ := json.Marshal(at)
			x = x[:len(x)-1] + `, "file_in_copy": ` + string(b) + "}"
		}
		if _, err = io.WriteString(w, x+"\n"); err != nil {
			return err
		}
		if n%1000 == 0 {
			if err = c.beat(ctx, words(name), false); err != nil {
				return err
			}
		}
	}
	if n > 0 {
		c.Tables = append(c.Tables, M{"Label": words(name), "File": "data/" + name + ".jsonl", "N": n})
	}
	return rows.Err()
}

func sizeText(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.0f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%d KB", n>>10+1)
}

var companyPage = template.Must(template.New("copy").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>All data of {{.Company}}</title><style>
body{font:15px/1.55 system-ui,sans-serif;color:#1a2233;background:#f5f6f9;margin:0}main{max-width:860px;margin:0 auto;padding:40px 24px}h1{font-size:26px;margin:0 0 4px}h2{font-size:17px;margin:32px 0 8px}p{margin:6px 0;color:#4a5468}
table{width:100%;border-collapse:collapse;background:#fff;border:1px solid #dde1ea;border-radius:6px}td,th{padding:7px 12px;text-align:left;border-top:1px solid #eceff4}th{font-size:13px;color:#4a5468;border:0}td:last-child,th:last-child{text-align:right;font-variant-numeric:tabular-nums}a{color:#1f49c6}code{font-size:13px}</style></head><body><main>
<h1>All data of {{.Company}}</h1><p>Taken on {{.Day}}.</p>
<h2>Lists</h2><p>Open them with Excel, Google Sheets or any other program for tables. Names stand where the program itself keeps numbers.</p>
<table><tr><th>List</th><th>Lines</th></tr>{{range .Lists}}<tr><td><a href="{{.File}}">{{.Label}}</a></td><td>{{.N}}</td></tr>{{end}}</table>
{{if .WantFiles}}<h2>Files</h2><p>{{.Files}} files lie in the folder <code>files</code>: from chats and the library, from customers and deals, documents, and sounds for calls.</p>{{end}}
{{if .WantRecs}}<h2>Recordings</h2><p>{{.Recs}} recordings lie in the folder <code>recordings</code>, by month{{if .Since}}, from {{.Since.Format "2 January 2006"}} on{{end}}. The number of the call is in the name. It is the ID in the list of calls.</p>{{end}}
{{if .Lost}}<p>{{.Lost}} files were not on the server any more.</p>{{end}}
<h2>Every table, for another program</h2><p>The folder <code>data</code> holds each table as JSON, one row in each line. The numbers in columns that end with <code>_id</code> are the <code>id</code> of a row in another table. Where a row belongs to a file, <code>file_in_copy</code> says where it lies here.</p>
<table><tr><th>Table</th><th>Rows</th></tr>{{range .Tables}}<tr><td><a href="{{.File}}">{{.Label}}</a></td><td>{{.N}}</td></tr>{{end}}</table>
<h2>What is not here</h2><p>Passwords, keys and links that open something, private talks between colleagues, notes on leave, and what lies in the recycle bin.</p>
</main></body></html>`))

// ── the work in the background ──

func (s *Server) copyTick(ctx context.Context) {
	s.copyPlans(ctx)
	rows, err := s.DB.Sys.Query(ctx, "UPDATE company_copies d SET file='',status='over',open_hash=NULL FROM company_copies o WHERE o.id=d.id AND d.status='ready' AND d.until<now() RETURNING o.file")
	if err == nil {
		l, _ := pgx.CollectRows(rows, pgx.RowTo[string])
		for _, f := range l {
			os.Remove(s.mediaPath(f))
		}
	}
	for ctx.Err() == nil {
		c := &copyRun{s: s, counts: M{}}
		var tries int
		var old, zone string
		var planned bool
		err := s.DB.Sys.QueryRow(ctx, `UPDATE company_copies d SET status='work',started_at=now(),beat=now(),share=0,part='',tries=d.tries+1 FROM companies c WHERE c.id=d.company_id AND d.id=(SELECT id FROM company_copies WHERE status='wait' OR status='work' AND beat<now()-interval '3 minutes' ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED)
			RETURNING d.id,d.company_id,d.files,d.recordings,d.since,d.tries,d.file,d.planned,c.name,c.timezone`).Scan(&c.id, &c.company, &c.files, &c.recordings, &c.since, &tries, &old, &planned, &c.name, &zone)
		if db.NotFound(err) {
			return
		} else if err != nil {
			slog.Error("company copy", "err", err)
			return
		}
		if c.loc, err = time.LoadLocation(zone); err != nil {
			c.loc = time.UTC
		}
		if old != "" { // what an interrupted run left behind
			os.Remove(s.mediaPath(old))
		}
		s.copyOne(ctx, c, tries, planned)
	}
}

func (s *Server) copyOne(ctx context.Context, c *copyRun, tries int, planned bool) {
	file := "company-" + secure.Token(20) + ".zip"
	to := s.mediaPath(file)
	_, err := s.DB.Sys.Exec(ctx, "UPDATE company_copies SET file=$2 WHERE id=$1", c.id, file)
	if err == nil && tries > 3 {
		err = conflict("It broke off three times.")
	}
	if err == nil {
		err = c.write(ctx, to)
	}
	var st os.FileInfo
	if err == nil {
		st, err = os.Stat(to)
	}
	end := context.WithoutCancel(ctx)
	if err != nil {
		os.Remove(to)
		if ctx.Err() != nil { // the server stops: the next start does it again
			s.DB.Sys.Exec(end, "UPDATE company_copies SET status='wait',file='' WHERE id=$1 AND status='work'", c.id)
			return
		}
		var why *Err
		text := "Something went wrong on the server. Try again."
		if errors.As(err, &why) {
			text = why.Message
		} else if !errors.Is(err, errStopped) {
			slog.Error("company copy", "id", c.id, "err", err)
		}
		s.DB.Sys.Exec(end, "UPDATE company_copies SET status='failed',file='',error=$2 WHERE id=$1 AND status='work'", c.id, text)
		if !errors.Is(err, errStopped) {
			s.tellPeople(end, c.company, s.withPerm(end, c.company, copyPerm), "privacy", "The copy of all data did not work: "+text, "Open the page", "/copy-of-all-data")
		}
	} else {
		until := "now()+interval '7 days'"
		if planned {
			until = "NULL"
		}
		tag, err := s.DB.Sys.Exec(end, "UPDATE company_copies SET status='ready',ready_at=now(),until="+until+",bytes=$2,counts=$3,share=100,part='',error='' WHERE id=$1 AND status='work'", c.id, st.Size(), mustJSON(c.counts))
		if err != nil || tag.RowsAffected() == 0 {
			os.Remove(to)
		} else {
			s.copyKeep(end, c.company)
			s.tellPeople(end, c.company, s.withPerm(end, c.company, copyPerm), "privacy", "A copy of all data of the company is ready", "Open the page", "/copy-of-all-data")
		}
	}
	s.Hub.ToPerm(c.company, copyPerm, "changed", M{"res": "company_copies"})
}

// copyKeep lets only the newest regular copies stay.
func (s *Server) copyKeep(ctx context.Context, company int64) {
	s.DB.Sys.Exec(ctx, "UPDATE company_copies SET until=now() WHERE company_id=$1 AND planned AND status='ready' AND until IS NULL AND id NOT IN (SELECT id FROM company_copies WHERE company_id=$1 AND planned AND status='ready' AND until IS NULL ORDER BY id DESC LIMIT coalesce((SELECT keep FROM copy_setup WHERE company_id=$1),1))", company)
}

// copyPlans starts the regular copies, in the night of the company.
func (s *Server) copyPlans(ctx context.Context) {
	_, err := s.DB.Sys.Exec(ctx, `WITH due AS (UPDATE copy_setup u SET next_at=copy_next(u.every,c.timezone) FROM companies c WHERE c.id=u.company_id AND c.status<>'suspended' AND u.every<>'' AND u.next_at<=now() RETURNING u.company_id,u.files,u.recordings,u.every)
		INSERT INTO company_copies(company_id,files,recordings,since,planned) SELECT company_id,files,recordings,CASE WHEN every='week' THEN current_date-8 ELSE current_date-32 END,true FROM due ON CONFLICT DO NOTHING`)
	if err != nil {
		slog.Error("company copies", "err", err)
	}
}

// ── the page ──

func (s *Server) copyRights(id *Ident) error {
	if id.outside() {
		return &Err{403, "forbidden", "Only people of the company itself can take a copy of its data.", ""}
	}
	return nil
}

func (s *Server) companyCopies(r *http.Request, id *Ident) (any, error) {
	if err := s.copyRights(id); err != nil {
		return nil, err
	}
	ctx := r.Context()
	l, err := db.List(ctx, s.DB.Sys, "SELECT d.id,d.status,d.files,d.recordings,d.since,d.planned,d.at,d.ready_at,d.until,d.part,d.share,d.bytes,d.counts,d.error,d.got_at,(SELECT name FROM users u WHERE u.id=d.user_id) AS person,(SELECT name FROM users u WHERE u.id=d.got_by) AS got_by FROM company_copies d WHERE d.company_id=$1 ORDER BY d.id DESC LIMIT 50", id.Company)
	if err != nil {
		return nil, err
	}
	setup, err := db.One(ctx, s.DB.Sys, "SELECT every,files,recordings,keep,next_at FROM copy_setup WHERE company_id=$1", id.Company)
	if db.NotFound(err) {
		setup, err = json.RawMessage(`{"every":"","files":true,"recordings":false,"keep":2}`), nil
	}
	if err != nil {
		return nil, err
	}
	var files, recs, nf, nr int64
	var from *time.Time
	err = s.DB.Sys.QueryRow(ctx, `SELECT (SELECT coalesce(sum(size),0) FROM media_files WHERE company_id=$1)::bigint+(SELECT coalesce(sum(size),0) FROM record_files WHERE company_id=$1)::bigint,(SELECT count(*) FROM media_files WHERE company_id=$1)+(SELECT count(*) FROM record_files WHERE company_id=$1),
		(SELECT coalesce(sum(bytes),0) FROM recordings WHERE company_id=$1)::bigint,(SELECT count(*) FROM recordings WHERE company_id=$1),(SELECT min(created_at) FROM recordings WHERE company_id=$1)`, id.Company).Scan(&files, &nf, &recs, &nr, &from)
	return M{"rows": l, "setup": setup, "size": M{"files": files, "files_n": nf, "recordings": recs, "recordings_n": nr, "recordings_from": from}, "password": id.way == 0}, err
}

func (s *Server) copyStart(r *http.Request, id *Ident) (any, error) {
	if err := s.copyRights(id); err != nil {
		return nil, err
	}
	var in struct {
		Files      bool   `json:"files"`
		Recordings bool   `json:"recordings"`
		Since      string `json:"since"`
		Password   string `json:"password"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	var since *time.Time
	if in.Recordings && in.Since != "" {
		t, err := time.Parse("2006-01-02", in.Since)
		if err != nil {
			return nil, badField("since", "Choose a day.")
		}
		since = &t
	}
	if err := s.askPassword(r, id, in.Password); err != nil {
		return nil, err
	}
	var n int64
	err := s.DB.Sys.QueryRow(r.Context(), "INSERT INTO company_copies(company_id,files,recordings,since,user_id) VALUES($1,$2,$3,$4,$5) RETURNING id", id.Company, in.Files, in.Recordings, since, id.User).Scan(&n)
	if dup(err) {
		return nil, conflict("A copy is being made already.")
	} else if err != nil {
		return nil, err
	}
	s.audit(r, id, "asked for a copy of all data", "company", n, M{"files": in.Files, "recordings": in.Recordings})
	s.copyWatch(r.Context(), id, id.Name+" is taking a copy of all data of the company")
	select {
	case s.copyWake <- struct{}{}:
	default:
	}
	return M{"id": n}, nil
}

// copyWatch tells the others who may do this. Nobody should take everything along unseen.
func (s *Server) copyWatch(ctx context.Context, id *Ident, text string) {
	l := slices.DeleteFunc(s.withPerm(ctx, id.Company, copyPerm), func(u int64) bool { return u == id.User })
	s.tellPeople(context.WithoutCancel(ctx), id.Company, l, "privacy", text, "Open the page", "/copy-of-all-data")
	s.Hub.ToPerm(id.Company, copyPerm, "changed", M{"res": "company_copies"})
}

// copyOpen gives a link that works for ten minutes. The file is too large to pass through the page.
func (s *Server) copyOpen(r *http.Request, id *Ident) (any, error) {
	if err := s.copyRights(id); err != nil {
		return nil, err
	}
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Password string `json:"password"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if err = s.askPassword(r, id, in.Password); err != nil {
		return nil, err
	}
	key := secure.Token(32)
	sum := sha256.Sum256([]byte(key))
	tag, err := s.DB.Sys.Exec(r.Context(), "UPDATE company_copies SET open_hash=$3,open_until=now()+interval '10 minutes',got_at=now(),got_by=$4 WHERE id=$1 AND company_id=$2 AND status='ready' AND (until IS NULL OR until>now())", n, id.Company, sum[:], id.User)
	if err != nil {
		return nil, err
	} else if tag.RowsAffected() == 0 {
		return nil, notFound()
	}
	s.audit(r, id, "downloaded a copy of all data", "company", n, nil)
	s.copyWatch(r.Context(), id, id.Name+" downloaded a copy of all data of the company")
	return M{"path": "/api/company-copy/" + key}, nil
}

func (s *Server) copyGet(w http.ResponseWriter, r *http.Request) error {
	sum := sha256.Sum256([]byte(r.PathValue("key")))
	var file, name string
	var at time.Time
	if s.DB.Sys.QueryRow(r.Context(), "SELECT d.file,c.name,d.ready_at FROM company_copies d JOIN companies c ON c.id=d.company_id AND c.status<>'suspended' WHERE d.open_hash=$1 AND d.open_until>now() AND d.status='ready'", sum[:]).Scan(&file, &name, &at) != nil {
		http.Error(w, "This link does not exist, or its time is over. Open the page “Copy of all data” and download it again.", 404)
		return nil
	}
	f, err := os.Open(s.mediaPath(file))
	if err != nil {
		http.Error(w, "The file is not there any more.", 404)
		return nil
	}
	defer f.Close()
	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", `attachment; filename="`+asciiName(name)+at.Format("-2006-01-02")+`.zip"`)
	h.Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, "", at, f)
	return nil
}

func asciiName(v string) string {
	v = strings.Trim(regexp.MustCompile(`[^A-Za-z0-9]+`).ReplaceAllString(v, "-"), "-")
	return strings.ToLower(first(v, "company"))
}

func (s *Server) copyStop(r *http.Request, id *Ident) (any, error) {
	if err := s.copyRights(id); err != nil {
		return nil, err
	}
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var file, was string
	err = s.DB.Sys.QueryRow(r.Context(), "UPDATE company_copies d SET status=CASE WHEN d.status='ready' THEN 'over' ELSE 'failed' END,error=CASE WHEN d.status='ready' THEN '' ELSE 'Stopped.' END,file='',open_hash=NULL,until=now() FROM company_copies o WHERE o.id=d.id AND d.id=$1 AND d.company_id=$2 AND d.status IN ('wait','work','ready') RETURNING o.file,o.status", n, id.Company).Scan(&file, &was)
	if db.NotFound(err) {
		return nil, notFound()
	} else if err != nil {
		return nil, err
	}
	if file != "" && was == "ready" { // a run that is stopped cleans up itself
		os.Remove(s.mediaPath(file))
	}
	s.audit(r, id, map[bool]string{true: "deleted a copy of all data", false: "stopped a copy of all data"}[was == "ready"], "company", n, nil)
	s.Hub.ToPerm(id.Company, copyPerm, "changed", M{"res": "company_copies"})
	return M{}, nil
}

func (s *Server) copySetup(r *http.Request, id *Ident) (any, error) {
	if err := s.copyRights(id); err != nil {
		return nil, err
	}
	var in struct {
		Every      string `json:"every"`
		Files      bool   `json:"files"`
		Recordings bool   `json:"recordings"`
		Keep       int    `json:"keep"`
		Password   string `json:"password"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if !slices.Contains([]string{"", "week", "month"}, in.Every) {
		return nil, badField("every", "Choose every week or every month.")
	}
	if in.Keep < 1 || in.Keep > 5 {
		return nil, badField("keep", "Keep between 1 and 5 copies.")
	}
	if err := s.askPassword(r, id, in.Password); err != nil {
		return nil, err
	}
	_, err := s.DB.Sys.Exec(r.Context(), `INSERT INTO copy_setup(company_id,every,files,recordings,keep,user_id,next_at) SELECT $1,$2,$3,$4,$5,$6,copy_next($2,timezone) FROM companies WHERE id=$1
		ON CONFLICT(company_id) DO UPDATE SET next_at=CASE WHEN copy_setup.every=excluded.every THEN copy_setup.next_at ELSE excluded.next_at END,every=excluded.every,files=excluded.files,recordings=excluded.recordings,keep=excluded.keep,user_id=excluded.user_id`, id.Company, in.Every, in.Files, in.Recordings, in.Keep, id.User)
	if err != nil {
		return nil, err
	}
	s.copyKeep(r.Context(), id.Company)
	s.audit(r, id, "changed the regular copies", "company", id.Company, M{"every": in.Every})
	s.copyWatch(r.Context(), id, id.Name+" changed the regular copies of all data")
	return M{}, nil
}

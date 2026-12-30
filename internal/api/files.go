package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
)

// Files on people, companies, deals and own records. They are private: they have no public address, and only who may see the record can open them.

const fileMost = 50 << 20

// fileCol is the column that ties a file to a record of this kind.
func fileCol(res string) string {
	if isOwnType(res) {
		return "record_id"
	}
	return map[string]string{"contacts": "contact_id", "organizations": "organization_id", "deals": "deal_id"}[res]
}

const fileCols = "f.id,f.name,f.mime,f.size,f.kind,f.note,f.ends_on,f.at,f.source,f.shared,f.got_at,(SELECT u.name FROM users u WHERE u.id=f.user_id) AS by"

// fileOwner finds the record of a request and checks that this person may see or change it.
func (s *Server) fileOwner(ctx context.Context, tx pgx.Tx, id *Ident, res string, n int64, write bool) (col string, err error) {
	who := id
	if id.key { // a program with the right to files sees the files of every record
		who = &Ident{Company: id.Company, system: true}
	}
	x := s.resOf(ctx, who, res)
	if col = fileCol(res); col == "" || x == nil {
		return "", notFound()
	}
	if !id.key {
		if !id.hasRes(x) || !id.moduleOn("crm") {
			return "", forbidden()
		}
		if err = id.allow(map[bool]string{true: x.Edit, false: x.View}[write]); err != nil {
			return "", err
		}
	}
	q := "SELECT true FROM " + x.Table + " t WHERE t.id=$1"
	if x.Where != "" {
		q += " AND " + x.Where
	}
	var ok bool
	if err = tx.QueryRow(ctx, q, n).Scan(&ok); errors.Is(err, pgx.ErrNoRows) {
		err = notFound()
	}
	return
}

type recordFile struct {
	ID                               int64
	Name, Mime, Token, Res           string
	Size                             int64
	Contact, Organization, Deal, Rec *int64
}

func (f *recordFile) row() int64 {
	for _, p := range []*int64{f.Contact, f.Organization, f.Deal, f.Rec} {
		if p != nil {
			return *p
		}
	}
	return 0
}

const recordFileSQL = "SELECT f.id,f.name,f.mime,f.token,CASE WHEN f.contact_id IS NOT NULL THEN 'contacts' WHEN f.organization_id IS NOT NULL THEN 'organizations' WHEN f.deal_id IS NOT NULL THEN 'deals' ELSE (SELECT y.key FROM records r JOIN record_types y ON y.id=r.type_id WHERE r.id=f.record_id) END,f.size,f.contact_id,f.organization_id,f.deal_id,f.record_id FROM record_files f WHERE "

// recordFile reads one file after checking the right to its record.
func (s *Server) recordFile(r *http.Request, id *Ident, write bool) (*recordFile, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var f recordFile
	return &f, s.tenant(r, id, func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), recordFileSQL+"f.id=$1", n)
		if err != nil {
			return err
		}
		if f, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[recordFile]); err != nil {
			return notFound()
		}
		_, err = s.fileOwner(r.Context(), tx, id, f.Res, f.row(), write)
		return err
	})
}

func (s *Server) fileRoutes() {
	h := s.handle
	h("GET /api/files/of/{res}/{row}", "", func(r *http.Request, id *Ident) (any, error) {
		out, n := M{}, atoi(r.PathValue("row"))
		return out, s.tenant(r, id, func(tx pgx.Tx) error {
			col, err := s.fileOwner(r.Context(), tx, id, r.PathValue("res"), n, false)
			if err != nil {
				return err
			}
			_, no := s.fileOwner(r.Context(), tx, id, r.PathValue("res"), n, true)
			out["edit"] = no == nil
			out["files"], err = db.List(r.Context(), tx, "SELECT "+fileCols+" FROM record_files f WHERE f."+col+"=$1 ORDER BY f.id DESC LIMIT 500", n)
			return err
		})
	})
	h("POST /api/files/of/{res}/{row}", "", func(r *http.Request, id *Ident) (any, error) {
		return s.fileAdd(r, id, r.PathValue("res"), atoi(r.PathValue("row")), "team")
	})
	h("GET /api/files/{id}", "", func(r *http.Request, id *Ident) (any, error) {
		f, err := s.recordFile(r, id, false)
		if err != nil {
			return nil, err
		}
		s.audit(r, id, "opened", "record_files", f.ID, M{"name": f.Name})
		return s.sendFile(f)
	})
	h("PUT /api/files/{id}", "", func(r *http.Request, id *Ident) (any, error) {
		f, err := s.recordFile(r, id, true)
		if err != nil {
			return nil, err
		}
		var in struct {
			Name, Kind, Note *string
			Ends             *string `json:"ends_on"`
		}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		name := f.Name
		if in.Name != nil {
			if name = cleanName(*in.Name); strings.TrimSpace(*in.Name) == "" || badFile.MatchString(name) {
				return nil, badField("name", "Write another name.")
			}
			if a, b := filepath.Ext(f.Name), filepath.Ext(name); a != "" && !strings.EqualFold(a, b) { // the ending says what it is
				name += a
			}
		}
		var ends any
		if in.Ends != nil && *in.Ends != "" {
			t, err := time.Parse("2006-01-02", *in.Ends)
			if err != nil {
				return nil, badField("ends_on", "Choose a day.")
			}
			ends = t
		}
		if in.Note != nil && len([]rune(*in.Note)) > 1000 || in.Kind != nil && len([]rune(*in.Kind)) > 60 {
			return nil, badField("note", "This is too long.")
		}
		err = s.tenant(r, id, func(tx pgx.Tx) error {
			_, err := tx.Exec(r.Context(), "UPDATE record_files SET name=$2,kind=coalesce($3,kind),note=coalesce($4,note),told_on=CASE WHEN $5::boolean AND ends_on IS DISTINCT FROM $6::date THEN NULL ELSE told_on END,ends_on=CASE WHEN $5 THEN $6::date ELSE ends_on END WHERE id=$1", f.ID, name, in.Kind, in.Note, in.Ends != nil, ends)
			return err
		})
		s.audit(r, id, "changed", "record_files", f.ID, M{"name": name})
		s.changed("record_files", id.Company)
		return M{"name": name}, err
	})
	h("DELETE /api/files/{id}", "", func(r *http.Request, id *Ident) (any, error) {
		f, err := s.recordFile(r, id, true)
		if err != nil {
			return nil, err
		}
		var bin int64
		if err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
			if bin, err = s.binPut(r.Context(), tx, id, "record_files", "record_files", f.ID); err == nil {
				_, err = tx.Exec(r.Context(), "DELETE FROM record_files WHERE id=$1", f.ID)
			}
			return
		}); err != nil {
			return nil, err
		}
		if bin == 0 {
			os.Remove(s.mediaPath(f.Token))
		}
		s.audit(r, id, "deleted", "record_files", f.ID, M{"name": f.Name})
		s.changed("record_files", id.Company)
		if bin > 0 {
			return M{"bin": []int64{bin}}, nil
		}
		return nil, nil
	})
	h("GET /api/files", "contacts.view|deals.view", s.fileList)
	h("PUT /api/files-setup", "settings.edit", func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			Days int `json:"file_days"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.Days < 0 || in.Days > 365 {
			return nil, badField("file_days", "Choose between 0 and 365 days.")
		}
		_, err := s.DB.Sys.Exec(r.Context(), "UPDATE companies SET file_days=$2 WHERE id=$1", id.Company, in.Days)
		s.audit(r, id, "changed", "files_setup", id.Company, M{"days": in.Days})
		return in, err
	})
	s.fileAPI()
}

func cleanName(v string) string {
	return strings.TrimSpace(strings.Map(func(c rune) rune {
		if c < 32 || strings.ContainsRune(`"\/<>`, c) {
			return '_'
		}
		return c
	}, cutRunes(filepath.Base(strings.TrimSpace(v)), 150)))
}

// fileAdd takes files of a form and puts them on a record.
func (s *Server) fileAdd(r *http.Request, id *Ident, res string, row int64, source string) (any, error) {
	ctx := r.Context()
	r.Body = http.MaxBytesReader(nil, r.Body, 4*fileMost)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		return nil, badField("file", "Choose files of at most 50 MB each.")
	}
	defer r.MultipartForm.RemoveAll()
	list := r.MultipartForm.File["file"]
	if len(list) == 0 {
		return nil, badField("file", "Choose a file.")
	} else if len(list) > 20 {
		return nil, badField("file", "At most 20 files at once.")
	}
	var total int64
	for _, h := range list {
		switch {
		case h.Size > fileMost:
			return nil, badField("file", "“"+cleanName(h.Filename)+"” is too large. A file may have 50 MB.")
		case h.Size == 0:
			return nil, badField("file", "“"+cleanName(h.Filename)+"” is empty.")
		case badFile.MatchString(cleanName(h.Filename)):
			return nil, badField("file", "“"+cleanName(h.Filename)+"” is a program. Programs cannot be kept here.")
		}
		total += h.Size
	}
	if err := os.MkdirAll(s.Cfg.MediaDir, 0o750); err != nil {
		return nil, err
	}
	var used, most int64
	if err := s.DB.Sys.QueryRow(ctx, "SELECT coalesce((SELECT sum(size) FROM record_files WHERE company_id=$1),0)::bigint,files_mb::bigint*1048576 FROM companies WHERE id=$1", id.Company).Scan(&used, &most); err != nil {
		return nil, err
	}
	if used+total > most {
		return nil, &Err{409, "full", "The space for files is used up. Delete old files, or ask for more space.", "file"}
	}
	made, ids := []string{}, []int64{}
	var token string
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		col, err := s.fileOwner(ctx, tx, id, res, row, true)
		if err != nil {
			return err
		}
		for _, h := range list {
			f, err := h.Open()
			if err != nil {
				return err
			}
			start := make([]byte, 512)
			n, _ := io.ReadFull(f, start)
			mime := fileMime(h.Header.Get("Content-Type"), start[:n])
			var one int64
			if err = tx.QueryRow(ctx, "INSERT INTO record_files(company_id,"+col+",name,mime,size,user_id,source,shared) VALUES($1,$2,$3,$4,$5,$6,$7,$7='customer') RETURNING id,token", id.Company, row, cleanName(h.Filename), mime, h.Size, null(id.User), source).Scan(&one, &token); err == nil {
				if _, err = f.Seek(0, io.SeekStart); err == nil {
					made = append(made, s.mediaPath(token))
					err = keepFile(s.mediaPath(token), f)
				}
			}
			f.Close()
			if err != nil {
				return err
			}
			ids = append(ids, one)
		}
		return nil
	})
	if err != nil {
		for _, p := range made {
			os.Remove(p)
		}
		return nil, err
	}
	for i, h := range list {
		m := M{"file_id": ids[i], "name": cleanName(h.Filename), "size": h.Size, "on": res, "id": row, "by_customer": source == "customer"}
		s.audit(r, id, "added a file", res, row, M{"name": cleanName(h.Filename)})
		s.Emit(id.Company, "file.added", m)
	}
	s.changed("record_files", id.Company)
	return M{"ids": ids}, nil
}

// fileMime trusts the beginning of a file more than what the browser says about it.
func fileMime(said string, start []byte) string {
	mime := strings.ToLower(strings.TrimSpace(strings.SplitN(said, ";", 2)[0]))
	real := strings.SplitN(http.DetectContentType(start), ";", 2)[0]
	if strings.HasPrefix(real, "image/") || real == "application/pdf" {
		return real
	} else if mime == "" || len(mime) > 100 || strings.HasPrefix(mime, "image/") || mime == "application/pdf" || strings.HasPrefix(mime, "text/") && mime != "text/plain" && mime != "text/csv" { // it is not what it says it is, or it would run in a browser
		return "application/octet-stream"
	}
	return mime
}

func keepFile(path string, in io.Reader) error {
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func (s *Server) sendFile(f *recordFile) (any, error) {
	fh, err := os.Open(s.mediaPath(f.Token))
	if err != nil {
		return nil, &Err{404, "not_found", "The file is no longer stored.", ""}
	}
	return fileReply(func(w http.ResponseWriter, r *http.Request) {
		defer fh.Close()
		h := w.Header()
		h.Set("Content-Type", f.Mime)
		h.Set("Cache-Control", "private, no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
		h.Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(f.Name))
		http.ServeContent(w, r, "", time.Time{}, fh)
	}), nil
}

// fileList finds files over all records that this person may see.
func (s *Server) fileList(r *http.Request, id *Ident) (any, error) {
	if !id.moduleOn("crm") {
		return nil, forbidden()
	}
	ctx, q := r.Context(), r.URL.Query()
	may := []string{}
	add := func(name, col string) {
		x := s.resOf(ctx, id, name)
		if x == nil || !id.hasRes(x) || id.allow(x.View) != nil || !id.moduleOn("crm") {
			return
		}
		w := "f." + col + " IS NOT NULL"
		if x.Where != "" {
			w = "EXISTS (SELECT 1 FROM " + x.Table + " t WHERE t.id=f." + col + " AND " + x.Where + ")"
		}
		may = append(may, w)
	}
	add("contacts", "contact_id")
	add("organizations", "organization_id")
	add("deals", "deal_id")
	types, err := s.recordTypes(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	for i := range types {
		add(types[i].Key, "record_id")
	}
	out := M{"files": []any{}, "total": 0}
	if len(may) == 0 {
		return out, nil
	}
	where, args := "("+strings.Join(may, " OR ")+")", []any{}
	if v := strings.TrimSpace(q.Get("q")); v != "" {
		args = append(args, "%"+strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(v)+"%")
		where += " AND (f.name ILIKE $1 OR f.note ILIKE $1 OR f.kind ILIKE $1 OR k.name ILIKE $1 OR o.name ILIKE $1 OR d.title ILIKE $1 OR x.title ILIKE $1)"
	}
	switch q.Get("show") {
	case "ending":
		where += " AND f.ends_on IS NOT NULL AND f.ends_on<=current_date+60"
	case "dated":
		where += " AND f.ends_on IS NOT NULL"
	}
	order := "f.id DESC"
	if q.Get("show") != "" {
		order = "f.ends_on,f.id"
	}
	const from = " FROM record_files f LEFT JOIN contacts k ON k.id=f.contact_id LEFT JOIN organizations o ON o.id=f.organization_id LEFT JOIN deals d ON d.id=f.deal_id LEFT JOIN records x ON x.id=f.record_id LEFT JOIN record_types y ON y.id=x.type_id WHERE "
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		var n int
		if err = tx.QueryRow(ctx, "SELECT count(*)"+from+where, args...).Scan(&n); err != nil {
			return
		}
		out["total"] = n
		page := int(max(1, qInt(r, "page", 1, 10000)))
		out["files"], err = db.List(ctx, tx, "SELECT "+fileCols+",coalesce(k.name,o.name,d.title,x.title,'') AS on_name,CASE WHEN f.contact_id IS NOT NULL THEN 'contacts' WHEN f.organization_id IS NOT NULL THEN 'organizations' WHEN f.deal_id IS NOT NULL THEN 'deals' ELSE y.key END AS on_res,CASE WHEN f.contact_id IS NOT NULL THEN 'Contact' WHEN f.organization_id IS NOT NULL THEN 'Company' WHEN f.deal_id IS NOT NULL THEN 'Deal' ELSE y.one END AS on_kind,coalesce(f.contact_id,f.organization_id,f.deal_id,f.record_id) AS on_id"+from+where+" ORDER BY "+order+fmt.Sprintf(" LIMIT 50 OFFSET %d", (page-1)*50), args...)
		return
	})
	if err != nil {
		return nil, err
	}
	var used int64
	var most, days int
	err = s.DB.Sys.QueryRow(ctx, "SELECT coalesce((SELECT sum(size) FROM record_files WHERE company_id=$1),0)::bigint,files_mb,file_days FROM companies WHERE id=$1", id.Company).Scan(&used, &most, &days)
	out["used"], out["most"], out["file_days"] = used, int64(most)<<20, days
	return out, err
}

// fileTick tells people about papers that end soon: who added the file, and who looks after the record.
func (s *Server) fileTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, `UPDATE record_files f SET told_on=current_date FROM companies c WHERE c.id=f.company_id AND c.file_days>0 AND c.status IN ('active','trial') AND f.ends_on IS NOT NULL AND f.told_on IS NULL AND f.ends_on BETWEEN (now() AT TIME ZONE c.timezone)::date AND (now() AT TIME ZONE c.timezone)::date+c.file_days
		RETURNING f.id,f.company_id,f.name,to_char(f.ends_on,'FMDD Month YYYY'),coalesce((SELECT name FROM contacts WHERE id=f.contact_id),(SELECT name FROM organizations WHERE id=f.organization_id),(SELECT title FROM deals WHERE id=f.deal_id),(SELECT title FROM records WHERE id=f.record_id),''),
			array_remove(ARRAY[f.user_id,(SELECT owner_id FROM contacts WHERE id=f.contact_id),(SELECT owner_id FROM organizations WHERE id=f.organization_id),(SELECT owner_id FROM deals WHERE id=f.deal_id),(SELECT owner_id FROM records WHERE id=f.record_id)],NULL)`)
	if err != nil {
		slog.Error("files", "err", err)
		return
	}
	type one struct {
		ID, Company   int64
		Name, Day, On string
		Users         []int64
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[one])
	if err != nil {
		slog.Error("files", "err", err)
	}
	for _, f := range l {
		slices.Sort(f.Users)
		s.tellPeople(ctx, f.Company, slices.Compact(f.Users), "plan", "“"+f.Name+"” of "+f.On+" ends on "+f.Day, "Open the files", "/files?show=ending")
		s.Emit(f.Company, "file.ending", M{"file_id": f.ID, "name": f.Name, "of": f.On, "ends_on": f.Day})
	}
}

// ── for programs ──

func (s *Server) fileAPI() {
	// target reads which record is meant from the address or the form.
	target := func(get func(string) string) (res string, n int64) {
		for _, x := range [][2]string{{"contact_id", "contacts"}, {"company_id", "organizations"}, {"deal_id", "deals"}} {
			if n = atoi(get(x[0])); n > 0 {
				return x[1], n
			}
		}
		if n = atoi(get("record_id")); n > 0 {
			return "record", n
		}
		return "", 0
	}
	real := func(r *http.Request, k *apiKey, res string, n int64) (string, error) {
		if res == "" {
			return "", badField("contact_id", "Say where the file belongs: contact_id, company_id, deal_id or record_id.")
		}
		if res == "record" {
			if err := s.DB.Sys.QueryRow(r.Context(), "SELECT y.key FROM records x JOIN record_types y ON y.id=x.type_id WHERE x.id=$1 AND x.company_id=$2", n, k.Company).Scan(&res); err != nil {
				return "", notFound()
			}
		}
		return res, nil
	}
	s.v1("GET /v1/record-files", "files", func(r *http.Request, k *apiKey) (any, error) {
		res, n := target(r.URL.Query().Get)
		res, err := real(r, k, res, n)
		if err != nil {
			return nil, err
		}
		out := M{}
		return out, s.DB.Tenant(r.Context(), k.Company, func(tx pgx.Tx) error {
			col, err := s.fileOwner(r.Context(), tx, k.ident(), res, n, false)
			if err != nil {
				return err
			}
			out["files"], err = db.List(r.Context(), tx, "SELECT f.id,f.name,f.mime,f.size,f.kind,f.note,f.ends_on,f.at AS added_at FROM record_files f WHERE f."+col+"=$1 ORDER BY f.id LIMIT 500", n)
			return err
		})
	})
	s.v1("POST /v1/record-files", "files", func(r *http.Request, k *apiKey) (any, error) {
		res, n := target(r.URL.Query().Get)
		res, err := real(r, k, res, n)
		if err != nil {
			return nil, err
		}
		return s.fileAdd(r, k.ident(), res, n, "api")
	})
	s.v1("GET /v1/record-files/{id}/content", "files", func(r *http.Request, k *apiKey) (any, error) {
		f, err := s.recordFile(r, k.ident(), false)
		if err != nil {
			return nil, err
		}
		return s.sendFile(f)
	})
	s.v1("DELETE /v1/record-files/{id}", "files", func(r *http.Request, k *apiKey) (any, error) {
		f, err := s.recordFile(r, k.ident(), true)
		if err != nil {
			return nil, err
		}
		if err = s.DB.Tenant(r.Context(), k.Company, func(tx pgx.Tx) error {
			_, err := tx.Exec(r.Context(), "DELETE FROM record_files WHERE id=$1", f.ID)
			return err
		}); err == nil {
			os.Remove(s.mediaPath(f.Token))
			s.changed("record_files", k.Company)
		}
		return nil, err
	})
}

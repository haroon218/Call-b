package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/haroon218/call-b/internal/ai"
	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const kbStale = "(t.enabled AND (t.review_at<=company_day(t.company_id) OR t.kind NOT IN ('website','help') AND t.checked_at<now()-interval '180 days')) AS stale"

func init() {
	define(&Resource{Name: "kb_sources", Label: "Knowledge", One: "source", Table: "kb_sources", Module: "ai", View: "ai.edit", Edit: "ai.edit", Search: []string{"title", "content", "url"}, Order: "t.updated_at DESC", Empty: "Add what the AI should know: articles, questions and answers, your website, or files.",
		Extra: "t.status,t.error,t.pages,t.chars,t.synced_at,t.checked_at,t.updated_at," + kbStale,
		Fields: []Field{f("kind", "Kind", "enum").E("article", "qa", "website", "file", "help").D("article").O().L(), f("title", "Title", "text").R().L(), f("content", "Text", "long"), f("url", "Address", "text").L(), f("max_pages", "Pages at most", "int").D(20).B(1, 200),
			f("refresh_days", "Read again every (days)", "int").D(7).B(0, 365).H("0 reads it only when you ask."), f("folder", "Folder", "text").L(), f("enabled", "In use", "bool").D(true).L(), f("review_at", "Check again on", "date")},
		Before: func(h *hook) error {
			if h.str("kind") == "help" || !h.New && h.kbHelp() {
				return conflict("This text comes from an article on your help pages. Change it there.")
			}
			if _, ok := h.Vals["folder"]; !ok && h.New {
				h.Vals["folder"] = ""
			}
			if h.str("kind") == "website" {
				u, err := url.Parse(h.str("url"))
				if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
					return badField("url", "Enter the full address, for example https://shop.example.com/help")
				}
			} else if h.New && h.str("content") == "" {
				return badField("content", "Write the text.")
			}
			return nil
		},
		After: func(h *hook) error {
			if _, err := h.Tx.Exec(h.R.Context(), "UPDATE kb_sources SET updated_at=now(),checked_at=now(),updated_by=$2 WHERE id=$1", h.Row, h.ID.User); err != nil {
				return err
			}
			return h.S.kbIndex(h.R.Context(), h.Tx, h.Row, h.New)
		},
		Remove: func(h *hook) error {
			if h.kbHelp() {
				return conflict("This text comes from an article on your help pages. Take the article offline there, or switch off that the AI reads them.")
			}
			return nil
		},
		Done: func(h *hook) error { h.S.wakeKB(); return nil }})
}

// kbHelp says whether the text belongs to an article of the help pages.
func (h *hook) kbHelp() (yes bool) {
	h.Tx.QueryRow(h.R.Context(), "SELECT help_id IS NOT NULL FROM kb_sources WHERE id=$1", h.Row).Scan(&yes)
	return
}

type kbPage struct{ title, url, text string }

// kbIndex cuts a written source into passages. A website is only marked: the worker reads it.
func (s *Server) kbIndex(ctx context.Context, tx pgx.Tx, id int64, fresh bool) error {
	var kind, title, text, u string
	if err := tx.QueryRow(ctx, "SELECT kind,title,content,url FROM kb_sources WHERE id=$1", id).Scan(&kind, &title, &text, &u); err != nil {
		return err
	}
	if kind == "website" {
		_, err := tx.Exec(ctx, "UPDATE kb_sources SET status='waiting',next_sync_at=now() WHERE id=$1 AND ($2 OR NOT EXISTS (SELECT 1 FROM kb_chunks WHERE source_id=$1))", id, fresh)
		return err
	}
	return kbStore(ctx, tx, id, []kbPage{{title, u, text}})
}

func kbStore(ctx context.Context, tx pgx.Tx, id int64, pages []kbPage) error {
	if _, err := tx.Exec(ctx, "DELETE FROM kb_chunks WHERE source_id=$1", id); err != nil {
		return err
	}
	n, chars := 0, 0
	rows := [][]any{}
	for _, p := range pages {
		chars += len([]rune(p.text))
		for _, c := range kbCut(p.title, p.text) {
			n++
			rows = append(rows, []any{id, n, c[0], p.url, c[1]})
		}
	}
	for _, r := range rows {
		if _, err := tx.Exec(ctx, "INSERT INTO kb_chunks(company_id,source_id,n,title,url,body) SELECT company_id,id,$2,$3,$4,$5 FROM kb_sources WHERE id=$1", r...); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, "UPDATE kb_sources SET status='ready',error='',pages=$2,chars=$3,synced_at=now(),next_sync_at=CASE WHEN kind='website' AND refresh_days>0 THEN now()+make_interval(days=>refresh_days) END WHERE id=$1", id, len(pages), chars)
	return err
}

const kbSize = 1400

var kbHead = regexp.MustCompile(`^#{1,6}\s+(.+)$`)

// kbCut makes passages of a readable size that begin at a heading or a paragraph.
func kbCut(title, text string) [][2]string {
	out, head, cur := [][2]string{}, "", ""
	flush := func() {
		if t := strings.TrimSpace(cur); t != "" {
			name := title
			if head != "" && head != title {
				name += " › " + head
			}
			out = append(out, [2]string{cutRunes(name, 300), t})
		}
		cur = ""
	}
	for _, p := range regexp.MustCompile(`\n\s*\n|\n(#{1,6}\s)`).Split(regexp.MustCompile(`(?m)^#{1,6}\s`).ReplaceAllString(strings.ReplaceAll(text, "\r", ""), "\n\n$0"), -1) {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		first, rest, _ := strings.Cut(p, "\n")
		if m := kbHead.FindStringSubmatch(first); m != nil {
			flush()
			head = strings.TrimSpace(m[1])
			if p = strings.TrimSpace(rest); p == "" {
				continue
			}
		}
		for len([]rune(p)) > kbSize { // one very long paragraph
			r := []rune(p)
			at := kbSize
			for i := kbSize; i > kbSize/2; i-- {
				if r[i] == '.' || r[i] == '\n' || r[i] == '۔' || r[i] == '؟' || r[i] == '।' {
					at = i + 1
					break
				}
			}
			flush()
			cur = string(r[:at])
			flush()
			p = strings.TrimSpace(string(r[at:]))
		}
		if len([]rune(cur))+len([]rune(p)) > kbSize {
			flush()
		}
		cur += p + "\n\n"
	}
	flush()
	return out
}

func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n])) + "…"
	}
	return s
}

type kbHit struct {
	ID, Source       int64
	Title, URL, Body string
	Score            float64
}

func (h kbHit) part() ai.Part {
	return ai.Part{ID: "kb:" + itoa(h.ID), Title: h.Title, Text: h.Body}
}

var kbWord = regexp.MustCompile(`[\p{L}\p{M}\p{N}]+`)

// kbSearch finds the passages that fit best. Rare words count more than common ones.
func (s *Server) kbSearch(ctx context.Context, company int64, folders []string, q string, n int) ([]kbHit, error) {
	words := []string{}
	for _, w := range kbWord.FindAllString(strings.ToLower(q), 60) {
		if len([]rune(w)) > 1 && len(w) < 80 && !slices.Contains(words, w) {
			words = append(words, w)
		}
	}
	if len(words) == 0 {
		return nil, nil
	}
	if folders == nil {
		folders = []string{}
	}
	var out []kbHit
	err := s.DB.Tenant(ctx, company, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `WITH w AS (SELECT w,to_tsquery('english',w)||to_tsquery('simple',w) AS q FROM unnest($1::text[]) w WHERE to_tsvector('english',w)<>''),
			hit AS (SELECT c.id,w.w,ts_rank(c.words,w.q,1)::float8 AS r FROM w JOIN kb_chunks c ON c.words@@w.q JOIN kb_sources k ON k.id=c.source_id AND k.enabled AND ($2::text[]='{}' OR k.folder=ANY($2))),
			df AS (SELECT w,count(*)::float8 AS n FROM hit GROUP BY 1),
			best AS (SELECT hit.id,sum((0.3+3*hit.r)*ln(1+(SELECT count(*) FROM kb_chunks)::float8/df.n)) AS score FROM hit JOIN df USING (w) GROUP BY 1 ORDER BY 2 DESC LIMIT $3)
			SELECT c.id,c.source_id,c.title,c.url,c.body,b.score FROM best b JOIN kb_chunks c ON c.id=b.id ORDER BY b.score DESC`, words, folders, n)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[kbHit])
		return err
	})
	return out, err
}

func (s *Server) wakeKB() {
	select {
	case s.kbWake <- struct{}{}:
	default:
	}
}

// kbTick reads websites that are new or due again.
func (s *Server) kbTick(ctx context.Context) {
	for range 20 {
		var id, company int64
		var u, title string
		var max int
		// A row that was being read when the server stopped is taken again after ten minutes.
		if s.DB.Sys.QueryRow(ctx, `UPDATE kb_sources SET status='reading',next_sync_at=now()+interval '10 minutes' WHERE id=(SELECT k.id FROM kb_sources k JOIN companies c ON c.id=k.company_id AND c.status<>'suspended' AND 'ai'=ANY(c.modules)
			WHERE k.kind='website' AND k.enabled AND k.next_sync_at<=now() ORDER BY k.next_sync_at LIMIT 1 FOR UPDATE OF k SKIP LOCKED) RETURNING id,company_id,url,title,max_pages`).Scan(&id, &company, &u, &title, &max) != nil {
			return
		}
		s.Hub.ToPerm(company, "ai.edit", "kb", M{})
		c, stop := context.WithTimeout(ctx, 5*time.Minute)
		pages, err := s.kbCrawl(c, u, max)
		stop()
		if err == nil {
			err = s.DB.Tenant(ctx, company, func(tx pgx.Tx) error { return kbStore(ctx, tx, id, pages) })
		}
		if err != nil { // what was read before stays in use
			slog.Warn("website for the AI", "url", u, "err", err)
			s.DB.Sys.Exec(ctx, "UPDATE kb_sources SET status='failed',error=$2,next_sync_at=now()+interval '1 day' WHERE id=$1", id, cutRunes(err.Error(), 300))
		}
		s.Hub.ToPerm(company, "ai.edit", "kb", M{})
	}
}

// kbCrawl reads a page and the pages below the same address that it links to.
func (s *Server) kbCrawl(ctx context.Context, start string, max int) ([]kbPage, error) {
	root, err := url.Parse(start)
	if err != nil {
		return nil, errors.New("the address is not valid")
	}
	base := root.Path
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[:i+1]
	}
	queue, seen, texts, out := []string{start}, map[string]bool{start: true}, map[string]bool{}, []kbPage{}
	var last error
	for i := 0; i < len(queue) && len(out) < max && i < max*4; i++ {
		code, b, err := s.Out.Do(ctx, "GET", queue[i], nil, "")
		if err != nil {
			last = errors.New("the website could not be reached")
			if ctx.Err() != nil {
				break
			}
			continue
		}
		if code != 200 || !strings.HasPrefix(http.DetectContentType(b), "text/") {
			last = fmt.Errorf("the website answered %d for %s", code, queue[i])
			continue
		}
		title, text, links := htmlText(b)
		if t := strings.Join(strings.Fields(text), " "); len([]rune(t)) > 40 && !texts[t] {
			texts[t] = true
			out = append(out, kbPage{first(title, queue[i]), queue[i], text})
		}
		at, _ := url.Parse(queue[i])
		for _, l := range links {
			u, err := at.Parse(l)
			if err != nil || u.Host != root.Host || u.Scheme != root.Scheme || !strings.HasPrefix(first(u.Path, "/"), base) {
				continue
			}
			u.Fragment, u.RawQuery = "", ""
			if k := u.String(); !seen[k] && len(queue) < max*6 && !regexp.MustCompile(`(?i)\.(jpe?g|png|gif|webp|svg|pdf|zip|mp4|mp3|css|js|xml|json)$`).MatchString(u.Path) {
				seen[k] = true
				queue = append(queue, k)
			}
		}
	}
	if len(out) == 0 {
		return nil, first2(last, errors.New("no readable text was found; pages that are built by scripts cannot be read"))
	}
	return out, nil
}

func first2(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

// htmlText keeps headings and paragraphs, and leaves out menus, scripts and forms.
func htmlText(b []byte) (title, text string, links []string) {
	doc, err := html.Parse(bytes.NewReader(b))
	if err != nil {
		return
	}
	var sb strings.Builder
	var walk func(n *html.Node, quiet bool)
	walk = func(n *html.Node, quiet bool) {
		if n.Type == html.TextNode && !quiet {
			sb.WriteString(strings.Join(strings.Fields(n.Data), " "))
			sb.WriteByte(' ')
		}
		if n.Type == html.ElementNode {
			switch n.DataAtom {
			case atom.Script, atom.Style, atom.Noscript, atom.Svg, atom.Iframe, atom.Template, atom.Button, atom.Select:
				return
			case atom.Title:
				if n.FirstChild != nil && title == "" {
					title = strings.TrimSpace(n.FirstChild.Data)
				}
				return
			case atom.Nav, atom.Footer, atom.Header, atom.Aside, atom.Form:
				quiet = true // their links still count
			case atom.A:
				for _, a := range n.Attr {
					if a.Key == "href" {
						links = append(links, a.Val)
					}
				}
			case atom.H1, atom.H2, atom.H3, atom.H4:
				if !quiet {
					sb.WriteString("\n\n## ")
				}
			case atom.P, atom.Div, atom.Section, atom.Article, atom.Table, atom.Ul, atom.Ol, atom.Dl:
				sb.WriteString("\n\n")
			case atom.Li, atom.Br, atom.Tr, atom.Dt, atom.Dd:
				sb.WriteString("\n")
			case atom.Td, atom.Th:
				sb.WriteString(" | ")
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, quiet)
		}
		if n.Type == html.ElementNode && slices.Contains([]atom.Atom{atom.H1, atom.H2, atom.H3, atom.H4, atom.P}, n.DataAtom) {
			sb.WriteString("\n\n")
		}
	}
	walk(doc, false)
	text = regexp.MustCompile(`[ \t]*\n[ \t]*`).ReplaceAllString(sb.String(), "\n")
	return title, strings.TrimSpace(regexp.MustCompile(`\n{3,}`).ReplaceAllString(text, "\n\n")), links
}

// kbUpload takes a PDF, Word, text, Markdown, CSV or web file.
func (s *Server) kbUpload(r *http.Request, id *Ident) (any, error) {
	r.Body = http.MaxBytesReader(nil, r.Body, 21<<20)
	fl, head, err := r.FormFile("file")
	if err != nil {
		return nil, badField("file", "Choose a file of at most 20 MB.")
	}
	defer r.MultipartForm.RemoveAll()
	defer fl.Close()
	b, err := io.ReadAll(fl)
	if err != nil {
		return nil, err
	}
	text, err := fileText(r.Context(), head.Filename, b)
	if err != nil {
		return nil, badField("file", err.Error())
	}
	text = strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(text, ""), "\x00", ""))
	if len([]rune(text)) < 20 {
		return nil, badField("file", "No text was found in this file. A scan is a picture; save it with text first.")
	}
	if len([]rune(text)) > 1_000_000 {
		return nil, badField("file", "This file has more than a million characters. Split it.")
	}
	name := strings.TrimSuffix(filepath.Base(head.Filename), filepath.Ext(head.Filename))
	var n int64
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), "INSERT INTO kb_sources(company_id,kind,title,content,url,folder,updated_by) VALUES($1,'file',$2,$3,$4,$5,$6) RETURNING id", id.Company, cutRunes(first(r.FormValue("title"), name), 300), text, filepath.Base(head.Filename), cutRunes(r.FormValue("folder"), 100), id.User).Scan(&n); err != nil {
			return err
		}
		return s.kbIndex(r.Context(), tx, n, true)
	})
	if err == nil {
		s.audit(r, id, "created", "kb_sources", n, M{"file": head.Filename})
		s.changed("kb_sources", id.Company)
	}
	return M{"id": n, "chars": len([]rune(text))}, err
}

func fileText(ctx context.Context, name string, b []byte) (string, error) {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".txt", ".md", ".csv":
		return string(b), nil
	case ".html", ".htm":
		_, t, _ := htmlText(b)
		return t, nil
	case ".docx":
		z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
		if err != nil {
			return "", errors.New("This Word file cannot be read.")
		}
		f, err := z.Open("word/document.xml")
		if err != nil {
			return "", errors.New("This Word file cannot be read.")
		}
		defer f.Close()
		var sb strings.Builder
		d := xml.NewDecoder(io.LimitReader(f, 50<<20))
		in := false
		for {
			t, err := d.Token()
			if err != nil {
				return sb.String(), nil
			}
			switch x := t.(type) {
			case xml.StartElement:
				in = x.Name.Local == "t"
				if x.Name.Local == "pStyle" && len(x.Attr) > 0 && strings.HasPrefix(x.Attr[0].Value, "Heading") {
					sb.WriteString("## ")
				}
				if x.Name.Local == "tab" {
					sb.WriteByte(' ')
				}
			case xml.EndElement:
				in = false
				if x.Name.Local == "p" {
					sb.WriteString("\n\n")
				}
			case xml.CharData:
				if in {
					sb.Write(x)
				}
			}
		}
	case ".pdf":
		c, stop := context.WithTimeout(ctx, 30*time.Second)
		defer stop()
		cmd := exec.CommandContext(c, "pdftotext", "-layout", "-enc", "UTF-8", "-", "-")
		cmd.Stdin = bytes.NewReader(b)
		out, err := cmd.Output()
		if err != nil {
			return "", errors.New("This PDF cannot be read. It may be protected.")
		}
		return strings.Map(func(r rune) rune {
			if r == '\f' {
				return '\n'
			}
			if unicode.IsControl(r) && r != '\n' && r != '\t' {
				return -1
			}
			return r
		}, regexp.MustCompile(` {3,}`).ReplaceAllString(string(out), "  ")), nil
	}
	return "", errors.New("Use a PDF, Word (.docx), text, Markdown, CSV or HTML file.")
}

func (s *Server) kbAct(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	sql := map[string]string{"sync": "UPDATE kb_sources SET status='waiting',next_sync_at=now(),error='' WHERE id=$1 AND kind='website'", "checked": "UPDATE kb_sources SET checked_at=now(),review_at=NULL WHERE id=$1"}[r.PathValue("act")]
	if sql == "" {
		return nil, notFound()
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		t, err := tx.Exec(r.Context(), sql, n)
		if err == nil && t.RowsAffected() == 0 {
			err = notFound()
		}
		return err
	})
	s.wakeKB()
	s.changed("kb_sources", id.Company)
	return nil, err
}

// kbFind lets a person see what the AI would find.
func (s *Server) kbFind(r *http.Request, id *Ident) (any, error) {
	hits, err := s.kbSearch(r.Context(), id.Company, nil, r.URL.Query().Get("q"), 8)
	out := []M{}
	for _, h := range hits {
		out = append(out, M{"id": h.ID, "source_id": h.Source, "title": h.Title, "url": h.URL, "body": h.Body, "score": h.Score})
	}
	return out, err
}

func (s *Server) kbView(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var out json.RawMessage
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		out, err = db.List(r.Context(), tx, "SELECT id,n,title,url,body FROM kb_chunks WHERE source_id=$1 ORDER BY n LIMIT 500", n)
		return
	})
	return out, err
}

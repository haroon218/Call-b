package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
)

// Google search: a company signs in at Google Search Console, and we fetch every few hours how often its website was
// shown and clicked, for which words, on which place, and which of its pages Google knows.

const (
	seoBack  = 480 // days: Google keeps sixteen months
	seoTop   = 1000
	seoGen   = "2026-05-18" // since then Google counts its AI answers
	seoSites = 10
)

type seoSite struct {
	ID, Company int64
	Login       *int64
	URL, Level  string
	To, Back    *time.Time
	Synced      *time.Time
	Pairs       *time.Time
	Tries       int
}

// covers says whether an address belongs to a property of Search Console.
func (x *seoSite) covers(u string) bool { return seoCovers(x.URL, u) }

func seoCovers(site, u string) bool {
	if d, ok := strings.CutPrefix(site, "sc-domain:"); ok {
		p, err := url.Parse(u)
		return err == nil && (p.Hostname() == d || strings.HasSuffix(p.Hostname(), "."+d))
	}
	return strings.HasPrefix(u+"/", site)
}

func seoOwner(level string) bool { return level == "siteOwner" || level == "siteFullUser" }

// seoToday is the day at Google, which counts in California.
func seoToday() time.Time {
	at := time.Now()
	if z, err := time.LoadLocation("America/Los_Angeles"); err == nil {
		at = at.In(z)
	}
	return time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.UTC)
}

type seoRow struct {
	Keys   []string `json:"keys"`
	Clicks float64  `json:"clicks"`
	Shown  float64  `json:"impressions"`
	Place  float64  `json:"position"`
}

func into(x any, to any) error {
	b, err := json.Marshal(x)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, to)
}

func (s *Server) seoWeb(ctx context.Context, login *int64, host string) (*crmWeb, error) {
	if login == nil {
		return nil, errSignIn
	}
	tok, err := s.netToken(ctx, *login)
	if err != nil {
		return nil, err
	}
	return s.netWeb("Google", host, tok, "error.message"), nil
}

// seoList asks which websites the person who signed in may see.
func (s *Server) seoList(ctx context.Context, company, login int64) (n int, err error) {
	w, err := s.seoWeb(ctx, &login, "gapi")
	if err != nil {
		return 0, err
	}
	x, err := w.do(ctx, "GET", "/webmasters/v3/sites", nil)
	if err != nil {
		return 0, err
	}
	var in struct {
		Sites []struct {
			URL   string `json:"siteUrl"`
			Level string `json:"permissionLevel"`
		} `json:"siteEntry"`
	}
	if err = into(x, &in); err != nil {
		return 0, err
	}
	b, err := s.blogOf(ctx, company)
	if err != nil {
		return 0, err
	}
	mine := []string{s.blogAt(b) + "/", b.Home}
	var on int
	if err = s.DB.Sys.QueryRow(ctx, "SELECT count(*) FROM seo_sites WHERE company_id=$1 AND enabled", company).Scan(&on); err != nil {
		return 0, err
	}
	good := in.Sites[:0]
	for _, x := range in.Sites {
		// Profiles on YouTube and the like are no websites, and an unverified one has no numbers.
		if x.Level != "siteUnverifiedUser" && !strings.HasPrefix(x.URL, "sc-creator-profile:") && len(x.URL) < 500 && len(good) < 200 {
			good = append(good, x)
		}
	}
	for _, x := range good {
		take := len(good) == 1
		for _, m := range mine {
			take = take || m != "" && seoCovers(x.URL, m)
		}
		take = take && on < seoSites
		var is bool
		if err = s.DB.Sys.QueryRow(ctx, `INSERT INTO seo_sites(company_id,login_id,url,level,enabled,next_at) VALUES($1,$2,$3,$4,$5,now()) ON CONFLICT (company_id,url) DO UPDATE SET login_id=excluded.login_id,level=excluded.level,problem='',tries=0,next_at=now() RETURNING enabled AND xmax=0`,
			company, login, x.URL, x.Level, take).Scan(&is); err != nil {
			return 0, err
		}
		if is {
			on++
		}
		n++
	}
	s.changed("seo", company)
	return n, nil
}

// ── fetching ──

type seoAsk struct{ kind, dim, scope string }

var seoAsks = []seoAsk{{"day", "", ""}, {"word", "query", ""}, {"page", "page", ""}, {"country", "country", ""}, {"device", "device", ""}, {"ai", "", "generativeAi"}, {"aipage", "page", "generativeAi"}}

func (s *Server) seoQuery(ctx context.Context, w *crmWeb, x *seoSite, in M) (rows []seoRow, unsure string, err error) {
	in["rowLimit"], in["type"], in["dataState"] = 25000, "web", "all"
	for at := 0; at < 200000; at += 25000 {
		in["startRow"] = at
		v, err := w.do(ctx, "POST", "/webmasters/v3/sites/"+url.PathEscape(x.URL)+"/searchAnalytics/query", in)
		if err != nil {
			return nil, "", err
		}
		var out struct {
			Rows []seoRow `json:"rows"`
			Meta struct {
				Unsure  string `json:"first_incomplete_date"`
				Unsure2 string `json:"firstIncompleteDate"`
			} `json:"metadata"`
		}
		if err = into(v, &out); err != nil {
			return nil, "", err
		}
		rows, unsure = append(rows, out.Rows...), first(unsure, out.Meta.Unsure, out.Meta.Unsure2)
		if len(out.Rows) < 25000 {
			break
		}
	}
	return rows, unsure, nil
}

// seoPull replaces the numbers of some days.
func (s *Server) seoPull(ctx context.Context, w *crmWeb, x *seoSite, from, to time.Time) (unsure string, err error) {
	const day = "2006-01-02"
	for _, a := range seoAsks {
		start := from.Format(day)
		if a.scope != "" {
			if start = max(start, seoGen); start > to.Format(day) {
				continue
			}
		}
		in := M{"startDate": start, "endDate": to.Format(day), "dimensions": []string{"date"}}
		if a.dim != "" {
			in["dimensions"] = []string{"date", a.dim}
		}
		if a.scope != "" {
			in["scope"] = a.scope
		}
		rows, no, err := s.seoQuery(ctx, w, x, in)
		if err != nil {
			var e *crmErr
			if a.scope != "" && errors.As(err, &e) && e.Code == 400 { // not every website has these numbers
				continue
			}
			return "", err
		}
		if a.kind == "day" {
			unsure = no
		}
		// The best of each day. Rows come sorted by day, not by clicks.
		slices.SortStableFunc(rows, func(a, b seoRow) int { return int(b.Clicks*1e4+b.Shown) - int(a.Clicks*1e4+a.Shown) })
		many, had := map[string]int{}, map[string]bool{}
		put := [][]any{}
		for _, r := range rows {
			if len(r.Keys) == 0 {
				continue
			}
			name := ""
			if a.dim != "" && len(r.Keys) > 1 {
				name = clean(r.Keys[1])
			}
			k := r.Keys[0] + "\n" + name
			if _, err := time.Parse(day, r.Keys[0]); err != nil || len(name) > 1500 || had[k] || many[r.Keys[0]] >= seoTop || a.dim != "" && name == "" {
				continue
			}
			had[k] = true
			many[r.Keys[0]]++
			put = append(put, []any{x.Company, x.ID, a.kind, r.Keys[0], name, int(r.Clicks), int(r.Shown), float32(r.Place)})
		}
		if err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "DELETE FROM seo_facts WHERE site_id=$1 AND kind=$2 AND day BETWEEN $3 AND $4", x.ID, a.kind, from, to); err != nil {
				return err
			}
			return seoPut(ctx, tx, "INSERT INTO seo_facts(company_id,site_id,kind,day,name,clicks,shown,place) SELECT (x->>0)::bigint,(x->>1)::bigint,x->>2,(x->>3)::date,x->>4,(x->>5)::int,(x->>6)::int,(x->>7)::real", put)
		}); err != nil {
			return "", err
		}
	}
	return unsure, nil
}

// seoPut writes many rows at once. COPY does not work where each company sees only its own rows.
func seoPut(ctx context.Context, tx pgx.Tx, sql string, rows [][]any) error {
	for l := range slices.Chunk(rows, 5000) {
		if _, err := tx.Exec(ctx, sql+" FROM jsonb_array_elements($1::jsonb) x", l); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) seoPairs(ctx context.Context, w *crmWeb, x *seoSite, to time.Time) error {
	rows, _, err := s.seoQuery(ctx, w, x, M{"startDate": to.AddDate(0, 0, -27).Format("2006-01-02"), "endDate": to.Format("2006-01-02"), "dimensions": []string{"query", "page"}})
	if err != nil {
		return err
	}
	put, had := [][]any{}, map[string]bool{}
	for _, r := range rows {
		if len(r.Keys) != 2 || len(r.Keys[0])+len(r.Keys[1]) > 2000 || len(put) >= 10000 {
			continue
		}
		w, p := clean(r.Keys[0]), clean(r.Keys[1])
		if had[w+"\n"+p] {
			continue
		}
		had[w+"\n"+p] = true
		put = append(put, []any{x.Company, x.ID, w, p, int(r.Clicks), int(r.Shown), float32(r.Place)})
	}
	return pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM seo_pairs WHERE site_id=$1", x.ID); err != nil {
			return err
		}
		if err := seoPut(ctx, tx, "INSERT INTO seo_pairs(company_id,site_id,word,page,clicks,shown,place) SELECT (x->>0)::bigint,(x->>1)::bigint,x->>2,x->>3,(x->>4)::int,(x->>5)::int,(x->>6)::real", put); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "UPDATE seo_sites SET pairs_at=now() WHERE id=$1", x.ID)
		return err
	})
}

func (s *Server) seoMaps(ctx context.Context, w *crmWeb, x *seoSite) error {
	v, err := w.do(ctx, "GET", "/webmasters/v3/sites/"+url.PathEscape(x.URL)+"/sitemaps", nil)
	if err != nil {
		return err
	}
	var in struct {
		Maps []struct {
			Path     string `json:"path"`
			Sent     string `json:"lastSubmitted"`
			Read     string `json:"lastDownloaded"`
			Pending  bool   `json:"isPending"`
			Warnings any    `json:"warnings"`
			Errors   any    `json:"errors"`
			Contents []struct {
				Submitted any `json:"submitted"`
			} `json:"contents"`
		} `json:"sitemap"`
	}
	if err = into(v, &in); err != nil {
		return err
	}
	out := []M{}
	for _, m := range in.Maps {
		if len(out) >= 50 {
			break
		}
		pages := int64(0)
		for _, c := range m.Contents {
			pages = max(pages, atoi(plain(c.Submitted)))
		}
		out = append(out, M{"url": m.Path, "sent_at": m.Sent, "read_at": m.Read, "pending": m.Pending, "warnings": atoi(plain(m.Warnings)), "errors": atoi(plain(m.Errors)), "pages": pages})
	}
	_, err = s.DB.Sys.Exec(ctx, "UPDATE seo_sites SET maps=$2 WHERE id=$1", x.ID, out)
	return err
}

// seoMap hands in the list of the articles, or takes it back.
func (s *Server) seoMap(ctx context.Context, x *seoSite, at, method string) error {
	w, err := s.seoWeb(ctx, x.Login, "gapi")
	if err != nil {
		return err
	}
	if _, err = w.do(ctx, method, "/webmasters/v3/sites/"+url.PathEscape(x.URL)+"/sitemaps/"+url.PathEscape(at), nil); err != nil {
		return err
	}
	return s.seoMaps(ctx, w, x)
}

// seoInspect asks what Google knows about one page.
func (s *Server) seoInspect(ctx context.Context, w *crmWeb, x *seoSite, u string) (was string, now string, err error) {
	v, err := w.do(ctx, "POST", "/v1/urlInspection/index:inspect", M{"inspectionUrl": u, "siteUrl": x.URL, "languageCode": "en-US"})
	if err != nil {
		return "", "", err
	}
	var in struct {
		R struct {
			Link  string `json:"inspectionResultLink"`
			Index struct {
				Verdict string `json:"verdict"`
				State   string `json:"coverageState"`
				Crawled string `json:"lastCrawlTime"`
				Google  string `json:"googleCanonical"`
			} `json:"indexStatusResult"`
			Rich struct {
				Items []struct {
					Type  string `json:"richResultType"`
					Items []struct {
						Issues []struct {
							Severity string `json:"severity"`
						} `json:"issues"`
					} `json:"items"`
				} `json:"detectedItems"`
			} `json:"richResultsResult"`
		} `json:"inspectionResult"`
	}
	if err = into(v, &in); err != nil {
		return "", "", err
	}
	i := in.R.Index
	now = "out"
	if i.Verdict == "PASS" {
		now = "in"
	} else if i.Verdict == "" || i.Verdict == "VERDICT_UNSPECIFIED" {
		now = "unknown"
	}
	rich, wrong := []string{}, 0
	for _, t := range in.R.Rich.Items {
		rich = append(rich, cutRunes(t.Type, 80))
		for _, y := range t.Items {
			for _, z := range y.Issues {
				if z.Severity == "ERROR" {
					wrong++
				}
			}
		}
	}
	var crawled *time.Time
	if t := crmTime(i.Crawled); !t.IsZero() {
		crawled = &t
	}
	if !strings.HasPrefix(in.R.Link, "https://") {
		in.R.Link = ""
	}
	err = s.DB.Sys.QueryRow(ctx, `WITH old AS (SELECT state FROM seo_index WHERE site_id=$2 AND url=$3) INSERT INTO seo_index(company_id,site_id,url,state,reason,crawled_at,google_url,link,rich,rich_bad) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		ON CONFLICT (site_id,url) DO UPDATE SET since=CASE WHEN seo_index.state=excluded.state THEN seo_index.since ELSE now() END,state=excluded.state,reason=excluded.reason,crawled_at=excluded.crawled_at,google_url=excluded.google_url,link=excluded.link,rich=excluded.rich,rich_bad=excluded.rich_bad,checked_at=now()
		RETURNING coalesce((SELECT state FROM old),'')`, x.Company, x.ID, u, now, cutRunes(i.State, 300), crawled, cutRunes(i.Google, 1500), cutRunes(in.R.Link, 1500), rich, wrong).Scan(&was)
	return was, now, err
}

// seoLook asks about the pages whose answer is old, at most n of them.
func (s *Server) seoLook(ctx context.Context, x *seoSite, n int) (int, error) {
	b, err := s.blogOf(ctx, x.Company)
	if err != nil {
		return 0, err
	}
	// Own articles first, then the pages that the check of the website found. New ones are asked about every day until Google has them.
	rows, err := s.DB.Sys.Query(ctx, `SELECT u,name FROM (
			SELECT $3||'/'||p.slug AS u,p.name,p.live_at AS at,0 AS n FROM blog_posts p WHERE p.company_id=$1 AND p.state='live' AND NOT p.hidden AND p.first_url='' AND $4
			UNION ALL SELECT g.url,'',c.at,1 FROM seo_check_pages g JOIN seo_checks c ON c.id=g.check_id WHERE c.id=(SELECT max(id) FROM seo_checks WHERE company_id=$1 AND state='done') AND g.code=200 AND g.found AND g.moved_to='') a
		LEFT JOIN seo_index i ON i.site_id=$2 AND i.url=a.u WHERE i.url IS NULL OR i.checked_at<now()-CASE WHEN i.state<>'in' AND a.n=0 AND a.at>now()-interval '45 days' THEN interval '20 hours' ELSE interval '14 days' END
		ORDER BY a.n,i.checked_at NULLS FIRST LIMIT 500`, x.Company, x.ID, s.blogAt(b), b.Found)
	if err != nil {
		return 0, err
	}
	type page struct{ URL, Name string }
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[page])
	if err != nil {
		return 0, err
	}
	l = slices.DeleteFunc(l, func(p page) bool { return !x.covers(p.URL) })
	if len(l) == 0 {
		return 0, nil
	}
	w, err := s.seoWeb(ctx, x.Login, "gsc")
	if err != nil {
		return 0, err
	}
	done := 0
	for _, p := range l[:min(n, len(l))] {
		was, now, err := s.seoInspect(ctx, w, x, p.URL)
		if err != nil {
			return done, err
		}
		if was == "in" && now == "out" && p.Name != "" {
			s.seoWarn(ctx, x.Company, "Google took “"+cutRunes(p.Name, 80)+"” out of its results", "See why", "/search-pages?only=out")
		}
		done++
	}
	return len(l) - done, nil
}

// seoWarn tells the people who want to know.
func (s *Server) seoWarn(ctx context.Context, company int64, text, button, path string) {
	var to []int64
	s.DB.Sys.QueryRow(ctx, "SELECT coalesce(array_agg(u.id),'{}') FROM seo_setup b JOIN users u ON u.id=ANY(b.warn_ids) AND u.company_id=b.company_id AND u.status='active' WHERE b.company_id=$1", company).Scan(&to)
	s.tellPeople(ctx, company, to, "plan", text, button, path)
}

// seoTick fetches one step for each website that is due.
func (s *Server) seoTick(ctx context.Context) {
	for range 200 { // one step after another, in turn for all who are waiting
		x := &seoSite{}
		err := s.DB.Sys.QueryRow(ctx, `UPDATE seo_sites t SET next_at=now()+interval '15 minutes' WHERE id=(SELECT x.id FROM seo_sites x JOIN companies c ON c.id=x.company_id AND c.status<>'suspended' AND c.modules && '{meta,outreach}'::text[] WHERE x.enabled AND x.login_id IS NOT NULL AND x.next_at<=now() ORDER BY x.next_at LIMIT 1 FOR UPDATE OF x SKIP LOCKED)
			RETURNING id,company_id,login_id,url,level,synced_to,back_to,synced_at,pairs_at,tries`).Scan(&x.ID, &x.Company, &x.Login, &x.URL, &x.Level, &x.To, &x.Back, &x.Synced, &x.Pairs, &x.Tries)
		if err != nil {
			if !db.NotFound(err) {
				slog.Error("search", "err", err)
			}
			return
		}
		next, err := s.seoStep(ctx, x)
		problem := ""
		if err != nil {
			next, problem = s.seoWait(err, x.Tries)
			slog.Warn("search", "site", x.ID, "err", err)
		}
		s.DB.Sys.Exec(ctx, "UPDATE seo_sites SET next_at=now()+$2,problem=$3,tries=CASE WHEN $3='' THEN 0 ELSE tries+1 END WHERE id=$1", x.ID, next, problem)
		s.changed("seo", x.Company)
	}
}

// seoWait says how long to wait after an error, and what to tell people.
func (s *Server) seoWait(err error, tries int) (time.Duration, string) {
	if errors.Is(err, errSignIn) {
		return 24 * time.Hour, "The sign-in at Google has ended. Sign in again."
	}
	var e *crmErr
	if !errors.As(err, &e) {
		return min(time.Hour, time.Duration(tries+1)*5*time.Minute), "Google could not be reached. We try again."
	}
	low := strings.ToLower(e.Text)
	switch {
	case e.Code == 429 || strings.Contains(low, "quota") || strings.Contains(low, "rate limit"):
		if tries > 2 { // more than the short limit
			return 3 * time.Hour, "Google asks us to slow down. We go on in a few hours."
		}
		return 15 * time.Minute, "Google asks us to slow down. We go on in 15 minutes."
	case e.Code == 403 || e.Code == 404:
		return 12 * time.Hour, "Google does not let this sign-in see the website any more. Check your rights in Search Console."
	}
	return min(6*time.Hour, time.Duration(tries+1)*10*time.Minute), cutRunes(e.Text, 300)
}

func (s *Server) seoStep(ctx context.Context, x *seoSite) (time.Duration, error) {
	w, err := s.seoWeb(ctx, x.Login, "gapi")
	if err != nil {
		return 0, err
	}
	today := seoToday()
	end := today.AddDate(0, 0, -seoBack)
	fresh := x.Synced == nil || time.Since(*x.Synced) > 5*time.Hour
	if x.To == nil {
		// The last weeks first, so that there is something to see at once.
		no, err := s.seoPull(ctx, w, x, today.AddDate(0, 0, -29), today)
		if err != nil {
			return 0, err
		}
		if _, err = s.DB.Sys.Exec(ctx, "UPDATE seo_sites SET synced_to=$2,back_to=$3,synced_at=now(),unsure_from=nullif($4,'')::date WHERE id=$1", x.ID, today, today.AddDate(0, 0, -29), no); err != nil {
			return 0, err
		}
		if err = s.seoMaps(ctx, w, x); err != nil {
			return 0, err
		}
		if b, err := s.blogOf(ctx, x.Company); err == nil && b.Found && seoOwner(x.Level) && x.covers(s.blogAt(b)+"/sitemap.xml") && s.seoPublic(b) {
			if err = s.seoMap(ctx, x, s.blogAt(b)+"/sitemap.xml", "PUT"); err != nil {
				slog.Warn("site map", "site", x.ID, "err", err)
			}
		}
		return 0, nil
	}
	if fresh {
		from := x.To.AddDate(0, 0, -4) // Google corrects the last days
		no, err := s.seoPull(ctx, w, x, from, today)
		if err != nil {
			return 0, err
		}
		if _, err = s.DB.Sys.Exec(ctx, "UPDATE seo_sites SET synced_to=$2,synced_at=now(),unsure_from=nullif($3,'')::date WHERE id=$1", x.ID, today, no); err != nil {
			return 0, err
		}
		var before int
		s.DB.Sys.QueryRow(ctx, "SELECT coalesce(sum((m->>'errors')::int),0) FROM seo_sites,jsonb_array_elements(maps) m WHERE id=$1", x.ID).Scan(&before)
		if err = s.seoMaps(ctx, w, x); err != nil {
			return 0, err
		}
		var after int
		s.DB.Sys.QueryRow(ctx, "SELECT coalesce(sum((m->>'errors')::int),0) FROM seo_sites,jsonb_array_elements(maps) m WHERE id=$1", x.ID).Scan(&after)
		if after > before {
			s.seoWarn(ctx, x.Company, "Google found mistakes in a site map of "+seoName(x.URL), "Look at it", "/search-setup")
		}
		s.seoFell(ctx, x)
	}
	if x.Pairs == nil || time.Since(*x.Pairs) > 20*time.Hour {
		return 0, s.seoPairs(ctx, w, x, today)
	}
	left, err := s.seoLook(ctx, x, 20)
	if err != nil {
		return 0, err
	}
	if x.Back != nil && x.Back.After(end) {
		to := x.Back.AddDate(0, 0, -1)
		from := to.AddDate(0, 0, -29)
		if from.Before(end) {
			from = end
		}
		if _, err = s.seoPull(ctx, w, x, from, to); err != nil {
			return 0, err
		}
		if _, err = s.DB.Sys.Exec(ctx, "UPDATE seo_sites SET back_to=$2 WHERE id=$1", x.ID, from); err != nil {
			return 0, err
		}
		return 0, nil
	}
	if left > 0 {
		return 0, nil
	}
	s.DB.Sys.Exec(ctx, "DELETE FROM seo_facts WHERE site_id=$1 AND day<$2", x.ID, end)
	return 6 * time.Hour, nil
}

func seoName(u string) string {
	return strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(u, "sc-domain:"), "https://"), "http://"), "/")
}

// seoFell warns when far fewer people come than in the week before.
func (s *Server) seoFell(ctx context.Context, x *seoSite) {
	var now, before int
	if s.DB.Sys.QueryRow(ctx, `WITH e AS (SELECT least(coalesce(unsure_from,synced_to-2),synced_to-2) AS d FROM seo_sites WHERE id=$1 AND (warned_at IS NULL OR warned_at<now()-interval '14 days'))
		SELECT coalesce(sum(clicks) FILTER (WHERE day>=e.d-7),0)::int,coalesce(sum(clicks) FILTER (WHERE day<e.d-7),0)::int FROM e JOIN seo_facts f ON f.site_id=$1 AND f.kind='day' AND f.day>=e.d-14 AND f.day<e.d`, x.ID).Scan(&now, &before) != nil || before < 50 || now*10 > before*6 {
		return
	}
	s.DB.Sys.Exec(ctx, "UPDATE seo_sites SET warned_at=now() WHERE id=$1", x.ID)
	s.seoWarn(ctx, x.Company, "Only "+itoa(int64(now))+" people came from Google to "+seoName(x.URL)+" in a week, after "+itoa(int64(before))+" in the week before", "See what changed", "/google-search?site="+itoa(x.ID)+"&days=7")
}

// ── telling Bing and others ──

// seoPublic says whether other computers can reach the blog at all.
func (s *Server) seoPublic(b *blogSetup) bool {
	u, err := url.Parse(s.blogAt(b))
	return s.Cfg.NetTestHost != "" || err == nil && strings.Contains(u.Hostname(), ".") && u.Scheme == "https"
}

// tellEngines notes that a page is new, changed or gone.
func (s *Server) tellEngines(ctx context.Context, company int64, slugs ...string) {
	b, err := s.blogOf(ctx, company)
	if err != nil || !b.Found || !s.seoPublic(b) {
		return
	}
	for _, x := range slugs {
		s.DB.Sys.Exec(ctx, `INSERT INTO seo_tells(company_id,url,next_at) SELECT $1,$2,now()+interval '20 seconds' FROM (SELECT coalesce((SELECT tell FROM seo_setup WHERE company_id=$1),true) AS on) o WHERE o.on ON CONFLICT DO NOTHING`, company, s.blogAt(b)+"/"+x)
	}
}

func (s *Server) tellTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT t.company_id,array_agg(t.id),array_agg(t.url) FROM seo_tells t JOIN companies c ON c.id=t.company_id AND c.status<>'suspended' AND c.modules && '{meta,outreach}'::text[] WHERE t.state='waiting' AND t.next_at<=now() GROUP BY 1 LIMIT 50")
	if err != nil {
		slog.Error("search engines", "err", err)
		return
	}
	type one struct {
		Company int64
		IDs     []int64
		URLs    []string
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[one])
	if err != nil {
		slog.Error("search engines", "err", err)
		return
	}
	for _, x := range l {
		b, err := s.blogOf(ctx, x.Company)
		if err != nil {
			continue
		}
		k, err := s.seoSetupOf(ctx, x.Company)
		if err != nil {
			continue
		}
		at, _ := url.Parse(s.blogAt(b))
		_, err = s.netWeb("IndexNow", "indexnow", "").do(ctx, "POST", "/indexnow", M{"host": at.Host, "key": k.Key, "keyLocation": s.blogAt(b) + "/" + k.Key + ".txt", "urlList": x.URLs})
		state, problem, wait := "done", "", time.Duration(0)
		var e *crmErr
		if errors.As(err, &e) && e.Code >= 400 && e.Code < 500 && e.Code != 429 {
			state, problem = "failed", map[int]string{403: "They could not read the key of the blog.", 422: "The addresses do not belong to the blog."}[e.Code]
			problem = first(problem, cutRunes(e.Text, 300))
		} else if err != nil && !(errors.As(err, &e) && e.Code == 502) { // some answer with a word instead of JSON
			state, problem, wait = "waiting", cutRunes(err.Error(), 300), time.Hour
		}
		s.DB.Sys.Exec(ctx, "UPDATE seo_tells SET state=CASE WHEN $2='waiting' AND tries>=5 THEN 'failed' ELSE $2 END,problem=$3,tries=tries+1,next_at=now()+$4 WHERE id=ANY($1)", x.IDs, state, problem, wait)
		s.changed("seo", x.Company)
	}
	s.DB.Sys.Exec(ctx, "DELETE FROM seo_tells WHERE at<now()-interval '60 days'")
}

// ── who reads the blog ──

// seoReaders are the programs that people want to know about, and what they are for.
var seoReaders = [][3]string{{"Googlebot", "Google", "search"}, {"bingbot", "Bing", "search"}, {"YandexBot", "Yandex", "search"}, {"DuckDuckBot", "DuckDuckGo", "search"}, {"Applebot", "Apple", "search"}, {"Baiduspider", "Baidu", "search"},
	{"OAI-SearchBot", "ChatGPT search", "ai"}, {"ChatGPT-User", "ChatGPT, for a person", "ai"}, {"GPTBot", "OpenAI, to learn", "learn"}, {"Claude-SearchBot", "Claude search", "ai"}, {"Claude-User", "Claude, for a person", "ai"}, {"ClaudeBot", "Anthropic, to learn", "learn"},
	{"PerplexityBot", "Perplexity", "ai"}, {"Perplexity-User", "Perplexity, for a person", "ai"}, {"meta-externalagent", "Meta AI", "learn"}, {"Amazonbot", "Amazon", "learn"}, {"CCBot", "Common Crawl", "learn"}, {"Bytespider", "ByteDance", "learn"}}

func (s *Server) seoReader(ctx context.Context, company int64, agent string) {
	low := strings.ToLower(agent)
	for _, x := range seoReaders {
		if strings.Contains(low, strings.ToLower(x[0])) {
			s.DB.Sys.Exec(ctx, "INSERT INTO seo_bots(company_id,day,bot,visits) SELECT id,(now() AT TIME ZONE timezone)::date,$2,1 FROM companies WHERE id=$1 ON CONFLICT (company_id,bot,day) DO UPDATE SET visits=seo_bots.visits+1,last_at=now()", company, x[0])
			return
		}
	}
}

// ── settings ──

type seoSetup struct {
	Google string   `json:"google_code"`
	Bing   string   `json:"bing_code"`
	Tell   bool     `json:"tell"`
	Key    string   `json:"-"`
	Site   string   `json:"site_url"`
	Most   int      `json:"most"`
	Every  string   `json:"every"`
	Skip   []string `json:"skip"`
	Warn   []int64  `json:"warn_ids"`
}

func (s *Server) seoSetupOf(ctx context.Context, company int64) (*seoSetup, error) {
	x := &seoSetup{}
	err := s.DB.Sys.QueryRow(ctx, `WITH new AS (INSERT INTO seo_setup(company_id) VALUES($1) ON CONFLICT DO NOTHING RETURNING *) SELECT google_code,bing_code,tell,tell_key,site_url,most,every,skip,warn_ids FROM (SELECT * FROM new UNION ALL SELECT * FROM seo_setup WHERE company_id=$1) a LIMIT 1`, company).
		Scan(&x.Google, &x.Bing, &x.Tell, &x.Key, &x.Site, &x.Most, &x.Every, &x.Skip, &x.Warn)
	return x, err
}

var (
	seoCode    = regexp.MustCompile(`^[A-Za-z0-9_=-]{8,120}$`)
	seoContent = regexp.MustCompile(`content\s*=\s*["']?([^"'\s>]+)`)
)

func (s *Server) seoSave(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	in, err := s.seoSetupOf(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	if err = body(r, in); err != nil {
		return nil, err
	}
	for _, x := range []struct {
		v  *string
		at string
	}{{&in.Google, "google_code"}, {&in.Bing, "bing_code"}} {
		if m := seoContent.FindStringSubmatch(*x.v); m != nil { // people paste the whole tag
			*x.v = m[1]
		}
		if *x.v = strings.TrimSpace(*x.v); *x.v != "" && !seoCode.MatchString(*x.v) {
			return nil, badField(x.at, "Copy the whole tag, or only the text after “content”.")
		}
	}
	if in.Site = strings.TrimSpace(in.Site); in.Site != "" {
		if in.Site, err = seoStart(in.Site); err != nil {
			return nil, err
		}
	}
	if in.Most < 10 || in.Most > 1000 {
		return nil, badField("most", "Choose between 10 and 1,000 pages.")
	}
	if !slices.Contains([]string{"off", "week", "month"}, in.Every) {
		return nil, badField("every", "Choose how often.")
	}
	skip := []string{}
	for _, p := range in.Skip {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		if !strings.HasPrefix(p, "/") || len(p) > 200 {
			return nil, badField("skip", "Each part starts with a slash, for example /cart.")
		}
		skip = append(skip, p)
	}
	if len(skip) > 50 {
		return nil, badField("skip", "At most 50.")
	}
	if in.Warn == nil {
		in.Warn = []int64{}
	}
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM users WHERE id=ANY($1)", in.Warn).Scan(&n); err != nil {
			return err
		} else if n != len(in.Warn) {
			return badField("warn_ids", "Choose people of your team.")
		}
		_, err := tx.Exec(ctx, "UPDATE seo_setup SET google_code=$2,bing_code=$3,tell=$4,site_url=$5,most=$6,every=$7,skip=$8,warn_ids=$9 WHERE company_id=$1", id.Company, in.Google, in.Bing, in.Tell, in.Site, in.Most, in.Every, skip, in.Warn)
		return err
	}); err != nil {
		return nil, err
	}
	s.audit(r, id, "changed", "seo_setup", id.Company, nil)
	s.changed("seo", id.Company)
	return M{"ok": true}, nil
}

func (s *Server) searchRoutes() {
	h := s.handle
	h("GET /api/seo", blogSee, func(r *http.Request, id *Ident) (any, error) {
		ctx := r.Context()
		k, err := s.seoSetupOf(ctx, id.Company)
		if err != nil {
			return nil, err
		}
		b, err := s.blogOf(ctx, id.Company)
		if err != nil {
			return nil, err
		}
		var app bool
		if err = s.DB.Sys.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM net_apps WHERE provider='google' AND (company_id=$1 OR company_id IS NULL))", id.Company).Scan(&app); err != nil {
			return nil, err
		}
		out := M{"setup": k, "app": app, "back": s.signBack(), "blog": s.blogAt(b), "map": s.blogAt(b) + "/sitemap.xml", "found": b.Found, "public": s.seoPublic(b), "key_url": s.blogAt(b) + "/" + k.Key + ".txt", "can_sign": id.Can(signEdit)}
		return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
			if out["sites"], err = db.List(ctx, tx, `SELECT t.id,t.url,t.level,t.enabled,t.synced_to,t.back_to,t.synced_at,t.unsure_from,t.problem,t.maps,t.login_id,l.name AS login,coalesce(l.problem,'') AS login_problem,
				(SELECT coalesce(sum(clicks),0) FROM seo_facts f WHERE f.site_id=t.id AND f.kind='day' AND f.day>t.synced_to-28)::int AS clicks FROM seo_sites t LEFT JOIN net_logins l ON l.id=t.login_id ORDER BY t.enabled DESC,clicks DESC,t.url`); err != nil {
				return
			}
			if out["tells"], err = db.List(ctx, tx, "SELECT id,url,at,state,problem FROM seo_tells ORDER BY id DESC LIMIT 10"); err != nil {
				return
			}
			out["people"], err = db.List(ctx, tx, "SELECT id,name FROM users WHERE id=ANY($1) ORDER BY name", k.Warn)
			return
		})
	})
	h("PUT /api/seo", blogEdit, s.seoSave)
	h("POST /api/seo/sites", signEdit, func(r *http.Request, id *Ident) (any, error) {
		var login int64
		if err := s.DB.Sys.QueryRow(r.Context(), "SELECT id FROM net_logins WHERE company_id=$1 AND provider='google' AND goal='search' ORDER BY id DESC LIMIT 1", id.Company).Scan(&login); err != nil {
			return nil, conflict("Sign in at Google first.")
		}
		n, err := s.seoList(r.Context(), id.Company, login)
		return M{"found": n}, netSay(err)
	})
	one := func(r *http.Request, id *Ident) (*seoSite, error) {
		x := &seoSite{}
		err := s.DB.Sys.QueryRow(r.Context(), "SELECT id,company_id,login_id,url,level FROM seo_sites WHERE id=$1 AND company_id=$2", atoi(r.PathValue("id")), id.Company).Scan(&x.ID, &x.Company, &x.Login, &x.URL, &x.Level)
		if db.NotFound(err) {
			return nil, notFound()
		}
		return x, err
	}
	h("PUT /api/seo/sites/{id}", blogEdit, func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			On bool `json:"enabled"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		x, err := one(r, id)
		if err != nil {
			return nil, err
		}
		if in.On && x.Login == nil {
			return nil, conflict("Sign in at Google first.")
		}
		if err = s.tenant(r, id, func(tx pgx.Tx) error {
			t, err := tx.Exec(r.Context(), "UPDATE seo_sites SET enabled=$2,next_at=now() WHERE id=$1 AND (NOT $2 OR (SELECT count(*) FROM seo_sites WHERE enabled AND id<>$1)<$3)", x.ID, in.On, seoSites)
			if err == nil && t.RowsAffected() == 0 {
				return conflict("At most " + itoa(seoSites) + " websites. Switch another one off first.")
			}
			return err
		}); err != nil {
			return nil, err
		}
		s.audit(r, id, map[bool]string{true: "switched on", false: "switched off"}[in.On], "seo_sites", x.ID, M{"name": seoName(x.URL)})
		s.changed("seo", id.Company)
		wake(s.seoWake)
		return M{"ok": true}, nil
	})
	h("DELETE /api/seo/sites/{id}", blogEdit, func(r *http.Request, id *Ident) (any, error) {
		x, err := one(r, id)
		if err != nil {
			return nil, err
		}
		if err = s.tenant(r, id, func(tx pgx.Tx) error {
			_, err := tx.Exec(r.Context(), "DELETE FROM seo_sites WHERE id=$1", x.ID)
			return err
		}); err != nil {
			return nil, err
		}
		s.audit(r, id, "deleted", "seo_sites", x.ID, M{"name": seoName(x.URL)})
		s.changed("seo", id.Company)
		return M{"ok": true}, nil
	})
	h("POST /api/seo/sites/{id}/now", blogEdit, func(r *http.Request, id *Ident) (any, error) {
		x, err := one(r, id)
		if err != nil {
			return nil, err
		}
		if x.Login == nil {
			return nil, conflict("Sign in at Google first.")
		}
		if !s.limits.ok("seo:"+itoa(x.ID), 1, 10*time.Minute) {
			return nil, conflict("The numbers were fetched a moment ago. Google counts once in a few hours.")
		}
		_, err = s.DB.Sys.Exec(r.Context(), "UPDATE seo_sites SET next_at=now(),synced_at=NULL,pairs_at=NULL,tries=0 WHERE id=$1", x.ID)
		wake(s.seoWake)
		return M{"ok": true}, err
	})
	h("POST /api/seo/sites/{id}/map", blogEdit, func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			URL  string `json:"url"`
			Away bool   `json:"away"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		x, err := one(r, id)
		if err != nil {
			return nil, err
		}
		if !strings.HasPrefix(in.URL, "http") || len(in.URL) > 1000 || !x.covers(in.URL) {
			return nil, badField("url", "The address does not belong to "+seoName(x.URL)+".")
		}
		if !seoOwner(x.Level) {
			return nil, conflict("You may only read this website in Search Console. Ask its owner for full rights.")
		}
		if err = netSay(s.seoMap(r.Context(), x, in.URL, map[bool]string{true: "DELETE", false: "PUT"}[in.Away])); err != nil {
			return nil, err
		}
		s.audit(r, id, map[bool]string{true: "took back", false: "handed in"}[in.Away], "seo_sites", x.ID, M{"name": in.URL})
		s.changed("seo", id.Company)
		return M{"ok": true}, nil
	})
	h("POST /api/seo/look", blogEdit, func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			URL string `json:"url"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		in.URL = strings.TrimSpace(in.URL)
		if u, err := url.Parse(in.URL); err != nil || u.Host == "" || len(in.URL) > 1500 {
			return nil, badField("url", "Enter the whole address of a page.")
		}
		rows, err := s.DB.Sys.Query(r.Context(), "SELECT id,company_id,login_id,url,level FROM seo_sites WHERE company_id=$1 AND enabled AND login_id IS NOT NULL ORDER BY length(url) DESC", id.Company)
		if err != nil {
			return nil, err
		}
		type pick struct {
			ID, Company int64
			Login       *int64
			URL, Level  string
		}
		l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[pick])
		if err != nil {
			return nil, err
		}
		for _, p := range l {
			if !seoCovers(p.URL, in.URL) {
				continue
			}
			if !s.limits.ok("look:"+itoa(id.Company), 60, time.Hour) {
				return nil, conflict("Enough for now. Google allows only a few questions each day.")
			}
			w, err := s.seoWeb(r.Context(), p.Login, "gsc")
			if err != nil {
				return nil, netSay(err)
			}
			if _, _, err = s.seoInspect(r.Context(), w, &seoSite{ID: p.ID, Company: p.Company, Login: p.Login, URL: p.URL}, in.URL); err != nil {
				return nil, netSay(err)
			}
			s.changed("seo", id.Company)
			var out json.RawMessage
			return M{"page": &out}, s.tenant(r, id, func(tx pgx.Tx) (err error) {
				out, err = db.One(r.Context(), tx, "SELECT url,state,reason,crawled_at,google_url,link,rich,rich_bad,since,checked_at FROM seo_index WHERE site_id=$1 AND url=$2", p.ID, in.URL)
				return
			})
		}
		return nil, badField("url", "This page belongs to none of the websites that you switched on.")
	})
	h("PUT /api/seo/watch", blogEdit, func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			Site int64  `json:"site"`
			Word string `json:"word"`
			On   bool   `json:"on"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.Word = strings.ToLower(strings.Join(strings.Fields(in.Word), " ")); in.Word == "" || len(in.Word) > 300 {
			return nil, badField("word", "Enter what people search.")
		}
		return M{"ok": true}, s.tenant(r, id, func(tx pgx.Tx) error {
			if !in.On {
				_, err := tx.Exec(r.Context(), "DELETE FROM seo_watch WHERE site_id=$1 AND word=$2", in.Site, in.Word)
				return err
			}
			var there bool
			var n int
			if err := tx.QueryRow(r.Context(), "SELECT EXISTS (SELECT 1 FROM seo_sites WHERE id=$1),(SELECT count(*) FROM seo_watch WHERE site_id=$1)", in.Site).Scan(&there, &n); err != nil {
				return err
			}
			if !there {
				return notFound()
			}
			if n >= 200 {
				return conflict("At most 200 words.")
			}
			_, err := tx.Exec(r.Context(), "INSERT INTO seo_watch(company_id,site_id,word) VALUES($1,$2,$3) ON CONFLICT DO NOTHING", id.Company, in.Site, in.Word)
			return err
		})
	})
	h("GET /api/seo/numbers", blogSee, s.seoNumbers)
	h("GET /api/seo/words", blogSee, s.seoWords)
	h("GET /api/seo/word", blogSee, s.seoWord)
	h("GET /api/seo/pages", blogSee, s.seoPages)
	h("GET /api/seo/page", blogSee, s.seoPage)
	h("GET /api/seo/answers", blogSee, s.seoAnswers)
	s.siteCheckRoutes()
	s.searchAPI()
}

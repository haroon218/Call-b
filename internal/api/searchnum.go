package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/article"
	"github.com/haroon218/call-b/internal/db"
)

// What the numbers of Google say: for the whole website, for a word, for a page.

// seoMain is the website that people look at when they chose none: the one with the most clicks.
const seoMain = "(SELECT t.id FROM seo_sites t WHERE t.enabled ORDER BY (SELECT coalesce(sum(clicks),0) FROM seo_facts f WHERE f.site_id=t.id AND f.kind='day' AND f.day>current_date-90) DESC,t.id LIMIT 1)"

// seoSum adds up rows of seo_facts f. The place counts more on days with more results.
const seoSum = "coalesce(sum(f.clicks) FILTER (WHERE %[1]s),0)::int AS clicks%[2]s,coalesce(sum(f.shown) FILTER (WHERE %[1]s),0)::int AS shown%[2]s,round((sum(f.place*f.shown) FILTER (WHERE %[1]s)/nullif(sum(f.shown) FILTER (WHERE %[1]s),0))::numeric,1)::float8 AS place%[2]s"

type seoTime struct {
	Site           int64
	URL            string
	From, To       time.Time
	From2, To2     time.Time
	Before         bool // whether there are numbers for the time before
	Unsure, Synced *time.Time
}

// seoSpan finds the website and the days: the last whole ones, and as many before them.
func (s *Server) seoSpan(ctx context.Context, tx pgx.Tx, site, days int64) (*seoTime, error) {
	x := &seoTime{}
	var last, back *time.Time
	err := tx.QueryRow(ctx, "SELECT id,url,CASE WHEN unsure_from IS NULL THEN synced_to-2 ELSE unsure_from-1 END,back_to,unsure_from,synced_at FROM seo_sites WHERE id=CASE WHEN $1=0 THEN "+seoMain+" ELSE $1 END", site).Scan(&x.Site, &x.URL, &last, &back, &x.Unsure, &x.Synced)
	if db.NotFound(err) {
		return nil, nil
	} else if err != nil || last == nil {
		return nil, err
	}
	n := int(min(max(days, 1), seoBack))
	x.To = *last
	x.From = x.To.AddDate(0, 0, 1-n)
	x.To2 = x.From.AddDate(0, 0, -1)
	x.From2 = x.To2.AddDate(0, 0, 1-n)
	x.Before = back != nil && !back.After(x.From2)
	return x, nil
}

func (x *seoTime) out() M {
	unsure := ""
	if x.Unsure != nil {
		unsure = x.Unsure.Format("2006-01-02")
	}
	return M{"site": x.Site, "url": x.URL, "name": seoName(x.URL), "from": x.From.Format("2006-01-02"), "to": x.To.Format("2006-01-02"), "before": x.Before, "unsure_from": unsure, "synced_at": x.Synced}
}

// seoAsked reads the website and the days from the address and runs fn. Without a website the answer is {"site":null}.
func (s *Server) seoAsked(r *http.Request, id *Ident, fn func(ctx context.Context, tx pgx.Tx, x *seoTime, out M) error) (any, error) {
	out := M{"site": nil}
	return out, s.tenant(r, id, func(tx pgx.Tx) error {
		x, err := s.seoSpan(r.Context(), tx, qInt(r, "site", 0, 1<<62), qInt(r, "days", 28, seoBack))
		if err != nil || x == nil {
			return err
		}
		for k, v := range x.out() {
			out[k] = v
		}
		return fn(r.Context(), tx, x, out)
	})
}

func seoTwo() string {
	return fmt.Sprintf(seoSum, "f.day>=$2", "") + "," + fmt.Sprintf(seoSum, "f.day<$2", "_was")
}

func (s *Server) seoNumbers(r *http.Request, id *Ident) (any, error) {
	return s.seoAsked(r, id, func(ctx context.Context, tx pgx.Tx, x *seoTime, out M) (err error) {
		get := func(k, sql string, args ...any) {
			if err == nil {
				out[k], err = db.List(ctx, tx, sql, args...)
			}
		}
		one := func(k, sql string, args ...any) {
			if err == nil {
				out[k], err = db.One(ctx, tx, sql, args...)
			}
		}
		one("totals", "SELECT "+seoTwo()+" FROM seo_facts f WHERE f.site_id=$1 AND f.kind='day' AND f.day BETWEEN $3 AND $4", x.Site, x.From, x.From2, x.To)
		one("ai", "SELECT coalesce(sum(f.shown) FILTER (WHERE f.day>=$2),0)::int AS shown,coalesce(sum(f.clicks) FILTER (WHERE f.day>=$2),0)::int AS clicks FROM seo_facts f WHERE f.site_id=$1 AND f.kind='ai' AND f.day BETWEEN $2 AND $3", x.Site, x.From, x.To)
		get("series", "SELECT to_char(g,'YYYY-MM-DD') AS t,coalesce(f.clicks,0) AS clicks,coalesce(f.shown,0) AS shown,nullif(round(f.place::numeric,1),0)::float8 AS place FROM generate_series($2::date,(SELECT synced_to FROM seo_sites WHERE id=$1),interval '1 day') g LEFT JOIN seo_facts f ON f.site_id=$1 AND f.kind='day' AND f.day=g::date ORDER BY 1", x.Site, x.From)
		for _, k := range []string{"device", "country"} {
			get(k, "SELECT f.name,"+fmt.Sprintf(seoSum, "true", "")+" FROM seo_facts f WHERE f.site_id=$1 AND f.kind=$4 AND f.day BETWEEN $2 AND $3 GROUP BY 1 ORDER BY 2 DESC,3 DESC LIMIT 10", x.Site, x.From, x.To, k)
		}
		if x.Before {
			for _, k := range []string{"word", "page"} {
				for way, o := range map[string][2]string{"up": {"DESC", ">"}, "down": {"ASC", "<"}} {
					get(k+"_"+way, "SELECT * FROM (SELECT f.name,"+seoTwo()+" FROM seo_facts f WHERE f.site_id=$1 AND f.kind=$5 AND f.day BETWEEN $3 AND $4 GROUP BY 1) a WHERE clicks"+o[1]+"clicks_was ORDER BY clicks-clicks_was "+o[0]+",shown DESC LIMIT 6", x.Site, x.From, x.From2, x.To, k)
				}
			}
		}
		// What is worth a look, as numbers that lead to the lists.
		one("chances", `WITH w AS (`+fmt.Sprintf(seoWordSQL, seoTwo())+`) SELECT count(*) FILTER (WHERE near) AS near,count(*) FILTER (WHERE poor) AS poor,count(*) FILTER (WHERE two) AS two,count(*) FILTER (WHERE fresh) AS fresh,(SELECT count(*) FROM seo_index WHERE site_id=$1 AND state='out') AS missing,(SELECT count(*) FROM seo_index WHERE site_id=$1 AND state='in') AS known FROM w`, x.Site, x.From, x.From2, x.To, x.Before)
		return
	})
}

// seoWordSQL lists the words of a time with what is worth a look. $1 site, $2 from, $3 from before, $4 to, $5 whether there are numbers before.
// Near: on the second page of the results or at the end of the first one. Poor: far fewer clicks than other words of this website on the same place, or beside it when fewer than three words stand there.
const seoWordSQL = `SELECT a.*,CASE WHEN a.shown>0 THEN round(100.0*a.clicks/a.shown,1)::float8 END AS rate,round((100*u.usual)::numeric,1)::float8 AS usual,
	a.place>8 AND a.place<=20 AND a.shown>=20 AS near,a.place<=10 AND a.shown>=100 AND u.usual IS NOT NULL AND 1.0*a.clicks/a.shown<u.usual*0.5 AS poor,coalesce($5 AND a.shown_was=0 AND a.shown>=10,false) AS fresh,coalesce(t.n>1,false) AS two,h.word IS NOT NULL AS watched
	FROM (SELECT f.name,` + "%s" + ` FROM seo_facts f WHERE f.site_id=$1 AND f.kind='word' AND f.day BETWEEN $3 AND $4 GROUP BY 1) a
	LEFT JOIN (SELECT place,CASE WHEN count(*)>=3 THEN sum(clicks)::float8/nullif(sum(shown),0) WHEN sum(count(*)) OVER near>=3 THEN sum(sum(clicks)) OVER near::float8/nullif(sum(sum(shown)) OVER near,0) END AS usual FROM (SELECT least(round(sum(f.place*f.shown)/nullif(sum(f.shown),0)),11)::int AS place,sum(f.clicks) AS clicks,sum(f.shown) AS shown FROM seo_facts f WHERE f.site_id=$1 AND f.kind='word' AND f.day BETWEEN $2 AND $4 GROUP BY f.name) x GROUP BY 1 WINDOW near AS (ORDER BY place RANGE BETWEEN 1 PRECEDING AND 1 FOLLOWING)) u ON u.place=round(a.place)
	LEFT JOIN (SELECT word,count(*) FILTER (WHERE shown>=20 AND shown>=0.2*al) AS n FROM (SELECT word,shown,sum(shown) OVER (PARTITION BY word) AS al FROM seo_pairs WHERE site_id=$1) p GROUP BY 1) t ON t.word=a.name
	LEFT JOIN seo_watch h ON h.site_id=$1 AND h.word=a.name`

var seoSorts = map[string]string{"clicks": "clicks DESC", "shown": "shown DESC", "place": "place", "rate": "rate DESC NULLS LAST", "up": "clicks-clicks_was DESC", "down": "clicks-clicks_was", "name": "name"}

func (s *Server) seoWords(r *http.Request, id *Ident) (any, error) {
	q := r.URL.Query()
	return s.seoAsked(r, id, func(ctx context.Context, tx pgx.Tx, x *seoTime, out M) (err error) {
		where := map[string]string{"": "shown>0", "near": "near", "poor": "poor", "two": "two", "fresh": "fresh", "up": "clicks>clicks_was", "down": "clicks<clicks_was", "watch": "watched"}[q.Get("only")]
		if where == "" {
			return badField("only", "There is no such list.")
		}
		sort := first(seoSorts[q.Get("sort")], map[string]string{"near": "shown DESC", "poor": "shown*(usual-rate) DESC", "up": "clicks-clicks_was DESC", "down": "clicks-clicks_was", "two": "shown DESC"}[q.Get("only")], "clicks DESC")
		page := qInt(r, "page", 1, 1000)
		sql := "WITH w AS (" + fmt.Sprintf(seoWordSQL, seoTwo()) + ")"
		if q.Get("only") == "watch" { // also the ones that nobody searched
			sql += ",l AS (SELECT h.word AS name,coalesce(w.clicks,0) AS clicks,coalesce(w.shown,0) AS shown,w.place,coalesce(w.clicks_was,0) AS clicks_was,coalesce(w.shown_was,0) AS shown_was,w.place_was,w.rate,w.usual,coalesce(w.near,false) AS near,coalesce(w.poor,false) AS poor,coalesce(w.fresh,false) AS fresh,coalesce(w.two,false) AS two,true AS watched FROM seo_watch h LEFT JOIN w ON w.name=h.word WHERE h.site_id=$1)"
		} else {
			sql += ",l AS (SELECT * FROM w WHERE " + where + ")"
		}
		args := []any{x.Site, x.From, x.From2, x.To, x.Before, likeOf(q.Get("q"))}
		var total int64
		if err = tx.QueryRow(ctx, sql+" SELECT count(*) FROM l WHERE name LIKE $6", args...).Scan(&total); err != nil {
			return err
		}
		out["total"] = total
		out["rows"], err = db.List(ctx, tx, sql+" SELECT l.*,(SELECT p.page FROM seo_pairs p WHERE p.site_id=$1 AND p.word=l.name ORDER BY p.clicks DESC,p.shown DESC LIMIT 1) AS page FROM l WHERE name LIKE $6 ORDER BY "+sort+",shown DESC,name LIMIT 50 OFFSET "+itoa((max(page, 1)-1)*50), args...)
		return
	})
}

// likeOf makes a pattern that finds the text anywhere.
func likeOf(t string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.ToLower(strings.TrimSpace(cutRunes(t, 200)))) + "%"
}

func (s *Server) seoWord(r *http.Request, id *Ident) (any, error) {
	word := strings.TrimSpace(r.URL.Query().Get("word"))
	b, err := s.blogOf(r.Context(), id.Company)
	if err != nil {
		return nil, err
	}
	return s.seoAsked(r, id, func(ctx context.Context, tx pgx.Tx, x *seoTime, out M) (err error) {
		if out["series"], err = db.List(ctx, tx, seoSeries, x.Site, x.From, x.To, "word", word); err != nil {
			return
		}
		if out["totals"], err = db.One(ctx, tx, "SELECT "+seoTwo()+",EXISTS (SELECT 1 FROM seo_watch WHERE site_id=$1 AND word=$5) AS watched FROM seo_facts f WHERE f.site_id=$1 AND f.kind='word' AND f.name=$5 AND f.day BETWEEN $3 AND $4", x.Site, x.From, x.From2, x.To, word); err != nil {
			return
		}
		out["pages"], err = db.List(ctx, tx, "SELECT p.page AS url,p.clicks,p.shown,round(p.place::numeric,1)::float8 AS place,b.id AS article,b.name FROM seo_pairs p LEFT JOIN blog_posts b ON b.state='live' AND p.page=$3||'/'||b.slug WHERE p.site_id=$1 AND p.word=$2 ORDER BY p.clicks DESC,p.shown DESC LIMIT 20", x.Site, word, s.blogAt(b))
		return
	})
}

const seoSeries = "SELECT to_char(g,'YYYY-MM-DD') AS t,coalesce(f.clicks,0) AS clicks,coalesce(f.shown,0) AS shown,nullif(round(f.place::numeric,1),0)::float8 AS place FROM generate_series($2::date,$3::date,interval '1 day') g LEFT JOIN seo_facts f ON f.site_id=$1 AND f.kind=$4 AND f.name=$5 AND f.day=g::date ORDER BY 1"

func (s *Server) seoPages(r *http.Request, id *Ident) (any, error) {
	q := r.URL.Query()
	b, err := s.blogOf(r.Context(), id.Company)
	if err != nil {
		return nil, err
	}
	return s.seoAsked(r, id, func(ctx context.Context, tx pgx.Tx, x *seoTime, out M) (err error) {
		where := map[string]string{"": "true", "articles": "article IS NOT NULL", "out": "state='out'", "unknown": "state='unknown'", "in": "state='in'", "up": "clicks>clicks_was", "down": "clicks<clicks_was", "other": "state='in' AND google_url<>'' AND google_url<>url"}[q.Get("only")]
		if where == "" {
			return badField("only", "There is no such list.")
		}
		sort := first(seoSorts[q.Get("sort")], map[string]string{"up": "clicks-clicks_was DESC", "down": "clicks-clicks_was"}[q.Get("only")], "clicks DESC")
		if sort == "name" {
			sort = "url"
		}
		sql := `WITH l AS (SELECT * FROM (SELECT coalesce(a.name,i.url) AS url,coalesce(a.clicks,0) AS clicks,coalesce(a.shown,0) AS shown,a.place,coalesce(a.clicks_was,0) AS clicks_was,coalesce(a.shown_was,0) AS shown_was,a.place_was,CASE WHEN a.shown>0 THEN round(100.0*a.clicks/a.shown,1)::float8 END AS rate,i.state,i.reason,i.crawled_at,coalesce(i.google_url,'') AS google_url,i.link,i.since,i.checked_at,i.rich,i.rich_bad,
			p.id AS article,p.name AS title,(SELECT count(*) FROM seo_pairs w WHERE w.site_id=$1 AND w.page=coalesce(a.name,i.url)) AS words FROM (SELECT f.name,` + seoTwo() + ` FROM seo_facts f WHERE f.site_id=$1 AND f.kind='page' AND f.day BETWEEN $3 AND $4 GROUP BY 1) a
			FULL JOIN (SELECT * FROM seo_index WHERE site_id=$1) i ON i.url=a.name LEFT JOIN blog_posts p ON p.state='live' AND coalesce(a.name,i.url)=$6||'/'||p.slug) z WHERE ` + where + ` AND (lower(url) LIKE $5 OR lower(title) LIKE $5))`
		args := []any{x.Site, x.From, x.From2, x.To, likeOf(q.Get("q")), s.blogAt(b)}
		var total int64
		if err = tx.QueryRow(ctx, sql+" SELECT count(*) FROM l", args...).Scan(&total); err != nil {
			return
		}
		out["total"] = total
		if out["counts"], err = db.One(ctx, tx, "SELECT count(*) FILTER (WHERE state='in') AS known,count(*) FILTER (WHERE state='out') AS missing,count(*) FILTER (WHERE state='unknown') AS unknown,count(*) FILTER (WHERE state='in' AND google_url<>'' AND google_url<>url) AS other FROM seo_index WHERE site_id=$1", x.Site); err != nil {
			return
		}
		out["rows"], err = db.List(ctx, tx, sql+" SELECT * FROM l ORDER BY "+sort+",shown DESC,url LIMIT 50 OFFSET "+itoa((max(qInt(r, "page", 1, 1000), 1)-1)*50), args...)
		return
	})
}

func (s *Server) seoPage(r *http.Request, id *Ident) (any, error) {
	u := r.URL.Query().Get("url")
	return s.seoAsked(r, id, func(ctx context.Context, tx pgx.Tx, x *seoTime, out M) error {
		return s.seoOfPage(ctx, tx, x, u, "", out)
	})
}

func (s *Server) seoOfPage(ctx context.Context, tx pgx.Tx, x *seoTime, u, text string, out M) (err error) {
	if out["series"], err = db.List(ctx, tx, seoSeries, x.Site, x.From, x.To, "page", u); err != nil {
		return
	}
	if out["totals"], err = db.One(ctx, tx, "SELECT "+seoTwo()+" FROM seo_facts f WHERE f.site_id=$1 AND f.kind='page' AND f.name=$5 AND f.day BETWEEN $3 AND $4", x.Site, x.From, x.From2, x.To, u); err != nil {
		return
	}
	rows, err := db.List(ctx, tx, "SELECT word,clicks,shown,round(place::numeric,1)::float8 AS place FROM seo_pairs WHERE site_id=$1 AND page=$2 ORDER BY clicks DESC,shown DESC LIMIT 30", x.Site, u)
	if err != nil {
		return
	}
	l := mapsOf(rows)
	if l == nil {
		l = []M{}
	}
	for _, w := range l {
		if text != "" {
			w["said"] = article.Has(text, strOf(w["word"]))
		}
	}
	out["words"] = l
	i, err := db.List(ctx, tx, "SELECT state,reason,crawled_at,google_url,link,rich,rich_bad,since,checked_at FROM seo_index WHERE site_id=$1 AND url=$2", x.Site, u)
	if err == nil {
		if m := mapsOf(i); len(m) == 1 {
			out["index"] = m[0]
		}
	}
	return
}

// seoArticle tells the editor how an article does at Google.
func (s *Server) seoArticle(r *http.Request, id *Ident) (any, error) {
	ctx, out := r.Context(), M{"site": nil}
	b, err := s.blogOf(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	return out, s.tenant(r, id, func(tx pgx.Tx) error {
		var slug, text string
		err := tx.QueryRow(ctx, "SELECT slug,name||'. '||summary||'. '||body FROM blog_posts WHERE id=$1 AND state='live'", atoi(r.PathValue("id"))).Scan(&slug, &text)
		if db.NotFound(err) {
			return notFound()
		} else if err != nil {
			return err
		}
		u := s.blogAt(b) + "/" + slug
		rows, err := tx.Query(ctx, "SELECT id,url FROM seo_sites WHERE enabled ORDER BY length(url) DESC")
		if err != nil {
			return err
		}
		type one struct {
			ID  int64
			URL string
		}
		l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[one])
		if err != nil {
			return err
		}
		i := slices.IndexFunc(l, func(x one) bool { return seoCovers(x.URL, u) })
		if i < 0 {
			return nil
		}
		x, err := s.seoSpan(ctx, tx, l[i].ID, 28)
		if err != nil || x == nil {
			return err
		}
		for k, v := range x.out() {
			out[k] = v
		}
		out["page"] = u
		return s.seoOfPage(ctx, tx, x, u, article.Read(text).Text, out)
	})
}

// seoAnswers shows how far the answers of AI services lead to the company.
func (s *Server) seoAnswers(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	b, err := s.blogOf(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	days := max(1, qInt(r, "days", 28, seoBack))
	out, err := s.seoAsked(r, id, func(ctx context.Context, tx pgx.Tx, x *seoTime, out M) (err error) {
		if out["google"], err = db.One(ctx, tx, "SELECT coalesce(sum(f.shown) FILTER (WHERE f.day>=$2),0)::int AS shown,coalesce(sum(f.clicks) FILTER (WHERE f.day>=$2),0)::int AS clicks,coalesce(sum(f.shown) FILTER (WHERE f.day<$2),0)::int AS shown_was,(SELECT coalesce(sum(shown),0)::int FROM seo_facts d WHERE d.site_id=$1 AND d.kind='day' AND d.day BETWEEN $2 AND $4) AS every FROM seo_facts f WHERE f.site_id=$1 AND f.kind='ai' AND f.day BETWEEN $3 AND $4", x.Site, x.From, x.From2, x.To); err != nil {
			return
		}
		if out["series"], err = db.List(ctx, tx, seoSeries, x.Site, x.From, x.To, "ai", ""); err != nil {
			return
		}
		out["pages"], err = db.List(ctx, tx, "SELECT f.name AS url,sum(f.shown)::int AS shown,sum(f.clicks)::int AS clicks,p.id AS article,p.name AS title FROM seo_facts f LEFT JOIN blog_posts p ON p.state='live' AND f.name=$4||'/'||p.slug WHERE f.site_id=$1 AND f.kind='aipage' AND f.day BETWEEN $2 AND $3 GROUP BY 1,4,5 ORDER BY 2 DESC LIMIT 25", x.Site, x.From, x.To, s.blogAt(b))
		return
	})
	if err != nil {
		return nil, err
	}
	o := out.(M)
	o["may"], o["found"] = b.AI, b.Found
	return o, s.tenant(r, id, func(tx pgx.Tx) error {
		if o["visits"], err = db.List(ctx, tx, `SELECT source AS name,sum(blog)::int AS blog,sum(site)::int AS site,sum(leads)::int AS leads FROM (SELECT source,visits AS blog,0 AS site,leads FROM blog_days WHERE way='ai' AND day>current_date-$1::int UNION ALL SELECT source,0,1,0 FROM visits WHERE way='ai' AND started_at>now()-make_interval(days=>$1::int)) a GROUP BY 1 ORDER BY sum(blog+site) DESC LIMIT 20`, days); err != nil {
			return err
		}
		rows, err := db.List(ctx, tx, "SELECT bot,sum(visits)::int AS visits,max(last_at) AS last_at FROM seo_bots WHERE day>current_date-$1::int GROUP BY 1 ORDER BY 2 DESC", days)
		if err != nil {
			return err
		}
		l := []M{}
		for _, x := range mapsOf(rows) {
			for _, k := range seoReaders {
				if k[0] == x["bot"] {
					x["name"], x["what"] = k[1], k[2]
				}
			}
			l = append(l, x)
		}
		o["bots"] = l
		return nil
	})
}

// ── report and API ──

func searchReport(sp span, one, list query) {
	const w = " f.site_id=" + seoMain + " AND f.day>=($1::timestamptz AT TIME ZONE $3)::date AND f.day<=(($2::timestamptz-interval '1 second') AT TIME ZONE $3)::date "
	all := fmt.Sprintf(seoSum, "true", "")
	rate := ",round(100.0*sum(f.clicks)/nullif(sum(f.shown),0),1)::float8 AS rate"
	one("totals", "SELECT "+all+rate+",(SELECT url FROM seo_sites WHERE id="+seoMain+") AS url,(SELECT coalesce(sum(shown),0)::int FROM seo_facts f WHERE f.kind='ai' AND"+w+") AS ai FROM seo_facts f WHERE f.kind='day' AND"+w, sp.from, sp.to, sp.tz)
	list("series", "SELECT to_char(g,'YYYY-MM-DD') AS t,coalesce(f.clicks,0) AS clicks,coalesce(f.shown,0) AS shown FROM generate_series(($1::timestamptz AT TIME ZONE $3)::date,least((($2::timestamptz-interval '1 second') AT TIME ZONE $3)::date,(SELECT synced_to FROM seo_sites WHERE id="+seoMain+")),interval '1 day') g LEFT JOIN seo_facts f ON f.kind='day' AND f.day=g::date AND f.site_id="+seoMain+" ORDER BY 1", sp.from, sp.to, sp.tz)
	for _, k := range [][2]string{{"words", "word"}, {"rows", "page"}, {"countries", "country"}, {"devices", "device"}} {
		list(k[0], "SELECT f.name,"+all+rate+" FROM seo_facts f WHERE f.kind='"+k[1]+"' AND"+w+"GROUP BY 1 ORDER BY 2 DESC,3 DESC LIMIT 100", sp.from, sp.to, sp.tz)
	}
}

func (s *Server) searchAPI() {
	s.handle("GET /api/seo/article/{id}", blogSee, s.seoArticle)
	s.v1("GET /v1/search", "search", func(r *http.Request, k *apiKey) (any, error) {
		q := r.URL.Query()
		by := first(q.Get("by"), "day")
		if !slices.Contains([]string{"day", "word", "page", "country", "device", "ai"}, by) {
			return nil, badField("by", "Choose day, word, page, country, device or ai.")
		}
		out, n := M{"site": nil, "rows": json.RawMessage("[]")}, max(1, qInt(r, "limit", 100, 1000))
		return out, s.DB.Tenant(r.Context(), k.Company, func(tx pgx.Tx) error {
			ctx := r.Context()
			x, err := s.seoSpan(ctx, tx, qInt(r, "site", 0, 1<<62), qInt(r, "days", 28, seoBack))
			if err != nil || x == nil {
				return err
			}
			out["site"], out["from"], out["to"] = seoName(x.URL), x.From.Format("2006-01-02"), x.To.Format("2006-01-02")
			name, order := "f.name", "2 DESC,3 DESC"
			if by == "day" || by == "ai" {
				name, order = "to_char(f.day,'YYYY-MM-DD')", "1"
			}
			out["rows"], err = db.List(ctx, tx, "SELECT "+name+" AS name,"+fmt.Sprintf(seoSum, "true", "")+" FROM seo_facts f WHERE f.site_id=$1 AND f.kind=$4 AND f.day BETWEEN $2 AND $3 GROUP BY 1 ORDER BY "+order+" LIMIT "+itoa(n), x.Site, x.From, x.To, by)
			return err
		})
	})
}

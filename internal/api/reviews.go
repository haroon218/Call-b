package api

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
)

// Reviews of products and of the shop: written by customers after they bought, looked at by the team, shown on the website with all their stars.

//go:embed sitereviews.js
var reviewScript string

// hideWhy are the reasons for which a review may be hidden. That it is a bad one is none: in many countries that is forbidden, and customers notice.
var hideWhy = map[string]string{"spam": "Advertising or not real", "insult": "Insults or hate", "private": "Private details of somebody", "other_shop": "Not about us or this product", "asked": "The customer asked for it"}

func reviewResources() {
	const see, edit = "outreach.view|meta.edit", "outreach.edit|meta.edit"
	define(&Resource{Name: "reviews", Module: mktMod, Label: "Reviews", One: "review", Table: "reviews", View: see, Edit: edit, NoCreate: true, NoDelete: true, Search: []string{"product", "name", "text"}, Order: "t.at DESC,t.id DESC", Empty: "No reviews yet. A survey of the kind Review asks customers after their order arrived.",
		Extra: "t.files,(SELECT c.name FROM net_channels c WHERE c.id=t.channel_id) AS place,(SELECT i.image FROM shop_items i WHERE i.id=t.item_id) AS image,(SELECT i.url FROM shop_items i WHERE i.id=t.item_id) AS url,(SELECT u.name FROM users u WHERE u.id=t.replied_by) AS replied_name",
		Marks: map[string]string{"new": "t.status='waiting'", "bad": "t.stars<=2 AND t.reply=''", "silent": "t.reply='' AND t.text<>''"}, Flags: [][2]string{{"new", "Nobody looked yet"}, {"bad", "One or two stars without an answer"}, {"silent", "Without an answer"}},
		Fields: []Field{f("at", "When", "ts").RO().L(), f("product", "Product", "text").RO().L(), f("stars", "Stars", "int").RO().L(), f("text", "Words", "text").RO().L(), f("name", "Name", "text").RO().L(), f("contact_id", "Contact", "ref").To("contacts").RO(), f("status", "Status", "enum").E("waiting", "shown", "hidden").RO().L(),
			f("why", "Hidden because", "text").RO(), f("source", "From", "enum").E("ours", "facebook", "google").RO().L(), f("bought", "Has bought it", "bool").RO(), f("reply", "Our answer", "text").RO(), f("replied_at", "Answered", "ts").RO(), f("item_id", "Shop product", "ref").To("shop_items").RO()}})
}

type boughtItem struct {
	Key, Name, Image, Ref string
	Item                  *int64
}

// boughtOf finds what somebody bought, so that each product gets its own stars.
func (s *Server) boughtOf(ctx context.Context, company int64, about string, id *int64) (l []boughtItem, err error) {
	from := map[string]string{"chat_order": "chat_orders", "order": "orders", "sale": "site_sales"}[about]
	if from == "" || id == nil {
		return nil, nil
	}
	rows, err := s.DB.Sys.Query(ctx, `SELECT '',left(coalesce(nullif(i.name,''),x->>'name',''),200),coalesce(i.image,''),coalesce(i.external_id,x->>'id',''),i.id FROM `+from+` o CROSS JOIN jsonb_array_elements(CASE jsonb_typeof(o.items) WHEN 'array' THEN o.items ELSE '[]' END) WITH ORDINALITY e(x,n)
		LEFT JOIN LATERAL (SELECT * FROM shop_items i WHERE i.company_id=o.company_id AND (coalesce(x->>'id','')<>'' AND (i.external_id=x->>'id' OR i.sku=x->>'id') OR i.id::text=x->>'item_id' OR lower(i.name)=lower(x->>'name')) ORDER BY i.id::text=x->>'item_id' DESC NULLS LAST,i.external_id=x->>'id' DESC NULLS LAST,i.id LIMIT 1) i ON true
		WHERE o.id=$1 AND o.company_id=$2 AND coalesce(x->>'name','')<>'' ORDER BY n LIMIT 8`, *id, company)
	if err != nil {
		return nil, err
	}
	if l, err = pgx.CollectRows(rows, pgx.RowToStructByPos[boughtItem]); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	l = slices.DeleteFunc(l, func(b boughtItem) bool { was := seen[b.Name]; seen[b.Name] = true; return was })
	for i := range l {
		l[i].Key = "p" + strconv.Itoa(i)
	}
	return l, nil
}

type newReview struct {
	Good  boughtItem
	Stars int
	Text  string
	Files []mediaFile
}

var pictureKinds = map[string]string{"image/jpeg": "jpg", "image/png": "png", "image/webp": "webp"}

func (s *Server) readReviews(r *http.Request, v *survey, goods []boughtItem, g *surveyGot) (out []newReview, err error) {
	count := 0
	for _, b := range append(slices.Clone(goods), boughtItem{Key: "shop"}) {
		n, e := strconv.Atoi(r.FormValue("stars_" + b.Key))
		text := cutRunes(strings.TrimSpace(strings.ReplaceAll(r.FormValue("text_"+b.Key), "\x00", "")), 3000)
		if e != nil || n < 1 || n > 5 {
			if text != "" {
				return nil, errors.New("Choose the stars for " + first(b.Name, "the shop") + ".")
			}
			continue
		}
		x := newReview{Good: b, Stars: n, Text: text}
		if r.MultipartForm != nil {
			for _, h := range r.MultipartForm.File["files_"+b.Key] {
				if h.Size == 0 {
					continue
				}
				if count++; count > 8 || len(x.Files) == 4 {
					return nil, errors.New("Send at most 4 pictures for each product.")
				}
				f, err := h.Open()
				if err != nil {
					return nil, err
				}
				data, err := io.ReadAll(f)
				f.Close()
				if err != nil {
					return nil, err
				}
				mime := strings.SplitN(http.DetectContentType(data), ";", 2)[0]
				if pictureKinds[mime] == "" {
					return nil, errors.New("Only pictures of the kinds JPG, PNG and WebP can be sent.")
				}
				m, err := s.keepFile(r.Context(), v.Company, "review."+pictureKinds[mime], mime, data)
				if err != nil {
					return nil, err
				}
				x.Files = append(x.Files, *m)
			}
		}
		if out = append(out, x); g.Score == nil || n < *g.Score { // the worst one says how somebody feels
			g.Score, g.Mood = &n, moodOf("happy", n)
		}
		if text != "" {
			g.Words = append(g.Words, text)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("Choose the stars first.")
	}
	return out, nil
}

// publicName is what others read: the first name and one letter.
func publicName(name string) string {
	l := strings.Fields(name)
	if len(l) == 0 || strings.ContainsAny(l[0], "@0123456789") {
		return ""
	}
	if len(l) == 1 {
		return l[0]
	}
	return l[0] + " " + string([]rune(l[len(l)-1])[:1]) + "."
}

func (s *Server) keepReview(ctx context.Context, v *survey, answer, contact int64, about string, x newReview) error {
	files, _ := json.Marshal(append([]mediaFile{}, x.Files...))
	var n int64
	name := "" // as the customer wrote it on the page, or from what we know
	s.DB.Sys.QueryRow(ctx, "SELECT coalesce(nullif(a.answers->>'_name',''),(SELECT name FROM contacts WHERE id=a.contact_id),'') FROM survey_answers a WHERE a.id=$1", answer).Scan(&name)
	if err := s.DB.Sys.QueryRow(ctx, "INSERT INTO reviews(company_id,item_id,product,ref,contact_id,answer_id,name,stars,text,files,status,bought) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id",
		v.Company, x.Good.Item, x.Good.Name, x.Good.Ref, null(contact), answer, publicName(name), x.Stars, x.Text, string(files), map[bool]string{true: "shown", false: "waiting"}[v.Auto], about != "").Scan(&n); err != nil {
		return err
	}
	s.reviewCame(v.Company, n, contact, x.Good.Name, x.Stars, x.Text, "ours")
	return nil
}

func (s *Server) reviewCame(company, n, contact int64, product string, stars int, text, source string) {
	s.changed("reviews", company)
	s.Emit(company, "review.received", M{"review_id": n, "contact_id": null(contact), "product": product, "stars": stars, "text": text, "source": source})
}

func (s *Server) reviewRoutes() {
	h := s.handle
	const see, edit = "outreach.view|meta.edit", "outreach.edit|meta.edit"
	h("GET /api/reviews/summary", see, func(r *http.Request, id *Ident) (any, error) {
		out := M{"why": hideWhy}
		return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
			if out["totals"], err = db.One(r.Context(), tx, "SELECT count(*) AS n,avg(stars)::float8 AS stars,count(*) FILTER (WHERE status='waiting') AS waiting,count(*) FILTER (WHERE status='shown') AS shown,count(*) FILTER (WHERE status='hidden') AS hidden,count(*) FILTER (WHERE stars<=2 AND reply='') AS open FROM reviews"); err != nil {
				return
			}
			if out["stars"], err = db.List(r.Context(), tx, "SELECT g AS name,count(x.id) AS n FROM generate_series(5,1,-1) g LEFT JOIN reviews x ON x.stars=g GROUP BY g ORDER BY g DESC"); err != nil {
				return
			}
			if out["sites"], err = db.List(r.Context(), tx, "SELECT name,public_id FROM sites WHERE enabled ORDER BY id"); err != nil {
				return
			}
			out["asking"], err = db.List(r.Context(), tx, "SELECT id,name FROM surveys WHERE kind='review' AND enabled ORDER BY id")
			return
		})
	})
	h("POST /api/reviews/{id}/{act}", edit, func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Why  string `json:"why"`
			Text string `json:"text"`
		}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		act := r.PathValue("act")
		sql, arg := "", ""
		switch act {
		case "show":
			sql = "UPDATE reviews SET status='shown',why='' WHERE id=$1 AND $2=''"
		case "hide":
			if arg = hideWhy[in.Why]; arg == "" {
				return nil, badField("why", "Say why. A review may not be hidden because it is a bad one.")
			}
			sql = "UPDATE reviews SET status='hidden',why=$2 WHERE id=$1"
		case "reply":
			if arg = strings.TrimSpace(in.Text); len([]rune(arg)) > 2000 {
				return nil, badField("text", "Write at most 2000 characters.")
			}
			sql = "UPDATE reviews SET reply=$2,replied_at=CASE WHEN $2<>'' THEN now() END,replied_by=CASE WHEN $2<>'' THEN " + itoa(id.User) + " END WHERE id=$1"
		default:
			return nil, notFound()
		}
		if act == "reply" { // a review on Google is answered there
			var channel *int64
			var ext string
			if err = s.tenant(r, id, func(tx pgx.Tx) error {
				return tx.QueryRow(r.Context(), "SELECT channel_id,external_id FROM reviews WHERE id=$1", n).Scan(&channel, &ext)
			}); db.NotFound(err) {
				return nil, notFound()
			} else if err != nil {
				return nil, err
			}
			if channel != nil {
				if err = s.googleAnswer(r.Context(), id.Company, *channel, ext, arg); err != nil {
					return nil, err
				}
			}
		}
		if err = s.tenant(r, id, func(tx pgx.Tx) error {
			t, err := tx.Exec(r.Context(), sql, n, arg)
			if err == nil && t.RowsAffected() == 0 {
				return notFound()
			}
			return err
		}); err != nil {
			return nil, err
		}
		s.audit(r, id, act, "reviews", n, M{"why": arg})
		s.changed("reviews", id.Company)
		return M{"ok": true}, nil
	})
	s.public("GET /w/{public}/reviews", s.siteReviews)
}

// siteReviews are the reviews that a website shows: those of one product, of the shop, or all.
func (s *Server) siteReviews(w http.ResponseWriter, r *http.Request) error {
	ctx, h := r.Context(), w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Cross-Origin-Resource-Policy", "cross-origin")
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "public, max-age=60")
	x, err := s.siteOf(ctx, r.PathValue("public"))
	if errors.Is(err, pgx.ErrNoRows) {
		return notFound()
	} else if err != nil {
		return err
	}
	q := r.URL.Query()
	ref, name := cutRunes(q.Get("p"), 200), cutRunes(strings.TrimSpace(q.Get("n")), 200)
	path := ""
	if u, err := url.Parse(q.Get("u")); err == nil {
		path = u.Path
	}
	from := min(max(atoi(q.Get("from")), 0), 10000)
	out := M{}
	if err = s.DB.Tenant(ctx, x.Company, func(tx pgx.Tx) (err error) {
		mode, item := "item", (*int64)(nil)
		if ref == "all" || ref == "shop" {
			mode = ref
		} else if item, _, err = itemOf(ctx, tx, x.Company, x.Domains, ref, path); err != nil {
			return err
		}
		const these = "status='shown' AND source<>'google' AND ($1::text='all' OR $1='shop' AND product='' OR $1='item' AND (item_id=$2::bigint OR $2::bigint IS NULL AND ($3::text<>'' AND ref=$3 OR $4::text<>'' AND lower(product)=lower($4))))"
		if out["totals"], err = db.One(ctx, tx, "SELECT count(*) AS n,coalesce(round(avg(stars),1),0)::float8 AS stars,ARRAY[count(*) FILTER (WHERE stars=1),count(*) FILTER (WHERE stars=2),count(*) FILTER (WHERE stars=3),count(*) FILTER (WHERE stars=4),count(*) FILTER (WHERE stars=5)] AS spread FROM reviews WHERE "+these, mode, item, ref, name); err != nil {
			return err
		}
		out["rows"], err = db.List(ctx, tx, "SELECT name,stars,text,product,reply,bought,at,(SELECT coalesce(json_agg($6::text||'/m/'||(f->>'token')||'/'||(f->>'name')),'[]') FROM jsonb_array_elements(files) f) AS pictures FROM reviews WHERE "+these+" ORDER BY text<>'' DESC,at DESC,id DESC LIMIT 6 OFFSET $5", mode, item, ref, name, from, s.site(x.Company))
		return err
	}); err != nil {
		return err
	}
	out["company"] = s.brand(ctx, x.Company).Customer
	return json.NewEncoder(w).Encode(out)
}

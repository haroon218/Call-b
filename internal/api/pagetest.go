package api

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"log/slog"
	"math"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
)

// Two versions of a landing page. The same person always sees the same one, without a cookie. Nobody has to know
// statistics: the page says how sure it is, and a test that looks clear after an hour goes on for a week.

const (
	testDays   = 7    // so that every day of the week counts
	testVisits = 100  // for each version
	testSure   = 0.95 // how sure we want to be
	testEnd    = 60   // days, then there is no difference worth waiting for
)

type pageTest struct {
	ID             int64
	Page, Company  int64
	Share          int
	Auto           bool
	VA, VB, LA, LB int
	Days           float64
	Name           string
	Told           bool
	By             *int64
}

// chance is how likely it is that the second version is really better, and not by luck.
func (t *pageTest) chance() float64 {
	part := func(l, v int) (float64, float64) {
		a, b := float64(min(l, v)+1), float64(max(v-l, 0)+1)
		return a / (a + b), a * b / ((a + b) * (a + b) * (a + b + 1))
	}
	pa, da := part(t.LA, t.VA)
	pb, db := part(t.LB, t.VB)
	return 0.5 * math.Erfc(-(pb-pa)/math.Sqrt(2*(da+db)))
}

// verdict says which version won, or what is missing. won is empty as long as nobody can know.
func (t *pageTest) verdict() (won, say string) {
	p := t.chance()
	switch {
	case min(t.VA, t.VB) < testVisits:
		if t.Days >= testEnd {
			return "a", fmt.Sprintf("After %d days there are still too few visits to tell.", testEnd)
		}
		return "", fmt.Sprintf("Too early to say. Each version needs at least %d visits.", testVisits)
	case t.Days < testDays:
		n := int(math.Ceil(testDays - t.Days))
		return "", fmt.Sprintf("It runs for a whole week, because people behave differently from day to day. %s left.", map[bool]string{true: "1 day", false: itoa(int64(n)) + " days"}[n == 1])
	case p >= testSure:
		return "b", fmt.Sprintf("The second version is better. We are %d%% sure.", min(int(p*100), 99))
	case p <= 1-testSure:
		return "a", fmt.Sprintf("The first version is better. We are %d%% sure.", min(int((1-p)*100), 99))
	case t.Days >= testEnd:
		return "a", fmt.Sprintf("After %d days there is no clear difference.", testEnd)
	}
	return "", "No clear difference yet."
}

const testCols = "SELECT t.id,t.page_id,t.company_id,t.share,t.auto,t.visits_a,t.visits_b,t.leads_a,t.leads_b,(extract(epoch FROM now()-t.started_at)/86400)::float8,p.name,t.told_at IS NOT NULL,t.user_id FROM landing_tests t JOIN landing_pages p ON p.id=t.page_id "

func scanTest(r pgx.CollectableRow) (*pageTest, error) {
	t := &pageTest{}
	return t, r.Scan(&t.ID, &t.Page, &t.Company, &t.Share, &t.Auto, &t.VA, &t.VB, &t.LA, &t.LB, &t.Days, &t.Name, &t.Told, &t.By)
}

// versionFor chooses for a visitor. It needs no cookie: the same address and browser give the same version during a test.
func versionFor(test int64, share int, ip, agent string) string {
	h := fnv.New64a()
	fmt.Fprintf(h, "%d|%s|%s", test, ip, agent)
	x := h.Sum64()
	x ^= x >> 33
	x *= 0xff51afd7ed558ccd
	x ^= x >> 33
	if int(x%100) < share {
		return "b"
	}
	return "a"
}

// cleanBlocks checks the parts of a page.
func cleanBlocks(l []landBlock) error {
	if len(l) == 0 || len(l) > 40 {
		return badField("blocks", "The content is not valid.")
	}
	return checkBlocks(l)
}

func hasForm(l []landBlock) bool {
	for _, b := range l {
		if b.Type == "form" {
			return true
		}
	}
	return false
}

func (s *Server) pageTestRoutes() {
	h := s.handle
	h("GET /api/landing-pages/{id}/test", "outreach.view", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		out := M{}
		return out, s.tenant(r, id, func(tx pgx.Tx) error {
			rows, err := tx.Query(r.Context(), testCols+"WHERE t.page_id=$1 AND t.ended_at IS NULL", n)
			if err != nil {
				return err
			}
			if t, err := pgx.CollectExactlyOneRow(rows, scanTest); err == nil {
				won, say := t.verdict()
				out["chance"], out["won"], out["say"] = math.Round(t.chance()*100), won, say
			} else if !db.NotFound(err) {
				return err
			}
			out["rows"], err = db.List(r.Context(), tx, "SELECT t.id,t.note,t.share,t.auto,t.visits_a,t.visits_b,t.leads_a,t.leads_b,t.started_at,t.ended_at,t.kept,t.why,t.blocks_a,t.blocks_b,(SELECT name FROM users u WHERE u.id=t.user_id) AS by FROM landing_tests t WHERE t.page_id=$1 ORDER BY t.ended_at IS NULL DESC,t.id DESC LIMIT 20", n)
			return err
		})
	})
	h("POST /api/landing-pages/{id}/test", "outreach.edit", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Blocks []landBlock `json:"blocks"`
			Note   string      `json:"note"`
			Share  int         `json:"share"`
			Auto   *bool       `json:"auto"`
		}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		if in.Share == 0 {
			in.Share = 50
		}
		if in.Share < 5 || in.Share > 95 {
			return nil, badField("share", "Between 5 and 95 percent see the second version.")
		}
		if err = cleanBlocks(in.Blocks); err != nil {
			return nil, err
		}
		var made int64
		err = s.tenant(r, id, func(tx pgx.Tx) error {
			var raw []byte
			var on, form, busy bool
			if err := tx.QueryRow(r.Context(), "SELECT blocks,enabled,form_id IS NOT NULL,EXISTS (SELECT 1 FROM landing_tests t WHERE t.page_id=p.id AND t.ended_at IS NULL) FROM landing_pages p WHERE id=$1 FOR UPDATE", n).Scan(&raw, &on, &form, &busy); db.NotFound(err) {
				return notFound()
			} else if err != nil {
				return err
			}
			var first []landBlock
			json.Unmarshal(raw, &first)
			a, _ := json.Marshal(first)
			b, _ := json.Marshal(in.Blocks)
			switch {
			case busy:
				return conflict("A test runs on this page already.")
			case !on:
				return bad("Put the page online first.")
			case !form || !hasForm(first) || !hasForm(in.Blocks):
				return badField("blocks", "Both versions need the form. The test counts how many people fill it in.")
			case string(a) == string(b):
				return badField("blocks", "Both versions are the same. Change something first.")
			}
			return tx.QueryRow(r.Context(), "INSERT INTO landing_tests(company_id,page_id,blocks_a,blocks_b,note,share,auto,user_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id", id.Company, n, string(a), string(b), cutRunes(strings.TrimSpace(in.Note), 200), in.Share, in.Auto == nil || *in.Auto, id.User).Scan(&made)
		})
		if err != nil {
			return nil, err
		}
		s.audit(r, id, "started a test of", "landing_pages", n, M{"share": in.Share})
		return M{"id": made}, nil
	})
	h("POST /api/landing-pages/{id}/test/end", "outreach.edit", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Keep string `json:"keep"`
		}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		if in.Keep != "a" && in.Keep != "b" {
			return nil, badField("keep", "Choose the version that stays.")
		}
		var test int64
		if err = s.tenant(r, id, func(tx pgx.Tx) error {
			return tx.QueryRow(r.Context(), "SELECT id FROM landing_tests WHERE page_id=$1 AND ended_at IS NULL", n).Scan(&test)
		}); db.NotFound(err) {
			return nil, conflict("No test runs on this page.")
		} else if err != nil {
			return nil, err
		}
		if _, err = s.endTest(r.Context(), test, in.Keep, "Ended by hand.", &id.User); err != nil {
			return nil, err
		}
		s.audit(r, id, "ended a test of", "landing_pages", n, M{"kept": in.Keep})
		return M{"ok": true}, nil
	})
}

// endTest keeps one version. The content of the page changes only here, so a test never loses a version.
func (s *Server) endTest(ctx context.Context, test int64, keep, why string, by *int64) (bool, error) {
	t, err := s.DB.Sys.Exec(ctx, `WITH t AS (UPDATE landing_tests SET ended_at=now(),kept=$2,why=$3,ended_by=$4 WHERE id=$1 AND ended_at IS NULL RETURNING page_id,CASE $2 WHEN 'b' THEN blocks_b ELSE blocks_a END AS blocks)
		UPDATE landing_pages p SET blocks=t.blocks,updated_at=now() FROM t WHERE p.id=t.page_id`, test, keep, why, by)
	return err == nil && t.RowsAffected() > 0, err
}

// pageTestTick looks at the tests that run, and ends those that are clear if that was wanted.
func (s *Server) pageTestTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, testCols+"JOIN companies c ON c.id=t.company_id WHERE t.ended_at IS NULL AND c.status<>'suspended' AND t.started_at<now()-make_interval(days=>$1)", testDays)
	if err != nil {
		slog.Error("page tests", "err", err)
		return
	}
	l, err := pgx.CollectRows(rows, scanTest)
	if err != nil {
		slog.Error("page tests", "err", err)
		return
	}
	for _, t := range l {
		won, say := t.verdict()
		if won == "" || !t.Auto && t.Told {
			continue
		}
		text := "Test of “" + t.Name + "”: " + say
		if t.Auto {
			if done, err := s.endTest(ctx, t.ID, won, say, nil); err != nil || !done {
				continue
			}
			text += " It stays online."
			if won == "a" {
				text = "Test of “" + t.Name + "”: " + say + " The first version stays online."
			}
		} else if _, err := s.DB.Sys.Exec(ctx, "UPDATE landing_tests SET told_at=now() WHERE id=$1", t.ID); err != nil {
			continue
		}
		if t.By != nil {
			s.tellPeople(ctx, t.Company, []int64{*t.By}, "plan", strings.TrimSuffix(text, "."), "Look at it", "/landing-pages/"+itoa(t.Page))
		}
	}
}

// countTest adds a visit or an entry to the version that somebody saw.
func (s *Server) countTest(ctx context.Context, test int64, version, what string) {
	if test != 0 && (version == "a" || version == "b") && (what == "visits" || what == "leads") {
		s.DB.Sys.Exec(ctx, "UPDATE landing_tests SET "+what+"_"+version+"="+what+"_"+version+"+1 WHERE id=$1 AND ended_at IS NULL", test)
	}
}

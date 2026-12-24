package api

import (
	"fmt"
	"math/big"
	"net/http"
	"regexp"
	"strings"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// carrier is everything about one carrier of the platform on one page.
func (s *Server) carrier(r *http.Request, _ *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	ctx, out := r.Context(), M{}
	if out["carrier"], err = db.One(ctx, s.DB.Sys, resources["shared_trunks"].selectSQL()+" WHERE t.id=$1 AND t.company_id IS NULL", n); err != nil {
		return nil, notFound()
	}
	q := func(k, sql string, a ...any) {
		if err == nil {
			out[k], err = db.List(ctx, s.DB.Sys, sql, a...)
		}
	}
	q("numbers", "SELECT n.id,n.number,n.label,n.company_id,c.name AS company,n.dest_type FROM numbers n LEFT JOIN companies c ON c.id=n.company_id WHERE n.trunk_id=$1 ORDER BY n.number LIMIT 5000", n)
	q("companies", "SELECT c.id,c.name,c.status,EXISTS (SELECT 1 FROM trunk_companies t WHERE t.trunk_id=$1 AND t.company_id=c.id) AS allowed FROM companies c ORDER BY c.name", n)
	q("prefixes", "SELECT p.id,p.prefix,p.name,p.strip_digits,p.prepend,p.priority,p.enabled,c.name AS company FROM prefixes p LEFT JOIN companies c ON c.id=p.company_id WHERE p.trunk_id=$1 ORDER BY p.prefix,p.priority", n)
	if h := s.PBX.LastHealth(); h != nil {
		for _, t := range h.Trunks {
			if t.ID == n {
				out["health"] = t
			}
		}
	}
	return out, err
}

// carrierCompanies chooses who may use a carrier.
func (s *Server) carrierCompanies(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Everyone  bool    `json:"everyone"`
		Companies []int64 `json:"companies"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(r.Context(), s.DB.Sys, func(tx pgx.Tx) error {
		ctx := r.Context()
		tag, err := tx.Exec(ctx, "UPDATE trunks SET everyone=$2 WHERE id=$1 AND company_id IS NULL", n, in.Everyone)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return notFound()
		}
		if _, err = tx.Exec(ctx, "DELETE FROM trunk_companies WHERE trunk_id=$1", n); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "INSERT INTO trunk_companies(trunk_id,company_id) SELECT $1,id FROM companies WHERE id=ANY($2)", n, in.Companies)
		return err
	})
	if err == nil {
		s.audit(r, id, "companies", "trunks", n, M{"everyone": in.Everyone, "companies": in.Companies})
	}
	return nil, err
}

var numberRange = regexp.MustCompile(`^\+?([0-9]{3,15})(?:(?:-|\.\.|–|to)\+?([0-9]{1,15}))?$`)

// numberList reads numbers from pasted text: one per line or separated by commas, and ranges such as 922135550100-922135550119 or 922135550100-119.
func numberList(text string) ([]string, error) {
	out, seen := []string{}, map[string]bool{}
	add := func(n string) {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	for _, part := range strings.FieldsFunc(text, func(c rune) bool { return c == '\n' || c == ',' || c == ';' || c == '\r' || c == '\t' }) {
		p := strings.NewReplacer(" ", "", "(", "", ")", "", ".", "").Replace(strings.TrimSpace(part))
		if p == "" {
			continue
		}
		m := numberRange.FindStringSubmatch(p)
		if m == nil { // perhaps dashes are only formatting, as in +92-21-3555-0100
			p = strings.ReplaceAll(p, "-", "")
			if m = numberRange.FindStringSubmatch(p); m == nil {
				return nil, badField("numbers", "“"+strings.TrimSpace(part)+"” is not a phone number.")
			}
		}
		if m[2] == "" {
			add(m[1])
			continue
		}
		last := m[2]
		if len(last) < len(m[1]) {
			last = m[1][:len(m[1])-len(last)] + last
		}
		a, _ := new(big.Int).SetString(m[1], 10)
		b, _ := new(big.Int).SetString(last, 10)
		d := new(big.Int).Sub(b, a)
		if d.Sign() < 0 || !d.IsInt64() || d.Int64() >= 1000 {
			return nil, badField("numbers", "“"+strings.TrimSpace(part)+"” is not a range of up to 1000 numbers.")
		}
		for i := int64(0); i <= d.Int64(); i++ {
			add(fmt.Sprintf("%0*s", len(m[1]), new(big.Int).Add(a, big.NewInt(i)).String()))
		}
	}
	if len(out) == 0 || len(out) > 2000 {
		return nil, badField("numbers", "Enter 1 to 2000 numbers.")
	}
	return out, nil
}

// numbersAdd adds many numbers at once.
func (s *Server) numbersAdd(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Text    string `json:"numbers"`
		Trunk   int64  `json:"trunk_id"`
		Company *int64 `json:"company_id"`
		Label   string `json:"label"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	list, err := numberList(in.Text)
	if err != nil {
		return nil, err
	}
	if in.Trunk == 0 {
		return nil, badField("trunk_id", "Choose the carrier.")
	}
	tag, err := s.DB.Sys.Exec(r.Context(), "INSERT INTO numbers(number,trunk_id,company_id,label) SELECT n,$2,$3,$4 FROM unnest($1::text[]) n ON CONFLICT DO NOTHING", list, in.Trunk, in.Company, in.Label)
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "added", "numbers", 0, M{"numbers": len(list), "trunk": in.Trunk, "company": in.Company})
	return M{"added": tag.RowsAffected(), "known": int64(len(list)) - tag.RowsAffected()}, nil
}

// numbersAssign gives numbers to a company, or takes them back. A number that moves starts without a destination.
func (s *Server) numbersAssign(r *http.Request, id *Ident) (any, error) {
	var in struct {
		IDs     []int64 `json:"ids"`
		Company *int64  `json:"company_id"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	_, err := s.DB.Sys.Exec(r.Context(), "UPDATE numbers SET dest_type='',dest_id=NULL,company_id=$2 WHERE id=ANY($1) AND company_id IS DISTINCT FROM $2", in.IDs, in.Company)
	if err == nil {
		s.audit(r, id, "assigned", "numbers", 0, M{"ids": in.IDs, "company": in.Company})
	}
	return nil, err
}

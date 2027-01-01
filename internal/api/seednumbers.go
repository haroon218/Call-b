package api

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// seedNumbers fills the number shop with numbers that do not exist.
func seedNumbers(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, "UPDATE num_setup SET shop_on=true,intro='Numbers ring within a minute. Setup is paid once, the rent every month.'"); err != nil {
		return err
	}
	for i, g := range []struct {
		name, city, kind  string
		setup, rent, cost float64
		papers, start     string
		n                 int
	}{
		{"Karachi, local", "Karachi", "local", 500, 350, 180, "", "92213555", 14},
		{"Lahore, local", "Lahore", "local", 500, 350, 180, "", "92423555", 12},
		{"Islamabad, local", "Islamabad", "local", 500, 400, 200, "", "92513555", 8},
		{"Free for the caller", "", "tollfree", 5000, 4500, 3000, "A copy of the registration of your company, and a letter that says what the number is for.", "92800555", 5},
	} {
		var id int64
		if err := tx.QueryRow(ctx, "INSERT INTO num_groups(name,country,city,kind,currency,setup,rent,cost,papers,check_first,position) VALUES($1,'Pakistan',$2,$3,'PKR',$4,$5,$6,$7,$7<>'',$8) RETURNING id", g.name, g.city, g.kind, g.setup, g.rent, g.cost, g.papers, i).Scan(&id); err != nil {
			return err
		}
		for k := range g.n {
			if _, err := tx.Exec(ctx, "INSERT INTO numbers(number,group_id) VALUES($1,$2)", g.start+fmt.Sprintf("%04d", 210+k*7), id); err != nil {
				return err
			}
		}
	}
	return nil
}

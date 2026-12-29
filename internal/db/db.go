// Package db owns the connection pools, migrations and tenant scoping.
package db

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrations embed.FS

// DB has two pools. App obeys row-level security; Sys is for the engine, auth and the platform admin.
type DB struct{ App, Sys *pgxpool.Pool }

func Open(ctx context.Context, appURL, sysURL string) (*DB, error) {
	a, err := pgxpool.New(ctx, appURL)
	if err != nil {
		return nil, err
	}
	s, err := pgxpool.New(ctx, sysURL)
	if err != nil {
		return nil, err
	}
	if err = a.Ping(ctx); err == nil {
		err = s.Ping(ctx)
	}
	return &DB{a, s}, err
}

// Tenant runs fn in a transaction that can only see one company's rows.
func (d *DB) Tenant(ctx context.Context, company int64, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, d.App, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.company_id',$1,true)", strconv.FormatInt(company, 10)); err != nil {
			return err
		}
		return fn(tx)
	})
}

type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// List returns the rows of a query as a JSON array.
func List(ctx context.Context, q Querier, sql string, args ...any) (json.RawMessage, error) {
	var out json.RawMessage
	err := q.QueryRow(ctx, "SELECT coalesce(json_agg(x),'[]') FROM ("+sql+") x", args...).Scan(&out)
	return out, err
}

// One returns the first row of a query as a JSON object, or pgx.ErrNoRows.
func One(ctx context.Context, q Querier, sql string, args ...any) (json.RawMessage, error) {
	var out json.RawMessage
	err := q.QueryRow(ctx, "SELECT row_to_json(x) FROM ("+sql+") x LIMIT 1", args...).Scan(&out)
	return out, err
}

func NotFound(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

// Migrate applies new migration files, re-applies grants and sets the role passwords found in roleURLs.
func Migrate(ctx context.Context, ownerURL string, roleURLs ...string) error {
	c, err := pgx.Connect(ctx, ownerURL)
	if err != nil {
		return err
	}
	defer c.Close(ctx)
	if _, err = c.Exec(ctx, "SELECT pg_advisory_lock(771201); CREATE TABLE IF NOT EXISTS schema_migrations(name text PRIMARY KEY, at timestamptz DEFAULT now())"); err != nil {
		return err
	}
	files, _ := migrations.ReadDir("migrations")
	names := []string{}
	for _, f := range files {
		names = append(names, f.Name())
	}
	sort.Strings(names)
	const grants = "003_grants.sql"
	run := func(name string) error {
		b, _ := migrations.ReadFile("migrations/" + name)
		for try := 1; ; try++ {
			_, err := c.Exec(ctx, "BEGIN;"+string(b)+";COMMIT")
			if err == nil {
				return nil
			}
			c.Exec(ctx, "ROLLBACK")
			// The version before this one may still be at work on the same tables. Nothing was changed yet, so try again.
			var pe *pgconn.PgError
			if try == 10 || !errors.As(err, &pe) || pe.Code != "40P01" {
				return fmt.Errorf("%s: %w", name, err)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(try) * 200 * time.Millisecond):
			}
		}
	}
	for _, n := range names {
		var done bool
		if err = c.QueryRow(ctx, "SELECT exists(SELECT 1 FROM schema_migrations WHERE name=$1)", n).Scan(&done); err != nil {
			return err
		}
		if done || n == grants {
			continue
		}
		if err = run(n); err != nil {
			return err
		}
		if _, err = c.Exec(ctx, "INSERT INTO schema_migrations(name) VALUES($1)", n); err != nil {
			return err
		}
	}
	if err = run(grants); err != nil {
		return err
	}
	for _, u := range roleURLs {
		p, err := url.Parse(u)
		if err != nil {
			return errors.New("invalid role database URL")
		}
		pw, _ := p.User.Password()
		if pw == "" {
			continue
		}
		if _, err = c.Exec(ctx, fmt.Sprintf("ALTER ROLE %s PASSWORD '%s'", pgx.Identifier{p.User.Username()}.Sanitize(), strings.ReplaceAll(pw, "'", "''"))); err != nil {
			return err
		}
	}
	return nil
}

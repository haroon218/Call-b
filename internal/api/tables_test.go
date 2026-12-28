package api

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestSQLNamesTables finds writes to a table that no migration makes. Such a statement compiles, and fails only when somebody needs it.
func TestSQLNamesTables(t *testing.T) {
	have := map[string]bool{}
	ms, _ := filepath.Glob("../db/migrations/*.sql")
	mk := regexp.MustCompile(`(?i)(?:CREATE (?:UNLOGGED |TEMP )?TABLE|CREATE (?:OR REPLACE )?(?:MATERIALIZED )?VIEW) (?:IF NOT EXISTS )?"?([a-z_0-9.]+)|RENAME TO ([a-z_0-9]+)`)
	for _, f := range ms {
		b, _ := os.ReadFile(f)
		for _, m := range mk.FindAllStringSubmatch(string(b), -1) {
			have[strings.TrimPrefix(m[1]+m[2], "public.")] = true
		}
	}
	if len(have) < 100 {
		t.Fatal("tables not found in the migrations", len(have))
	}
	made := regexp.MustCompile(`(?i)CREATE (?:UNLOGGED |TEMP )?TABLE (?:IF NOT EXISTS )?([a-z_0-9.]+)|\b([a-z_0-9]+)(?:\([a-z_, 0-9]+\))? AS (?:NOT )?(?:MATERIALIZED )?\(`)
	use := regexp.MustCompile(`\b(?:INSERT INTO|DELETE FROM|UPDATE) ([a-z_][a-z_0-9]*)\b`)
	seen := 0
	filepath.Walk("../..", func(p string, i os.FileInfo, err error) error {
		if err != nil || i.IsDir() && (i.Name() == "run" || i.Name() == ".git") {
			return filepath.SkipDir
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, _ := os.ReadFile(p)
		here := map[string]bool{}
		for _, m := range made.FindAllStringSubmatch(string(b), -1) {
			here[m[1]+m[2]] = true
		}
		for _, m := range use.FindAllStringSubmatch(string(b), -1) {
			if seen++; !have[m[1]] && !here[m[1]] {
				t.Errorf("%s writes to %q, and there is no such table", p, m[1])
			}
		}
		return nil
	})
	if seen < 500 {
		t.Fatal("too few statements were read", seen)
	}
}

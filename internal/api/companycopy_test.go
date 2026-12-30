package api

import (
	"context"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// maybeSecret is wider than secretCol. A column with such a name is either left out, or somebody decided here that it holds nothing that opens something.
var maybeSecret = regexp.MustCompile(`enc|hash|token|secret|pass|_key|^key|nonce|private|totp|otp|cookie|session|signature|credential|salt|pin$|_code$|^code|auth|hook`)

func TestCopyHoldsNoSecret(t *testing.T) {
	e := setup(t)
	tables, _, err := e.s.copyTables(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var cols []string
	for tb, l := range tables {
		for _, c := range l {
			cols = append(cols, tb+"."+c)
		}
	}
	if len(cols) < 1500 {
		t.Fatalf("only %d columns", len(cols))
	}
	raw, err := os.ReadFile("testdata/copy_open.txt")
	if err != nil {
		t.Fatal(err)
	}
	open := set(strings.Fields(string(raw)))
	var bad []string
	for _, c := range cols {
		tb, col, _ := strings.Cut(c, ".")
		if !maybeSecret.MatchString(col) || strings.HasSuffix(col, "currency") || !inCopy(tb, col) || open[c] || openCol[c] {
			continue
		}
		bad = append(bad, c)
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Errorf("decide about these columns (secretCol, notInCopy, or testdata/copy_open.txt when they open nothing):\n%s", strings.Join(bad, "\n"))
	}
}

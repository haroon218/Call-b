package safe

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoop(t *testing.T) {
	n := 0
	Loop(t.Context(), func() {
		if n++; n < 3 {
			panic("again")
		}
	})
	if n != 3 {
		t.Errorf("ran %d times", n)
	}
}

func TestCatch(t *testing.T) {
	done := make(chan bool)
	go func() {
		defer close(done)
		defer Catch()
		var m map[string]string
		m["a"] = "b"
	}()
	<-done
}

// Every goroutine of the program catches its panics: by Catch, by a recover of its own, or because it runs in a loop or guard that does.
func TestEveryWorkerIsCaught(t *testing.T) {
	caught := func(f *ast.FuncLit) bool {
		for _, st := range f.Body.List {
			d, ok := st.(*ast.DeferStmt)
			if !ok {
				continue
			}
			if x, ok := d.Call.Fun.(*ast.SelectorExpr); ok && x.Sel.Name == "Catch" {
				return true
			}
			own := false
			ast.Inspect(d, func(n ast.Node) bool {
				if i, ok := n.(*ast.Ident); ok && i.Name == "recover" {
					own = true
				}
				return true
			})
			if own {
				return true
			}
		}
		return false
	}
	set, n := token.NewFileSet(), 0
	for _, dir := range []string{"../../internal", "../../cmd"} {
		filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			f, err := parser.ParseFile(set, path, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(f, func(x ast.Node) bool {
				var fun ast.Expr
				switch v := x.(type) {
				case *ast.GoStmt:
					fun = v.Call.Fun
				case *ast.CallExpr:
					if s, ok := v.Fun.(*ast.SelectorExpr); ok && s.Sel.Name == "Go" && len(v.Args) == 1 {
						fun = v.Args[0]
					} else if ok && s.Sel.Name == "AfterFunc" && len(v.Args) == 2 {
						fun = v.Args[1]
					}
				}
				if fun == nil {
					return true
				}
				n++
				if l, ok := fun.(*ast.FuncLit); ok && caught(l) {
					return true
				}
				if i, ok := fun.(*ast.Ident); ok && i.Name == "cancel" { // ends a context, nothing more
					return true
				}
				if c, ok := x.(*ast.GoStmt); ok {
					if s, ok := c.Call.Fun.(*ast.SelectorExpr); ok && s.Sel.Name == "Loop" {
						return true
					}
				}
				if s, ok := fun.(*ast.SelectorExpr); ok && (s.Sel.Name == "loop" || s.Sel.Name == "guard") {
					return true
				}
				t.Errorf("%s: starts a worker without \"defer safe.Catch()\"", set.Position(x.Pos()))
				return true
			})
			return nil
		})
	}
	if n < 50 {
		t.Errorf("only %d workers were found", n)
	}
}

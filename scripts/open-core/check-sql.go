//go:build ignore

// Run from the repository root against a disposable schema-only database.
// This check only prepares statements. It cannot establish data invariants
// or cover SQL assembled dynamically or supplied through string constants.
package main

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var statement = regexp.MustCompile(`(?i)^(SELECT|WITH|INSERT|UPDATE|DELETE)\b`)

func literal(c *ast.CallExpr) string {
	sel, ok := c.Fun.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	method := strings.TrimSuffix(sel.Sel.Name, "Context")
	if method != "Query" && method != "QueryRow" && method != "Exec" {
		return ""
	}
	idx := 0
	if method != sel.Sel.Name {
		idx = 1
	}
	if idx >= len(c.Args) {
		return ""
	}
	v, ok := c.Args[idx].(*ast.BasicLit)
	if !ok || v.Kind != token.STRING {
		return ""
	}
	raw, err := strconv.Unquote(v.Value)
	q := strings.TrimSuffix(strings.TrimSpace(raw), ";")
	if err != nil || !statement.MatchString(q) || strings.Contains(q, ";") {
		return ""
	}
	return q
}

func main() {
	url := os.Getenv("AXOTTLE_AUDIT_DATABASE_URL")
	if url == "" {
		fmt.Fprintln(os.Stderr, "Set AXOTTLE_AUDIT_DATABASE_URL to an isolated database with the target schemas")
		os.Exit(2)
	}
	paths, err := exec.Command("git", "ls-files", "-z", "*.go").Output()
	if err != nil {
		panic(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Audit database unavailable")
		os.Exit(2)
	}
	defer conn.Close(context.Background())
	if _, err = conn.Exec(ctx, "SET default_transaction_read_only=on; SET lock_timeout='1s'; SET statement_timeout='3s'"); err != nil {
		panic(err)
	}
	files := token.NewFileSet()
	count, failed := 0, 0
	for _, name := range strings.Split(string(paths), "\x00") {
		if name == "" || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, e := parser.ParseFile(files, name, nil, parser.AllErrors)
		if e != nil {
			panic(e)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			q := literal(c)
			if q == "" {
				return true
			}
			count++
			if _, e := conn.Prepare(ctx, "", q); e != nil {
				failed++
				fmt.Fprintf(os.Stderr, "%s %v\n", files.Position(n.Pos()), e)
			}
			return true
		})
	}
	fmt.Printf("Prepared %d of %d literal statements, %d failed\n", count-failed, count, failed)
	if failed != 0 || count == 0 {
		os.Exit(1)
	}
}

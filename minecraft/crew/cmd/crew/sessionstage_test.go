package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const unitlogFile = "../../../crew-control/internal/unitlog/unitlog.go"

func parsed(t *testing.T, path string) *ast.File {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func literal(t *testing.T, e ast.Expr) string {
	t.Helper()
	l, ok := e.(*ast.BasicLit)
	if !ok {
		t.Fatalf("not a string literal at %v", e.Pos())
	}
	s, err := strconv.Unquote(l.Value)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// crew-control tells a lost session from a failed join only by how the error
// text begins, so a stage added or reworded here has to be listed there.
func TestCrewControlKnowsTheStagesAfterSpawn(t *testing.T) {
	var stages []string
	ast.Inspect(parsed(t, unitlogFile), func(n ast.Node) bool {
		v, ok := n.(*ast.ValueSpec)
		if ok && v.Names[0].Name == "joinedStages" {
			for _, e := range v.Values[0].(*ast.CompositeLit).Elts {
				stages = append(stages, literal(t, e))
			}
		}
		return true
	})
	if len(stages) == 0 {
		t.Fatal("joinedStages not found")
	}

	var session *ast.FuncDecl
	for _, d := range parsed(t, "main.go").Decls {
		if f, ok := d.(*ast.FuncDecl); ok && f.Name.Name == "session" {
			session = f
		}
	}
	if session == nil {
		t.Fatal("session not found")
	}
	var spawned token.Pos
	ast.Inspect(session.Body, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok {
			if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "spawned" {
				spawned = c.Pos()
			}
		}
		return true
	})
	if !spawned.IsValid() {
		t.Fatal("session no longer calls spawned")
	}

	used := map[string]bool{}
	ast.Inspect(session.Body, func(n ast.Node) bool {
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		r, ok := n.(*ast.ReturnStmt)
		if !ok {
			return true
		}
		if id, ok := r.Results[0].(*ast.Ident); ok && (id.Name == "nil" || r.Pos() < spawned) {
			return true
		}
		c, ok := r.Results[0].(*ast.CallExpr)
		if !ok {
			t.Errorf("an error after spawn is returned without a stage")
			return true
		}
		text := literal(t, c.Args[0])
		i := slices.IndexFunc(stages, func(s string) bool { return strings.HasPrefix(text, s) })
		switch {
		case r.Pos() < spawned && i >= 0:
			t.Errorf("%q fails before spawn but crew-control counts it as a lost session", text)
		case r.Pos() > spawned && i < 0:
			t.Errorf("%q ends a spawned session but is not in joinedStages", text)
		case i >= 0:
			used[stages[i]] = true
		}
		return true
	})
	for _, s := range stages {
		if !used[s] {
			t.Errorf("joinedStages lists %q, which session no longer returns", s)
		}
	}
}

package testutil

import (
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// RequireExplicitNilPanic checks the source before a regression test exercises
// a nil input that could otherwise crash the Windows runtime.
func RequireExplicitNilPanic(t testing.TB, source, function, variable, message, operation string) {
	t.Helper()
	if err := checkExplicitNilPanic(source, function, variable, message, operation); err != nil {
		t.Fatal(err)
	}
}

func checkExplicitNilPanic(source, function, variable, message, operation string) error {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "embedded.go", source, parser.SkipObjectResolution)
	if err != nil {
		return fmt.Errorf("parse source for %s: %w", function, err)
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Recv == nil && fn.Name.Name == function && fn.Body != nil {
			guard := fmt.Sprintf("if %s == nil {\n\tpanic(%q)\n}", variable, message)
			return checkGuardedOperation(fset, fn, guard, operation)
		}
	}
	return fmt.Errorf("nil panic guard: function %s not found", function)
}

func checkGuardedOperation(fset *token.FileSet, fn *ast.FuncDecl, guard, operation string) error {
	found := false
	var err error
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		block, ok := n.(*ast.BlockStmt)
		if !ok || err != nil {
			return err == nil
		}
		for i, stmt := range block.List {
			expr := statementExpression(stmt)
			if expr == nil {
				continue
			}
			var text strings.Builder
			if err = format.Node(&text, fset, expr); err != nil {
				return false
			}
			if text.String() != operation {
				continue
			}
			found = true
			text.Reset()
			if i > 0 {
				if err = format.Node(&text, fset, block.List[i-1]); err != nil {
					return false
				}
			}
			if text.String() != guard {
				err = fmt.Errorf("nil panic guard: %s must explicitly panic on nil before %s at line %d", fn.Name, operation, fset.Position(stmt.Pos()).Line)
				return false
			}
		}
		return true
	})
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("nil panic guard: operation %s not found in %s", operation, fn.Name)
	}
	return nil
}

func statementExpression(stmt ast.Stmt) ast.Expr {
	switch s := stmt.(type) {
	case *ast.ExprStmt:
		return s.X
	case *ast.IfStmt:
		return s.Cond
	default:
		return nil
	}
}

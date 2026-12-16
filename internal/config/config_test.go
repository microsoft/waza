package config

import (
	_ "embed"
	"go/ast"
	"go/parser"
	"go/token"
	"testing"

	"github.com/microsoft/waza/internal/models"
)

//go:embed config.go
var evalConfigSource string

func TestNewEvalConfig_DefaultValues(t *testing.T) {
	spec := &models.EvalSpec{SpecIdentity: models.SpecIdentity{Name: "test-spec"}}

	cfg := NewEvalConfig(spec)

	if cfg.Spec() != spec {
		t.Fatalf("Spec() = %p, want %p", cfg.Spec(), spec)
	}
	if cfg.SpecDir() != "" {
		t.Fatalf("SpecDir() = %q, want empty", cfg.SpecDir())
	}
	if cfg.FixtureDir() != "" {
		t.Fatalf("FixtureDir() = %q, want empty", cfg.FixtureDir())
	}
	if cfg.ContextRoot() != "" {
		t.Fatalf("ContextRoot() = %q, want empty", cfg.ContextRoot())
	}
	if cfg.Verbose() {
		t.Fatalf("Verbose() = true, want false")
	}
	if cfg.OutputPath() != "" {
		t.Fatalf("OutputPath() = %q, want empty", cfg.OutputPath())
	}
	if cfg.LogPath() != "" {
		t.Fatalf("LogPath() = %q, want empty", cfg.LogPath())
	}
	if cfg.TranscriptDir() != "" {
		t.Fatalf("TranscriptDir() = %q, want empty", cfg.TranscriptDir())
	}
}

func TestNewEvalConfig_AppliesFunctionalOptions(t *testing.T) {
	spec := &models.EvalSpec{}

	cfg := NewEvalConfig(
		spec,
		WithSpecDir("/tmp/specs"),
		WithFixtureDir("/tmp/fixtures"),
		WithVerbose(true),
		WithOutputPath("results.json"),
		WithLogPath("logs/run.log"),
		WithTranscriptDir("transcripts"),
	)

	if cfg.SpecDir() != "/tmp/specs" {
		t.Fatalf("SpecDir() = %q, want %q", cfg.SpecDir(), "/tmp/specs")
	}
	if cfg.FixtureDir() != "/tmp/fixtures" {
		t.Fatalf("FixtureDir() = %q, want %q", cfg.FixtureDir(), "/tmp/fixtures")
	}
	if cfg.ContextRoot() != "/tmp/fixtures" {
		t.Fatalf("ContextRoot() = %q, want %q", cfg.ContextRoot(), "/tmp/fixtures")
	}
	if !cfg.Verbose() {
		t.Fatalf("Verbose() = false, want true")
	}
	if cfg.OutputPath() != "results.json" {
		t.Fatalf("OutputPath() = %q, want %q", cfg.OutputPath(), "results.json")
	}
	if cfg.LogPath() != "logs/run.log" {
		t.Fatalf("LogPath() = %q, want %q", cfg.LogPath(), "logs/run.log")
	}
	if cfg.TranscriptDir() != "transcripts" {
		t.Fatalf("TranscriptDir() = %q, want %q", cfg.TranscriptDir(), "transcripts")
	}
}

func TestWithContextRoot_Alias(t *testing.T) {
	cfg := NewEvalConfig(&models.EvalSpec{}, WithContextRoot("fixtures"))

	if cfg.FixtureDir() != "fixtures" {
		t.Fatalf("FixtureDir() = %q, want %q", cfg.FixtureDir(), "fixtures")
	}
	if cfg.ContextRoot() != "fixtures" {
		t.Fatalf("ContextRoot() = %q, want %q", cfg.ContextRoot(), "fixtures")
	}
}

func TestOptionOrder_LastOptionWins(t *testing.T) {
	cfg := NewEvalConfig(
		&models.EvalSpec{},
		WithVerbose(true),
		WithVerbose(false),
		WithFixtureDir("first"),
		WithContextRoot("second"),
	)

	if cfg.Verbose() {
		t.Fatalf("Verbose() = true, want false")
	}
	if cfg.FixtureDir() != "second" {
		t.Fatalf("FixtureDir() = %q, want %q", cfg.FixtureDir(), "second")
	}
	if cfg.ContextRoot() != "second" {
		t.Fatalf("ContextRoot() = %q, want %q", cfg.ContextRoot(), "second")
	}
}

func TestNewEvalConfig_NilSpecAllowed(t *testing.T) {
	cfg := NewEvalConfig(nil, WithOutputPath(""), WithLogPath(""), WithTranscriptDir(""))

	if cfg.Spec() != nil {
		t.Fatalf("Spec() = %v, want nil", cfg.Spec())
	}
	if cfg.OutputPath() != "" {
		t.Fatalf("OutputPath() = %q, want empty", cfg.OutputPath())
	}
	if cfg.LogPath() != "" {
		t.Fatalf("LogPath() = %q, want empty", cfg.LogPath())
	}
	if cfg.TranscriptDir() != "" {
		t.Fatalf("TranscriptDir() = %q, want empty", cfg.TranscriptDir())
	}
}

func TestNewEvalConfig_NilOptionPanics(t *testing.T) {
	// Fail before passing nil if the workaround for golang/go#82978 is removed.
	file, err := parser.ParseFile(token.NewFileSet(), "config.go", evalConfigSource, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	if !guardedEvalOptionLoop(file) {
		t.Fatal("NewEvalConfig must explicitly panic before invoking a nil option")
	}

	applied := 0
	option := func(*EvalConfig) { applied++ }
	defer func() {
		if got, want := recover(), "config.NewEvalConfig: nil option"; got != want {
			t.Errorf("panic = %v (%T), want %q", got, got, want)
		}
		if applied != 1 {
			t.Errorf("applied %d options, want only the option before nil", applied)
		}
	}()

	NewEvalConfig(&models.EvalSpec{}, option, nil, option)
}

func TestEvalOptionPanicGuardControls(t *testing.T) {
	const loop = "for _, opt := range opts { "
	const valid = loop + `if opt == nil { panic("nil option") }; opt(cfg) }`
	for _, tc := range []struct {
		name string
		body string
		want bool
	}{
		{"explicit panic", valid, true},
		{"reversed comparison", loop + `if nil == opt { panic("nil option") }; opt(cfg) }`, true},
		{"unguarded call", loop + `opt(cfg) }`, false},
		{"late guard", loop + `opt(cfg); if opt == nil { panic("nil option") } }`, false},
		{"wrong option", loop + `if other == nil { panic("nil option") }; opt(cfg) }`, false},
		{"silently skips nil", loop + `if opt == nil { continue }; opt(cfg) }`, false},
		{"fault while preparing panic", loop + `if opt == nil { panic(opt(cfg)) }; opt(cfg) }`, false},
		{"another use of opts", valid + `; opts[0](cfg)`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const prefix = "package config\nfunc NewEvalConfig(opts ...func(int)) { "
			file, err := parser.ParseFile(token.NewFileSet(), "config.go", prefix+tc.body+" }", parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			if got := guardedEvalOptionLoop(file); got != tc.want {
				t.Errorf("guarded option loop = %t, want %t", got, tc.want)
			}
		})
	}
}

func guardedEvalOptionLoop(file *ast.File) bool {
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != "NewEvalConfig" || fn.Body == nil {
			continue
		}
		for _, stmt := range fn.Body.List {
			loop, ok := stmt.(*ast.RangeStmt)
			if !ok || !evalOptionIdent(loop.X, "opts") {
				continue
			}
			opt, ok := loop.Value.(*ast.Ident)
			return ok && loop.Tok == token.DEFINE && len(loop.Body.List) == 2 && soleEvalOptionsUse(fn.Body, loop.X) &&
				explicitEvalOptionPanic(loop.Body.List[0], opt.Name) &&
				evalOptionCall(loop.Body.List[1], opt.Name) != nil
		}
	}
	return false
}

func soleEvalOptionsUse(body *ast.BlockStmt, allowed ast.Expr) bool {
	for node := range ast.Preorder(body) {
		id, ok := node.(*ast.Ident)
		if ok && id.Name == "opts" && id != allowed {
			return false
		}
	}
	return true
}

func explicitEvalOptionPanic(stmt ast.Stmt, option string) bool {
	guard, ok := stmt.(*ast.IfStmt)
	if !ok || guard.Init != nil || guard.Else != nil || len(guard.Body.List) != 1 {
		return false
	}
	cond, ok := guard.Cond.(*ast.BinaryExpr)
	if !ok || cond.Op != token.EQL {
		return false
	}
	forward := evalOptionIdent(cond.X, option) && evalOptionIdent(cond.Y, "nil")
	reverse := evalOptionIdent(cond.Y, option) && evalOptionIdent(cond.X, "nil")
	if !forward && !reverse {
		return false
	}
	call := evalOptionCall(guard.Body.List[0], "panic")
	if call == nil {
		return false
	}
	msg, ok := call.Args[0].(*ast.BasicLit)
	return ok && msg.Kind == token.STRING
}

func evalOptionCall(stmt ast.Stmt, name string) *ast.CallExpr {
	expr, ok := stmt.(*ast.ExprStmt)
	if !ok {
		return nil
	}
	call, ok := expr.X.(*ast.CallExpr)
	if !ok || len(call.Args) != 1 || !evalOptionIdent(call.Fun, name) {
		return nil
	}
	return call
}

func evalOptionIdent(expr ast.Expr, name string) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == name
}

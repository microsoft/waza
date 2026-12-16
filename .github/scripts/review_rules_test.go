package scripts

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Each rule mechanizes a Copilot review finding class that recurred on two or
// more PRs; see docs/CI-CD-GUIDE.md#review-findings-mechanized. Allowlists are
// shrink-only: an entry that no longer matches fails until it is removed.

var (
	githubTokenRedaction = regexp.MustCompile(`gh(?:\[[a-z]{2,}\]|[pousr])_(?:\[|\\|\(|\)|\|)`)
	fineGrainedRedaction = regexp.MustCompile(`github_pat_(?:\[|\\|\(|\)|\|)`)
	hashComment          = regexp.MustCompile(`(?m)^[ \t]*#[^\n]*`)
	// A comment opener cannot follow a URL colon, a glob star, an escape, a
	// quote or a slash, so patterns and literals that contain // or /* survive
	// without parsing each language's string and regex syntax.
	slashComment = regexp.MustCompile("(?s:(?:^|[^:*\\\\`'\"/])/\\*.*?\\*/)|(?m:(?:^|[^:*\\\\`'\"/])//[^\n]*)")
)

var scannerErrAllowlist = map[string]string{
	"internal/inventory/generate.go:OSRelease": "os-release lines are short and the function has no error result",
	".adc-sdk/sandbox_instance.go:StreamLogs":  "the streaming channel API has no error path",
}

func reviewRuleSources(t *testing.T, root string, exts ...string) map[string][]byte {
	t.Helper()
	listing, err := exec.Command("git", "-C", root, "ls-files", "-z").Output()
	if err != nil {
		t.Fatalf("list tracked sources: %v", err)
	}
	sources := map[string][]byte{}
	for name := range strings.SplitSeq(strings.TrimSuffix(string(listing), "\x00"), "\x00") {
		base := path.Base(name)
		if strings.HasSuffix(base, "_test.go") || strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") || !slices.Contains(exts, path.Ext(base)) {
			continue
		}
		if slices.ContainsFunc(strings.Split(path.Dir(name), "/"), func(segment string) bool {
			return slices.Contains([]string{"node_modules", "dist", "testdata", "fixtures", "vendor"}, segment)
		}) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		sources[name] = data
	}
	if len(sources) == 0 {
		t.Fatalf("no %v sources tracked under %s", exts, root)
	}
	return sources
}

// redactionGap requires github_pat_ in pattern form outside comments, so a
// note or an unrelated literal cannot stand in for a redaction pattern.
func redactionGap(data []byte) bool {
	code := slashComment.ReplaceAllFunc(hashComment.ReplaceAll(data, nil), func(comment []byte) []byte {
		if comment[0] != '/' {
			return comment[:1]
		}
		return nil
	})
	return githubTokenRedaction.Match(code) && !fineGrainedRedaction.Match(code)
}

func TestReviewRuleRedactionCoversFineGrainedTokens(t *testing.T) {
	sources := reviewRuleSources(t, "../..", ".go", ".cjs", ".js", ".mjs", ".ts", ".tsx", ".py")
	matched := 0
	for name, data := range sources {
		if githubTokenRedaction.Match(data) {
			matched++
		}
		if redactionGap(data) {
			t.Errorf("%s redacts classic GitHub token prefixes but not fine-grained github_pat_ tokens", name)
		}
	}
	if matched == 0 {
		t.Fatal("no GitHub token redaction patterns found; the rule inspected nothing")
	}
}

func TestReviewRuleRedactionControls(t *testing.T) {
	for source, want := range map[string]bool{
		"`gh[pousr]_[A-Za-z0-9_]{36,}`":                                           true,
		"/ghp_[A-Za-z0-9]{36}/":                                                   true,
		"`gh[pousr]_[A-Za-z0-9_]{36,}|github_pat_\\w+`":                           false,
		`token := "ghp_" + strings.Repeat("a", 36)`:                               false,
		"/(?:gh[pousr]_)[A-Za-z0-9_]+/g":                                          true,
		"/(?:gh[pousr]_|github_pat_)[A-Za-z0-9_]+/g":                              false,
		"/ghp_[a-z]+/;\nthrow new Error(\"github_pat_\");":                        true,
		"regexp.MustCompile(`https?://[^\\s]+/(gh[pousr]_[A-Za-z0-9_]{36,})`)":    true,
		"glob := \"**/*.go\"\nregexp.MustCompile(`gh[pousr]_[a-z]+`) // */":       true,
		"value.replace(/ghp_[a-z]+/g, '[REDACTED]');//github_pat_[a-z]+":          true,
		"value.replace(/ghp_[^'\"]{36,}/g, \"[REDACTED]\"); // github_pat_[a-z]+": true,
		"/gh[pousr]_[a-z]+/;/* github_pat_[a-z]+ */":                              true,
		"x := `//`\nre := `gh[pousr]_[a-z]+|github_pat_[a-z]+`":                   false,
	} {
		if got := redactionGap([]byte(source)); got != want {
			t.Errorf("redactionGap(%q) = %v, want %v", source, got, want)
		}
	}
}

func scannerErrViolations(name string, src []byte) ([]string, error) {
	fileSet := token.NewFileSet()
	file, err := parser.ParseFile(fileSet, name, src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	// Type-check without imports so identifiers resolve to their own
	// declarations; a shadowed scanner cannot satisfy another binding's check.
	info := &types.Info{Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}}
	config := types.Config{Importer: offlineImporter{}, Error: func(error) {}}
	_, _ = config.Check("review", fileSet, []*ast.File{file}, info)
	binding := func(ident *ast.Ident) types.Object {
		if object := info.Defs[ident]; object != nil {
			return object
		}
		return info.Uses[ident]
	}
	var violations []string
	for _, body := range functionBodies(file) {
		for range uncheckedScanners(body.block, binding, info) {
			violations = append(violations, name+":"+body.label)
		}
	}
	return violations, nil
}

type functionBody struct {
	label string
	block *ast.BlockStmt
}

// functionBodies returns each function declaration body and each outermost
// function literal in package-level declarations, labeled by the declared
// name it initializes. Nested literals are analyzed with their outer body.
func functionBodies(file *ast.File) []functionBody {
	var bodies []functionBody
	for _, decl := range file.Decls {
		if function, ok := decl.(*ast.FuncDecl); ok {
			if function.Body != nil {
				bodies = append(bodies, functionBody{function.Name.Name, function.Body})
			}
			continue
		}
		label := "init"
		ast.Inspect(decl, func(node ast.Node) bool {
			switch node := node.(type) {
			case *ast.ValueSpec:
				label = node.Names[0].Name
			case *ast.FuncLit:
				bodies = append(bodies, functionBody{label, node.Body})
				return false
			}
			return true
		})
	}
	return bodies
}

// uncheckedScanners returns one entry per scanner allocation whose terminating
// error is not consumed, in the allocating function, after its last scanning
// loop and before the binding is reassigned or the function exits early.
func uncheckedScanners(body *ast.BlockStmt, binding func(*ast.Ident) types.Object, info *types.Info) []types.Object {
	uses := &scannerUses{binding: binding, info: info, allocations: map[types.Object][]scoped{}, assignments: map[types.Object][]assignment{}, checks: map[types.Object][]scoped{}, scans: map[types.Object][]scanUse{}, failedScans: map[types.Object][]*ast.IfStmt{}}
	ast.Inspect(body, uses.visit)
	var unchecked []types.Object
	for scanner, starts := range uses.allocations {
		for _, start := range starts {
			end := body.End()
			for _, assigned := range uses.assignments[scanner] {
				if assigned.from > start.pos && assigned.end < end {
					end = assigned.end
				}
			}
			if !uses.checked(scanner, start, end) {
				unchecked = append(unchecked, scanner)
			}
		}
	}
	return unchecked
}

type scannerUses struct {
	binding     func(*ast.Ident) types.Object
	info        *types.Info
	allocations map[types.Object][]scoped
	assignments map[types.Object][]assignment
	checks      map[types.Object][]scoped
	scans       map[types.Object][]scanUse
	failedScans map[types.Object][]*ast.IfStmt // if !s.Scan() { ... }
	exits       []scopedNode                   // return statements
	stack       []ast.Node
}

// scoped is a position and its innermost enclosing function literal, nil for
// the declaration body, so a closure that may never run cannot check a scanner.
type scoped struct {
	pos   token.Pos
	scope ast.Node
}

type scopedNode struct {
	node  ast.Node
	scope ast.Node
}

// assignment replaces a scanner binding: from is where the assigning statement
// starts, so an allocation's own initializing statement is not its
// replacement, and end is where the old value stops being visible, after the
// right-hand side is evaluated.
type assignment struct {
	from, end token.Pos
}

// scanUse is a Scan() call and its enclosing loops, innermost first.
type scanUse struct {
	pos   token.Pos
	loops []ast.Node
}

// endAfter returns the end of the outermost enclosing loop that starts after
// the allocation, or whose initializer allocates it, so a loop that allocates a
// scanner per iteration does not count as that scanner's scanning loop.
func (s scanUse) endAfter(start token.Pos) token.Pos {
	end := s.pos
	for _, loop := range s.loops {
		if loop.Pos() > start || allocatedInInit(loop, start) {
			end = loop.End()
		}
	}
	return end
}

func allocatedInInit(loop ast.Node, start token.Pos) bool {
	forLoop, ok := loop.(*ast.ForStmt)
	return ok && forLoop.Init != nil && forLoop.Init.Pos() < start && start <= forLoop.Init.End()
}

func (u *scannerUses) visit(node ast.Node) bool {
	if node == nil {
		u.stack = u.stack[:len(u.stack)-1]
		return true
	}
	u.stack = append(u.stack, node)
	switch node := node.(type) {
	case *ast.AssignStmt:
		u.recordAssigned(node.Pos(), node.End(), node.Lhs...)
		u.recordScanners(node.Lhs, node.Rhs, node.End())
	case *ast.RangeStmt:
		if node.Tok == token.ASSIGN {
			u.recordAssigned(node.Pos(), node.Pos(), node.Key, node.Value)
		}
	case *ast.ValueSpec:
		names := make([]ast.Expr, len(node.Names))
		for i, ident := range node.Names {
			names[i] = ident
		}
		u.recordScanners(names, node.Values, node.End())
	case *ast.IfStmt:
		if scanner := u.negatedScan(node.Cond); scanner != nil {
			u.failedScans[scanner] = append(u.failedScans[scanner], node)
		}

	case *ast.ReturnStmt:
		u.exits = append(u.exits, scopedNode{node, u.scope()})
	case *ast.CallExpr:
		u.recordCall(node)
	}
	return true
}

func (u *scannerUses) recordAssigned(from, end token.Pos, targets ...ast.Expr) {
	for _, target := range targets {
		if ident, ok := target.(*ast.Ident); ok && u.assigned(ident) != nil {
			u.assignments[u.assigned(ident)] = append(u.assignments[u.assigned(ident)], assignment{from, end})
		}
	}
}

// assigned resolves an assignment target. The offline type checker skips
// range targets whose range expression cannot be typed, so an unresolved name
// falls back to the innermost visible scanner of that name.
func (u *scannerUses) assigned(ident *ast.Ident) types.Object {
	if object := u.binding(ident); object != nil {
		return object
	}
	var found types.Object
	for object := range u.allocations {
		visible := object.Parent() != nil && object.Parent().Contains(ident.Pos())
		if visible && object.Name() == ident.Name && (found == nil || object.Pos() > found.Pos()) {
			found = object
		}
	}
	return found
}

func (u *scannerUses) recordCall(call *ast.CallExpr) {
	if object := u.method(call, "Err"); object != nil && u.consumed(call) {
		u.checks[object] = append(u.checks[object], scoped{call.Pos(), u.scope()})
	}
	if object := u.method(call, "Scan"); object != nil {
		u.scans[object] = append(u.scans[object], scanUse{pos: call.Pos(), loops: u.enclosingLoops()})
	}
}

// method returns the binding whose named method call is call, if any.
func (u *scannerUses) method(call *ast.CallExpr, name string) types.Object {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != name {
		return nil
	}
	ident, ok := selector.X.(*ast.Ident)
	if !ok {
		return nil
	}
	return u.binding(ident)
}

// consumed rejects Err() results that are discarded as a statement, by defer
// or go, or into _, including through parentheses, operators, conversions and
// type assertions that only derive a value, and blank var declarations.
func (u *scannerUses) consumed(call *ast.CallExpr) bool {
	var value ast.Expr = call
	parent := len(u.stack) - 2
	for ; parent >= 0; parent-- {
		derived, ok := u.derives(u.stack[parent], value)
		if !ok {
			break
		}
		value = derived
	}
	if parent < 0 {
		return true
	}
	switch parent := u.stack[parent].(type) {
	case *ast.ExprStmt, *ast.DeferStmt, *ast.GoStmt:
		return false
	case *ast.AssignStmt:
		return !blankTarget(parent.Lhs, parent.Rhs, value)
	case *ast.ValueSpec:
		names := make([]ast.Expr, len(parent.Names))
		for i, name := range parent.Names {
			names[i] = name
		}
		return !blankTarget(names, parent.Values, value)
	}
	return true
}

// derives returns node when it only derives a value from value, so the Err()
// result is consumed only if node's own value is.
func (u *scannerUses) derives(node ast.Node, value ast.Expr) (ast.Expr, bool) {
	switch node := node.(type) {
	case *ast.ParenExpr:
		return node, true
	case *ast.UnaryExpr:
		return node, true
	case *ast.BinaryExpr:
		return node, true
	case *ast.StarExpr:
		return node, true
	case *ast.TypeAssertExpr:
		return node, node.X == value
	case *ast.CallExpr:
		return node, len(node.Args) == 1 && node.Args[0] == value && u.conversion(node.Fun)
	}
	return nil, false
}

// conversion reports whether fun names a type, making its call a conversion.
func (u *scannerUses) conversion(fun ast.Expr) bool {
	switch fun := ast.Unparen(fun).(type) {
	case *ast.Ident:
		_, ok := u.info.Uses[fun].(*types.TypeName)
		return ok
	case *ast.SelectorExpr:
		_, ok := u.info.Uses[fun.Sel].(*types.TypeName)
		return ok
	case *ast.ArrayType, *ast.MapType, *ast.ChanType, *ast.FuncType, *ast.InterfaceType, *ast.StructType, *ast.StarExpr:
		return true
	}
	return false
}

// blankTarget reports whether value is assigned only to _; a single value
// feeding several targets, such as a comma-ok assertion, needs all of them blank.
func blankTarget(targets, values []ast.Expr, value ast.Expr) bool {
	index := slices.Index(values, value)
	if index == 0 && len(values) == 1 && len(targets) > 1 {
		return !slices.ContainsFunc(targets, func(target ast.Expr) bool {
			ident, ok := target.(*ast.Ident)
			return !ok || ident.Name != "_"
		})
	}
	if index < 0 || index >= len(targets) {
		return false
	}
	ident, ok := targets[index].(*ast.Ident)
	return ok && ident.Name == "_"
}

func (u *scannerUses) negatedScan(cond ast.Expr) types.Object {
	not, ok := ast.Unparen(cond).(*ast.UnaryExpr)
	if !ok || not.Op != token.NOT {
		return nil
	}
	call, ok := ast.Unparen(not.X).(*ast.CallExpr)
	if !ok {
		return nil
	}
	return u.method(call, "Scan")
}

func (u *scannerUses) scope() ast.Node {
	for _, node := range slices.Backward(u.stack) {
		if literal, ok := node.(*ast.FuncLit); ok {
			return literal
		}
	}
	return nil
}

func (u *scannerUses) enclosingLoops() []ast.Node {
	var loops []ast.Node
	for _, node := range slices.Backward(u.stack) {
		switch node.(type) {
		case *ast.ForStmt, *ast.RangeStmt:
			loops = append(loops, node)
		case *ast.FuncLit:
			return loops
		}
	}
	return loops
}

// checked requires a consumed Err() in the allocation's function after the
// last scanning loop, with no return between them and none after a failed
// Scan() that precedes a check in the same branch.
func (u *scannerUses) checked(scanner types.Object, start scoped, end token.Pos) bool {
	checks := u.checksIn(scanner, start, end)
	last := u.lastScan(scanner, start.pos, end, checks)
	first := token.NoPos
	for _, check := range checks {
		if check > last && (first == token.NoPos || check < first) {
			first = check
		}
	}
	if first == token.NoPos || u.exitBefore(start.scope, last, first, nil) {
		return false
	}
	for _, failed := range u.failedScans[scanner] {
		if body := failed.Body; body.Pos() > start.pos && body.Pos() < end && u.exitBefore(start.scope, body.Pos(), body.End(), checks) {
			return false
		}
	}
	return true
}

// lastScan returns the end of the last scanning loop. A Scan() whose failed
// branch itself checks Err() ends at that call: every terminating read is
// checked there, so the loop need not be followed by another check.
func (u *scannerUses) lastScan(scanner types.Object, start, end token.Pos, checks []token.Pos) token.Pos {
	last := start
	for _, scan := range u.scans[scanner] {
		if scan.pos <= start || scan.pos >= end {
			continue
		}
		if u.checkedOnFailure(scanner, scan.pos, checks) {
			last = max(last, scan.pos)
		} else {
			last = max(last, scan.endAfter(start))
		}
	}
	return last
}

// checkedOnFailure reports whether the Scan() at pos is the condition of an
// if !s.Scan() whose body contains a consumed Err() check.
func (u *scannerUses) checkedOnFailure(scanner types.Object, pos token.Pos, checks []token.Pos) bool {
	return slices.ContainsFunc(u.failedScans[scanner], func(failed *ast.IfStmt) bool {
		inCond := failed.Cond.Pos() <= pos && pos < failed.Cond.End()
		return inCond && slices.ContainsFunc(checks, func(check token.Pos) bool {
			return failed.Body.Pos() < check && check < failed.Body.End()
		})
	})
}

func (u *scannerUses) checksIn(scanner types.Object, start scoped, end token.Pos) []token.Pos {
	var checks []token.Pos
	for _, check := range u.checks[scanner] {
		if check.scope == start.scope && check.pos > start.pos && check.pos < end {
			checks = append(checks, check.pos)
		}
	}
	return checks
}

// exitBefore reports a return in scope between from and to that neither
// contains a check nor follows one inside that range.
func (u *scannerUses) exitBefore(scope ast.Node, from, to token.Pos, checks []token.Pos) bool {
	for _, exit := range u.exits {
		at := exit.node.Pos()
		if exit.scope != scope || at <= from || at >= to || exit.node.End() > to {
			continue
		}
		if !slices.ContainsFunc(checks, func(check token.Pos) bool { return check > from && check < exit.node.End() }) {
			return true
		}
	}
	return false
}

type offlineImporter struct{}

// Import supplies a bufio package that declares only NewScanner, so aliased
// and dot imports resolve through real bindings without loading any package.
func (offlineImporter) Import(path string) (*types.Package, error) {
	if path != "bufio" {
		return nil, fmt.Errorf("review rules do not load package %s", path)
	}
	pkg := types.NewPackage(path, "bufio")
	anything := types.NewInterfaceType(nil, nil)
	params := types.NewTuple(types.NewVar(token.NoPos, pkg, "r", types.NewSlice(anything)))
	results := types.NewTuple(types.NewVar(token.NoPos, pkg, "", anything))
	pkg.Scope().Insert(types.NewFunc(token.NoPos, pkg, "NewScanner", types.NewSignatureType(nil, nil, nil, params, results, true)))
	pkg.MarkComplete()
	return pkg, nil
}

// recordScanners starts each allocated scanner's interval at end, after the
// allocating statement, because its right-hand side still sees the old value.
func (u *scannerUses) recordScanners(names, values []ast.Expr, end token.Pos) {
	for i, value := range values {
		call, ok := value.(*ast.CallExpr)
		if !ok || i >= len(names) || !isNewScanner(call, u.info) {
			continue
		}
		if ident, ok := names[i].(*ast.Ident); ok && u.binding(ident) != nil {
			u.allocations[u.binding(ident)] = append(u.allocations[u.binding(ident)], scoped{end, u.scope()})
		}
	}
}

func isNewScanner(call *ast.CallExpr, info *types.Info) bool {
	var name *ast.Ident
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		name = fun
	case *ast.SelectorExpr:
		name = fun.Sel
	default:
		return false
	}
	function, ok := info.Uses[name].(*types.Func)
	return ok && function.Name() == "NewScanner" && function.Pkg() != nil && function.Pkg().Path() == "bufio"
}

func TestReviewRuleScannerErrorsAreChecked(t *testing.T) {
	found := map[string]int{}
	for name, data := range reviewRuleSources(t, "../..", ".go") {
		violations, err := scannerErrViolations(name, data)
		if err != nil {
			t.Fatal(err)
		}
		for _, violation := range violations {
			if found[violation]++; found[violation] > 1 {
				t.Errorf("%s: another unchecked bufio.Scanner was added; check scanner.Err()", violation)
			}
			if _, ok := scannerErrAllowlist[violation]; !ok {
				t.Errorf("%s: bufio.Scanner stops silently at a token-limit or read error; check scanner.Err() so partial input is not reported as complete", violation)
			}
		}
	}
	for entry := range scannerErrAllowlist {
		if found[entry] == 0 {
			t.Errorf("%s no longer violates the rule; remove it from the shrink-only allowlist", entry)
		}
	}
}

func TestReviewRuleScannerControls(t *testing.T) {
	for src, want := range map[string]int{
		"package p\nfunc f() { s := bufio.NewScanner(r); for s.Scan() {} }":                                                                                                     1,
		"package p\nfunc f() error { s := bufio.NewScanner(r); for s.Scan() {}; return s.Err() }":                                                                               0,
		"package p\nvar f = func() { s := bufio.NewScanner(r); for s.Scan() {} }":                                                                                               1,
		"package p\nvar f = func() error { s := bufio.NewScanner(r); for s.Scan() {}; return s.Err() }":                                                                         0,
		"package p\nvar handlers = map[string]func(){\"a\": func() { s := bufio.NewScanner(r); for s.Scan() {} }}":                                                              1,
		"package p\nvar x = run(func() { s := bufio.NewScanner(r); for s.Scan() {} })":                                                                                          1,
		"package p\nvar f = func() { g := func() { s := bufio.NewScanner(r); for s.Scan() {} }; g() }":                                                                          1,
		"package p\nvar (\n\ta = 1\n\tf = func() error { s := bufio.NewScanner(r); for s.Scan() {}; return s.Err() }\n)":                                                        0,
		"package p\ntype T struct{ f func() }\nvar t = T{f: func() { s := bufio.NewScanner(r); for s.Scan() {} }}":                                                              1,
		"package p\nfunc f() { var s = bufio.NewScanner(r); _ = s }":                                                                                                            1,
		"package p\nfunc f() { s := other.NewScanner(r); _ = s }":                                                                                                               0,
		"package p\nfunc f() { s := bufio.NewScanner(a); for s.Scan() {}; _ = func() error { s := bufio.NewScanner(b); return s.Err() }() }":                                    1,
		"package p\nfunc f() { s := bufio.NewScanner(a); use(s.Err()); s = bufio.NewScanner(b); for s.Scan() {} }":                                                              1,
		"package p\nfunc f() (err error) { s := bufio.NewScanner(a); for s.Scan() {}; s, err = nil, s.Err(); return }":                                                          0,
		"package p\nfunc f() (err error) { s := bufio.NewScanner(a); for s.Scan() {}; err, s = s.Err(), bufio.NewScanner(b); for s.Scan() {}; return }":                         1,
		"package p\nfunc f() (err error) { s := bufio.NewScanner(a); for s.Scan() {}; err, s = s.Err(), bufio.NewScanner(b); for s.Scan() {}; return s.Err() }":                 0,
		"package p\nfunc f() { s := bufio.NewScanner(a); for s.Scan() {}; s = bufio.NewScanner(next(s.Err())); for s.Scan() {} }":                                               1,
		"package p\nfunc f() { s := bufio.NewScanner(a); use(s.Err()); s = bufio.NewScanner(b); use(s.Err()) }":                                                                 0,
		"package p\nfunc f() { s := bufio.NewScanner(r); use(s.Err()); for s.Scan() {} }":                                                                                       1,
		"package p\nfunc f() error { s := bufio.NewScanner(r); for s.Scan() { if err := s.Err(); err != nil { return err } }; return nil }":                                     1,
		"package p\nfunc f() error { s := bufio.NewScanner(a); for s.Scan() {}; s = replacement; return s.Err() }":                                                              1,
		"package p\nfunc f() (result error) { for _, r := range inputs { s := bufio.NewScanner(r); if s.Scan() {}; result = errors.Join(result, s.Err()) }; return }":           0,
		"package p\nfunc f() error { for s := bufio.NewScanner(r); s.Scan(); { if err := s.Err(); err != nil { return err } }; return nil }":                                    1,
		"package p\nimport b \"bufio\"\nfunc f() { s := b.NewScanner(r); for s.Scan() {} }":                                                                                     1,
		"package p\nimport b \"bufio\"\nfunc f() error { s := b.NewScanner(r); for s.Scan() {}; return s.Err() }":                                                               0,
		"package p\nimport . \"bufio\"\nfunc f() { s := NewScanner(r); for s.Scan() {} }":                                                                                       1,
		"package p\nimport . \"bufio\"\nfunc f() error { s := NewScanner(r); for s.Scan() {}; return s.Err() }":                                                                 0,
		"package p\nimport bufio \"example.com/other\"\nfunc f() { s := bufio.NewScanner(r); for s.Scan() {} }":                                                                 0,
		"package p\nfunc f() { bufio := other; s := bufio.NewScanner(r); for s.Scan() {} }":                                                                                     0,
		"package p\nfunc f() { s := bufio.NewScanner(r); for s.Scan() {}; _ = s.Err() }":                                                                                        1,
		"package p\nfunc f() { s := bufio.NewScanner(r); for s.Scan() {}; var _ = s.Err() }":                                                                                    1,
		"package p\nfunc f() { s := bufio.NewScanner(r); defer s.Err(); for s.Scan() {} }":                                                                                      1,
		"package p\nfunc f() { s := bufio.NewScanner(r); for s.Scan() {}; go s.Err() }":                                                                                         1,
		"package p\nfunc f() { s := bufio.NewScanner(r); for s.Scan() {}; _, _ = s.Err(), 0 }":                                                                                  1,
		"package p\nfunc f() { s := bufio.NewScanner(r); for s.Scan() {}; _ = s.Err() != nil }":                                                                                 1,
		"package p\nfunc f() { s := bufio.NewScanner(r); for s.Scan() {}; _ = error((s.Err())) }":                                                                               1,
		"package p\nfunc f() error { s := bufio.NewScanner(r); for s.Scan() {}; return error(s.Err()) }":                                                                        0,
		"package p\nfunc f() bool { s := bufio.NewScanner(r); for s.Scan() {}; return !(s.Err() == nil) }":                                                                      0,
		"package p\nfunc f() { s := bufio.NewScanner(r); for s.Scan() {}; log(s.Err()) }":                                                                                       0,
		"package p\nfunc f() bool { s := bufio.NewScanner(r); for s.Scan() {}; _, ok := s.Err().(interface{ Timeout() bool }); return ok }":                                     0,
		"package p\nfunc f() { s := bufio.NewScanner(r); for s.Scan() {}; _, _ = s.Err().(interface{ Timeout() bool }) }":                                                       1,
		"package p\nfunc f() error { s := bufio.NewScanner(r); for { if !s.Scan() { return s.Err() }; use(s.Text()) } }":                                                        0,
		"package p\nfunc f() error { s := bufio.NewScanner(r); for { if !s.Scan() { if err := s.Err(); err != nil { return err }; break } }; return nil }":                      0,
		"package p\nfunc f() error { s := bufio.NewScanner(r); for i := 0; i < n; i++ { if !s.Scan() { return s.Err() } }; return nil }":                                        0,
		"package p\nfunc f() error { s := bufio.NewScanner(r); for { if !s.Scan() { return nil } } }":                                                                           1,
		"package p\nfunc f() error { s := bufio.NewScanner(r); for { if !s.Scan() { return s.Err() } }; for s.Scan() {}; return nil }":                                          1,
		"package p\nfunc f() (string, error) { s := bufio.NewScanner(r); if s.Scan() { return s.Text(), nil }; return \"\", s.Err() }":                                          1,
		"package p\nfunc f() (string, error) { s := bufio.NewScanner(r); if s.Scan() { use(s.Text()) }; return \"\", nil }":                                                     1,
		"package p\nfunc f() { s := bufio.NewScanner(r); for s.Scan() {}; _ = (s.Err()) }":                                                                                      1,
		"package p\nfunc f() error { s := bufio.NewScanner(r); for s.Scan() {}; return (s.Err()) }":                                                                             0,
		"package p\nfunc f() { s := bufio.NewScanner(r); for s.Scan() {}; s.Err() }":                                                                                            1,
		"package p\nfunc f() error { s := bufio.NewScanner(r); for s.Scan() {}; err := s.Err(); return err }":                                                                   0,
		"package p\nfunc f() bool { s := bufio.NewScanner(r); if !s.Scan() { return true }; for s.Scan() {}; return s.Err() == nil }":                                           1,
		"package p\nfunc f() error { s := bufio.NewScanner(r); if !s.Scan() { if err := s.Err(); err != nil { return err }; return io.EOF }; for s.Scan() {}; return s.Err() }": 0,
		"package p\nfunc f() error { s := bufio.NewScanner(r); for s.Scan() {}; if done { return nil }; return s.Err() }":                                                       1,
		"package p\nfunc f() error { s := bufio.NewScanner(r); for s.Scan() { if found { return nil } }; return s.Err() }":                                                      0,
		"package p\nfunc f() error { s := bufio.NewScanner(r); for s.Scan() {}; for _, s = range replacements {}; return s.Err() }":                                             1,
		"package p\nfunc f() { s := bufio.NewScanner(r); for s.Scan() {}; check := func() error { return s.Err() }; _ = check }":                                                1,
	} {
		if !strings.Contains(src, "import ") && !strings.Contains(src, "bufio := other") {
			src = strings.Replace(src, "package p\n", "package p\nimport \"bufio\"\n", 1)
		}
		violations, err := scannerErrViolations("control.go", []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		if len(violations) != want {
			t.Errorf("%q: got %v, want %d violations", src, violations, want)
		}
	}
}

func agenticWorkflowFrontmatterErrors(source []byte) error {
	parts := strings.SplitN(strings.ReplaceAll(string(source), "\r\n", "\n"), "---\n", 3)
	if len(parts) != 3 || parts[0] != "" {
		return fmt.Errorf("missing YAML frontmatter")
	}
	var frontmatter map[string]any
	if err := yaml.Unmarshal([]byte(parts[1]), &frontmatter); err != nil {
		return fmt.Errorf("decode frontmatter: %w", err)
	}
	var problems []string
	if frontmatter["strict"] != true {
		problems = append(problems, "strict: true")
	}
	if timeout, ok := frontmatter["timeout-minutes"].(int); !ok || timeout <= 0 {
		problems = append(problems, "a positive timeout-minutes")
	}
	if frontmatter["permissions"] == nil {
		problems = append(problems, "permissions")
	}
	if len(problems) != 0 {
		return fmt.Errorf("gh-aw frontmatter must declare %s", strings.Join(problems, ", "))
	}
	return nil
}

func TestReviewRuleAgenticWorkflowFrontmatter(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "workflows", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no gh-aw workflow sources found")
	}
	for _, file := range files {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := agenticWorkflowFrontmatterErrors(source); err != nil {
			t.Errorf("%s: %v", filepath.Base(file), err)
		}
	}
}

func TestReviewRuleAgenticWorkflowFrontmatterControls(t *testing.T) {
	const valid = "---\nstrict: true\ntimeout-minutes: 10\npermissions:\n  contents: read\n---\nbody\n"
	for source, want := range map[string]string{
		valid:                                   "",
		strings.ReplaceAll(valid, "\n", "\r\n"): "",
		strings.Replace(valid, "strict: true", "strict: false", 1):             "strict",
		strings.Replace(valid, "timeout-minutes: 10\n", "", 1):                 "timeout",
		strings.Replace(valid, "timeout-minutes: 10", "timeout-minutes: 0", 1): "timeout",
		strings.Replace(valid, "permissions:\n  contents: read\n", "", 1):      "permissions",
		"no frontmatter": "frontmatter",
	} {
		err := agenticWorkflowFrontmatterErrors([]byte(source))
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: got %v, want %q", source, err, want)
		}
	}
}

// lifecycleSleepViolations reports fixed delays (time.Sleep or a bare
// time.After receive) inside runner dispatch, lifecycle observer and
// trackLifecycle callbacks, whether written inline or named. Heartbeat timing
// varies with timer granularity, so these tests must wait on committed
// lifecycle events; simulated engine work belongs in engine methods.
func lifecycleSleepViolations(name string, src []byte) ([]string, int, error) {
	fileSet := token.NewFileSet()
	file, err := parser.ParseFile(fileSet, name, src, 0)
	if err != nil {
		return nil, 0, err
	}
	timeName := importName(file, "time")
	callbacks := lifecycleCallbacks(file)
	var violations []string
	for _, callback := range callbacks {
		ast.Inspect(callback, func(node ast.Node) bool {
			if timeName != "" && isFixedDelay(node, timeName) {
				violations = append(violations, fmt.Sprintf("%s:%d", name, fileSet.Position(node.Pos()).Line))
			}
			return true
		})
	}
	return violations, len(callbacks), nil
}

func importName(file *ast.File, importPath string) string {
	for _, spec := range file.Imports {
		if spec.Path.Value != `"`+importPath+`"` {
			continue
		}
		if spec.Name != nil {
			return spec.Name.Name
		}
		return path.Base(importPath)
	}
	return ""
}

func isPackageCall(expr ast.Expr, pkg, function string) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return false
	}
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != function {
		return false
	}
	ident, ok := selector.X.(*ast.Ident)
	return ok && ident.Name == pkg
}

// isFixedDelay matches time.Sleep and a time.After receive used as a
// statement. A select case on time.After is a deadline bound, not a delay,
// and is the CommClause's Comm rather than a statement in a body.
func isFixedDelay(node ast.Node, timeName string) bool {
	switch node := node.(type) {
	case *ast.CallExpr:
		return isPackageCall(node, timeName, "Sleep")
	case *ast.BlockStmt:
		return slices.ContainsFunc(node.List, func(stmt ast.Stmt) bool { return isAfterReceive(stmt, timeName) })
	case *ast.CommClause:
		return slices.ContainsFunc(node.Body, func(stmt ast.Stmt) bool { return isAfterReceive(stmt, timeName) })
	case *ast.CaseClause:
		return slices.ContainsFunc(node.Body, func(stmt ast.Stmt) bool { return isAfterReceive(stmt, timeName) })
	}
	return false
}

func isAfterReceive(stmt ast.Stmt, timeName string) bool {
	expr, ok := stmt.(*ast.ExprStmt)
	if !ok {
		return false
	}
	receive, ok := expr.X.(*ast.UnaryExpr)
	return ok && receive.Op == token.ARROW && isPackageCall(receive.X, timeName, "After")
}

func isLifecycleField(expr ast.Expr) bool {
	var name string
	switch expr := expr.(type) {
	case *ast.SelectorExpr:
		name = expr.Sel.Name
	case *ast.Ident:
		name = expr.Name
	}
	return name == "dispatch" || name == "lifecycleAppended"
}

// lifecycleCallbacks finds callbacks assigned to a dispatch or
// lifecycleAppended field (directly or in a keyed literal) or passed to
// trackLifecycle, resolving names to same-file function literals and
// declarations.
func lifecycleCallbacks(file *ast.File) []ast.Node {
	named := namedFunctions(file)
	var callbacks []ast.Node
	add := func(expr ast.Expr) {
		callbacks = append(callbacks, resolveCallback(expr, named)...)
	}
	ast.Inspect(file, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.AssignStmt:
			for i, target := range node.Lhs {
				if i < len(node.Rhs) && isLifecycleField(target) {
					add(node.Rhs[i])
				}
			}
		case *ast.KeyValueExpr:
			if isLifecycleField(node.Key) {
				add(node.Value)
			}
		case *ast.CallExpr:
			if function, ok := node.Fun.(*ast.Ident); ok && function.Name == "trackLifecycle" {
				for _, argument := range node.Args {
					add(argument)
				}
			}
		}
		return true
	})
	return callbacks
}

// resolveCallback returns every same-named binding for an identifier, since
// the rule does not track lexical scope; inspecting all is conservative.
func resolveCallback(expr ast.Expr, named map[string][]ast.Node) []ast.Node {
	switch expr := expr.(type) {
	case *ast.FuncLit:
		return []ast.Node{expr.Body}
	case *ast.Ident:
		return named[expr.Name]
	}
	return nil
}

// namedFunctions maps same-file function declarations and variables bound to
// function literals to their bodies.
func namedFunctions(file *ast.File) map[string][]ast.Node {
	named := map[string][]ast.Node{}
	ast.Inspect(file, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.FuncDecl:
			if node.Recv == nil && node.Body != nil {
				named[node.Name.Name] = append(named[node.Name.Name], node.Body)
			}
		case *ast.AssignStmt:
			bindFunctions(named, node.Lhs, node.Rhs)
		case *ast.ValueSpec:
			names := make([]ast.Expr, len(node.Names))
			for i, name := range node.Names {
				names[i] = name
			}
			bindFunctions(named, names, node.Values)
		}
		return true
	})
	return named
}

func bindFunctions(named map[string][]ast.Node, targets, values []ast.Expr) {
	for i, target := range targets {
		ident, ok := target.(*ast.Ident)
		if !ok || i >= len(values) {
			continue
		}
		if literal, ok := values[i].(*ast.FuncLit); ok {
			named[ident.Name] = append(named[ident.Name], literal.Body)
		}
	}
}

func TestReviewRuleLifecycleTestsWaitOnEvents(t *testing.T) {
	listing, err := exec.Command("git", "-C", "../..", "ls-files", "-z", "--", "internal/runnerunit/*_test.go").Output()
	if err != nil {
		t.Fatalf("list runner unit tests: %v", err)
	}
	callbacks := 0
	for name := range strings.SplitSeq(strings.TrimSuffix(string(listing), "\x00"), "\x00") {
		if name == "" {
			continue
		}
		source, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		violations, inspected, err := lifecycleSleepViolations(name, source)
		if err != nil {
			t.Fatal(err)
		}
		callbacks += inspected
		for _, violation := range violations {
			t.Errorf("%s: lifecycle test callback sleeps; wait on a committed lifecycle event (Service.lifecycleAppended) instead", violation)
		}
	}
	if callbacks == 0 {
		t.Fatal("no runner dispatch or trackLifecycle callbacks found; the rule inspected nothing")
	}
}

func TestReviewRuleLifecycleTestsWaitOnEventsControls(t *testing.T) {
	const header = "package p\nimport \"time\"\n"
	for src, want := range map[string]int{
		header + "func f(s *S) { s.dispatch = func() { time.Sleep(1) } }":                                                   1,
		"package p\nimport clock \"time\"\nfunc f(s *S) { s.dispatch = func() { clock.Sleep(1) } }":                         1,
		header + "func f() { trackLifecycle(c, r, 1, func() { if x { time.Sleep(1) } }) }":                                  1,
		header + "func f(s *S) { s.lifecycleAppended = func() { time.Sleep(1) } }":                                          1,
		header + "func f(s *S) { s.dispatch = func() { <-time.After(1) } }":                                                 1,
		header + "func f(s *S) { s.dispatch = func() { select { case <-c: <-time.After(1) } } }":                            1,
		header + "func f(s *S) { run := func() { time.Sleep(1) }; s.dispatch = run }":                                       1,
		header + "func run() { time.Sleep(1) }\nfunc f(s *S) { s.dispatch = run }":                                          1,
		header + "func f() { _ = &Service{dispatch: func() { time.Sleep(1) }} }":                                            1,
		header + "func f(s *S) { run := func() { time.Sleep(1) }; s.dispatch = run }\nfunc g() { run := func() {}; run() }": 1,
		header + "func f(s *S) { run := func() { time.Sleep(1) }; s.dispatch = run }\nfunc run() {}":                        1,
		header + "func f(s *S) { s.dispatch = func() { select { case <-c: case <-time.After(1): } } }":                      0,
		header + "func f(s *S) { s.other = func() { time.Sleep(1) } }":                                                      0,
		header + "func (e *E) Shutdown() { time.Sleep(1) }":                                                                 0,
		header + "func run() { time.Sleep(1) }\nfunc f(s *S) { s.other = run }":                                             0,
		"package p\nfunc f(s *S) { s.dispatch = func() { other.Sleep(1) } }":                                                0,
	} {
		violations, _, err := lifecycleSleepViolations("control.go", []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		if len(violations) != want {
			t.Errorf("%q: got %v, want %d violations", src, violations, want)
		}
	}
}

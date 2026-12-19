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
	"strconv"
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

// sleepSyncAllowlist records existing runnerunit sleeps that model elapsed
// engine work, age a journal past its orphan threshold, or pace
// deadline-bounded polling of another process; none assumes an event landed.
var sleepSyncAllowlist = map[string]int{
	"internal/runnerunit/budget_test.go: time.Sleep(e.delay)":                           1,
	"internal/runnerunit/budget_test.go: time.Sleep(e.drain)":                           1,
	"internal/runnerunit/lifecycle_process_test.go: time.Sleep(10 * time.Millisecond)":  1,
	"internal/runnerunit/lifecycle_process_test.go: time.Sleep(150 * time.Millisecond)": 1,
}

// importName returns the file's local name for a standard-library import.
func importName(file *ast.File, importPath string) string {
	for _, spec := range file.Imports {
		if path, err := strconv.Unquote(spec.Path.Value); err != nil || path != importPath {
			continue
		}
		if spec.Name != nil {
			return spec.Name.Name
		}
		return importPath
	}
	return ""
}

// markNonReferences records names that are not package-level references:
// selector fields, function declarations and composite-literal keys.
func markNonReferences(node ast.Node, skip map[*ast.Ident]bool) {
	switch node := node.(type) {
	case *ast.SelectorExpr:
		skip[node.Sel] = true
	case *ast.FuncDecl:
		skip[node.Name] = true
	case *ast.KeyValueExpr:
		if key, ok := node.Key.(*ast.Ident); ok {
			skip[key] = true
		}
	}
}

// packageReference returns which of names node references from the
// package imported as local. Unresolved identifiers (nil Obj) are
// package-level or imported names, so a shadowing local does not match.
func packageReference(node ast.Node, local string, skip map[*ast.Ident]bool, names []string) string {
	var ident *ast.Ident
	switch node := node.(type) {
	case *ast.SelectorExpr:
		if pkg, ok := node.X.(*ast.Ident); ok && local != "." && pkg.Name == local && pkg.Obj == nil {
			ident = node.Sel
		}
	case *ast.Ident:
		if local == "." && node.Obj == nil && !skip[node] {
			ident = node
		}
	}
	if ident != nil && slices.Contains(names, ident.Name) {
		return ident.Name
	}
	return ""
}

// packageReferences returns offsets of references to names in the standard
// package importPath, called or used as values, resolving import aliases, dot
// imports and local shadowing through parser scopes.
func packageReferences(name string, source []byte, importPath string, names ...string) (map[string][]int, error) {
	fileSet := token.NewFileSet()
	file, err := parser.ParseFile(fileSet, name, source, 0)
	if err != nil {
		return nil, err
	}
	local := importName(file, importPath)
	if local == "" || local == "_" {
		return nil, nil
	}
	skip, offsets := map[*ast.Ident]bool{}, map[string][]int{}
	// Inspect visits parents first, so a selector or key marks its child
	// identifier before that identifier is checked.
	ast.Inspect(file, func(node ast.Node) bool {
		markNonReferences(node, skip)
		if ref := packageReference(node, local, skip, names); ref != "" {
			offsets[ref] = append(offsets[ref], fileSet.Position(node.Pos()).Offset)
		}
		return true
	})
	return offsets, nil
}

func sleepReferences(name string, source []byte) ([]int, error) {
	offsets, err := packageReferences(name, source, "time", "Sleep")
	return offsets["Sleep"], err
}

// TestReviewRuleRunnerUnitTestsDoNotSleepToSynchronize keeps runner lifecycle
// and runner-adapter tests event-driven: a fixed sleep assumed a heartbeat
// would land and flaked on Windows timer granularity
// (TestSubmitRecordsOwnerLifecycle), and a sleeping grandchild assumed it
// would outlive its race-enabled parent's exit
// (TestCommandProvenanceVerifierBoundsOutputAndPipeDrain, #1295).
func TestReviewRuleRunnerUnitTestsDoNotSleepToSynchronize(t *testing.T) {
	found := map[string]int{}
	for _, scope := range []string{"internal/runnerunit/*_test.go", "cmd/waza/cmd_runner_adapter*_test.go"} {
		listing, err := exec.Command("git", "-C", "../..", "ls-files", "-z", "--", scope).Output()
		if err != nil {
			t.Fatalf("list %s: %v", scope, err)
		}
		inspected := 0
		for name := range strings.SplitSeq(strings.TrimSuffix(string(listing), "\x00"), "\x00") {
			if name == "" {
				continue
			}
			source, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(name)))
			if err != nil {
				t.Fatal(err)
			}
			offsets, err := sleepReferences(name, source)
			if err != nil {
				t.Fatal(err)
			}
			inspected++
			recordFindings(found, name, string(source), offsets)
		}
		if inspected == 0 {
			t.Fatalf("no tests match %s; the rule inspected nothing there", scope)
		}
	}
	checkFindingAllowlist(t, "wait on an observed event with a deadline instead of time.Sleep", found, sleepSyncAllowlist)
}

func TestReviewRuleSleepReferenceControls(t *testing.T) {
	for source, want := range map[string]int{
		"package p\nimport \"time\"\nfunc f() { sleep := time.Sleep; sleep(1) }":                                                   1,
		"package p\nimport \"time\"\nfunc f() { (time.Sleep)(1) }":                                                                 1,
		"package p\nimport . \"time\"\nvar sleep = Sleep":                                                                          1,
		"package p\nimport . \"time\"\ntype t struct{ Sleep int }\nfunc (t) Sleep() {}\nfunc f() { _ = t{Sleep: 1}; t{}.Sleep() }": 0,
		"package p\nimport \"time\"\nfunc f() { time.Sleep(time.Millisecond) }":                                                    1,
		"package p\nimport \"time\"\nfunc f() { go func() { time.Sleep(1) }() }":                                                   1,
		"package p\nimport clock \"time\"\nfunc f() { clock.Sleep(1) }":                                                            1,
		"package p\nimport . \"time\"\nfunc f() { Sleep(Millisecond) }":                                                            1,
		"package p\nimport `time`\nfunc f() { time.Sleep(1) }":                                                                     1,
		"package p\nimport \"time\"\nfunc f() { <-time.After(time.Millisecond) }":                                                  0,
		"package p\nimport \"time\"\ntype s struct{}\nfunc (s) Sleep(time.Duration) {}\nfunc f() { time := s{}; time.Sleep(1) }":   0,
		"package p\nimport time \"example.com/clock\"\nfunc f() { time.Sleep(1) }":                                                 0,
		"package p\nfunc Sleep(int) {}\nfunc f() { Sleep(1) }":                                                                     0,
	} {
		offsets, err := sleepReferences("control.go", []byte(source))
		if err != nil || len(offsets) != want {
			t.Errorf("sleepReferences(%q) = %v %v, want %d", source, offsets, err, want)
		}
	}
}

// TestReviewRuleMkdirTempFixturesUseBoundedRemoval keeps hand-allocated test
// fixtures on fixturedir.RemoveAll, which tolerates a transient external
// Windows holder that a bare os.RemoveAll turns into a failure (#1282). The
// scope is the package directory, so allocation helpers in another test file
// are covered.
func TestReviewRuleMkdirTempFixturesUseBoundedRemoval(t *testing.T) {
	listing, err := exec.Command("git", "-C", "../..", "ls-files", "-z", "--", "*_test.go").Output()
	if err != nil {
		t.Fatalf("list Go tests: %v", err)
	}
	type testFile struct {
		name, source string
		removals     []int
	}
	files, allocating, inspected := []testFile{}, map[string]bool{}, false
	for name := range strings.SplitSeq(strings.TrimSuffix(string(listing), "\x00"), "\x00") {
		if name == "" || slices.Contains(strings.Split(path.Dir(name), "/"), "testdata") {
			continue
		}
		source, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		removals, allocates, err := osFixtureReferences(name, source)
		if err != nil {
			t.Fatal(err)
		}
		allocating[path.Dir(name)] = allocating[path.Dir(name)] || allocates
		inspected = inspected || allocates
		files = append(files, testFile{name, string(source), removals})
	}
	if !inspected {
		t.Fatal("no os.MkdirTemp test fixtures found; the rule inspected nothing")
	}
	found := map[string]int{}
	for _, file := range files {
		if allocating[path.Dir(file.name)] {
			recordFindings(found, file.name, file.source, file.removals)
		}
	}
	checkFindingAllowlist(t, "remove os.MkdirTemp test fixtures with fixturedir.RemoveAll", found, rawRemovalAllowlist)
}

// rawRemovalAllowlist records raw os.RemoveAll calls that predate the rule in
// packages that allocate os.MkdirTemp fixtures: deliberate os.RemoveAll
// behavior checks and product-created directories. Shrink-only.
var rawRemovalAllowlist = map[string]int{
	".github/scripts/release_assets_workflow_test.go: if err := os.RemoveAll(artifact); err != nil {":                                                1,
	".github/scripts/release_assets_workflow_test.go: if err := os.RemoveAll(filepath.Join(dir, \"web\", \"dist\", \"assets\")); err != nil {":       1,
	".github/scripts/release_builder_test.go: t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(line)) })":                                            1,
	"cmd/waza/cmd_grade_program_context_test.go: require.NoError(t, os.RemoveAll(contextDir))":                                                       1,
	"cmd/waza/cmd_run_test.go: require.NoError(t, os.RemoveAll(junitPath))":                                                                          1,
	"cmd/waza/mcp_attempt_runtime_test.go: require.NoError(t, os.RemoveAll(filepath.Dir(leaked)), \"removing planted MCP residue beneath %s\", key)": 1,
	"cmd/waza/program_context_lock_windows_test.go: require.NoError(t, os.RemoveAll(dir))":                                                           1,
	"cmd/waza/program_context_lock_windows_test.go: require.True(t, deletionDenied(os.RemoveAll(dir)))":                                              1,
	"cmd/waza/program_context_lock_windows_test.go: {\"os.RemoveAll(dir)\", func() error { return os.RemoveAll(dir) }},":                             1,
	"cmd/waza/workspace_capture_precheck_test.go: t.Cleanup(func() { require.NoError(t, os.RemoveAll(run.WorkspaceDir)) })":                          1,
	"internal/execution/copilot_shutdown_admission_test.go: t.Cleanup(func() { require.NoError(t, os.RemoveAll(dir)) })":                             1,
	"internal/execution/engine_shutdown_test.go: _ = os.RemoveAll(wsDir)":                                                                            1,
	"internal/execution/workspace_precheck_test.go: require.NoError(t, os.RemoveAll(workspace))":                                                     1,
	"internal/execution/workspace_precheck_test.go: t.Cleanup(func() { require.NoError(t, os.RemoveAll(resp.WorkspaceDir)) })":                       1,
	"internal/execution/workspace_test.go: if err := os.RemoveAll(workspace); err != nil {":                                                          1,
	"internal/graders/program_context_file_test.go: t.Cleanup(func() { require.NoError(t, os.RemoveAll(dir+\".moved\")) })":                          1,
	"internal/graders/program_context_file_test.go: t.Cleanup(func() { require.NoError(t, os.RemoveAll(filepath.Dir(p))) })":                         1,
	"internal/nativesnapshot/capture_associations_test.go: require.NoError(t, os.RemoveAll(base))":                                                   1,
	"internal/nativesnapshot/slots_test.go: require.NoError(t, os.RemoveAll(f.base))":                                                                1,
}

func TestReviewRuleOSFixtureReferenceControls(t *testing.T) {
	for source, want := range map[string][2]int{
		"package p\nimport \"os\"\nfunc f() { d, _ := os.MkdirTemp(\"\", \"x\"); os.RemoveAll(d) }":                                       {1, 1},
		"package p\nimport \"os\"\nfunc b(d string) { defer os.RemoveAll(d) }":                                                            {1, 0},
		"package p\nimport \"os\"\nvar remove = os.RemoveAll":                                                                             {1, 0},
		"package p\nimport stdos \"os\"\nfunc f() { d, _ := stdos.MkdirTemp(\"\", \"x\"); stdos.RemoveAll(d) }":                           {1, 1},
		"package p\nimport . \"os\"\nfunc f() { d, _ := MkdirTemp(\"\", \"x\"); RemoveAll(d) }":                                           {1, 1},
		"package p\nimport \"os\"\ntype fs struct{}\nfunc (fs) RemoveAll(string) {}\nfunc f() { os := fs{}; os.RemoveAll(\"x\") }":        {0, 0},
		"package p\nimport . \"os\"\ntype s struct{ RemoveAll int }\nfunc f() { _ = s{RemoveAll: 1}; _ = s{}.RemoveAll }":                 {0, 0},
		"package p\nimport (\"os\"; \"example.com/fixturedir\")\nfunc f() { d, _ := os.MkdirTemp(\"\", \"x\"); fixturedir.RemoveAll(d) }": {0, 1},
		"package p\nimport os \"example.com/fs\"\nfunc f() { d, _ := os.MkdirTemp(\"\", \"x\"); os.RemoveAll(d) }":                        {0, 0},
	} {
		removals, allocates, err := osFixtureReferences("control_test.go", []byte(source))
		if err != nil || len(removals) != want[0] || allocates != (want[1] == 1) {
			t.Errorf("osFixtureReferences(%q) = %v %v %v, want %v", source, removals, allocates, err, want)
		}
	}
}

// osFixtureReferences returns os.RemoveAll reference offsets and whether the
// file references os.MkdirTemp.
func osFixtureReferences(name string, source []byte) ([]int, bool, error) {
	offsets, err := packageReferences(name, source, "os", "RemoveAll", "MkdirTemp")
	return offsets["RemoveAll"], len(offsets["MkdirTemp"]) > 0, err
}

// TestReviewRuleNativeWindowsTestsAdmitFreshCLIs keeps native Windows tests
// from timing the first launch of a freshly linked CLI. That launch stalled in
// cmd.Start for up to 31s on windows-latest and exhausted startup budgets
// (#1516); admitCompiledCLI runs it once under its own bound. The rule checks
// each path from a *_windows_test.go function to a `go build` exec: some
// function on it must admit the built binary before any other use. A build is
// admitted when the next reference to its `-o` binary or assigned result is an
// argument of an admitCompiledCLI statement in a block that encloses the build,
// and no closure holds the build without the admission. A `-o` binary that is
// referenced before the build, other than where it is assigned, fails closed,
// because an alias could launch it. It does not check launches inside a
// builder before it returns, launches in portable files, or calls through
// function values. It resolves a build argument only from a literal, a
// constant, or a variable declared in the same function that is never replaced
// except by appending to itself, following chains of these; it does not track
// mutation through pointers or callees. The binary is the identifier after the
// last `-o`; a slice that is appended to leaves it unresolved, which fails
// closed.
func TestReviewRuleNativeWindowsTestsAdmitFreshCLIs(t *testing.T) {
	listing, err := exec.Command("git", "-C", "../..", "ls-files", "-z", "--", "cmd/waza/*_test.go").Output()
	if err != nil {
		t.Fatalf("list cmd/waza tests: %v", err)
	}
	sources := map[string][]byte{}
	for name := range strings.SplitSeq(strings.TrimSuffix(string(listing), "\x00"), "\x00") {
		if name == "" || path.Dir(name) != "cmd/waza" {
			continue
		}
		source, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		sources[name] = source
	}
	findings, inspected, err := unadmittedWindowsCLIBuilds(sources)
	if err != nil {
		t.Fatal(err)
	}
	if inspected == 0 {
		t.Fatal("no Windows-only cmd/waza test reaches a go build; the rule inspected nothing")
	}
	for _, finding := range findings {
		t.Errorf("admit the freshly built CLI with admitCompiledCLI before its timed launch: %s", finding)
	}
}

func TestReviewRuleNativeWindowsAdmissionControls(t *testing.T) {
	const builder = "package p\nimport \"os/exec\"\nfunc buildCLI() string { b := \"x\"; exec.Command(\"go\", \"build\", \"-o\", b).Run(); return b }\n"
	const wrapper = builder + "func wrapCLI() string { return buildCLI() }\n"
	windowsCaller := func(body string) map[string]string {
		return map[string]string{"b_test.go": builder, "a_windows_test.go": "package p\nimport \"os/exec\"\nfunc TestX(c bool) { b := buildCLI(); " + body + " }"}
	}
	for _, control := range []struct {
		name      string
		sources   map[string]string
		want      []string
		inspected int
	}{
		{"unadmitted Windows builder", map[string]string{"a_windows_test.go": builder}, []string{"a_windows_test.go: buildCLI"}, 1},
		{"admitting Windows builder", map[string]string{"a_windows_test.go": strings.Replace(builder, "return b", "admitCompiledCLI(nil, b); return b", 1)}, nil, 1},
		{"Windows builder launches before admitting", map[string]string{"a_windows_test.go": strings.Replace(builder, "return b", "exec.Command(b).Run(); admitCompiledCLI(nil, b); return b", 1)}, []string{"a_windows_test.go: buildCLI"}, 1},
		{"Windows builder admits another value", map[string]string{"a_windows_test.go": strings.Replace(builder, "return b", "admitCompiledCLI(nil, \"\"); return b", 1)}, []string{"a_windows_test.go: buildCLI"}, 1},
		{"admitting builder with argument slice", map[string]string{"a_windows_test.go": "package p\nimport \"os/exec\"\nfunc buildCLI() string { b := \"x\"; args := []string{\"build\", \"-o\", b}; exec.Command(\"go\", args...).Run(); admitCompiledCLI(nil, b); return b }"}, nil, 1},
		{"appended argument slice", map[string]string{"a_windows_test.go": "package p\nimport \"os/exec\"\nfunc buildCLI() string { b := \"x\"; args := []string{\"build\", \"-o\", b}; args = append(args, \"-o\", \"y\"); exec.Command(\"go\", args...).Run(); admitCompiledCLI(nil, b); return b }"}, []string{"a_windows_test.go: buildCLI"}, 1},
		{"repeated output flag", map[string]string{"a_windows_test.go": strings.Replace(builder, "\"-o\", b).Run(); return b", "\"-o\", b, \"-o\", \"y\").Run(); admitCompiledCLI(nil, b); return b", 1)}, []string{"a_windows_test.go: buildCLI"}, 1},
		{"constant output flag", map[string]string{"a_windows_test.go": "package p\nimport \"os/exec\"\nconst outputFlag = \"-o\"\nfunc buildCLI() string { first, b := \"x\", \"y\"; exec.Command(\"go\", \"build\", \"-o\", first, outputFlag, b).Run(); admitCompiledCLI(nil, first); return b }"}, []string{"a_windows_test.go: buildCLI"}, 1},
		{"alias captured before build", map[string]string{"a_windows_test.go": strings.Replace(builder, "exec.Command(\"go\", \"build\", \"-o\", b).Run(); return b", "a := b; exec.Command(\"go\", \"build\", \"-o\", b).Run(); exec.Command(a).Run(); admitCompiledCLI(nil, b); return b", 1)}, []string{"a_windows_test.go: buildCLI"}, 1},
		{"output assigned before build", map[string]string{"a_windows_test.go": strings.Replace(builder, "exec.Command(\"go\", \"build\", \"-o\", b).Run(); return b", "b += \".exe\"; exec.Command(\"go\", \"build\", \"-o\", b).Run(); admitCompiledCLI(nil, b); return b", 1)}, nil, 1},
		{"var-declared result", map[string]string{"b_test.go": builder, "a_windows_test.go": "package p\nimport \"os/exec\"\nfunc TestX() { var b = buildCLI(); admitCompiledCLI(nil, b); exec.Command(b).Run() }"}, nil, 1},
		{"Windows caller of portable builder", map[string]string{"b_test.go": builder, "a_windows_test.go": "package p\nfunc TestX() { _ = buildCLI() }"}, []string{"a_windows_test.go: TestX"}, 1},
		{"Windows caller admits", map[string]string{"b_test.go": builder, "a_windows_test.go": "package p\nfunc TestX() { admitCompiledCLI(nil, buildCLI()) }"}, nil, 1},
		{"Windows caller admits before launch", windowsCaller("admitCompiledCLI(nil, b); exec.Command(b).Run()"), nil, 1},
		{"admission after launch", windowsCaller("exec.Command(b).Run(); admitCompiledCLI(nil, b)"), []string{"a_windows_test.go: TestX"}, 1},
		{"conditional admission", windowsCaller("if c { admitCompiledCLI(nil, b) }; exec.Command(b).Run()"), []string{"a_windows_test.go: TestX"}, 1},
		{"deferred admission", windowsCaller("defer admitCompiledCLI(nil, b); exec.Command(b).Run()"), []string{"a_windows_test.go: TestX"}, 1},
		{"admits another value", windowsCaller("admitCompiledCLI(nil, \"other\"); exec.Command(b).Run()"), []string{"a_windows_test.go: TestX"}, 1},
		{"alias used before admission", windowsCaller("a := b; exec.Command(a).Run(); admitCompiledCLI(nil, b)"), []string{"a_windows_test.go: TestX"}, 1},
		{"map key copy before admission", windowsCaller("for a := range map[string]bool{b: true} { exec.Command(a).Run() }; admitCompiledCLI(nil, b)"), []string{"a_windows_test.go: TestX"}, 1},
		{"build in a later closure", map[string]string{"b_test.go": builder, "a_windows_test.go": "package p\nfunc TestX() { var b string; f := func() { b = buildCLI() }; admitCompiledCLI(nil, b); f() }"}, []string{"a_windows_test.go: TestX"}, 1},
		{"unadmitted wrapper", map[string]string{"b_test.go": wrapper, "a_windows_test.go": "package p\nfunc TestX() { t.Run(\"x\", func() { wrapCLI() }) }"}, []string{"a_windows_test.go: TestX"}, 1},
		{"admitting wrapper", map[string]string{"b_test.go": strings.Replace(wrapper, "return buildCLI()", "b := buildCLI(); admitCompiledCLI(nil, b); return b", 1), "a_windows_test.go": "package p\nfunc TestX() { wrapCLI() }"}, nil, 1},
		{"portable caller", map[string]string{"b_test.go": builder + "func TestX() { buildCLI() }"}, nil, 0},
		{"go env is not a build", map[string]string{"a_windows_test.go": "package p\nimport \"os/exec\"\nfunc f() { exec.Command(\"go\", \"env\"); _ = \"build\" }"}, nil, 0},
		{"argument slice", map[string]string{"a_windows_test.go": "package p\nimport \"os/exec\"\nfunc f() { args := []string{\"build\", \"-o\", \"x\"}; args = append(args, \".\"); exec.CommandContext(nil, \"go\", args...) }"}, []string{"a_windows_test.go: f"}, 1},
		{"replaced argument slice", map[string]string{"a_windows_test.go": "package p\nimport \"os/exec\"\nfunc f() { args := []string{\"build\"}; args = []string{\"env\"}; exec.Command(\"go\", args...) }"}, nil, 0},
		{"element-replaced argument slice", map[string]string{"a_windows_test.go": "package p\nimport \"os/exec\"\nfunc f() { args := []string{\"build\"}; args[0] = \"env\"; exec.Command(\"go\", args...) }"}, nil, 0},
		{"redeclared argument slice", map[string]string{"a_windows_test.go": "package p\nimport \"os/exec\"\nfunc f() { args := []string{\"build\"}; args, n := []string{\"env\"}, 0; _ = n; exec.Command(\"go\", args...) }"}, nil, 0},
		{"package variable", map[string]string{"a_windows_test.go": "package p\nimport \"os/exec\"\nvar args = []string{\"build\"}\nfunc f() { exec.Command(\"go\", args...) }"}, nil, 0},
		{"constant subcommand", map[string]string{"a_windows_test.go": "package p\nimport \"os/exec\"\nconst sub = \"build\"\nfunc f() { exec.Command(\"go\", sub) }"}, []string{"a_windows_test.go: f"}, 1},
		{"constant go program", map[string]string{"a_windows_test.go": "package p\nimport \"os/exec\"\nconst tool = \"go\"\nfunc f() { exec.Command(tool, \"build\") }"}, []string{"a_windows_test.go: f"}, 1},
		{"constant and variable chain", map[string]string{"a_windows_test.go": "package p\nimport \"os/exec\"\nconst goTool = \"go\"\nconst buildTool = goTool\nfunc f() { sub := \"build\"; again := sub; exec.Command(buildTool, again) }"}, []string{"a_windows_test.go: f"}, 1},
		{"self-referential constant", map[string]string{"a_windows_test.go": "package p\nimport \"os/exec\"\nconst a = b\nconst b = a\nfunc f() { exec.Command(a, \"build\") }"}, nil, 0},
		{"aliased import", map[string]string{"a_windows_test.go": "package p\nimport run \"os/exec\"\nfunc f() { run.CommandContext(nil, `go`, `build`) }"}, []string{"a_windows_test.go: f"}, 1},
		{"dot import", map[string]string{"a_windows_test.go": "package p\nimport . \"os/exec\"\nfunc f() { Command(\"go\", \"build\") }"}, []string{"a_windows_test.go: f"}, 1},
		{"shadowed exec", map[string]string{"a_windows_test.go": "package p\nimport \"os/exec\"\ntype c struct{}\nfunc (c) Command(...string) {}\nfunc f() { exec := c{}; exec.Command(\"go\", \"build\") }"}, nil, 0},
		{"shadowed builder", map[string]string{"b_test.go": builder, "a_windows_test.go": "package p\nfunc f() { buildCLI := func() {}; buildCLI() }"}, nil, 0},
		{"no os/exec import", map[string]string{"a_windows_test.go": "package p\nfunc Command(...string) {}\nfunc f() { Command(\"go\", \"build\") }"}, nil, 0},
	} {
		sources := map[string][]byte{}
		for name, source := range control.sources {
			sources[name] = []byte(source)
		}
		findings, inspected, err := unadmittedWindowsCLIBuilds(sources)
		if err != nil || !slices.Equal(findings, control.want) || inspected != control.inspected {
			t.Errorf("%s: unadmittedWindowsCLIBuilds = %q %d %v, want %q %d", control.name, findings, inspected, err, control.want, control.inspected)
		}
	}
}

type cliBuildFunction struct {
	file, name               string
	builds, unadmittedBuild  bool
	calls                    []cliBuildCall
	reachesBuild, unadmitted bool
}

type cliBuildCall struct {
	name     string
	admitted bool
}

// unadmittedWindowsCLIBuilds returns "file: function" for each top-level
// function in a *_windows_test.go file that reaches an exec of "go" with a
// "build" argument, directly or through top-level helpers, when no function on
// that path admits the built binary before using it. It also counts the
// Windows-only functions that reach a build at all.
func unadmittedWindowsCLIBuilds(sources map[string][]byte) ([]string, int, error) {
	functions, err := cliBuildFunctions(sources)
	if err != nil {
		return nil, 0, err
	}
	propagateCLIBuilds(functions)
	var findings []string
	inspected := 0
	for _, function := range functions {
		if !strings.HasSuffix(function.file, "_windows_test.go") || !function.reachesBuild {
			continue
		}
		inspected++
		if function.unadmitted {
			findings = append(findings, function.file+": "+function.name)
		}
	}
	slices.Sort(findings)
	return findings, inspected, nil
}

func cliBuildFunctions(sources map[string][]byte) ([]*cliBuildFunction, error) {
	var functions []*cliBuildFunction
	for name, source := range sources {
		file, err := parser.ParseFile(token.NewFileSet(), name, source, 0)
		if err != nil {
			return nil, err
		}
		local := importName(file, "os/exec")
		if local != "" {
			local = path.Base(local)
		}
		for _, decl := range file.Decls {
			if declaration, ok := decl.(*ast.FuncDecl); ok && declaration.Recv == nil && declaration.Body != nil {
				functions = append(functions, inspectCLIBuildFunction(name, declaration, local))
			}
		}
	}
	return functions, nil
}

func inspectCLIBuildFunction(file string, declaration *ast.FuncDecl, local string) *cliBuildFunction {
	function := &cliBuildFunction{file: file, name: declaration.Name.Name}
	skip := map[*ast.Ident]bool{}
	arguments := newLocalArguments(declaration.Body)
	order := admissionOrder{results: map[ast.Expr]*ast.Ident{}, written: map[*ast.Ident]bool{}}
	var builds, calls []cliBuildSite
	ast.Inspect(declaration.Body, func(node ast.Node) bool {
		markNonReferences(node, skip)
		order.record(node)
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		if build, binary := goBuildCall(call, local, skip, arguments); build {
			builds = append(builds, cliBuildSite{call: call, binary: binary})
		}
		if callee, ok := call.Fun.(*ast.Ident); ok && (callee.Obj == nil || callee.Obj.Kind == ast.Fun) {
			calls = append(calls, cliBuildSite{call: call, binary: order.results[call], callee: callee.Name})
		}
		return true
	})
	for _, build := range builds {
		function.builds = true
		function.unadmittedBuild = function.unadmittedBuild || order.escapes(build) || !order.admitted(build)
	}
	for _, call := range calls {
		function.calls = append(function.calls, cliBuildCall{call.callee, order.admitted(call)})
	}
	return function
}

// cliBuildSite is a go build exec or a call to a top-level function, with the
// identifier holding the binary it produced: the -o argument or the assigned
// result.
type cliBuildSite struct {
	call   *ast.CallExpr
	binary *ast.Ident
	callee string
}

// admissionOrder holds what one function body needs to decide whether a build
// site is admitted before any other use of its binary.
type admissionOrder struct {
	references []*ast.Ident
	results    map[ast.Expr]*ast.Ident
	// written holds identifiers that are declared or assigned, not read.
	written    map[*ast.Ident]bool
	admissions []admissionStatement
	closures   []*ast.FuncLit
}

type admissionStatement struct {
	call  *ast.CallExpr
	block *ast.BlockStmt
}

func (order *admissionOrder) record(node ast.Node) {
	switch node := node.(type) {
	case *ast.Ident:
		order.references = append(order.references, node)
	case *ast.FuncLit:
		order.closures = append(order.closures, node)
	case *ast.AssignStmt:
		names := make([]*ast.Ident, len(node.Lhs))
		for i, left := range node.Lhs {
			names[i], _ = left.(*ast.Ident)
		}
		order.declare(names, node.Rhs)
	case *ast.ValueSpec:
		order.declare(node.Names, node.Values)
	case *ast.BlockStmt:
		for _, statement := range node.List {
			if call := admissionCall(statement); call != nil {
				order.admissions = append(order.admissions, admissionStatement{call, node})
			}
		}
	}
}

// declare records assigned names, and the name that receives each value. A
// multi-value call is bound to its first name.
func (order *admissionOrder) declare(names []*ast.Ident, values []ast.Expr) {
	for i, name := range names {
		if name != nil {
			order.written[name] = true
		}
		if i < len(values) {
			order.results[values[i]] = name
		}
	}
}

// escapes reports whether a build's -o binary is referenced before the build,
// other than where it is assigned or passed as the output, so an alias could
// launch the fresh binary before admission.
func (order admissionOrder) escapes(site cliBuildSite) bool {
	return site.binary != nil && site.binary.Obj != nil && slices.ContainsFunc(order.references, func(reference *ast.Ident) bool {
		return reference.Obj == site.binary.Obj && reference.Pos() < site.call.End() && reference != site.binary && !order.written[reference]
	})
}

// admissionCall returns the admitCompiledCLI call of an expression statement.
// Deferred, goroutine and nested calls are not admissions.
func admissionCall(statement ast.Stmt) *ast.CallExpr {
	expression, ok := statement.(*ast.ExprStmt)
	if !ok {
		return nil
	}
	call, ok := expression.X.(*ast.CallExpr)
	if !ok {
		return nil
	}
	callee, ok := call.Fun.(*ast.Ident)
	if !ok || callee.Name != "admitCompiledCLI" || (callee.Obj != nil && callee.Obj.Kind != ast.Fun) {
		return nil
	}
	return call
}

// admitted reports whether an admission statement takes the site's call, or
// the next reference to its binary, as a direct argument. The statement must
// be in a block enclosing the site and outside no closure that holds the site.
func (order admissionOrder) admitted(site cliBuildSite) bool {
	next := order.nextReference(site)
	return slices.ContainsFunc(order.admissions, func(admission admissionStatement) bool {
		argument := slices.Contains(admission.call.Args, ast.Expr(site.call)) ||
			next != nil && slices.Contains(admission.call.Args, ast.Expr(next))
		return argument && within(admission.block, site.call) && !slices.ContainsFunc(order.closures, func(closure *ast.FuncLit) bool {
			return within(closure, site.call) && !within(closure, admission.call)
		})
	})
}

func (order admissionOrder) nextReference(site cliBuildSite) *ast.Ident {
	if site.binary == nil || site.binary.Obj == nil {
		return nil
	}
	var next *ast.Ident
	for _, reference := range order.references {
		if reference.Obj == site.binary.Obj && reference.Pos() > site.call.End() && (next == nil || reference.Pos() < next.Pos()) {
			next = reference
		}
	}
	return next
}

func within(outer, inner ast.Node) bool {
	return outer.Pos() <= inner.Pos() && inner.End() <= outer.End()
}

// propagateCLIBuilds marks functions that reach a go build through top-level
// calls, and those that reach one with no admission on the path.
func propagateCLIBuilds(functions []*cliBuildFunction) {
	byName := map[string][]*cliBuildFunction{}
	for _, function := range functions {
		byName[function.name] = append(byName[function.name], function)
	}
	reaches := func(callee string, unadmitted bool) bool {
		return slices.ContainsFunc(byName[callee], func(function *cliBuildFunction) bool {
			return function.reachesBuild && (!unadmitted || function.unadmitted)
		})
	}
	for changed := true; changed; {
		changed = false
		for _, function := range functions {
			reachesBuild, unadmitted := function.builds, function.unadmittedBuild
			for _, call := range function.calls {
				reachesBuild = reachesBuild || reaches(call.name, false)
				unadmitted = unadmitted || !call.admitted && reaches(call.name, true)
			}
			changed = changed || reachesBuild != function.reachesBuild || unadmitted != function.unadmitted
			function.reachesBuild, function.unadmitted = reachesBuild, unadmitted
		}
	}
}

// goBuildCall reports whether call is an os/exec Command or CommandContext call
// of "go" whose first argument is "build", resolving aliases, dot imports,
// shadowing, and arguments through localArguments. It also returns the
// identifier after the last "-o", or nil when that is not an identifier or the
// argument slice is later appended to.
func goBuildCall(call *ast.CallExpr, local string, skip map[*ast.Ident]bool, arguments localArguments) (bool, *ast.Ident) {
	index := 0
	switch packageReference(call.Fun, local, skip, []string{"Command", "CommandContext"}) {
	case "":
		return false, nil
	case "CommandContext":
		index = 1
	}
	if len(call.Args) <= index+1 || stringLiteral(arguments.value(call.Args[index])) != "go" {
		return false, nil
	}
	elements, appended := call.Args[index+1:], false
	if slice, ok := arguments.value(elements[0]).(*ast.CompositeLit); ok {
		ident, _ := elements[0].(*ast.Ident)
		elements, appended = slice.Elts, ident != nil && arguments.appended[ident.Obj]
	}
	if len(elements) == 0 || stringLiteral(arguments.value(elements[0])) != "build" {
		return false, nil
	}
	for i := len(elements) - 2; i >= 1 && !appended; i-- {
		if stringLiteral(arguments.value(elements[i])) == "-o" {
			binary, _ := elements[i+1].(*ast.Ident)
			return true, binary
		}
	}
	return true, nil
}

// localArguments resolves argument identifiers in one function body. A
// variable is replaced when it is reassigned, element-assigned or redeclared,
// other than by appending to itself; replaced variables stay unresolved.
type localArguments struct {
	body *ast.BlockStmt
	// replaced and appended are keyed by identifier Obj values.
	replaced, appended map[any]bool
}

func newLocalArguments(body *ast.BlockStmt) localArguments {
	replaced, appended := map[any]bool{}, map[any]bool{}
	ast.Inspect(body, func(node ast.Node) bool {
		if assign, ok := node.(*ast.AssignStmt); ok {
			for i, left := range assign.Lhs {
				if name := assignedIdent(left); name != nil && name.Obj != nil && name.Obj.Decl != assign {
					if appendsToItself(assign, i, name) {
						appended[name.Obj] = true
					} else {
						replaced[name.Obj] = true
					}
				}
			}
		}
		return true
	})
	return localArguments{body, replaced, appended}
}

func assignedIdent(left ast.Expr) *ast.Ident {
	if index, ok := left.(*ast.IndexExpr); ok {
		left = index.X
	}
	ident, _ := left.(*ast.Ident)
	return ident
}

func appendsToItself(assign *ast.AssignStmt, i int, name *ast.Ident) bool {
	if assign.Lhs[i] != name || len(assign.Rhs) != len(assign.Lhs) {
		return false
	}
	call, ok := assign.Rhs[i].(*ast.CallExpr)
	if !ok || len(call.Args) == 0 {
		return false
	}
	fun, isIdent := call.Fun.(*ast.Ident)
	first, firstIdent := call.Args[0].(*ast.Ident)
	return isIdent && fun.Name == "append" && fun.Obj == nil && firstIdent && first.Obj == name.Obj
}

// value resolves a constant or an unreplaced variable declared in the body to
// its declared value, following chains of such identifiers.
func (arguments localArguments) value(expr ast.Expr) ast.Expr {
	for seen := map[any]bool{}; ; {
		ident, ok := expr.(*ast.Ident)
		if !ok || ident.Obj == nil || seen[ident.Obj] {
			return expr
		}
		seen[ident.Obj] = true
		declaration, isNode := ident.Obj.Decl.(ast.Node)
		inBody := isNode && declaration.Pos() >= arguments.body.Pos() && declaration.End() <= arguments.body.End()
		if ident.Obj.Kind != ast.Con && (ident.Obj.Kind != ast.Var || !inBody || arguments.replaced[ident.Obj]) {
			return expr
		}
		expr = declaredValue(ident)
	}
}

// declaredValue returns the value an identifier was declared with in the same
// file, or the identifier itself when the declaration has no matching value.
func declaredValue(ident *ast.Ident) ast.Expr {
	var names []*ast.Ident
	var values []ast.Expr
	switch declaration := ident.Obj.Decl.(type) {
	case *ast.AssignStmt:
		for _, left := range declaration.Lhs {
			name, _ := left.(*ast.Ident)
			names = append(names, name)
		}
		values = declaration.Rhs
	case *ast.ValueSpec:
		names, values = declaration.Names, declaration.Values
	}
	for i, name := range names {
		if name != nil && name.Obj == ident.Obj && len(names) == len(values) {
			return values[i]
		}
	}
	return ident
}

func stringLiteral(expr ast.Expr) string {
	literal, ok := expr.(*ast.BasicLit)
	if !ok || literal.Kind != token.STRING {
		return ""
	}
	value, err := strconv.Unquote(literal.Value)
	if err != nil {
		return ""
	}
	return value
}

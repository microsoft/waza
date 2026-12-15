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
	for _, decl := range file.Decls {
		function, ok := decl.(*ast.FuncDecl)
		if !ok || function.Body == nil {
			continue
		}
		for range uncheckedScanners(function.Body, binding) {
			violations = append(violations, name+":"+function.Name.Name)
		}
	}
	return violations, nil
}

// uncheckedScanners returns one entry per scanner allocation without an Err()
// call after its last scanning loop and before the binding is reassigned.
func uncheckedScanners(body *ast.BlockStmt, binding func(*ast.Ident) types.Object) []types.Object {
	uses := &scannerUses{binding: binding, allocations: map[types.Object][]token.Pos{}, assignments: map[types.Object][]token.Pos{}, checks: map[types.Object][]token.Pos{}, scans: map[types.Object][]scanUse{}}
	ast.Inspect(body, uses.visit)
	var unchecked []types.Object
	for scanner, starts := range uses.allocations {
		for _, start := range starts {
			end := body.End()
			for _, assigned := range uses.assignments[scanner] {
				if assigned > start && assigned < end {
					end = assigned
				}
			}
			if !checkedAfterLastScan(start, end, uses.scans[scanner], uses.checks[scanner]) {
				unchecked = append(unchecked, scanner)
			}
		}
	}
	return unchecked
}

type scannerUses struct {
	binding                          func(*ast.Ident) types.Object
	allocations, assignments, checks map[types.Object][]token.Pos
	scans                            map[types.Object][]scanUse
	stack                            []ast.Node
}

// scanUse is a Scan() call and its enclosing loops, innermost first.
type scanUse struct {
	pos   token.Pos
	loops []ast.Node
}

// endAfter returns the end of the outermost enclosing loop that starts after
// the allocation, so a loop that allocates a scanner per iteration does not
// count as that scanner's scanning loop.
func (s scanUse) endAfter(start token.Pos) token.Pos {
	end := s.pos
	for _, loop := range s.loops {
		if loop.Pos() > start {
			end = loop.End()
		}
	}
	return end
}

func (u *scannerUses) visit(node ast.Node) bool {
	if node == nil {
		u.stack = u.stack[:len(u.stack)-1]
		return true
	}
	u.stack = append(u.stack, node)
	switch node := node.(type) {
	case *ast.AssignStmt:
		for _, lhs := range node.Lhs {
			if ident, ok := lhs.(*ast.Ident); ok && u.binding(ident) != nil {
				u.assignments[u.binding(ident)] = append(u.assignments[u.binding(ident)], ident.Pos())
			}
		}
		recordScanners(u.allocations, u.binding, node.Lhs, node.Rhs)
	case *ast.ValueSpec:
		names := make([]ast.Expr, len(node.Names))
		for i, ident := range node.Names {
			names[i] = ident
		}
		recordScanners(u.allocations, u.binding, names, node.Values)
	case *ast.CallExpr:
		u.recordCall(node)
	}
	return true
}

func (u *scannerUses) recordCall(call *ast.CallExpr) {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return
	}
	ident, ok := selector.X.(*ast.Ident)
	if !ok || u.binding(ident) == nil {
		return
	}
	switch object := u.binding(ident); selector.Sel.Name {
	case "Err":
		u.checks[object] = append(u.checks[object], call.Pos())
	case "Scan":
		u.scans[object] = append(u.scans[object], scanUse{pos: call.Pos(), loops: u.enclosingLoops()})
	}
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

func checkedAfterLastScan(start, end token.Pos, scans []scanUse, checks []token.Pos) bool {
	last := start
	for _, scan := range scans {
		if scan.pos > start && scan.pos < end {
			last = max(last, scan.endAfter(start))
		}
	}
	return slices.ContainsFunc(checks, func(check token.Pos) bool { return last < check && check < end })
}

type offlineImporter struct{}

func (offlineImporter) Import(path string) (*types.Package, error) {
	return nil, fmt.Errorf("review rules do not load package %s", path)
}

func recordScanners(allocations map[types.Object][]token.Pos, binding func(*ast.Ident) types.Object, names, values []ast.Expr) {
	for i, value := range values {
		call, ok := value.(*ast.CallExpr)
		if !ok || i >= len(names) {
			continue
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || selector.Sel.Name != "NewScanner" {
			continue
		}
		if pkg, ok := selector.X.(*ast.Ident); ok && pkg.Name == "bufio" {
			if ident, ok := names[i].(*ast.Ident); ok && binding(ident) != nil {
				allocations[binding(ident)] = append(allocations[binding(ident)], call.Pos())
			}
		}
	}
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
		"package p\nfunc f() { s := bufio.NewScanner(r); for s.Scan() {} }":                                                                                           1,
		"package p\nfunc f() error { s := bufio.NewScanner(r); for s.Scan() {}; return s.Err() }":                                                                     0,
		"package p\nfunc f() { var s = bufio.NewScanner(r); _ = s }":                                                                                                  1,
		"package p\nfunc f() { s := other.NewScanner(r); _ = s }":                                                                                                     0,
		"package p\nfunc f() { s := bufio.NewScanner(a); for s.Scan() {}; func() { s := bufio.NewScanner(b); _ = s.Err() }() }":                                       1,
		"package p\nfunc f() { s := bufio.NewScanner(a); _ = s.Err(); s = bufio.NewScanner(b); for s.Scan() {} }":                                                     1,
		"package p\nfunc f() { s := bufio.NewScanner(a); _ = s.Err(); s = bufio.NewScanner(b); _ = s.Err() }":                                                         0,
		"package p\nfunc f() { s := bufio.NewScanner(r); _ = s.Err(); for s.Scan() {} }":                                                                              1,
		"package p\nfunc f() error { s := bufio.NewScanner(r); for s.Scan() { if err := s.Err(); err != nil { return err } }; return nil }":                           1,
		"package p\nfunc f() error { s := bufio.NewScanner(a); for s.Scan() {}; s = replacement; return s.Err() }":                                                    1,
		"package p\nfunc f() (result error) { for _, r := range inputs { s := bufio.NewScanner(r); if s.Scan() {}; result = errors.Join(result, s.Err()) }; return }": 0,
	} {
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

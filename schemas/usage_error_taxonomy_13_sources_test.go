package schemas_test

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/microsoft/waza/schemas"
)

// taxonomy13PendingSources lists the taxonomy 1.3 codes whose CLI change has
// not landed, so their sources may still name identifiers that no package
// declares yet. The change that implements a code removes it here.
var taxonomy13PendingSources = map[string]string{
	"run_copilot_first_event_timeout":     "#1636",
	"run_task_timed_out":                  "#1636",
	"run_tool_policy_denied":              "#1636",
	"run_discovery_incomplete":            "#1636",
	"run_skill_not_found":                 "#1636",
	"assure_calibrate_output_unsupported": "#1633",
	"compare_policy_with_result_files":    "#1633",
	"new_eval_invalid_options":            "#1635",
	"new_eval_skill_unavailable":          "#1635",
	"new_eval_skill_invalid":              "#1635",
	"new_eval_output_write_failed":        "#1635",
	"grade_spec_not_found":                "#1635",
	"grade_spec_invalid":                  "#1635",
	"grade_task_unavailable":              "#1635",
	"grade_unsupported_mode":              "#1635",
	"grade_workspace_invalid":             "#1635",
	"grade_results_unreadable":            "#1635",
	"grade_results_invalid":               "#1635",
	"grade_results_no_matching_runs":      "#1635",
	"grade_evidence_invalid":              "#1635",
	"quality_invalid_options":             "#1635",
	"quality_skill_unavailable":           "#1635",
	"quality_skill_invalid":               "#1635",
	"quality_judge_response_invalid":      "#1635",
	"adversarial_config_invalid":          "#1635",
	"adversarial_spec_not_found":          "#1635",
	"adversarial_spec_invalid":            "#1635",
	"adversarial_skill_unavailable":       "#1635",
	"adversarial_output_write_failed":     "#1635",
	"run_cwd_unavailable":                 "#1636",
	"check_invalid_options":               "#1634",
	"check_cwd_unavailable":               "#1634",
	"check_skill_not_found":               "#1634",
	"check_skill_invalid":                 "#1634",
	"check_output_write_failed":           "#1634",
	"coverage_invalid_options":            "#1634",
	"coverage_cwd_unavailable":            "#1634",
	"coverage_root_invalid":               "#1634",
	"coverage_no_skills":                  "#1634",
	"coverage_output_write_failed":        "#1634",
	"spec_invalid_options":                "#1634",
	"spec_judge_model_missing":            "#1634",
	"spec_cwd_unavailable":                "#1634",
	"spec_skill_not_found":                "#1634",
	"spec_skill_ambiguous":                "#1634",
	"spec_skill_invalid":                  "#1634",
	"spec_eval_not_found":                 "#1634",
	"spec_tasks_missing":                  "#1634",
	"spec_task_invalid":                   "#1634",
	"spec_dataset_invalid":                "#1634",
	"spec_output_write_failed":            "#1634",
	"tokens_invalid_options":              "#1634",
	"tokens_cwd_unavailable":              "#1634",
	"tokens_path_not_found":               "#1634",
	"tokens_skill_not_found":              "#1634",
	"tokens_limits_config_invalid":        "#1634",
	"tokens_compare_not_git":              "#1634",
	"tokens_output_write_failed":          "#1634",
}

// taxonomy13ProseSources lists the codes whose source describes a mechanism
// rather than naming a Go identifier, with the reason. Every other source must
// name at least one identifier.
var taxonomy13ProseSources = map[string]string{
	"cli_unknown_command":     "a dispatch condition across Cobra lookup paths, not one Go identifier",
	"coverage_config_invalid": "names the project-config load sentinel that #1687 adds",
	"tokens_config_invalid":   "names the project-config load sentinel that #1687 adds",
}

// sourceExternalSymbols are the identifiers outside this module that a source
// may name. A source naming any other symbol of these packages fails.
var sourceExternalSymbols = map[string]bool{
	"exec.ErrNotFound": true, "exec.ExitError": true, "filepath.ErrBadPattern": true,
	"fs.ErrExist": true, "fs.ErrNotExist": true, "fs.ErrPermission": true, "fs.PathError": true,
	"pflag.InvalidSyntaxError": true, "pflag.InvalidValueError": true, "pflag.NotExistError": true,
	"pflag.ValueRequiredError": true, "cobra.Command.ValidateRequiredFlags": true,
	"cobra.Command.ValidateFlagGroups": true,
}

func externalQualifier(qualifier string) bool {
	for symbol := range sourceExternalSymbols {
		if strings.HasPrefix(symbol, qualifier+".") {
			return true
		}
	}
	return false
}

var (
	qualifiedMethodIdent   = regexp.MustCompile(`\b([a-z]\w*)\.([A-Z]\w*)\.([A-Z]\w*)`)
	qualifiedSourceIdent   = regexp.MustCompile(`(\*?)\b([a-z]\w*)\.([A-Z]\w*)`)
	compositeFieldIdent    = regexp.MustCompile(`\b([a-z]\w*)\.[A-Z]\w*\{\w+:\s*([A-Z]\w*)\}`)
	methodSourceIdent      = regexp.MustCompile(`(?:^|[^.\w*])([A-Z]\w*)\.([A-Z]\w*)`)
	unqualifiedSourceIdent = regexp.MustCompile(`(\*?)\b([a-z]\w*[A-Z]\w*)\b|(\*)\b([A-Z]\w*)\b`)
)

// sourceIdent is one Go identifier a source names. recv names the type of a
// method reference; pointer marks a *Type reference.
type sourceIdent struct {
	pointer               bool
	qualifier, recv, name string
}

func (id sourceIdent) String() string {
	name := id.name
	if id.recv != "" {
		name = id.recv + "." + name
	}
	if id.qualifier != "" {
		name = id.qualifier + "." + name
	}
	if id.pointer {
		name = "*" + name
	}
	return name
}

// sourceIdents returns the Go identifiers a source value names: qualified
// pkg.Type.Method and pkg.Name references, the constant in a
// pkg.Type{Field: Const} literal, Type.Method references, unqualified camelCase names and unqualified *Type
// references. A leading * names a type.
func sourceIdents(value string) []sourceIdent {
	var idents []sourceIdent
	for _, m := range qualifiedMethodIdent.FindAllStringSubmatch(value, -1) {
		idents = append(idents, sourceIdent{qualifier: m[1], recv: m[2], name: m[3]})
	}
	value = qualifiedMethodIdent.ReplaceAllString(value, "")
	for _, m := range compositeFieldIdent.FindAllStringSubmatch(value, -1) {
		idents = append(idents, sourceIdent{qualifier: m[1], name: m[2]})
	}
	for _, m := range qualifiedSourceIdent.FindAllStringSubmatch(value, -1) {
		idents = append(idents, sourceIdent{pointer: m[1] == "*", qualifier: m[2], name: m[3]})
	}
	for _, m := range methodSourceIdent.FindAllStringSubmatch(value, -1) {
		idents = append(idents, sourceIdent{recv: m[1], name: m[2]})
	}
	rest := methodSourceIdent.ReplaceAllString(qualifiedSourceIdent.ReplaceAllString(value, ""), "")
	for _, m := range unqualifiedSourceIdent.FindAllStringSubmatch(rest, -1) {
		if m[4] != "" {
			idents = append(idents, sourceIdent{pointer: true, name: m[4]})
			continue
		}
		idents = append(idents, sourceIdent{pointer: m[1] == "*", name: m[2]})
	}
	return idents
}

// Every taxonomy 1.3 source names identifiers its package declares, so the
// contract cannot describe a boundary the CLI does not have. A code whose CLI
// change has not landed is listed in taxonomy13PendingSources, and stays
// listed only while its source still names an undeclared identifier.
func TestUsageErrorTaxonomy13SourcesNameDeclaredIdentifiers(t *testing.T) {
	var doc struct {
		Entries []struct {
			ErrorCode string `json:"error_code"`
			Source    struct{ Value, Package string }
		}
	}
	require.NoError(t, json.Unmarshal([]byte(schemas.UsageErrorTelemetryTaxonomy13JSON), &doc))
	packages := modulePackages(t)
	codes := map[string]bool{}
	for _, e := range doc.Entries {
		codes[e.ErrorCode] = true
		own, ok := strings.CutPrefix(e.Source.Package, "github.com/microsoft/waza/")
		require.True(t, ok, "%s names a package in this module", e.ErrorCode)
		idents := sourceIdents(e.Source.Value)
		if reason, prose := taxonomy13ProseSources[e.ErrorCode]; prose {
			assert.Empty(t, idents, "%s names an identifier; remove it from taxonomy13ProseSources (%s)", e.ErrorCode, reason)
			continue
		}
		if !assert.NotEmpty(t, idents, "%s source names no Go identifier", e.ErrorCode) {
			continue
		}
		var missing []string
		for _, id := range idents {
			if !sourceIdentDeclared(t, packages, own, id) {
				missing = append(missing, id.String())
			}
		}
		if issue, pending := taxonomy13PendingSources[e.ErrorCode]; pending {
			assert.NotEmpty(t, missing, "%s names only declared identifiers; remove it from taxonomy13PendingSources (%s)", e.ErrorCode, issue)
			continue
		}
		assert.Empty(t, missing, "%s names identifiers its package does not declare", e.ErrorCode)
	}
	for code := range taxonomy13PendingSources {
		require.True(t, codes[code], "pending source %s is a taxonomy 1.3 code", code)
	}
	for code := range taxonomy13ProseSources {
		require.True(t, codes[code], "prose source %s is a taxonomy 1.3 code", code)
	}
}

// The resolver accepts every source form the taxonomy uses and rejects a
// near miss of each, so the check above cannot pass vacuously.
func TestUsageErrorTaxonomy13SourceResolver(t *testing.T) {
	packages := modulePackages(t)
	for value, want := range map[string]bool{
		"*execution.CopilotFailure{Code: CodeSend}":    true,
		"*execution.CopilotFailure{Code: CodeMissing}": false,
		"*execution.CopilotFailure":                    true,
		"*execution.CopilotFailureMissing":             false,
		"*execution.CodeSend":                          false,
		"CopilotEngine.Execute":                        true,
		"CopilotEngine.ExecuteMissing":                 false,
		"newCopilotFailure":                            false,
		"copilotFailure":                               true,
		"fs.ErrPermission under the file read":         true,
		"fs.ErrPermissionDenied":                       false,
		"*pflag.NotExistError":                         true,
		"cobra.Command.ValidateRequiredFlags":          true,
		"cobra.Command.ValidateRequiredFlagsMissing":   false,
		"cobra.Command.Execute":                        false,
		"Command.ValidateRequiredFlags":                false,
		"execution.CopilotEngine.Execute":              true,
		"execution.CopilotEngine.ExecuteMissing":       false,
	} {
		idents := sourceIdents(value)
		require.NotEmpty(t, idents, value)
		all := true
		for _, id := range idents {
			all = all && sourceIdentDeclared(t, packages, "internal/execution", id)
		}
		require.Equal(t, want, all, value)
	}
}

func sourceIdentDeclared(t *testing.T, packages map[string][]string, own string, id sourceIdent) bool {
	t.Helper()
	if externalQualifier(id.qualifier) {
		return sourceExternalSymbols[strings.TrimPrefix(id.String(), "*")]
	}
	dirs := []string{filepath.Join("..", filepath.FromSlash(own))}
	if id.qualifier != "" {
		dirs = packages[id.qualifier]
		require.NotEmpty(t, dirs, "package %s exists", id.qualifier)
	}
	return declaresIdent(t, dirs, id)
}

// modulePackages maps each Go package name in this module to its directories.
func modulePackages(t *testing.T) map[string][]string {
	t.Helper()
	packages := map[string][]string{}
	require.NoError(t, filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch name := d.Name(); {
			case path != ".." && strings.HasPrefix(name, "."), name == "node_modules", name == "testdata", name == "web", name == "site":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.PackageClauseOnly)
		if err != nil {
			return err
		}
		dir := filepath.Dir(path)
		if dirs := packages[file.Name.Name]; len(dirs) == 0 || dirs[len(dirs)-1] != dir {
			packages[file.Name.Name] = append(dirs, dir)
		}
		return nil
	}))
	return packages
}

// declaresIdent reports whether any of dirs declares id at package level. A
// pointer reference must name a type, and a method reference a method on recv.
func declaresIdent(t *testing.T, dirs []string, id sourceIdent) bool {
	t.Helper()
	found := false
	for _, dir := range dirs {
		forEachGoFile(t, dir, func(file *ast.File) { found = found || fileDeclares(file, id) })
	}
	return found
}

// forEachGoFile parses each non-test Go file in dir.
func forEachGoFile(t *testing.T, dir string, visit func(*ast.File)) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, name), nil, parser.SkipObjectResolution)
		require.NoError(t, err)
		visit(file)
	}
}

func fileDeclares(file *ast.File, id sourceIdent) bool {
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if !id.pointer && d.Name.Name == id.name && receiverName(d) == id.recv {
				return true
			}
		case *ast.GenDecl:
			if id.recv == "" && genDeclDeclares(d, id) {
				return true
			}
		}
	}
	return false
}

func genDeclDeclares(d *ast.GenDecl, id sourceIdent) bool {
	for _, spec := range d.Specs {
		switch s := spec.(type) {
		case *ast.TypeSpec:
			if s.Name.Name == id.name {
				return true
			}
		case *ast.ValueSpec:
			for _, n := range s.Names {
				if !id.pointer && n.Name == id.name {
					return true
				}
			}
		}
	}
	return false
}

// receiverName returns the receiver type name of a method, or "" for a function.
func receiverName(d *ast.FuncDecl) string {
	if d.Recv == nil || len(d.Recv.List) == 0 {
		return ""
	}
	typ := d.Recv.List[0].Type
	if star, ok := typ.(*ast.StarExpr); ok {
		typ = star.X
	}
	if ident, ok := typ.(*ast.Ident); ok {
		return ident.Name
	}
	return ""
}

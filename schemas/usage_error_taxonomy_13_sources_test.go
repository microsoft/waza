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
	"run_duplicate_model":                 "#1636",
	"run_invalid_options":                 "#1636",
	"run_discovery_empty":                 "#1636",
	"run_workspace_no_eval":               "#1636",
	"run_output_write_failed":             "#1636",
	"run_skill_not_found":                 "#1636",
	"cli_unknown_command":                 "#1633",
	"cli_unknown_flag":                    "#1633",
	"cli_invalid_flag_value":              "#1633",
	"cli_invalid_arguments":               "#1633",
	"cli_missing_required_flag":           "#1633",
	"cli_invalid_flag_combination":        "#1633",
	"assure_calibrate_output_unsupported": "#1633",
	"compare_policy_with_result_files":    "#1633",
	"grade_spec_not_found":                "#1635",
	"grade_spec_invalid":                  "#1635",
	"grade_task_unavailable":              "#1635",
	"grade_unsupported_mode":              "#1635",
	"grade_workspace_invalid":             "#1635",
	"grade_results_unreadable":            "#1635",
	"grade_results_invalid":               "#1635",
	"grade_results_no_matching_runs":      "#1635",
	"grade_evidence_invalid":              "#1635",
	"grade_judge_provider_failed":         "#1635",
	"grade_judge_start_failed":            "#1635",
	"grade_judge_session_create_failed":   "#1635",
	"grade_judge_session_send_failed":     "#1635",
	"new_eval_invalid_options":            "#1635",
	"new_eval_skill_unavailable":          "#1635",
	"new_eval_skill_invalid":              "#1635",
	"new_eval_output_exists":              "#1635",
	"new_eval_output_write_failed":        "#1635",
}

// sourceExternalQualifiers are packages outside this module that a source may
// name.
var sourceExternalQualifiers = map[string]bool{
	"context": true, "exec": true, "filepath": true, "fs": true, "os": true, "pflag": true,
}

var (
	qualifiedSourceIdent   = regexp.MustCompile(`(\*?)\b([a-z]\w*)\.([A-Z]\w*)`)
	unqualifiedSourceIdent = regexp.MustCompile(`(\*?)\b([a-z]\w*[A-Z]\w*)\b|(\*)\b([A-Z]\w*)\b`)
)

type sourceIdent struct {
	pointer         bool
	qualifier, name string
}

// sourceIdents returns the Go identifiers a source value names: qualified
// pkg.Name references, unqualified camelCase names and unqualified *Type
// references. A leading * names a type.
func sourceIdents(value string) []sourceIdent {
	var idents []sourceIdent
	for _, m := range qualifiedSourceIdent.FindAllStringSubmatch(value, -1) {
		idents = append(idents, sourceIdent{m[1] == "*", m[2], m[3]})
	}
	for _, m := range unqualifiedSourceIdent.FindAllStringSubmatch(qualifiedSourceIdent.ReplaceAllString(value, ""), -1) {
		if m[4] != "" {
			idents = append(idents, sourceIdent{true, "", m[4]})
			continue
		}
		idents = append(idents, sourceIdent{m[1] == "*", "", m[2]})
	}
	return idents
}

// Every implemented taxonomy 1.3 code names a source its package declares, so
// the contract cannot describe a boundary the CLI does not have.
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
	checked := 0
	for _, e := range doc.Entries {
		codes[e.ErrorCode] = true
		if _, pending := taxonomy13PendingSources[e.ErrorCode]; pending {
			continue
		}
		own, ok := strings.CutPrefix(e.Source.Package, "github.com/microsoft/waza/")
		require.True(t, ok, "%s names a package in this module", e.ErrorCode)
		idents := sourceIdents(e.Source.Value)
		require.NotEmpty(t, idents, "%s names an identifier", e.ErrorCode)
		for _, id := range idents {
			if sourceExternalQualifiers[id.qualifier] {
				continue
			}
			dirs := []string{filepath.Join("..", filepath.FromSlash(own))}
			if id.qualifier != "" {
				dirs = packages[id.qualifier]
				require.NotEmpty(t, dirs, "%s names package %s", e.ErrorCode, id.qualifier)
			}
			require.True(t, declaresIdent(t, dirs, id), "%s names %s%s, which its package does not declare",
				e.ErrorCode, map[bool]string{true: "*"}[id.pointer], strings.TrimPrefix(id.qualifier+"."+id.name, "."))
		}
		checked++
	}
	require.Positive(t, checked)
	for code := range taxonomy13PendingSources {
		require.True(t, codes[code], "pending source %s is a taxonomy 1.3 code", code)
	}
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

// declaresIdent reports whether any of dirs declares id at package level; a
// pointer reference must name a type.
func declaresIdent(t *testing.T, dirs []string, id sourceIdent) bool {
	t.Helper()
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, name), nil, parser.SkipObjectResolution)
			require.NoError(t, err)
			if fileDeclares(file, id) {
				return true
			}
		}
	}
	return false
}

func fileDeclares(file *ast.File, id sourceIdent) bool {
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if !id.pointer && d.Recv == nil && d.Name.Name == id.name {
				return true
			}
		case *ast.GenDecl:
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
		}
	}
	return false
}

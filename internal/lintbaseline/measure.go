package lintbaseline

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/fzipp/gocyclo"
)

func Measure(root string) ([]Entry, error) {
	files := map[string]bool{}
	for _, target := range targets {
		names, err := targetFiles(root, target)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			files[name] = true
		}
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	var entries []Entry
	for _, name := range names {
		found, err := MeasureFile(root, name)
		if err != nil {
			return nil, err
		}
		entries = append(entries, found...)
	}
	return entries, nil
}

func targetFiles(root, target string) ([]string, error) {
	packages, err := targetPackages(root, target)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, pkg := range packages {
		for _, group := range [][]string{pkg.GoFiles, pkg.CgoFiles, pkg.TestGoFiles, pkg.XTestGoFiles} {
			for _, file := range group {
				relative, err := filepath.Rel(root, filepath.Join(pkg.Dir, file))
				if err != nil || !filepath.IsLocal(relative) {
					return nil, fmt.Errorf("complexity source outside repository: %s/%s", pkg.Dir, file)
				}
				files = append(files, relative)
			}
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("empty complexity source inventory")
	}
	return files, nil
}

type packageInfo struct {
	Dir          string
	ImportPath   string
	GoFiles      []string
	CgoFiles     []string
	TestGoFiles  []string
	XTestGoFiles []string
}

func Packages(root, target string) ([]string, error) {
	packages, err := targetPackages(root, target)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(packages))
	for _, pkg := range packages {
		relative, err := filepath.Rel(root, pkg.Dir)
		if err != nil {
			return nil, fmt.Errorf("locate lint package %s: %w", pkg.Dir, err)
		}
		name := "."
		if relative != "." {
			name += string(filepath.Separator) + relative
		}
		names = append(names, name)
	}
	return names, nil
}

func targetPackages(root, target string) ([]packageInfo, error) {
	if target != targets[0] && target != targets[1] {
		return nil, fmt.Errorf("unsupported complexity build target %q", target)
	}
	cmd := exec.Command("go", "list", "-mod=readonly", "-json", "./...", "./.github/scripts/...")
	cmd.Dir = root
	parts := strings.Split(target, "/")
	cmd.Env = replaceEnv(os.Environ(), map[string]string{"GOOS": parts[0], "GOARCH": parts[1], "CGO_ENABLED": "0"})
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("list complexity sources for %s: %w: %s", target, err, &stderr)
	}
	return packageInventory(root, data)
}

func packageInventory(root string, data []byte) ([]packageInfo, error) {
	var packages []packageInfo
	decoder := json.NewDecoder(bytes.NewReader(data))
	for {
		var pkg packageInfo
		err := decoder.Decode(&pkg)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("decode complexity package inventory: %w", err)
		}
		relative, err := filepath.Rel(root, pkg.Dir)
		if err != nil || !filepath.IsLocal(relative) || pkg.ImportPath == "" {
			return nil, fmt.Errorf("invalid repository package: %s", pkg.Dir)
		}
		// Match the existing Makefile's exclusion of installed frontend dependencies.
		if strings.Contains("/"+filepath.ToSlash(relative)+"/", "/node_modules/") {
			continue
		}
		packages = append(packages, pkg)
	}
	if len(packages) == 0 {
		return nil, fmt.Errorf("empty complexity package inventory")
	}
	return packages, nil
}

func MeasureFile(root, name string) ([]Entry, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filepath.Join(root, name), nil, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("parse complexity source %s: %w", name, err)
	}
	if err := checkDirectives(file, name); err != nil {
		return nil, err
	}
	if err := checkReceivers(file, name); err != nil {
		return nil, err
	}
	stats := gocyclo.AnalyzeASTFile(file, fset, nil)
	seen := map[string]bool{}
	entries := make([]Entry, 0, len(stats))
	for _, stat := range stats {
		e := Entry{File: filepath.ToSlash(name), Function: stat.FuncName, Complexity: stat.Complexity}
		if seen[key(e)] {
			return nil, fmt.Errorf("ambiguous gocyclo identity %s (including generic receiver normalization)", key(e))
		}
		seen[key(e)] = true
		entries = append(entries, e)
	}
	return entries, nil
}

func checkReceivers(file *ast.File, name string) error {
	for _, declaration := range file.Decls {
		function, ok := declaration.(*ast.FuncDecl)
		if !ok || function.Recv == nil {
			continue
		}
		for _, field := range function.Recv.List {
			if !supportedReceiver(field.Type) {
				return fmt.Errorf("unsupported pinned gocyclo receiver identity in %s", name)
			}
		}
	}
	return nil
}

func supportedReceiver(expression ast.Expr) bool {
	switch receiver := expression.(type) {
	case *ast.Ident:
		return true
	case *ast.StarExpr:
		return supportedReceiver(receiver.X)
	case *ast.IndexExpr:
		return supportedReceiver(receiver.X)
	case *ast.IndexListExpr:
		return supportedReceiver(receiver.X)
	default:
		return false
	}
}

func checkDirectives(file *ast.File, name string) error {
	const prefix = "//gocyclo:"
	for _, group := range file.Comments {
		for _, comment := range group.List {
			if strings.HasPrefix(comment.Text, prefix) && strings.TrimSpace(strings.TrimPrefix(comment.Text, prefix)) == "ignore" {
				return fmt.Errorf("complexity directives cannot bypass the exact baseline: %s", name)
			}
		}
	}
	return nil
}

func replaceEnv(env []string, changes map[string]string) []string {
	result := make([]string, 0, len(env)+len(changes))
	for _, setting := range env {
		name, _, _ := strings.Cut(setting, "=")
		if _, replaced := changes[strings.ToUpper(name)]; !replaced {
			result = append(result, setting)
		}
	}
	for name, value := range changes {
		result = append(result, name+"="+value)
	}
	return result
}

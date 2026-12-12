#!/usr/bin/env bash
set -uo pipefail

usage() {
  cat <<'EOF'
Usage: bash .github/scripts/regression_proof.sh [--base <ref>] [--run <go -run regex>] [pkg ...]

Run the HEAD changed Go tests against their merged-base source in a detached
temporary worktree. The default base is origin/main.

Exit codes:
  0  PROVEN      A copied test executed and failed against the base.
  1  NOT PROVEN  The copied tests passed against the base.
  2  INCONCLUSIVE Usage, build, environment, or test-selection failure.
EOF
}

inconclusive() {
  printf 'INCONCLUSIVE: %s\n' "$*" >&2
  exit 2
}

base=origin/main
run_regex=
packages=()
while [ "$#" -gt 0 ]; do
  case "$1" in
    --base)
      [ "$#" -ge 2 ] || { usage >&2; inconclusive "--base requires a ref"; }
      base=$2
      shift 2
      ;;
    --run)
      [ "$#" -ge 2 ] || { usage >&2; inconclusive "--run requires a Go test regex"; }
      run_regex=$2
      shift 2
      ;;
    -h|--help)
      usage
      exit 2
      ;;
    --)
      shift
      packages+=("$@")
      break
      ;;
    -*)
      usage >&2
      inconclusive "unknown option: $1"
      ;;
    *)
      packages+=("$1")
      shift
      ;;
  esac
done

[ -n "$base" ] || inconclusive "base ref is empty"
command -v git >/dev/null 2>&1 || inconclusive "git is unavailable"
command -v go >/dev/null 2>&1 || inconclusive "go is unavailable"

root=$(git rev-parse --show-toplevel 2>/dev/null) ||
  inconclusive "not inside a Git worktree"
cd "$root" || inconclusive "cannot enter repository root"
git rev-parse --verify --quiet "${base}^{commit}" >/dev/null ||
  inconclusive "base ref does not resolve: $base"
merge_base=$(git merge-base "$base" HEAD 2>/dev/null) ||
  inconclusive "cannot compute merge-base for $base and HEAD"

tmp_root=$(mktemp -d "/tmp/waza-regression-proof.XXXXXX") ||
  inconclusive "cannot create temporary directory"
root_physical=$(cd "$root" && pwd -P) || inconclusive "cannot resolve repository root"
tmp_physical=$(cd "$tmp_root" && pwd -P) || inconclusive "cannot resolve temporary directory"
case "$tmp_physical/" in
  "$root_physical/"*) rm -rf -- "$tmp_root"; inconclusive "temporary proof worktree is inside the checkout" ;;
esac
proof_tree="$tmp_root/worktree"
worktree_added=false
cleanup() {
  if [ "$worktree_added" = true ]; then
    git -C "$root" worktree remove --force "$proof_tree" >/dev/null 2>&1 || true
  fi
  rm -rf -- "$tmp_root"
}
trap cleanup EXIT HUP INT TERM

git -C "$root" worktree add --quiet --detach "$proof_tree" "$merge_base" ||
  inconclusive "cannot create detached base worktree"
worktree_added=true

changed_file="$tmp_root/changed-files"
git diff --name-only -z --diff-filter=ACMR "$merge_base" HEAD -- > "$changed_file" ||
  inconclusive "cannot enumerate changed files"

declare -A selected=()
copy_count=0
copied_test_files=()
while IFS= read -r -d '' relative; do
  case "$relative" in
    *_test.go|*/testdata/*)
      if git cat-file -e "HEAD:$relative" 2>/dev/null; then
        mkdir -p "$proof_tree/$(dirname "$relative")"
        git cat-file blob "HEAD:$relative" > "$proof_tree/$relative" ||
          inconclusive "cannot copy $relative into base worktree"
        copy_count=$((copy_count + 1))
        if [[ "$relative" == *_test.go ]]; then
          copied_test_files+=("$proof_tree/$relative")
          package_dir=$(dirname "$relative")
          if [ "$package_dir" = "." ]; then
            selected["."]=1
          else
            selected["./$package_dir"]=1
          fi
        fi
      fi
      ;;
  esac
done < "$changed_file"

if [ "${#packages[@]}" -gt 0 ]; then
  for package in "${packages[@]}"; do
    package=${package#./}
    case "$package" in
      ""|/*|*/..|../*|*/../*) inconclusive "invalid package path: $package" ;;
    esac
    if [ "$package" = "." ]; then
      selected["."]=1
    else
      selected["./$package"]=1
    fi
  done
fi

[ "$copy_count" -gt 0 ] || inconclusive "HEAD has no changed *_test.go or testdata files to copy"
[ "${#selected[@]}" -gt 0 ] || inconclusive "no Go packages were derived from changed tests"

selected_packages=()
while IFS= read -r package; do
  selected_packages+=("$package")
done < <(printf '%s\n' "${!selected[@]}" | LC_ALL=C sort)

printf 'Regression proof base: %s (%s)\n' "$base" "$merge_base"
printf 'Copied changed test inputs: %d\n' "$copy_count"
printf 'Selected packages: %s\n' "${selected_packages[*]}"
if [ -n "$run_regex" ]; then
  printf 'Go test selector: %s\n' "$run_regex"
fi

module_path=$(sed -n 's/^module[[:space:]]\+//p' "$proof_tree/go.mod" | head -n 1)
module_path=${module_path#\"}
module_path=${module_path%\"}
[ -n "$module_path" ] || inconclusive "cannot derive the proof worktree module path"
proof_import="$module_path/internal/wazaregressionproof"
proof_dir="$proof_tree/internal/wazaregressionproof"
proof_state_dir="$tmp_root/execution-state"
mkdir -p "$proof_state_dir" || inconclusive "cannot create execution proof state"
mkdir -p "$proof_dir" || inconclusive "cannot create the regression proof helper package"
cat >"$proof_dir/proof.go" <<'EOF'
package wazaregressionproof

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var token = "not-configured"

func Enter(t *testing.T, testName string) {
	t.Helper()
	if token == "not-configured" || t.Name() != testName {
		return
	}

	callers := make([]uintptr, 32)
	frames := runtime.CallersFrames(callers[:runtime.Callers(2, callers)])
	caller, more := frames.Next()
	if !strings.HasSuffix(caller.Function, "."+testName) {
		return
	}
	for {
		frame, hasMore := frames.Next()
		if frame.Function == "testing.tRunner" {
			packagePath := strings.TrimSuffix(caller.Function, "."+testName)
			packagePath = strings.TrimSuffix(packagePath, "_test")
			recordProof(packagePath, t.Name())
			return
		}
		if !more || !hasMore {
			return
		}
	}
}

func recordProof(packagePath, testName string) {
	stateDir := os.Getenv("WAZA_REGRESSION_PROOF_STATE_DIR")
	if stateDir == "" {
		return
	}

	identity := packagePath + "\x00" + testName
	sum := sha256.Sum256([]byte(identity))
	recordPath := filepath.Join(stateDir, hex.EncodeToString(sum[:])+".record")
	record, err := os.OpenFile(recordPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return
	}
	_, writeErr := fmt.Fprintf(record, "%s\t%s\t%s\n", packagePath, testName, token)
	closeErr := record.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(recordPath)
	}
}
EOF

execution_marker="__WAZA_REGRESSION_PROOF_${RANDOM}${RANDOM}${RANDOM}${RANDOM}_EXECUTED__"
instrumenter="$tmp_root/instrument-tests.go"
cat >"$instrumenter" <<'EOF'
package main

import (
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"strconv"
)

func main() {
	if len(os.Args) < 3 {
		panic("usage: instrument-tests PROOF_IMPORT FILE...")
	}
	proofImport := os.Args[1]
	for _, path := range os.Args[2:] {
		fileset := token.NewFileSet()
		file, err := parser.ParseFile(fileset, path, nil, parser.ParseComments)
		if err != nil {
			fail(path, err)
		}
		changed := false
		for _, declaration := range file.Decls {
			function, ok := declaration.(*ast.FuncDecl)
			if !ok || function.Recv != nil || function.Body == nil ||
				len(function.Name.Name) <= len("Test") ||
				function.Name.Name[:len("Test")] != "Test" ||
				function.Type.Params == nil ||
				len(function.Type.Params.List) != 1 {
				continue
			}

			parameter := function.Type.Params.List[0]
			pointer, ok := parameter.Type.(*ast.StarExpr)
			if !ok {
				continue
			}
			selector, ok := pointer.X.(*ast.SelectorExpr)
			if !ok || selector.Sel.Name != "T" {
				continue
			}

			receiver := ""
			if len(parameter.Names) == 0 {
				receiver = "_wazaRegressionProofT"
				parameter.Names = []*ast.Ident{ast.NewIdent(receiver)}
			} else {
				receiver = parameter.Names[0].Name
				if receiver == "_" {
					receiver = "_wazaRegressionProofT"
					parameter.Names[0].Name = receiver
				}
			}
			proofStatement := &ast.ExprStmt{
				X: &ast.CallExpr{
					Fun: &ast.SelectorExpr{
						X:   ast.NewIdent("_wazaRegressionProof"),
						Sel: ast.NewIdent("Enter"),
					},
					Args: []ast.Expr{
						ast.NewIdent(receiver),
						&ast.BasicLit{
							Kind:  token.STRING,
							Value: strconv.Quote(function.Name.Name),
						},
					},
				},
			}
			function.Body.List = append([]ast.Stmt{proofStatement}, function.Body.List...)
			changed = true
		}
		if !changed {
			continue
		}

		importSpec := &ast.ImportSpec{
			Name: ast.NewIdent("_wazaRegressionProof"),
			Path: &ast.BasicLit{
				Kind:  token.STRING,
				Value: strconv.Quote(proofImport),
			},
		}
		imported := false
		for _, declaration := range file.Decls {
			gen, ok := declaration.(*ast.GenDecl)
			if !ok || gen.Tok != token.IMPORT {
				continue
			}
			gen.Specs = append(gen.Specs, importSpec)
			imported = true
			break
		}
		if !imported {
			file.Decls = append([]ast.Decl{&ast.GenDecl{
				Tok:   token.IMPORT,
				Specs: []ast.Spec{importSpec},
			}}, file.Decls...)
		}

		output, err := os.Create(path)
		if err != nil {
			fail(path, err)
		}
		if err := format.Node(output, fileset, file); err != nil {
			output.Close()
			fail(path, err)
		}
		if err := output.Close(); err != nil {
			fail(path, err)
		}
	}
}

func fail(path string, err error) {
	fmt.Fprintf(os.Stderr, "cannot instrument %s: %v\n", path, err)
	os.Exit(1)
}
EOF

(
  cd "$proof_tree"
  go run "$instrumenter" "$proof_import" "${copied_test_files[@]}"
) >"$tmp_root/instrument.log" 2>&1 ||
  inconclusive "cannot instrument copied Go tests to prove execution"

go_args=(-json -count=1 -ldflags "-X $proof_import.token=$execution_marker")
if [ -n "$run_regex" ]; then
  go_args+=(-run "$run_regex")
fi
go_args+=("${selected_packages[@]}")
output_file="$tmp_root/go-test.log"
(
  cd "$proof_tree"
  WAZA_REGRESSION_PROOF_STATE_DIR="$proof_state_dir" go test "${go_args[@]}"
) >"$output_file" 2>&1
go_status=$?
cat "$output_file"

# go test's JSON converter interprets TestMain stdout such as "=== RUN" as test
# events, even when m.Run was never called. The linker token is therefore
# deliberately not an output event proof: TestMain can recover it from the
# running binary. The helper instead records a filesystem state transition only
# after an instrumented test function is reached through an active
# testing.tRunner frame. Output alone never admits a test as executed.
declare -A executed_tests=()
shopt -s nullglob
for record in "$proof_state_dir"/*.record; do
  while IFS=$'\t' read -r package test_name record_token; do
    if [ "$record_token" = "$execution_marker" ] &&
       [ -n "$package" ] && [ -n "$test_name" ]; then
      executed_tests["$package"$'\x1f'"$test_name"]=1
    fi
  done < "$record"
done
shopt -u nullglob

failed_test=false
completed_test=false
test_event='^\{"Time":"[^"]+","Action":"(fail|pass|skip)","Package":"([^"\\]+)","Test":"([^"\\]+)"'
while IFS= read -r event; do
  if [[ "$event" =~ $test_event ]]; then
    action=${BASH_REMATCH[1]}
    key="${BASH_REMATCH[2]}"$'\x1f'"${BASH_REMATCH[3]}"
    if [ "${executed_tests[$key]:-}" = 1 ]; then
      completed_test=true
      if [ "$action" = fail ]; then
        failed_test=true
      fi
      unset 'executed_tests[$key]'
    fi
  fi
done < "$output_file"

if [ "$failed_test" = true ]; then
  printf 'PROVEN: the changed tests executed and failed against the base source.\n'
  exit 0
fi

if [ "$go_status" -eq 0 ]; then
  if [ "$completed_test" = true ]; then
    printf 'NOT PROVEN: the changed tests passed against the base source.\n' >&2
    exit 1
  fi
  inconclusive "the selected package set executed no applicable tests"
fi

if grep -Eqi 'undefined:|not defined|too (many|few) arguments|cannot use .* as |could not import|build failed|failed to compile|no required module provides package|setup failed' "$output_file"; then
  cat >&2 <<'EOF'
INCONCLUSIVE: the changed tests do not compile against the base source.
If the test requires a newly introduced API, supply an alternative proof that
uses only the base-visible producer/fixture contract and keeps the assertion
observable through a public path.
EOF
  exit 2
fi

inconclusive "go test failed before an observable test failure; no selected test executed or the compiler, selector, or environment prevented execution"

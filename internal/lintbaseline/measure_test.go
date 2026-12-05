package lintbaseline

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/fzipp/gocyclo"
)

func TestPinnedAlgorithmBoundaryAndIdentities(t *testing.T) {
	root := fixtureDirectory(t)
	writeFixture(t, root, "example.go", "package example\n"+
		"func Boundary() "+branchBody(14)+
		"func High() "+branchBody(15)+
		"type Box[T any] struct{}\n"+
		"func (b *Box[T]) Method() "+branchBody(15)+
		"var Closure = func() "+branchBody(15))
	entries, err := MeasureFile(root, "example.go")
	if err != nil {
		t.Fatal(err)
	}
	actual := entryMap(entries)
	for name, want := range map[string]int{"Boundary": 15, "High": 16, "(*Box).Method": 16, "Closure": 16} {
		if actual["example.go:"+name] != want {
			t.Fatalf("%s measured %d, want %d", name, actual["example.go:"+name], want)
		}
	}
	filtered := (gocyclo.Stats{{Complexity: 15}, {Complexity: 16}}).SortAndFilter(-1, Threshold)
	if len(filtered) != 1 || filtered[0].Complexity != 16 {
		t.Fatalf("pinned threshold is not strictly greater than 15: %v", filtered)
	}
	writeFixture(t, root, "collision.go", "package example\nfunc init(){}\nfunc init(){}\n")
	if _, err := MeasureFile(root, "collision.go"); err == nil {
		t.Fatal("ambiguous repeated init identity accepted")
	}
}

func TestIgnoreDirectiveCannotBypassBaseline(t *testing.T) {
	root := fixtureDirectory(t)
	for _, directive := range []string{"//gocyclo:ignore", "//gocyclo: ignore"} {
		writeFixture(t, root, "ignored.go", "package example\n"+directive+"\nfunc Ignored() "+branchBody(15))
		if _, err := MeasureFile(root, "ignored.go"); err == nil {
			t.Fatalf("pinned ignore directive bypassed the baseline: %s", directive)
		}
	}
}

func TestValidNamesAreNotReceiverSentinels(t *testing.T) {
	root := fixtureDirectory(t)
	writeFixture(t, root, "example.go", "package example\ntype BADRECV struct{}\n"+
		"func BADRECVHelper() "+branchBody(15)+
		"func (b BADRECV) Method() "+branchBody(15))
	entries, err := MeasureFile(root, "example.go")
	if err != nil {
		t.Fatal(err)
	}
	actual := entryMap(entries)
	for _, identity := range []string{"example.go:BADRECVHelper", "example.go:(BADRECV).Method"} {
		if actual[identity] != 16 {
			t.Fatalf("valid function identity %s was lost: %v", identity, actual)
		}
	}
}

func TestTargetUnionIncludesTests(t *testing.T) {
	root := fixtureDirectory(t)
	writeFixture(t, root, "go.mod", "module example\n\ngo 1.26.4\n")
	writeFixture(t, root, "shared.go", "package example\nfunc Shared() "+branchBody(15))
	writeFixture(t, root, "only_linux.go", "package example\nfunc Linux() "+branchBody(15))
	writeFixture(t, root, "only_windows.go", "package example\nfunc Windows() "+branchBody(15))
	writeFixture(t, root, "linux_tag.go", "//go:build linux\n\npackage example\nfunc TaggedLinux() "+branchBody(15))
	writeFixture(t, root, "windows_tag.go", "//go:build windows\n\npackage example\nfunc TaggedWindows() "+branchBody(15))
	writeFixture(t, root, "shared_test.go", "package example\nfunc HelperInTests() "+branchBody(15))
	writeFixture(t, root, ".github/scripts/workflow_test.go", "package scripts\nfunc WorkflowControl() "+branchBody(15))
	writeFixture(t, root, ".github/scripts/complexity/main.go", "package main\nfunc main() {}\nfunc ComplexityCommand() "+branchBody(15))
	writeFixture(t, root, ".github/scripts/nested/go.mod", "module nested\n\ngo 1.26.4\n")
	writeFixture(t, root, ".github/scripts/nested/ignored.go", "package nested\nfunc NestedModule() "+branchBody(15))
	writeFixture(t, root, "vendor/ignored/ignored.go", "package ignored\nfunc Vendored() "+branchBody(15))
	writeFixture(t, root, ".adc-sdk/go.mod", "module sdk\n\ngo 1.26.4\n")
	writeFixture(t, root, ".adc-sdk/ignored.go", "package sdk\nfunc SDK() "+branchBody(15))
	writeFixture(t, root, "web/node_modules/dependency/dependency.go", "package dependency\nfunc Installed() "+branchBody(15))
	entries, err := Measure(root)
	if err != nil {
		t.Fatal(err)
	}
	actual := entryMap(entries)
	if len(entries) != 9 {
		t.Fatalf("union measured %d declarations, want nine root-module declarations", len(entries))
	}
	for _, k := range []string{"shared.go:Shared", "only_linux.go:Linux", "only_windows.go:Windows", "shared_test.go:HelperInTests", "linux_tag.go:TaggedLinux", "windows_tag.go:TaggedWindows", ".github/scripts/workflow_test.go:WorkflowControl", ".github/scripts/complexity/main.go:ComplexityCommand"} {
		if actual[k] != 16 {
			t.Fatalf("missing target/test declaration %s: %v", k, actual)
		}
	}
	packages, err := Packages(root, "linux/amd64")
	if err != nil || len(packages) != 3 || packages[0] != "." ||
		packages[1] != filepath.FromSlash("./.github/scripts") ||
		packages[2] != filepath.FromSlash("./.github/scripts/complexity") {
		t.Fatalf("lint inventory diverges from measured repository packages: %v, %v", packages, err)
	}
}

func TestRepositoryComplexityBaseline(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(BaselinePath)))
	if err != nil {
		t.Fatalf("mandatory complexity baseline: %v", err)
	}
	baseline, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckConfig(root); err != nil {
		t.Fatal(err)
	}
	current, err := Measure(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := Check(current, baseline); err != nil {
		t.Fatal(err)
	}
	t.Logf("checked %d declarations against %d exact over-threshold entries on %v", len(current), len(baseline.Entries), targets)
}

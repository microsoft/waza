package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/microsoft/waza/internal/lintbaseline"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	root, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("locate complexity repository: %w", err)
	}
	if len(os.Args) < 2 {
		return fmt.Errorf("usage: complexity check | shrink | snapshot | packages linux|windows | filter report.json")
	}
	if os.Args[1] == "snapshot" {
		entries, err := lintbaseline.Measure(root)
		if err != nil {
			return err
		}
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(lintbaseline.Snapshot(entries))
	}
	if os.Args[1] == "packages" {
		if len(os.Args) != 3 {
			return fmt.Errorf("packages requires linux or windows")
		}
		packages, err := lintbaseline.Packages(root, os.Args[2]+"/amd64")
		if err != nil {
			return err
		}
		for _, name := range packages {
			fmt.Println(name)
		}
		return nil
	}
	baseline, err := loadBaseline(root)
	if err != nil {
		return err
	}
	switch os.Args[1] {
	case "check":
		return check(root, baseline)
	case "shrink":
		return shrink(root, baseline)
	case "filter":
		if len(os.Args) != 3 {
			return fmt.Errorf("filter requires the structured lint report")
		}
		return filter(root, os.Args[2], baseline)
	default:
		return fmt.Errorf("unknown complexity command %q", os.Args[1])
	}
}

func check(root string, baseline lintbaseline.Baseline) error {
	if err := lintbaseline.CheckConfig(root); err != nil {
		return err
	}
	entries, err := lintbaseline.Measure(root)
	if err != nil {
		return err
	}
	if err := lintbaseline.Check(entries, baseline); err != nil {
		return err
	}
	return lintbaseline.CheckBase(root, baseline)
}

func shrink(root string, baseline lintbaseline.Baseline) error {
	entries, err := lintbaseline.Measure(root)
	if err != nil {
		return err
	}
	proposed, err := lintbaseline.Shrink(entries, baseline)
	if err != nil {
		return err
	}
	if err := lintbaseline.CheckBase(root, proposed); err != nil {
		return err
	}
	data, err := json.MarshalIndent(proposed, "", "  ")
	if err != nil {
		return fmt.Errorf("encode complexity baseline: %w", err)
	}
	name := filepath.Join(root, filepath.FromSlash(lintbaseline.BaselinePath))
	if err := os.WriteFile(name, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("write complexity baseline: %w", err)
	}
	fmt.Printf("Complexity baseline now records %d entries (was %d).\n", len(proposed.Entries), len(baseline.Entries))
	return nil
}

func loadBaseline(root string) (lintbaseline.Baseline, error) {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(lintbaseline.BaselinePath)))
	if err != nil {
		return lintbaseline.Baseline{}, fmt.Errorf("read mandatory complexity baseline: %w", err)
	}
	return lintbaseline.Decode(data)
}

func filter(root, name string, baseline lintbaseline.Baseline) error {
	data, err := os.ReadFile(name)
	if err != nil {
		return fmt.Errorf("read lint findings: %w", err)
	}
	remaining, err := lintbaseline.Filter(root, data, baseline)
	if err != nil {
		return err
	}
	for _, issue := range remaining {
		fmt.Fprintf(os.Stderr, "%s:%d:%d: %s (%s)\n", issue.Pos.Filename, issue.Pos.Line, issue.Pos.Column, issue.Text, issue.FromLinter)
	}
	if len(remaining) != 0 {
		return fmt.Errorf("%d unadmitted full-tree lint findings", len(remaining))
	}
	return nil
}

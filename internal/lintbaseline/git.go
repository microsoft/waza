package lintbaseline

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

const localComplexityBase = "refs/remotes/origin/main"

func CheckBase(root string, baseline Baseline) error {
	sha, err := resolveBase(root)
	if err != nil {
		return err
	}
	tree, err := gitOutput(root, "ls-tree", "--name-only", sha, "--", BaselinePath)
	if err != nil {
		return fmt.Errorf("inspect complexity base %s: %w", sha, err)
	}
	if strings.TrimSpace(tree) == "" {
		return checkBootstrap(sha)
	}
	data, err := gitOutput(root, "show", sha+":"+BaselinePath)
	if err != nil {
		return fmt.Errorf("read complexity baseline at base %s: %w", sha, err)
	}
	previous, err := Decode([]byte(data))
	if err != nil {
		return fmt.Errorf("invalid complexity baseline at base %s: %w", sha, err)
	}
	return CheckGrowth(baseline, previous)
}

func resolveBase(root string) (string, error) {
	if base := os.Getenv("WAZA_COMPLEXITY_BASE"); base != "" {
		sha, err := gitOutput(root, "rev-parse", "--verify", base+"^{commit}")
		if err != nil {
			return "", fmt.Errorf("resolve expected complexity base %q: %w", base, err)
		}
		return strings.TrimSpace(sha), nil
	}
	if os.Getenv("CI") != "" || os.Getenv("GITHUB_ACTIONS") != "" {
		return "", fmt.Errorf("CI complexity guard requires the authoritative WAZA_COMPLEXITY_BASE commit")
	}
	// The working tree carries the baseline from where the branch forked, so a
	// later main shrink must not count as growth by an untouched branch.
	sha, err := gitOutput(root, "merge-base", "HEAD", localComplexityBase)
	if err != nil {
		return "", fmt.Errorf("resolve local complexity base (merge base of HEAD and %s): %w", localComplexityBase, err)
	}
	return strings.TrimSpace(sha), nil
}

func checkBootstrap(sha string) error {
	if sha != BootstrapBase {
		return fmt.Errorf("complexity baseline missing from base %s; bootstrap is only allowed against %s", sha, BootstrapBase)
	}
	return nil
}

func gitOutput(root string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, output)
	}
	return string(output), nil
}

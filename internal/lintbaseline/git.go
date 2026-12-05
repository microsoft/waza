package lintbaseline

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func CheckBase(root string, baseline Baseline) error {
	base := os.Getenv("WAZA_COMPLEXITY_BASE")
	if base == "" {
		if os.Getenv("CI") != "" || os.Getenv("GITHUB_ACTIONS") != "" {
			return fmt.Errorf("CI complexity guard requires the authoritative WAZA_COMPLEXITY_BASE commit")
		}
		base = "refs/remotes/origin/main"
	}
	sha, err := gitOutput(root, "rev-parse", "--verify", base+"^{commit}")
	if err != nil {
		return fmt.Errorf("resolve expected complexity base %q: %w", base, err)
	}
	sha = strings.TrimSpace(sha)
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

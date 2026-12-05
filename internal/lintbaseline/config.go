package lintbaseline

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

func CheckConfig(root string) error {
	data, err := os.ReadFile(filepath.Join(root, ".golangci.yml"))
	if err != nil {
		return fmt.Errorf("read full-tree lint configuration: %w", err)
	}
	var config struct {
		Issues map[string]any
		Run    struct {
			Tests bool
		}
		Linters struct {
			Settings struct {
				Gocyclo struct {
					Minimum int `yaml:"min-complexity"`
				}
			}
		}
	}
	if err := yaml.Unmarshal(data, &config); err != nil {
		return fmt.Errorf("decode full-tree lint configuration: %w", err)
	}
	if len(config.Issues) != 3 || config.Issues["max-issues-per-linter"] != 0 ||
		config.Issues["max-same-issues"] != 0 || config.Issues["uniq-by-line"] != false {
		return fmt.Errorf("lint issues must contain only uncapped, non-deduplicated full-tree reporting settings")
	}
	if !config.Run.Tests || config.Linters.Settings.Gocyclo.Minimum != Threshold {
		return fmt.Errorf("lint must include tests and retain the pinned gocyclo threshold %d", Threshold)
	}
	return nil
}

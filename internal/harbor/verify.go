package harbor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"

	"github.com/microsoft/waza/internal/graders"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/rootedfile"
)

// Verify runs only the exported filesystem graders. Operational errors produce
// no reward; an ordinary failed assertion produces a numeric score.
func Verify(ctx context.Context, metadataPath, workspace, rewardPath string) (resultErr error) {
	if err := os.Remove(rewardPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	data, err := os.ReadFile(metadataPath)
	if err != nil {
		return err
	}
	var m Metadata
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	if m.SchemaVersion != SchemaVersion || m.TaskID == "" {
		return errors.New("expected task export metadata schema_version 1")
	}
	configs, err := decodeGraders(m.Graders)
	if err != nil {
		return err
	}
	snapshot, err := os.MkdirTemp("", "waza-harbor-verify-")
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, os.RemoveAll(snapshot)) }()
	if err := snapshotWorkspace(workspace, snapshot); err != nil {
		return fmt.Errorf("capturing regular workspace files: %w", err)
	}
	workspace = snapshot
	output := ""
	outputMissing := false
	if m.OutputFile != "" {
		if !safeRelative(m.OutputFile) {
			return errors.New("output_file must be workspace-relative without traversal")
		}
		root, err := os.OpenRoot(workspace)
		if err != nil {
			return err
		}
		defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
		data, err := root.ReadFile(filepath.FromSlash(m.OutputFile))
		if errors.Is(err, os.ErrNotExist) {
			outputMissing = true
		} else if err != nil {
			return fmt.Errorf("reading output artifact: %w", err)
		}
		output = string(data)
	}
	rewards := map[string]float64{}
	var weighted, weights float64
	for _, cfg := range configs {
		if cfg.Identifier == "" || cfg.Identifier == "aggregate" {
			return fmt.Errorf("empty or reserved grader name %q", cfg.Identifier)
		}
		if _, exists := rewards[cfg.Identifier]; exists {
			return fmt.Errorf("duplicate grader name %q", cfg.Identifier)
		}
		if deferredReason(cfg.Kind, m.OutputFile) != "" {
			return fmt.Errorf("non-filesystem grader %q in verifier", cfg.Identifier)
		}
		if cfg.Kind == models.GraderKindProgram && !m.FilesystemPrograms {
			return fmt.Errorf("program grader %q requires explicit filesystem_programs opt-in", cfg.Identifier)
		}
		if outputMissing && (cfg.Kind == models.GraderKindText || cfg.Kind == models.GraderKindJSONSchema || cfg.Kind == models.GraderKindInlineScript) {
			rewards[cfg.Identifier] = 0
			weights += cfg.EffectiveWeight()
			continue
		}
		grader, err := graders.Create(cfg.Identifier, cfg.Parameters)
		if err != nil {
			return err
		}
		result, err := grader.Grade(ctx, &graders.Context{
			TestCase:     &models.TestCase{TestID: m.TaskID},
			WorkspaceDir: workspace, Output: output,
		})
		if err != nil {
			return fmt.Errorf("grader %q: %w", cfg.Identifier, err)
		}
		for _, key := range []string{graders.ProgramOperationalErrorKey, "evaluation_errors"} {
			if value, ok := result.Details[key]; ok && value != nil && !reflectEmpty(value) {
				return fmt.Errorf("grader %q: %s: %v", cfg.Identifier, key, value)
			}
		}
		if math.IsNaN(result.Score) || math.IsInf(result.Score, 0) || result.Score < 0 || result.Score > 1 {
			return fmt.Errorf("grader %q returned invalid score %v", cfg.Identifier, result.Score)
		}
		rewards[cfg.Identifier] = result.Score
		weight := cfg.EffectiveWeight()
		weighted += result.Score * weight
		weights += weight
	}
	// No filesystem evidence is not a successful evaluation.
	rewards["aggregate"] = 0
	if weights > 0 {
		rewards["aggregate"] = weighted / weights
	}
	data, err = json.MarshalIndent(rewards, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(rewardPath, append(data, '\n'), 0o644)
}

// Existing graders read native paths; grade a private copy whose entries cannot
// resolve actor-controlled links into verifier assets uploaded after the run.
func snapshotWorkspace(workspace, snapshot string) (resultErr error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	return fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlinked submission is unsupported: %s", path)
		}
		dst := filepath.Join(snapshot, filepath.FromSlash(path))
		if entry.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		file, err := rootedfile.Open(root, filepath.FromSlash(path))
		if err != nil {
			return err
		}
		info, statErr := file.Stat()
		if statErr != nil || !info.Mode().IsRegular() {
			return errors.Join(fmt.Errorf("submission must contain regular files: %s", path), statErr, file.Close())
		}
		data, readErr := io.ReadAll(file)
		if err := errors.Join(readErr, file.Close()); err != nil {
			return err
		}
		return writeFile(dst, data, info.Mode().Perm())
	})
}

func reflectEmpty(value any) bool {
	switch v := value.(type) {
	case map[string]string:
		return len(v) == 0
	case map[int]string:
		return len(v) == 0
	case []string:
		return len(v) == 0
	case string:
		return v == ""
	}
	return false
}

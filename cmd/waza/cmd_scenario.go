package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/microsoft/waza/internal/randname"
	"github.com/microsoft/waza/internal/scaffold"
	"github.com/spf13/cobra"
)

func scenarioNewCommandE(cmd *cobra.Command, name, outputPath, template string) error {
	fileConfig := scaffold.ReadProjectFiles()
	_, model := scaffold.ReadProjectDefaults()
	if outputPath == "" {
		outputPath = filepath.Join("evals", name, fileConfig.EvalFile)
	}
	files, err := scaffold.ScenarioFiles(name, model, filepath.Base(outputPath), fileConfig.TaskGlob, fileConfig.TaskFileSuffix, template)
	if err != nil {
		return withSentinel(errNewEvalInvalidOptions, err)
	}
	if err := writeScaffoldFiles(filepath.Dir(outputPath), files); err != nil {
		return &scaffoldWriteError{err: err}
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Scenario scaffold created: %s\nReal execution: waza run %s\nFor harness-only checks, set config.executor: mock in a copy (not agent-quality evidence).\n", outputPath, outputPath)
	return nil
}

// createScaffoldFile creates one scaffold leaf exclusively; tests replace it to
// inject competing writers between preflight and creation.
var createScaffoldFile = writeScenarioFileAt

// writeScaffoldFiles creates files (relative to base) with exclusive leaf
// creation under admitted physical parents. On failure it removes only files
// this call created and still owns.
func writeScaffoldFiles(base string, files map[string]string) (err error) {
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	if err := preflightScaffoldFiles(base, paths); err != nil {
		return err
	}
	directory, err := openScenarioDirectory(base, true)
	if err != nil {
		return err
	}
	parents := make(map[string]*os.Root, len(paths))
	defer func() {
		for _, path := range paths {
			if parent := parents[path]; parent != nil {
				if closeErr := parent.Close(); closeErr != nil {
					err = errors.Join(err, scaffoldCleanupFailure(fmt.Errorf("closing scaffold output parent %s: %w", path, closeErr)))
				}
			}
		}
		if directory != nil {
			err = errors.Join(err, scaffoldCleanupFailure(directory.Close()))
		}
	}()
	for _, path := range paths {
		parent, err := walkScenarioDirectory(directory, filepath.Dir(path), true)
		if err != nil {
			return err
		}
		parents[path] = parent
		if err := checkScenarioOutput(parent, filepath.Base(path), filepath.Join(base, path)); err != nil {
			return err
		}
	}
	if err := writeScenarioFiles(paths, parents, base, files, createScaffoldFile); err != nil {
		return err
	}
	for _, path := range paths {
		closeErr := parents[path].Close()
		parents[path] = nil
		if closeErr != nil {
			err = errors.Join(err, scaffoldCleanupFailure(fmt.Errorf("closing scaffold output parent %s: %w", path, closeErr)))
		}
	}
	err = errors.Join(err, scaffoldCleanupFailure(directory.Close()))
	directory = nil
	return err
}

// preflightScaffoldFiles rejects existing leaves without creating directories.
func preflightScaffoldFiles(base string, paths []string) error {
	directory, err := openScenarioDirectory(base, false)
	if err != nil || directory == nil {
		return err
	}
	for _, path := range paths {
		parent, parentErr := walkScenarioDirectory(directory, filepath.Dir(path), false)
		if parentErr != nil {
			return errors.Join(parentErr, scaffoldCleanupFailure(directory.Close()))
		}
		if parent == nil {
			continue
		}
		checkErr := checkScenarioOutput(parent, filepath.Base(path), filepath.Join(base, path))
		if checkErr = errors.Join(checkErr, scaffoldCleanupFailure(parent.Close())); checkErr != nil {
			return errors.Join(checkErr, scaffoldCleanupFailure(directory.Close()))
		}
	}
	if err := directory.Close(); err != nil {
		return scaffoldCleanupFailure(fmt.Errorf("closing scaffold preflight directory: %w", err))
	}
	return nil
}

func checkScenarioOutput(parent *os.Root, name, path string) error {
	if _, err := parent.Lstat(name); err == nil {
		return &scaffoldExistsError{path: path}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("checking %s: %w", path, err)
	}
	return nil
}

func writeScenarioFiles(paths []string, parents map[string]*os.Root, base string, files map[string]string,
	create func(*os.Root, string, string, string) (*os.File, error),
) (err error) {
	created := make(map[string]*os.File, len(paths))
	defer func() {
		if err != nil {
			for _, path := range slices.Backward(paths) {
				file := created[path]
				if file == nil {
					continue
				}
				original, originalErr := file.Stat()
				if originalErr != nil {
					err = errors.Join(err, scaffoldCleanupFailure(fmt.Errorf("inspecting scaffold rollback ownership %s: %w", path, originalErr)))
					continue
				}
				if rollbackErr := rollbackScaffoldFile(parents[path], filepath.Base(path), path, original); rollbackErr != nil {
					err = errors.Join(err, scaffoldCleanupFailure(rollbackErr))
				}
			}
		}
		for _, path := range paths {
			if file := created[path]; file != nil {
				if closeErr := file.Close(); closeErr != nil {
					err = errors.Join(err, scaffoldCleanupFailure(fmt.Errorf("closing scaffold output %s: %w", path, closeErr)))
				}
			}
		}
	}()
	for _, path := range paths {
		file, createErr := create(parents[path], filepath.Base(path), filepath.Join(base, path), files[path])
		if file != nil {
			created[path] = file
		}
		if createErr != nil {
			return createErr
		}
	}
	return nil
}

// afterScaffoldRollbackCapture lets tests act between capturing a leaf and
// checking its identity.
var afterScaffoldRollbackCapture = func(*os.Root, string) {}

// rollbackScaffoldFile removes name only if it is still the file this call
// created. It first renames the entry to an unguessable sibling, so a
// replacement made at name at any point remains there or is restored there; a
// competing scaffold file is never deleted. A process that deliberately swaps
// the private quarantine entry between the identity check and removal is out
// of scope: deletion is by path, and no portable handle-based unlink exists.
func rollbackScaffoldFile(parent *os.Root, name, path string, original os.FileInfo) error {
	quarantine := "." + name + ".waza-rollback-" + randname.Text()
	if err := parent.Rename(name, quarantine); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("checking scaffold rollback %s: %w", path, err)
	}
	afterScaffoldRollbackCapture(parent, name)
	captured, err := parent.Lstat(quarantine)
	if err == nil && os.SameFile(original, captured) {
		if removeErr := parent.Remove(quarantine); removeErr != nil {
			return fmt.Errorf("rolling back scaffold output %s (retained as %s): %w", path, quarantine, removeErr)
		}
		return nil
	}
	// Link never replaces an entry that appeared at name meanwhile.
	if linkErr := parent.Link(quarantine, name); linkErr != nil {
		return errors.Join(err, fmt.Errorf("refusing scaffold rollback of replaced file %s; it was retained as %s: %w",
			path, filepath.Join(filepath.Dir(path), quarantine), linkErr))
	}
	if removeErr := parent.Remove(quarantine); removeErr != nil {
		return fmt.Errorf("refusing scaffold rollback of replaced file %s; remove its extra link %s: %w", path, quarantine, removeErr)
	}
	return fmt.Errorf("refusing scaffold rollback of replaced file %s; inspect retained output", path)
}

func writeScenarioFileAt(parent *os.Root, name, path, contents string) (*os.File, error) {
	file, err := parent.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		return nil, &scaffoldExistsError{path: path}
	}
	if err != nil {
		return nil, fmt.Errorf("creating %s: %w", path, err)
	}
	_, statErr := file.Stat()
	if statErr != nil {
		return nil, errors.Join(fmt.Errorf("inspecting new scaffold file %s; retained because ownership is unavailable: %w", path, statErr), scaffoldCleanupFailure(file.Close()))
	}
	_, writeErr := file.WriteString(contents)
	if writeErr != nil {
		return file, fmt.Errorf("writing %s: %w", path, writeErr)
	}
	return file, nil
}

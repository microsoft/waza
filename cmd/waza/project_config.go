package main

import (
	"errors"

	"github.com/microsoft/waza/internal/projectconfig"
	"github.com/microsoft/waza/internal/usagetelemetry"
)

func loadProjectConfig(startDir string) (*projectconfig.ProjectConfig, error) {
	cfg, err := projectconfig.Load(startDir)
	if err != nil {
		return nil, &ExitCodeError{Code: ExitError, Err: err}
	}
	return cfg, nil
}

func withProjectConfigCode(code usagetelemetry.ErrorCode, fallback func(error) usagetelemetry.ErrorCode) func(error) usagetelemetry.ErrorCode {
	return func(err error) usagetelemetry.ErrorCode {
		// Unwrap only the single-error chain, never one branch of a join.
		for node := err; node != nil; node = errors.Unwrap(node) {
			if _, ok := node.(*projectconfig.LoadError); ok { //nolint:errorlint // Inspect this node, not its descendants.
				return code
			}
		}
		if fallback != nil {
			return fallback(err)
		}
		return usagetelemetry.NoErrorCode
	}
}

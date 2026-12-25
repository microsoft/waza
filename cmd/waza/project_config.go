package main

import "github.com/microsoft/waza/internal/projectconfig"

func loadProjectConfig(startDir string) (*projectconfig.ProjectConfig, error) {
	cfg, err := projectconfig.Load(startDir)
	if err != nil {
		return nil, &ExitCodeError{Code: ExitError, Err: err}
	}
	return cfg, nil
}

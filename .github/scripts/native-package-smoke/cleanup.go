package main

import (
	"errors"
	"fmt"
	"io"
)

func closeResource(resource io.Closer, result *error) {
	if err := resource.Close(); err != nil {
		*result = errors.Join(*result, fmt.Errorf("close resource: %w", err))
	}
}

func removeWorkspace(path string, result *error, remove func(string) error) {
	if err := remove(path); err != nil {
		*result = errors.Join(*result, fmt.Errorf("remove smoke workspace %s: %w", path, err))
	}
}

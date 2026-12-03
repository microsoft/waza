package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHarborRunFlagAdmission(t *testing.T) {
	for _, test := range []struct {
		name   string
		engine string
		args   []string
		err    string
	}{
		{"defaults", "harbor", nil, ""},
		{"batch flags", "harbor", []string{"--agent", "oracle", "--sandbox", "daytona", "--n-concurrent", "2", "--trials", "3", "--model", "test", "--output", "results.json"}, ""},
		{"native agent", "mock", []string{"--agent", "oracle"}, "requires --engine harbor"},
		{"no native cache", "harbor", []string{"--cache"}, "--cache is not supported"},
		{"no native filters", "harbor", []string{"--task", "first"}, "--task is not supported"},
		{"no native snapshots", "harbor", []string{"--snapshot", "out"}, "--snapshot is not supported"},
		{"no native baseline", "harbor", []string{"--baseline"}, "--baseline is not supported"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cmd := newRunCommand()
			require.NoError(t, cmd.ParseFlags(test.args))
			err := validateHarborRunFlags(cmd, test.engine)
			if test.err == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, test.err)
			}
		})
	}
	// Command construction resets the package-level native flag destinations.
	newRunCommand()
}

//go:build !linux

package execution

import (
	"os"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/stretchr/testify/require"
)

func TestOwnedRuntimeNonLinuxCleanupUnchanged(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	t.Setenv(fakeStdioRuntimeEnv, "1")
	t.Setenv(fakeStdioRuntimeHang, "1")
	client := newCopilotClient(&copilot.ClientOptions{
		Mode:    copilot.ModeCodingAgent,
		Runtime: copilot.SpawnedStdioConnection{Path: exe},
	})
	require.NoError(t, client.Start(t.Context()))
	force, ok := client.(interface{ ForceStop() error })
	require.True(t, ok)
	require.NoError(t, force.ForceStop())
	require.NoError(t, client.Stop())
}

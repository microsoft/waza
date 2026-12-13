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
	wrapper, ok := client.(*copilotClientWrapper)
	require.True(t, ok)
	generation := wrapper.beginRuntimeCleanup()
	_, err = client.GetAuthStatus(t.Context())
	require.NoError(t, err, "overlapping a reconnect-capable request must not taint non-Linux cleanup")
	force, ok := client.(interface{ ForceStop() error })
	require.True(t, ok)
	require.NoError(t, force.ForceStop())
	require.NoError(t, wrapper.endRuntimeCleanup(generation))
	require.NoError(t, client.Stop())
}

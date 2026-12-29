package usagetelemetry

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestSpoolIsOwnerOnlyOnWindows(t *testing.T) {
	path := settingsPath(t)
	require.NoError(t, SaveSettings(path, Settings{}))
	require.NoError(t, writeSpool(spoolPath(path), eventSpool{InstallationID: foreignID}, soon(), publishAlways))
	sd, err := windows.GetNamedSecurityInfo(spoolPath(path), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	require.NoError(t, err)
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	require.NoError(t, err)
	// Render the expectation through the same API so well-known SIDs use their aliases.
	want, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")")
	require.NoError(t, err)
	assert.Equal(t, want.String(), sd.String())
}

func TestClaimKeepsNothingWhenSpoolRemovalFails(t *testing.T) {
	path := settingsPath(t)
	ownedSpool(t, path)
	name, err := windows.UTF16PtrFromString(spoolPath(path))
	require.NoError(t, err)
	// Without FILE_SHARE_DELETE the claim cannot remove the spool.
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	require.NoError(t, err)
	c := &client{policy: Policy{settingsPath: path}, permissionAt: time.Now()}
	c.claimSpool(context.Background())
	require.NoError(t, windows.CloseHandle(h))
	assert.Empty(t, c.replay)
	assert.FileExists(t, spoolPath(path))
}

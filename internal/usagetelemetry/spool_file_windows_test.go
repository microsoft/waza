package usagetelemetry

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestSpoolIsOwnerOnlyOnWindows(t *testing.T) {
	path := settingsPath(t)
	require.NoError(t, SaveSettings(path, Settings{}))
	require.NoError(t, writeSpool(spoolPath(path), eventSpool{InstallationID: foreignID}, time.Time{}, publishAlways))
	sd, err := windows.GetNamedSecurityInfo(spoolPath(path), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	require.NoError(t, err)
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	require.NoError(t, err)
	// Render the expectation through the same API so well-known SIDs use their aliases.
	want, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")")
	require.NoError(t, err)
	assert.Equal(t, want.String(), sd.String())
}

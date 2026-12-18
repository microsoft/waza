package fixturedir

import (
	"errors"

	"golang.org/x/sys/windows"
)

func sharingViolation(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

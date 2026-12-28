package tokens

import (
	"errors"

	"github.com/microsoft/waza/internal/usagetelemetry"
)

// Sentinels mark waza tokens failures without changing their text.
var (
	errTokensInvalidOptions = errors.New("tokens options invalid")
	errCompareNotGit        = errors.New("tokens compare outside a git repository")
)

var tokensSentinelCodes = map[error]usagetelemetry.ErrorCode{
	errTokensInvalidOptions: usagetelemetry.ErrorTokensInvalidOptions,
	errCompareNotGit:        usagetelemetry.ErrorTokensCompareNotGit,
}

// sentinelError attaches a failure-kind sentinel without changing the text.
type sentinelError struct{ sentinel, err error }

func (e *sentinelError) Error() string        { return e.err.Error() }
func (e *sentinelError) Unwrap() error        { return e.err }
func (e *sentinelError) Is(target error) bool { return target == e.sentinel }

func invalidOptions(err error) error {
	return &sentinelError{sentinel: errTokensInvalidOptions, err: err}
}

// ErrorNodeCode classifies one tokens error node by type, never by text.
func ErrorNodeCode(err error) (code usagetelemetry.ErrorCode, terminal bool) {
	if node, ok := err.(*sentinelError); ok { //nolint:errorlint // Exact per-node inspection; the caller walks the tree.
		return tokensSentinelCodes[node.sentinel], true
	}
	return usagetelemetry.NoErrorCode, false
}

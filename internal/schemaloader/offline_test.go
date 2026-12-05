package schemaloader

import (
	"errors"
	"fmt"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/stretchr/testify/require"
)

func TestClassifyErrorPreservesWrappedAndAggregateCauses(t *testing.T) {
	invalid := errors.New("invalid schema")
	loadFailure := &jsonschema.LoadURLError{URL: "https://example.invalid/schema", Err: ErrExternalReference}

	for _, test := range []struct {
		name              string
		err               error
		invalid, external bool
	}{
		{"nil", nil, false, false},
		{"wrapped external", fmt.Errorf("compile: %w", ErrExternalReference), false, true},
		{"load URL external", fmt.Errorf("schema: %w", loadFailure), false, true},
		{"mixed aggregate", errors.Join(invalid, fmt.Errorf("load: %w", ErrExternalReference)), true, true},
		{"wrapped mixed aggregate", fmt.Errorf("compile: %w", errors.Join(invalid, loadFailure)), true, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			invalidResult, externalResult := ClassifyError(test.err)
			require.Equal(t, test.invalid, invalidResult)
			require.Equal(t, test.external, externalResult)
		})
	}
}

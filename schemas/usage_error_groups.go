package schemas

import (
	"bytes"
	"errors"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const usageErrorGroupsSchemaID = "https://microsoft.github.io/waza/schemas/usage-error-groups-1.0.schema.json"

var compiledUsageErrorGroupsSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	return compileOfflineSchema(usageErrorGroupsSchemaID, UsageErrorGroupsSchemaJSON)
})

// ValidateUsageErrorGroupsSnapshot checks one error-groups snapshot 1.0 body
// against its schema. Its consumer, internal/errortriage, also decodes it
// strictly and checks the invariants a schema cannot express.
func ValidateUsageErrorGroupsSnapshot(body []byte) error {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		return errors.New("error groups snapshot is not valid JSON")
	}
	compiled, err := compiledUsageErrorGroupsSchema()
	if err != nil {
		return err
	}
	if compiled.Validate(doc) != nil {
		return errors.New("error groups snapshot does not satisfy schema 1.0")
	}
	return nil
}

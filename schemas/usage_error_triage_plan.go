package schemas

import (
	"bytes"
	"errors"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const usageErrorTriagePlanSchemaID = "https://microsoft.github.io/waza/schemas/usage-error-triage-plan-1.0.schema.json"

var compiledUsageErrorTriagePlanSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	return compileOfflineSchema(usageErrorTriagePlanSchemaID, UsageErrorTriagePlanSchemaJSON)
})

// ValidateUsageErrorTriagePlan checks one triage plan 1.0 body against its
// schema. internal/errortriage.MarshalPlan runs it on every plan it writes.
func ValidateUsageErrorTriagePlan(body []byte) error {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		return errors.New("triage plan is not valid JSON")
	}
	compiled, err := compiledUsageErrorTriagePlanSchema()
	if err != nil {
		return err
	}
	if compiled.Validate(doc) != nil {
		return errors.New("triage plan does not satisfy schema 1.0")
	}
	return nil
}

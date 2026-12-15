package schemas

import _ "embed"

//go:embed usage-telemetry-1.0.schema.json
var UsageTelemetrySchemaJSON string

//go:embed usage-model-telemetry-1.1.schema.json
var UsageModelTelemetrySchemaJSON string

//go:embed usage-error-telemetry-1.2.schema.json
var UsageErrorTelemetrySchemaJSON string

//go:embed usage-error-taxonomy-1.0.json
var UsageErrorTelemetryTaxonomyJSON string

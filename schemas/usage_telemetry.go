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

//go:embed usage-error-telemetry-1.3.schema.json
var UsageErrorTelemetry13SchemaJSON string

//go:embed usage-error-taxonomy-1.1.json
var UsageErrorTelemetryTaxonomy11JSON string

//go:embed usage-error-telemetry-1.4.schema.json
var UsageErrorTelemetry14SchemaJSON string

//go:embed usage-error-taxonomy-1.2.json
var UsageErrorTelemetryTaxonomy12JSON string

//go:embed cli-error-1.0.schema.json
var CLIErrorSchemaJSON string

//go:embed usage-error-telemetry-1.5.schema.json
var UsageErrorTelemetry15SchemaJSON string

//go:embed usage-error-taxonomy-1.3.json
var UsageErrorTelemetryTaxonomy13JSON string

//go:embed usage-error-groups-1.0.schema.json
var UsageErrorGroupsSchemaJSON string

//go:embed usage-error-triage-plan-1.0.schema.json
var UsageErrorTriagePlanSchemaJSON string

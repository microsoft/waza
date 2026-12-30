package usagetelemetry

// Taxonomy 1.3 project configuration load failures.
const (
	ErrorRunConfigInvalid                ErrorCode = "run_config_invalid"
	ErrorResultsConfigInvalid            ErrorCode = "results_config_invalid"
	ErrorCheckConfigInvalid              ErrorCode = "check_config_invalid"
	ErrorInitConfigInvalid               ErrorCode = "init_config_invalid"
	ErrorRegistrySearchConfigInvalid     ErrorCode = "registry_search_config_invalid"
	ErrorQualityConfigInvalid            ErrorCode = "quality_config_invalid"
	ErrorAdversarialProjectConfigInvalid ErrorCode = "adversarial_project_config_invalid"
)

const hintProjectConfig = "Fix the .waza.yaml error shown above; the waza-yaml reference page lists every field."

var _ = registerErrors(
	runSpec13(ErrorRunConfigInvalid, "input", FaultUser, hintProjectConfig),
	runSpec13(ErrorResultsConfigInvalid, "input", FaultUser, hintProjectConfig),
	runSpec13(ErrorCheckConfigInvalid, "input", FaultUser, hintProjectConfig),
	runSpec13(ErrorInitConfigInvalid, "input", FaultUser, hintProjectConfig),
	runSpec13(ErrorRegistrySearchConfigInvalid, "input", FaultUser, hintProjectConfig),
	runSpec13(ErrorQualityConfigInvalid, "input", FaultUser, hintProjectConfig),
	runSpec13(ErrorAdversarialProjectConfigInvalid, "input", FaultUser, hintProjectConfig),
)

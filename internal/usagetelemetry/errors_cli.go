package usagetelemetry

const (
	ErrorCLIUnknownCommand         ErrorCode = "cli_unknown_command"
	ErrorCLIUnknownFlag            ErrorCode = "cli_unknown_flag"
	ErrorCLIInvalidFlagValue       ErrorCode = "cli_invalid_flag_value"
	ErrorCLIInvalidArguments       ErrorCode = "cli_invalid_arguments"
	ErrorCLIMissingRequiredFlag    ErrorCode = "cli_missing_required_flag"
	ErrorCLIInvalidFlagCombination ErrorCode = "cli_invalid_flag_combination"

	// Pre-entry Args failures that choose their own exit status.
	ErrorAssureCalibrateOutputUnsupported ErrorCode = "assure_calibrate_output_unsupported"
	ErrorComparePolicyWithResultFiles     ErrorCode = "compare_policy_with_result_files"
)

func cliInputSpec(code ErrorCode, hint string) ErrorSpec {
	return ErrorSpec{Code: code, Stage: "input", Taxonomy: ErrorTaxonomy13Version, Schema: "1.5", Fault: FaultUser, Hint: hint}
}

var _ = registerErrors(
	cliInputSpec(ErrorCLIUnknownCommand, "Check the command name; run `waza --help` to list the available commands."),
	cliInputSpec(ErrorCLIUnknownFlag, "Check the flag spelling; run the command with --help to list its flags."),
	cliInputSpec(ErrorCLIInvalidFlagValue, "Give the flag a valid value; run the command with --help to see what it accepts."),
	cliInputSpec(ErrorCLIInvalidArguments, "Check the arguments; run the command with --help to see its usage."),
	cliInputSpec(ErrorCLIMissingRequiredFlag, "Add the required flag; run the command with --help to see which flags are required."),
	cliInputSpec(ErrorCLIInvalidFlagCombination, "Fix the flag combination; run the command with --help to see which flags go together."),
	cliInputSpec(ErrorAssureCalibrateOutputUnsupported,
		"Omit --output and read the calibration report from stdout, because this platform cannot replace the file atomically."),
	cliInputSpec(ErrorComparePolicyWithResultFiles,
		"Remove the positional result files, because --release-policy, --collection-dir and assessment flags read their paired collection instead."),
)

package usagetelemetry

import "net/http"

// OverrideErrorCollectionForTesting enables or disables schema 1.2 error
// classification for tests. It is not reachable from any CLI flag, environment
// variable, or configuration file.
func OverrideErrorCollectionForTesting(on bool) (restore func()) {
	prev := errorCollectionOn
	errorCollectionOn = on
	return func() { errorCollectionOn = prev }
}

// OverrideErrorTaxonomy11ForTesting enables or disables schema 1.3 (taxonomy
// 1.1) classification for tests. It is not reachable from any CLI flag,
// environment variable, or configuration file.
func OverrideErrorTaxonomy11ForTesting(on bool) (restore func()) {
	prev := errorTaxonomy11On
	errorTaxonomy11On = on
	return func() { errorTaxonomy11On = prev }
}

// OverrideErrorTaxonomy12ForTesting enables or disables schema 1.4 (taxonomy
// 1.2) classification for tests. It is not reachable from any CLI flag,
// environment variable, or configuration file.
func OverrideErrorTaxonomy12ForTesting(on bool) (restore func()) {
	prev := errorTaxonomy12On
	errorTaxonomy12On = on
	return func() { errorTaxonomy12On = prev }
}

// OverrideErrorTaxonomy13ForTesting enables or disables schema 1.5 (taxonomy
// 1.3) classification for tests. It is not reachable from any CLI flag,
// environment variable, or configuration file.
func OverrideErrorTaxonomy13ForTesting(on bool) (restore func()) {
	prev := errorTaxonomy13On
	errorTaxonomy13On = on
	return func() { errorTaxonomy13On = prev }
}

// OverrideActivationForTesting replaces the build-time activation decisions so
// tests can drive a local fake collector. It is not reachable from any CLI
// flag, environment variable, or configuration file. The returned function
// restores the previous values. Overridden activation also admits development
// builds so tests need not stamp a release version.
func OverrideActivationForTesting(collector string, httpClient *http.Client, defaultOn, ciOn bool) (restore func()) {
	prevEndpoint, prevClient, prevDefault, prevCI, prevDev := endpoint, testHTTPClient, defaultCollectionOn, ciCollectionOn, devBuildCollectionOn
	endpoint, testHTTPClient, defaultCollectionOn, ciCollectionOn, devBuildCollectionOn = collector, httpClient, defaultOn, ciOn, true
	return func() {
		discardPending()
		endpoint, testHTTPClient, defaultCollectionOn, ciCollectionOn, devBuildCollectionOn = prevEndpoint, prevClient, prevDefault, prevCI, prevDev
	}
}

// RegisterErrorForTesting registers one code for tests, such as a waza-fault
// code before any exists. The returned function removes it again.
func RegisterErrorForTesting(spec ErrorSpec) (restore func()) {
	registerErrors(spec)
	return func() { delete(errorRegistry, spec.Code) }
}

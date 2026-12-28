package usagetelemetry

import (
	"os"
	"testing"
)

var shippedEndpoint, shippedDefaultOn, shippedCIOn, shippedDevOn = endpoint, defaultCollectionOn, ciCollectionOn, devBuildCollectionOn

var shippedErrorCollectionOn, shippedErrorTaxonomy11On, shippedErrorTaxonomy12On = errorCollectionOn, errorTaxonomy11On, errorTaxonomy12On

var shippedSpoolOn = spoolOnShutdown

// TestMain makes the package inert so no test can reach the real collector;
// tests opt in to a local fake collector with activate. The shutdown spool is
// enabled so its tests exercise the production path.
func TestMain(m *testing.M) {
	OverrideActivationForTesting("", nil, false, false)
	spoolOnShutdown = true
	os.Exit(m.Run())
}

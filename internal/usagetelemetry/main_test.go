package usagetelemetry

import (
	"os"
	"testing"
)

var shippedEndpoint, shippedDefaultOn, shippedCIOn, shippedDevOn = endpoint, defaultCollectionOn, ciCollectionOn, devBuildCollectionOn

var shippedErrorCollectionOn, shippedErrorTaxonomy11On, shippedErrorTaxonomy12On = errorCollectionOn, errorTaxonomy11On, errorTaxonomy12On

// TestMain makes the package inert so no test can reach the real collector;
// tests opt in to a local fake collector with activate.
func TestMain(m *testing.M) {
	OverrideActivationForTesting("", nil, false, false)
	os.Exit(m.Run())
}

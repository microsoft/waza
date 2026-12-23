package config

// DefaultPublicRegistryURL is a reserved, non-fetchable placeholder for the
// built-in public registry index source until a real index is published (#1202).
const DefaultPublicRegistryURL = "https://example.com/waza-registry"

// RegistrySource describes one configured registry index source used for
// discovery. Resolver/package content remains canonical outside the index.
type RegistrySource struct {
	Name     string `yaml:"name" json:"name"`
	URL      string `yaml:"url" json:"url"`
	Priority int    `yaml:"priority,omitempty" json:"priority,omitempty"`
}

// DefaultRegistrySources returns the built-in public registry sources.
func DefaultRegistrySources() []RegistrySource {
	return []RegistrySource{
		{
			Name: "public",
			URL:  DefaultPublicRegistryURL,
		},
	}
}

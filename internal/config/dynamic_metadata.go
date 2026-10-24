package config

import "fmt"

// DynamicMetadata selects which dynamic metadata is stored.
type DynamicMetadata struct {
	// FilterNamespaces lists the filter namespaces (e.g.
	// `envoy.filters.http.ext_authz`) whose keys are kept as
	// `<filter>.<key>`. Empty keeps none.
	FilterNamespaces []string `yaml:"filter_namespaces"`
}

func (d DynamicMetadata) validate() []error {
	var errs []error
	for i, ns := range d.FilterNamespaces {
		if ns == "" {
			errs = append(errs, fmt.Errorf("dynamic_metadata.filter_namespaces[%d] must not be empty", i))
		}
	}
	return errs
}

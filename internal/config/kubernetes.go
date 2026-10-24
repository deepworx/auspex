package config

import (
	"fmt"
	"net/netip"
)

// Kubernetes configures Kubernetes Enrichment.
type Kubernetes struct {
	// PodCIDRs are the cluster's pod ranges. An address inside one that
	// matches no pod is `unresolved` instead of `external`.
	PodCIDRs []string `yaml:"pod_cidrs"`
	// PodLabels and NamespaceLabels are the label keys copied into each
	// Workload's label maps. Other labels are dropped from the cache.
	PodLabels       []string `yaml:"pod_labels"`
	NamespaceLabels []string `yaml:"namespace_labels"`
}

func defaultKubernetes() Kubernetes {
	return Kubernetes{}
}

// PodPrefixes returns PodCIDRs parsed. Call it only on a validated config.
func (k Kubernetes) PodPrefixes() []netip.Prefix {
	prefixes := make([]netip.Prefix, 0, len(k.PodCIDRs))
	for _, cidr := range k.PodCIDRs {
		if p, err := netip.ParsePrefix(cidr); err == nil {
			prefixes = append(prefixes, p.Masked())
		}
	}
	return prefixes
}

func (k Kubernetes) validate() []error {
	var errs []error
	for _, cidr := range k.PodCIDRs {
		if _, err := netip.ParsePrefix(cidr); err != nil {
			errs = append(errs, fmt.Errorf("kubernetes.pod_cidrs: invalid CIDR %q", cidr))
		}
	}
	return errs
}

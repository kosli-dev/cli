package gke

import (
	"slices"
	"strings"

	"github.com/kosli-dev/cli/internal/filters"
)

// Filter selects pods by cluster, location and namespace; an unset part selects
// every value. Selection runs client side because ListAssets has no content filter.
type Filter struct {
	Clusters   filters.ResourceFilterOptions
	Locations  []string
	Namespaces filters.ResourceFilterOptions
}

// Select returns the pods that match every part of f.
func (f Filter) Select(pods []Pod) ([]Pod, error) {
	clusters := f.Clusters.Compile()
	namespaces := f.Namespaces.Compile()
	selected := []Pod{}
	for _, p := range pods {
		if len(f.Locations) > 0 && !slices.ContainsFunc(f.Locations, func(l string) bool { return inLocation(p.Location, l) }) {
			continue
		}
		included, err := clusters.ShouldInclude(p.Cluster)
		if err != nil {
			return nil, err
		}
		if !included {
			continue
		}
		included, err = namespaces.ShouldInclude(p.Pod.Namespace)
		if err != nil {
			return nil, err
		}
		if included {
			selected = append(selected, p)
		}
	}
	return selected, nil
}

// inLocation reports whether a cluster location is l or, when l is a region, one
// of its zones, which are named <region>-<letter>.
func inLocation(location, l string) bool {
	return location == l || strings.HasPrefix(location, l+"-")
}

package model

import (
	"fmt"

	"k8s.io/apimachinery/pkg/api/resource"
)

// ValidResources checks quantities and request/limit ordering using the same
// quantity parser as Kubernetes. Audit requires strictly positive values.
func ValidResources(requests, limits map[string]any, required bool) error {
	for _, key := range []string{"cpu", "memory"} {
		var values [2]*resource.Quantity
		for i, source := range []map[string]any{requests, limits} {
			value, exists := source[key]
			if !exists || value == nil || fmt.Sprint(value) == "" {
				if required {
					return fmt.Errorf("missing %s quantity", key)
				}
				continue
			}
			parsed, err := resource.ParseQuantity(fmt.Sprint(value))
			if err != nil || parsed.Sign() < 0 || required && parsed.Sign() == 0 {
				return fmt.Errorf("invalid %s quantity %v", key, value)
			}
			values[i] = &parsed
		}
		if values[0] != nil && values[1] != nil && values[0].Cmp(*values[1]) > 0 {
			return fmt.Errorf("%s request exceeds limit", key)
		}
	}
	return nil
}

// DefaultResources keeps source requests/limits valid when filling omitted
// fields. Kubernetes defaults a missing request to its supplied limit.
func DefaultResources(c *Container) error {
	if err := ValidResources(map[string]any{"cpu": c.Resources.RequestsCPU, "memory": c.Resources.RequestsMemory}, map[string]any{"cpu": c.Resources.LimitsCPU, "memory": c.Resources.LimitsMemory}, false); err != nil {
		return err
	}
	fill := func(request, limit *string, defaultRequest, defaultLimit string) {
		if *request == "" && *limit != "" {
			*request = *limit
		}
		if *request == "" {
			*request = defaultRequest
		}
		if *limit == "" {
			*limit = defaultLimit
			req, _ := resource.ParseQuantity(*request)
			lim, _ := resource.ParseQuantity(*limit)
			if req.Cmp(lim) > 0 {
				*limit = *request
			}
		}
	}
	fill(&c.Resources.RequestsCPU, &c.Resources.LimitsCPU, "100m", "500m")
	fill(&c.Resources.RequestsMemory, &c.Resources.LimitsMemory, "128Mi", "512Mi")
	return nil
}

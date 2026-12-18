package model

import "testing"

func TestDefaultResourcesRespectSourceBounds(t *testing.T) {
	for _, source := range []Resources{
		{LimitsCPU: "10m", LimitsMemory: "16Mi"},
		{RequestsCPU: "2", RequestsMemory: "2Gi"},
		{RequestsCPU: "100m", LimitsCPU: "1", RequestsMemory: "128Mi", LimitsMemory: "1Gi"},
	} {
		c := Container{Resources: source}
		if err := DefaultResources(&c); err != nil {
			t.Fatal(err)
		}
		if err := ValidResources(map[string]any{"cpu": c.Resources.RequestsCPU, "memory": c.Resources.RequestsMemory}, map[string]any{"cpu": c.Resources.LimitsCPU, "memory": c.Resources.LimitsMemory}, true); err != nil {
			t.Fatalf("defaults produced invalid resources: %+v: %v", c.Resources, err)
		}
	}
}

func TestImageDigestSplit(t *testing.T) {
	for _, image := range []string{"nginx@sha256:abcd", "localhost:5000/app:v1@sha256:abcd"} {
		repo, tag := SplitImage(image)
		if repo != image || tag != "" {
			t.Fatalf("digest split: %q %q", repo, tag)
		}
	}
}

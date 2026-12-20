package yaml

import (
	"testing"

	"github.com/KADHIRAVANEG/helmify/internal/model"
)

func FuzzParseManifests(f *testing.F) {
	for _, input := range []string{"kind: Deployment\nmetadata: {name: app}\nspec: {}\n", "kind: Secret\nmetadata: {name: ignored}\n", "kind: [", ""} {
		f.Add([]byte(input))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 65536 {
			return
		}
		project := &model.Project{Name: "fuzz"}
		if err := parseBytes(raw, project); err != nil {
			return
		}
		for _, workload := range project.Workloads {
			if workload.Container.Name == "" || workload.Container.Image == "" || workload.Replicas < 0 {
				t.Fatal("incomplete workload accepted")
			}
		}
	})
}

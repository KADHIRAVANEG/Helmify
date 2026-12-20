package audit

import "testing"

func FuzzDecodeManifests(f *testing.F) {
	for _, input := range []string{hardenedPod, isolationPolicy, "kind: [", "kind: List\nitems: []\n", "# {{ template }}\nkind: Pod\n"} {
		f.Add([]byte(input))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 65536 {
			return
		}
		docs, err := decodeYAML(raw)
		if err != nil {
			return
		}
		for _, doc := range docs {
			switch doc.Kind {
			case "Pod", "Deployment", "StatefulSet", "DaemonSet", "Job", "CronJob":
				for _, finding := range auditWorkload(doc) {
					if finding.Check == "" || finding.Resource == "" {
						t.Fatal("audit emitted an unidentified finding")
					}
				}
			}
		}
	})
}

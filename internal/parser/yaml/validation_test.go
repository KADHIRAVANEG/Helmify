package yaml

import (
	"strings"
	"testing"

	"github.com/KADHIRAVANEG/helmify/internal/model"
)

func TestRejectMalformedContainerFields(t *testing.T) {
	base := "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: app}\nspec:\n  template:\n    spec:\n      containers:\n        - name: app\n          image: nginx\n"
	for _, field := range []string{
		`command: echo hello`,
		`command: [echo, null]`,
		`args: [1, true]`,
		`env: {NAME: value}`,
		`env: [invalid]`,
		`env: [{value: secret}]`,
		`env: [{name: NAME, valueFrom: secret}]`,
		`env: [{name: NAME, valueFrom: {}}]`,
		`env: [{name: NAME, value: secret, valueFrom: {secretKeyRef: {name: db, key: password}}}]`,
		`ports: {containerPort: 80}`,
		`resources: invalid`,
		`resources: {requests: invalid}`,
	} {
		t.Run(field, func(t *testing.T) {
			project := &model.Project{Name: "test"}
			err := parseBytes([]byte(base+"          "+field+"\n"), project)
			if err == nil {
				t.Fatal("malformed container configuration was silently accepted")
			}
			if strings.Contains(err.Error(), "secret") {
				t.Fatal("error exposed an input value")
			}
		})
	}
}

func TestOptionalNullFieldsRemainValid(t *testing.T) {
	source := `kind: Deployment
metadata: {name: app}
spec:
  template:
    spec:
      containers:
        - name: app
          image: nginx
          command: null
          args: ["", "say hello"]
          env:
            - name: KEY
              value: ""
              valueFrom: {secretKeyRef: {name: db, key: password}}
          resources: null
`
	project := &model.Project{Name: "test"}
	if err := parseBytes([]byte(source), project); err != nil {
		t.Fatal(err)
	}
	c := project.Workloads[0].Container
	if len(c.Args) != 2 || c.Args[0] != "" || len(c.Env) != 1 || c.Env[0].ValueFrom == nil {
		t.Fatal("valid input changed")
	}
}

package generator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KADHIRAVANEG/helmify/internal/model"
)

func TestGenerate_CronJobOnlyDoesNotPanic(t *testing.T) {
	out := t.TempDir()
	proj := &model.Project{
		Name: "cron-only",
		CronJobs: []model.CronJob{
			{
				Name:     "nightly_job",
				Schedule: "0 2 * * *",
				Container: model.Container{
					Name:    "runner",
					Image:   "busybox",
					Tag:     "1.36",
					Command: []string{"/bin/sh", "-c"},
					Args:    []string{"echo hello"},
				},
			},
		},
	}

	if err := Generate(proj, Options{OutputDir: out, Secure: true, RBAC: true}); err != nil {
		t.Fatalf("Generate failed for cron-only project: %v", err)
	}

	cjBytes, err := os.ReadFile(filepath.Join(out, "templates", "cronjob-nightly-job.yaml"))
	if err != nil {
		t.Fatalf("reading generated cronjob template: %v", err)
	}
	cj := string(cjBytes)
	if !strings.Contains(cj, "command:") || !strings.Contains(cj, "args:") {
		t.Errorf("expected command and args in cronjob template, got:\n%s", cj)
	}
}

func TestGenerate_ServiceSelectorAndNetworkPolicy(t *testing.T) {
	out := t.TempDir()
	proj := &model.Project{
		Name: "My_App",
		Workloads: []model.Workload{
			{
				Kind:     "Deployment",
				Name:     "api_server",
				Replicas: 2,
				Container: model.Container{
					Name:    "api",
					Image:   "example/api",
					Tag:     "v1",
					Command: []string{"./api"},
					Args:    []string{"--serve"},
				},
			},
		},
		Services: []model.Service{
			{
				Name:       "api_server",
				Type:       "ClusterIP",
				Port:       80,
				TargetPort: 8080,
				Protocol:   "TCP",
			},
		},
		Ingresses: []model.Ingress{
			{
				Name:        "api-ing",
				Host:        "api.example.com",
				Path:        "/",
				Port:        80,
				ServiceName: "api-server",
				Class:       "nginx",
			},
		},
	}

	if err := Generate(proj, Options{
		OutputDir: out,
		Secure:    true,
		RBAC:      true,
		ArgoCD:    true,
		Flux:      true,
	}); err != nil {
		t.Fatalf("Generate failed: %v", err)
	}

	svcBytes, err := os.ReadFile(filepath.Join(out, "templates", "service-api-server.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(svcBytes), "app.kubernetes.io/name: api-server") {
		t.Errorf("expected service selector to include app.kubernetes.io/name: api-server, got:\n%s", string(svcBytes))
	}

	npBytes, err := os.ReadFile(filepath.Join(out, "templates", "networkpolicy-api-server.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	np := string(npBytes)
	if !strings.Contains(np, "ingress: []") || !strings.Contains(np, "namespaceSelector: {}") {
		t.Errorf("expected default-deny ingress and namespaceSelector DNS egress, got:\n%s", np)
	}

	ingBytes, err := os.ReadFile(filepath.Join(out, "templates", "ingress-api-ing.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	ing := string(ingBytes)
	if !strings.Contains(ing, "ingressClassName: nginx") || !strings.Contains(ing, "-api-server") {
		t.Errorf("unexpected ingress template:\n%s", ing)
	}

	depBytes, err := os.ReadFile(filepath.Join(out, "templates", "deployment-api-server.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	dep := string(depBytes)
	if !strings.Contains(dep, "mountPath: /tmp") || !strings.Contains(dep, "emptyDir:") {
		t.Errorf("expected /tmp emptyDir mount in secure deployment template, got:\n%s", dep)
	}
}

func TestGenerate_MultiContainerSidecar(t *testing.T) {
	out := t.TempDir()
	proj := &model.Project{
		Name: "multi",
		Workloads: []model.Workload{
			{
				Kind:     "Deployment",
				Name:     "app",
				Replicas: 1,
				Container: model.Container{
					Name:  "main",
					Image: "nginx",
					Tag:   "1.27",
				},
				Sidecars: []model.Container{
					{
						Name:  "metrics-exporter",
						Image: "prom/nginx-exporter",
						Tag:   "latest",
					},
				},
			},
		},
	}

	if err := Generate(proj, Options{OutputDir: out, Secure: true}); err != nil {
		t.Fatalf("Generate failed: %v", err)
	}

	depBytes, err := os.ReadFile(filepath.Join(out, "templates", "deployment-app.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	dep := string(depBytes)
	if !strings.Contains(dep, "- name: metrics-exporter") || !strings.Contains(dep, "prom/nginx-exporter:latest") {
		t.Errorf("expected sidecar container in deployment template, got:\n%s", dep)
	}
}

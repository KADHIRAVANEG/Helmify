// Package generator scaffolds a full Helm chart (Chart.yaml, values.yaml,
// templates/*) on disk from a model.Project.
package generator

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/KADHIRAVANEG/helmify/internal/model"
)

// Options controls how the chart is generated.
type Options struct {
	OutputDir string
	Secure    bool // when true, CIS-aligned security hardening is injected into templates
	ArgoCD    bool // when true, generates ArgoCD Application manifest
	Flux      bool // when true, generates Flux HelmRelease manifest
	RBAC      bool // when true, generates ServiceAccount, Role, RoleBinding
}

type valuesView struct {
	Project *model.Project
	Options Options
}

// Generate writes a complete Helm chart for proj into opts.OutputDir.
func Generate(proj *model.Project, opts Options) error {
	sanitizeProject(proj)

	dirs := []string{
		opts.OutputDir,
		filepath.Join(opts.OutputDir, "templates"),
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf("creating %s: %w", d, err)
		}
	}

	if err := writeFile(filepath.Join(opts.OutputDir, "Chart.yaml"), chartYAMLTemplate, proj); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(opts.OutputDir, "values.yaml"), valuesYAMLTemplate, valuesView{Project: proj, Options: opts}); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(opts.OutputDir, ".helmignore"), helmignoreTemplate, proj); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(opts.OutputDir, "templates", "_helpers.tpl"), helpersTemplate, proj); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(opts.OutputDir, "templates", "NOTES.txt"), notesTemplate, proj); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(opts.OutputDir, "README.md"), chartReadmeTemplate, proj); err != nil {
		return err
	}

	if opts.ArgoCD {
		if err := writeFile(filepath.Join(opts.OutputDir, "argocd-application.yaml"), argocdApplicationTemplate, proj); err != nil {
			return err
		}
	}
	if opts.Flux {
		if err := writeFile(filepath.Join(opts.OutputDir, "flux-helmrelease.yaml"), fluxHelmReleaseTemplate, proj); err != nil {
			return err
		}
	}

	if opts.RBAC {
		if err := writeFile(filepath.Join(opts.OutputDir, "templates", "serviceaccount.yaml"), serviceAccountTemplate, proj); err != nil {
			return err
		}
		if err := writeFile(filepath.Join(opts.OutputDir, "templates", "role.yaml"), roleTemplate, proj); err != nil {
			return err
		}
		if err := writeFile(filepath.Join(opts.OutputDir, "templates", "rolebinding.yaml"), roleBindingTemplate, proj); err != nil {
			return err
		}
	}

	for _, w := range proj.Workloads {
		w.Name = model.SanitizeName(w.Name)
		fname := fmt.Sprintf("%s-%s.yaml", strings.ToLower(w.Kind), w.Name)
		if err := writeFile(filepath.Join(opts.OutputDir, "templates", fname), workloadTemplate, workloadView{Project: proj, Workload: w, Secure: opts.Secure}); err != nil {
			return err
		}
		if opts.Secure {
			npFile := fmt.Sprintf("networkpolicy-%s.yaml", w.Name)
			if err := writeFile(filepath.Join(opts.OutputDir, "templates", npFile), networkPolicyTemplate, workloadView{Project: proj, Workload: w, Secure: opts.Secure}); err != nil {
				return err
			}
		}
	}

	for _, cj := range proj.CronJobs {
		cj.Name = model.SanitizeName(cj.Name)
		fname := fmt.Sprintf("cronjob-%s.yaml", cj.Name)
		if err := writeFile(filepath.Join(opts.OutputDir, "templates", fname), cronJobTemplate, cronJobView{Project: proj, CronJob: cj, Secure: opts.Secure}); err != nil {
			return err
		}
	}

	for _, s := range proj.Services {
		s.Name = model.SanitizeName(s.Name)
		fname := fmt.Sprintf("service-%s.yaml", s.Name)
		if err := writeFile(filepath.Join(opts.OutputDir, "templates", fname), serviceTemplate, serviceView{Project: proj, Service: s}); err != nil {
			return err
		}
	}

	for _, cm := range proj.ConfigMaps {
		cm.Name = model.SanitizeName(cm.Name)
		fname := fmt.Sprintf("configmap-%s.yaml", cm.Name)
		if err := writeFile(filepath.Join(opts.OutputDir, "templates", fname), configMapTemplate, configMapView{Project: proj, ConfigMap: cm}); err != nil {
			return err
		}
	}

	for _, ing := range proj.Ingresses {
		ing.Name = model.SanitizeName(ing.Name)
		fname := fmt.Sprintf("ingress-%s.yaml", ing.Name)
		if err := writeFile(filepath.Join(opts.OutputDir, "templates", fname), ingressTemplate, ingressView{Project: proj, Ingress: ing}); err != nil {
			return err
		}
	}

	return nil
}

type workloadView struct {
	Project  *model.Project
	Workload model.Workload
	Secure   bool
}

type cronJobView struct {
	Project *model.Project
	CronJob model.CronJob
	Secure  bool
}

type serviceView struct {
	Project *model.Project
	Service model.Service
}

type configMapView struct {
	Project   *model.Project
	ConfigMap model.ConfigMap
}

type ingressView struct {
	Project *model.Project
	Ingress model.Ingress
}

func sanitizeProject(proj *model.Project) {
	if proj == nil {
		return
	}
	proj.Name = model.SanitizeName(proj.Name)
	for i := range proj.Workloads {
		proj.Workloads[i].Name = model.SanitizeName(proj.Workloads[i].Name)
	}
	for i := range proj.CronJobs {
		proj.CronJobs[i].Name = model.SanitizeName(proj.CronJobs[i].Name)
	}
	for i := range proj.Services {
		proj.Services[i].Name = model.SanitizeName(proj.Services[i].Name)
	}
	for i := range proj.ConfigMaps {
		proj.ConfigMaps[i].Name = model.SanitizeName(proj.ConfigMaps[i].Name)
	}
	for i := range proj.Ingresses {
		proj.Ingresses[i].Name = model.SanitizeName(proj.Ingresses[i].Name)
	}
}

func writeFile(path, tmplText string, data any) error {
	t, err := template.New(filepath.Base(path)).Funcs(template.FuncMap{
		"default": func(def, val string) string {
			if val == "" {
				return def
			}
			return val
		},
	}).Parse(tmplText)
	if err != nil {
		return fmt.Errorf("parsing template for %s: %w", path, err)
	}

	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("creating %s: %w", path, err)
	}
	defer f.Close()

	if err := t.Execute(f, data); err != nil {
		return fmt.Errorf("rendering %s: %w", path, err)
	}
	return nil
}

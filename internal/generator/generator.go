// Package generator scaffolds a full Helm chart (Chart.yaml, values.yaml,
// templates/*) on disk from a model.Project.
package generator

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/KADHIRAVANEG/helmify/internal/model"
	goyaml "gopkg.in/yaml.v3"
)

// Options controls how the chart is generated.
type Options struct {
	OutputDir string
	Secure    bool   // when true, CIS-aligned security hardening is injected into templates
	ArgoCD    bool   // when true, generates ArgoCD Application manifest
	Flux      bool   // when true, generates Flux HelmRelease manifest
	RBAC      bool   // when true, generates ServiceAccount, Role, RoleBinding
	RepoURL   string // Git repository URL for ArgoCD/Flux manifests
	Namespace string // Target namespace for ArgoCD/Flux manifests (defaults to "default")
}

type valuesView struct {
	Project *model.Project
	Options Options
}

type gitopsView struct {
	Project   *model.Project
	RepoURL   string
	Namespace string
}

// Generate writes a complete Helm chart for proj into opts.OutputDir.
func Generate(proj *model.Project, opts Options) error {
	if (opts.ArgoCD || opts.Flux) && strings.TrimSpace(opts.RepoURL) == "" {
		return fmt.Errorf("RepoURL is required when ArgoCD or Flux is enabled")
	}
	if strings.TrimSpace(opts.Namespace) == "" {
		opts.Namespace = "default"
	}

	if proj == nil {
		return fmt.Errorf("project must not be nil")
	}
	sanitizeProject(proj)
	if err := validateProject(proj); err != nil {
		return err
	}
	if model.SanitizeName(opts.Namespace) != opts.Namespace || len(opts.Namespace) > 63 {
		return fmt.Errorf("invalid namespace %q", opts.Namespace)
	}

	dirs := []string{
		opts.OutputDir,
		filepath.Join(opts.OutputDir, "templates"),
	}
	for _, d := range dirs {
		if err := rejectSymlinkDirs(d); err != nil {
			return err
		}
		if err := os.MkdirAll(d, 0o750); err != nil {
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
		if err := writeFile(filepath.Join(opts.OutputDir, "argocd-application.yaml"), argocdApplicationTemplate, gitopsView{Project: proj, RepoURL: opts.RepoURL, Namespace: opts.Namespace}); err != nil {
			return err
		}
	}
	if opts.Flux {
		if err := writeFile(filepath.Join(opts.OutputDir, "flux-helmrelease.yaml"), fluxHelmReleaseTemplate, gitopsView{Project: proj, RepoURL: opts.RepoURL, Namespace: opts.Namespace}); err != nil {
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
			if err := writeFile(filepath.Join(opts.OutputDir, "templates", npFile), networkPolicyTemplate, networkPolicyView{Project: proj, Name: w.Name}); err != nil {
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
		if opts.Secure {
			npFile := fmt.Sprintf("networkpolicy-%s.yaml", cj.Name)
			if err := writeFile(filepath.Join(opts.OutputDir, "templates", npFile), networkPolicyTemplate, networkPolicyView{Project: proj, Name: cj.Name}); err != nil {
				return err
			}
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

type networkPolicyView struct {
	Project *model.Project
	Name    string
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
		if proj.Workloads[i].Kind == "" {
			proj.Workloads[i].Kind = "Deployment"
		}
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
		proj.Ingresses[i].ServiceName = model.SanitizeName(proj.Ingresses[i].ServiceName)
		proj.Ingresses[i].Name = model.SanitizeName(proj.Ingresses[i].Name)
	}
}

func writeFile(path, tmplText string, data any) error {
	t, err := template.New(filepath.Base(path)).Funcs(template.FuncMap{
		"yamlQuote": func(s string) string { return fmt.Sprintf("%q", s) },
		"helmQuote": func(s string) string {
			return strings.ReplaceAll(fmt.Sprintf("%q", s), "{{", `{{ "{{" }}`)
		},
		"default": func(def, val string) string {
			if val == "" {
				return def
			}
			return val
		},
		"toYAMLIndent": yamlIndent,
		"toHelmYAMLIndent": func(v any, spaces int) (string, error) {
			out, err := yamlIndent(v, spaces)
			return strings.ReplaceAll(out, "{{", `{{ "{{" }}`), err
		},
	}).Parse(tmplText)
	if err != nil {
		return fmt.Errorf("parsing template for %s: %w", path, err)
	}

	var rendered bytes.Buffer
	if err := t.Execute(&rendered, data); err != nil {
		return fmt.Errorf("rendering %s: %w", path, err)
	}
	// Rename replaces a destination symlink rather than following it, and
	// prevents failed renders from truncating an existing chart file.
	f, err := os.CreateTemp(filepath.Dir(path), ".helmify-*")
	if err != nil {
		return fmt.Errorf("creating %s: %w", path, err)
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(rendered.Bytes()); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}

func rejectSymlinkDirs(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	for dir := abs; ; dir = filepath.Dir(dir) {
		st, err := os.Lstat(dir)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil && st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("output directory contains symlink: %s", dir)
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	return nil
}

func validateProject(proj *model.Project) error {
	valid := func(name string) error {
		if name == "" || len(name) > 63 {
			return fmt.Errorf("resource name must contain 1-63 DNS label characters: %q", name)
		}
		return nil
	}
	if err := valid(proj.Name); err != nil {
		return err
	}
	names := make(map[string]bool)
	add := func(kind, name string) error {
		if err := valid(name); err != nil {
			return err
		}
		key := kind + "/" + name
		if names[key] {
			return fmt.Errorf("duplicate resource name after normalization: %s", key)
		}
		names[key] = true
		return nil
	}
	values := make(map[string]bool)
	addWorkload := func(kind, name string) error {
		if values[name] || name == "security" || name == "rbac" {
			return fmt.Errorf("conflicting workload values key: %s", name)
		}
		values[name] = true
		return add(kind, name)
	}
	for _, w := range proj.Workloads {
		if w.Kind != "Deployment" && w.Kind != "StatefulSet" && w.Kind != "DaemonSet" {
			return fmt.Errorf("unsupported workload kind %q", w.Kind)
		}
		if err := addWorkload(w.Kind, w.Name); err != nil {
			return err
		}
	}
	for _, c := range proj.CronJobs {
		if err := addWorkload("CronJob", c.Name); err != nil {
			return err
		}
	}
	for _, v := range proj.Services {
		if err := add("Service", v.Name); err != nil {
			return err
		}
	}
	for _, v := range proj.ConfigMaps {
		if err := add("ConfigMap", v.Name); err != nil {
			return err
		}
	}
	for _, v := range proj.Ingresses {
		if err := add("Ingress", v.Name); err != nil {
			return err
		}
	}
	return nil
}

func yamlIndent(v any, spaces int) (string, error) {
	b, err := goyaml.Marshal(v)
	if err != nil {
		return "", err
	}
	pad := strings.Repeat(" ", spaces)
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	for i := range lines {
		lines[i] = pad + lines[i]
	}
	return strings.Join(lines, "\n"), nil
}

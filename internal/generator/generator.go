// Package generator scaffolds a full Helm chart (Chart.yaml, values.yaml,
// templates/*) on disk from a model.Project.
package generator

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"regexp"

	"github.com/KADHIRAVANEG/helmify/internal/model"
	"github.com/KADHIRAVANEG/helmify/internal/safeio"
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
	Project    *model.Project
	Options    Options
	DisableTmp bool
}

type gitopsView struct {
	Project   *model.Project
	RepoURL   string
	Namespace string
	ChartPath string
}

// Generate writes a complete Helm chart for proj into opts.OutputDir.
//
//nolint:gocyclo // Explicit per-field validation and conversion branches are regression-tested together.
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
	if err := resolveSelectors(proj); err != nil {
		return err
	}
	sanitizeProject(proj)
	for i := range proj.Workloads {
		normalizeContainer(&proj.Workloads[i].Container)
		for j := range proj.Workloads[i].Sidecars {
			normalizeContainer(&proj.Workloads[i].Sidecars[j])
		}
		if err := model.DefaultResources(&proj.Workloads[i].Container); err != nil {
			return err
		}
		for j := range proj.Workloads[i].Sidecars {
			if err := model.DefaultResources(&proj.Workloads[i].Sidecars[j]); err != nil {
				return err
			}
		}
	}
	for i := range proj.CronJobs {
		normalizeContainer(&proj.CronJobs[i].Container)
		for j := range proj.CronJobs[i].Sidecars {
			normalizeContainer(&proj.CronJobs[i].Sidecars[j])
		}
		if err := model.DefaultResources(&proj.CronJobs[i].Container); err != nil {
			return err
		}
		for j := range proj.CronJobs[i].Sidecars {
			if err := model.DefaultResources(&proj.CronJobs[i].Sidecars[j]); err != nil {
				return err
			}
		}
	}
	if err := validateProject(proj); err != nil {
		return err
	}
	if opts.RBAC {
		for i := range proj.Workloads {
			if _, exists := proj.Workloads[i].PodExtras["serviceAccountName"]; exists {
				fmt.Fprintf(os.Stderr, "warning: %s/%s: --rbac replaces the source serviceAccountName with the generated chart account\n", proj.Workloads[i].Kind, proj.Workloads[i].Name)
			}
			delete(proj.Workloads[i].PodExtras, "serviceAccountName")
		}
		for i := range proj.CronJobs {
			if _, exists := proj.CronJobs[i].PodExtras["serviceAccountName"]; exists {
				fmt.Fprintf(os.Stderr, "warning: CronJob/%s: --rbac replaces the source serviceAccountName with the generated chart account\n", proj.CronJobs[i].Name)
			}
			delete(proj.CronJobs[i].PodExtras, "serviceAccountName")
		}
	}
	if opts.Secure {
		for _, w := range proj.Workloads {
			if w.PodExtras["securityContext"] != nil {
				fmt.Fprintf(os.Stderr, "warning: %s/%s: --secure replaces the source pod securityContext\n", w.Kind, w.Name)
			}
		}
		for _, c := range proj.CronJobs {
			if c.PodExtras["securityContext"] != nil {
				fmt.Fprintf(os.Stderr, "warning: CronJob/%s: --secure replaces the source pod securityContext\n", c.Name)
			}
		}
	}
	if model.SanitizeName(opts.Namespace) != opts.Namespace || len(opts.Namespace) > 63 {
		return fmt.Errorf("invalid namespace %q", opts.Namespace)
	}

	files := make(chartFiles)

	if err := files.render(filepath.Join("Chart.yaml"), chartYAMLTemplate, proj); err != nil {
		return err
	}
	if err := files.render(filepath.Join("values.yaml"), valuesYAMLTemplate, valuesView{Project: proj, Options: opts, DisableTmp: hasSourceVolumes(proj)}); err != nil {
		return err
	}
	if err := files.render(filepath.Join(".helmignore"), helmignoreTemplate, proj); err != nil {
		return err
	}
	if err := files.render(filepath.Join("templates", "_helpers.tpl"), helpersTemplate, proj); err != nil {
		return err
	}
	if err := files.render(filepath.Join("templates", "NOTES.txt"), notesTemplate, proj); err != nil {
		return err
	}
	if err := files.render(filepath.Join("README.md"), chartReadmeTemplate, proj); err != nil {
		return err
	}

	if opts.ArgoCD {
		if err := files.render(filepath.Join("argocd-application.yaml"), argocdApplicationTemplate, gitopsView{Project: proj, RepoURL: opts.RepoURL, Namespace: opts.Namespace, ChartPath: chartPath(opts.OutputDir)}); err != nil {
			return err
		}
	}
	if opts.Flux {
		if err := files.render(filepath.Join("flux-helmrelease.yaml"), fluxHelmReleaseTemplate, gitopsView{Project: proj, RepoURL: opts.RepoURL, Namespace: opts.Namespace, ChartPath: chartPath(opts.OutputDir)}); err != nil {
			return err
		}
	}

	if opts.RBAC {
		if err := files.render(filepath.Join("templates", "serviceaccount.yaml"), serviceAccountTemplate, proj); err != nil {
			return err
		}
		if err := files.render(filepath.Join("templates", "role.yaml"), roleTemplate, proj); err != nil {
			return err
		}
		if err := files.render(filepath.Join("templates", "rolebinding.yaml"), roleBindingTemplate, proj); err != nil {
			return err
		}
	}

	for _, w := range proj.Workloads {
		w.Name = model.SanitizeName(w.Name)
		fname := fmt.Sprintf("%s-%s.yaml", strings.ToLower(w.Kind), w.Name)
		if err := files.render(filepath.Join("templates", fname), workloadTemplate, workloadView{Project: proj, Workload: w, Secure: opts.Secure}); err != nil {
			return err
		}
		if opts.Secure {
			npFile := fmt.Sprintf("networkpolicy-%s.yaml", w.Name)
			if err := files.render(filepath.Join("templates", npFile), networkPolicyTemplate, networkPolicyView{Project: proj, Name: w.Name}); err != nil {
				return err
			}
		}
	}

	for _, cj := range proj.CronJobs {
		cj.Name = model.SanitizeName(cj.Name)
		fname := fmt.Sprintf("cronjob-%s.yaml", cj.Name)
		if err := files.render(filepath.Join("templates", fname), cronJobTemplate, cronJobView{Project: proj, CronJob: cj, Secure: opts.Secure}); err != nil {
			return err
		}
		if opts.Secure {
			npFile := fmt.Sprintf("networkpolicy-%s.yaml", cj.Name)
			if err := files.render(filepath.Join("templates", npFile), networkPolicyTemplate, networkPolicyView{Project: proj, Name: cj.Name}); err != nil {
				return err
			}
		}
	}

	for _, s := range proj.Services {
		s.Name = model.SanitizeName(s.Name)
		fname := fmt.Sprintf("service-%s.yaml", s.Name)
		if err := files.render(filepath.Join("templates", fname), serviceTemplate, serviceView{Project: proj, Service: s}); err != nil {
			return err
		}
	}

	for _, cm := range proj.ConfigMaps {
		cm.Name = model.SanitizeName(cm.Name)
		fname := fmt.Sprintf("configmap-%s.yaml", cm.Name)
		if err := files.render(filepath.Join("templates", fname), configMapTemplate, configMapView{Project: proj, ConfigMap: cm}); err != nil {
			return err
		}
	}

	for _, ing := range proj.Ingresses {
		ing.Name = model.SanitizeName(ing.Name)
		fname := fmt.Sprintf("ingress-%s.yaml", ing.Name)
		if err := files.render(filepath.Join("templates", fname), ingressTemplate, ingressView{Project: proj, Ingress: ing}); err != nil {
			return err
		}
	}

	return files.commit(opts.OutputDir)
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
		for _, key := range []string{"app.kubernetes.io/name", "app.kubernetes.io/instance"} {
			delete(proj.Workloads[i].PodLabels, key)
		}
		proj.Workloads[i].ServiceName = model.SanitizeName(proj.Workloads[i].ServiceName)
		if proj.Workloads[i].Kind == "" {
			proj.Workloads[i].Kind = "Deployment"
		}
	}
	for i := range proj.CronJobs {
		proj.CronJobs[i].Name = model.SanitizeName(proj.CronJobs[i].Name)
	}
	for i := range proj.Services {
		proj.Services[i].Name = model.SanitizeName(proj.Services[i].Name)
		if proj.Services[i].Protocol == "" {
			proj.Services[i].Protocol = "TCP"
		}
		for j := range proj.Services[i].Ports {
			if proj.Services[i].Ports[j].Protocol == "" {
				proj.Services[i].Ports[j].Protocol = "TCP"
			}
		}
	}
	for i := range proj.ConfigMaps {
		proj.ConfigMaps[i].Name = model.SanitizeName(proj.ConfigMaps[i].Name)
	}
	for i := range proj.Ingresses {
		proj.Ingresses[i].ServiceName = model.SanitizeName(proj.Ingresses[i].ServiceName)
		proj.Ingresses[i].Name = model.SanitizeName(proj.Ingresses[i].Name)
	}
}

type chartFiles map[string][]byte

func (files chartFiles) render(path, tmplText string, data any) error {
	t, err := template.New(filepath.Base(path)).Funcs(template.FuncMap{
		"podExtras": func(source map[string]any, secure bool) map[string]any {
			out := make(map[string]any)
			for key, value := range source {
				if secure && key == "securityContext" {
					continue
				}
				out[key] = value
			}
			return out
		},
		"imageRef": imageRef,
		"imageTag": func(c model.Container) string {
			if strings.Contains(c.Image, "@") {
				return ""
			}
			if c.Tag == "" {
				return "latest"
			}
			return c.Tag
		},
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
	files[path] = append([]byte(nil), rendered.Bytes()...)
	return nil
}

// commit pins directory handles before any writes, including templates/. A
// concurrent rename/symlink swap cannot redirect these handles outside output.
//
//nolint:gocyclo // Explicit per-field validation and conversion branches are regression-tested together.
func (files chartFiles) commit(output string) error {
	abs, err := canonicalOutputPath(output)
	if err != nil {
		return err
	}
	if inspectErr := rejectSymlinkDirs(abs); inspectErr != nil {
		return inspectErr
	}
	volume := filepath.VolumeName(abs) + string(os.PathSeparator)
	base, err := os.OpenRoot(volume)
	if err != nil {
		return err
	}
	defer func() { _ = base.Close() }()
	rel, err := filepath.Rel(volume, abs)
	if err != nil {
		return err
	}
	root, err := descend(base, rel, true)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	if st, inspectErr := root.Lstat("templates"); inspectErr == nil && st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("templates directory must not be a symlink")
	}
	if mkdirErr := root.MkdirAll("templates", 0o750); mkdirErr != nil {
		return mkdirErr
	}
	templates, err := descend(root, "templates", false)
	if err != nil {
		return err
	}
	defer func() { _ = templates.Close() }()
	target := func(name string) (*os.Root, string, error) {
		if !filepath.IsLocal(name) {
			return nil, "", fmt.Errorf("invalid generated filename %q", name)
		}
		if filepath.Dir(name) == "templates" {
			return templates, filepath.Base(name), nil
		}
		if filepath.Dir(name) == "." {
			return root, name, nil
		}
		return nil, "", fmt.Errorf("invalid generated filename %q", name)
	}
	const manifest = ".helmify-files.json"
	previous := make(map[string]string)
	if raw, manifestErr := safeio.Read(root, manifest); manifestErr == nil {
		if len(raw) > 1<<20 {
			return fmt.Errorf("generation manifest is too large")
		}
		if decodeErr := json.Unmarshal(raw, &previous); decodeErr != nil {
			return fmt.Errorf("invalid generation manifest: %w", decodeErr)
		}
	} else if !os.IsNotExist(manifestErr) {
		return manifestErr
	}
	// Check every owned file before replacing/removing anything. Refuse to
	// overwrite manual changes or untracked files with the same names.
	check := make(map[string]bool)
	for name := range previous {
		check[name] = true
	}
	for name := range files {
		check[name] = true
	}
	for name := range check {
		dir, leaf, targetErr := target(name)
		if targetErr != nil {
			return targetErr
		}
		st, statErr := dir.Lstat(leaf)
		if os.IsNotExist(statErr) {
			continue
		}
		if statErr != nil {
			return statErr
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing output symlink %s", name)
		}
		if !st.Mode().IsRegular() || st.Size() > 32<<20 {
			return fmt.Errorf("invalid existing output file %s", name)
		}
		content, readErr := safeio.Read(dir, leaf)
		if readErr != nil {
			return readErr
		}
		if expected, owned := previous[name]; !owned || digest(content) != expected {
			return fmt.Errorf("refusing to overwrite or remove modified/untracked file %s; use a new output directory", name)
		}
	}
	next := make(map[string]string)
	for name, content := range files {
		dir, leaf, targetErr := target(name)
		if targetErr != nil {
			return targetErr
		}
		if writeErr := atomicWrite(dir, leaf, content); writeErr != nil {
			return writeErr
		}
		next[name] = digest(content)
	}
	for name := range previous {
		if _, keep := files[name]; keep {
			continue
		}
		dir, leaf, targetErr := target(name)
		if targetErr != nil {
			return targetErr
		}
		if removeErr := dir.Remove(leaf); removeErr != nil && !os.IsNotExist(removeErr) {
			return removeErr
		}
	}
	raw, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(root, manifest, raw)
}

func digest(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func atomicWrite(root *os.Root, name string, content []byte) error {
	var random [16]byte
	if _, err := io.ReadFull(rand.Reader, random[:]); err != nil {
		return err
	}
	temp := ".helmify-" + hex.EncodeToString(random[:])
	f, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = root.Remove(temp) }()
	if _, err := f.Write(content); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return root.Rename(temp, name)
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

//nolint:gocyclo // Explicit per-field validation and conversion branches are regression-tested together.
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
		if w.Replicas < 0 {
			return fmt.Errorf("negative replicas for %s", w.Name)
		}
		if w.Kind == "StatefulSet" {
			if w.ServiceName == "" {
				return fmt.Errorf("StatefulSet %s requires serviceName", w.Name)
			}
			found := false
			for _, service := range proj.Services {
				if service.Name == w.ServiceName && service.Headless {
					found = true
				}
			}
			if !found {
				return fmt.Errorf("StatefulSet %s requires its headless Service %s in the input", w.Name, w.ServiceName)
			}
		}
		for _, c := range append([]model.Container{w.Container}, w.Sidecars...) {
			if err := validateContainer(c); err != nil {
				return fmt.Errorf("%s: %w", w.Name, err)
			}
		}
		if w.Kind != "Deployment" && w.Kind != "StatefulSet" && w.Kind != "DaemonSet" {
			return fmt.Errorf("unsupported workload kind %q", w.Kind)
		}
		if err := addWorkload(w.Kind, w.Name); err != nil {
			return err
		}
	}
	for _, c := range proj.CronJobs {
		if strings.TrimSpace(c.Schedule) == "" {
			return fmt.Errorf("CronJob %s requires schedule", c.Name)
		}
		for _, container := range append([]model.Container{c.Container}, c.Sidecars...) {
			if err := validateContainer(container); err != nil {
				return err
			}
		}
		if err := addWorkload("CronJob", c.Name); err != nil {
			return err
		}
	}
	for _, v := range proj.Services {
		ports := v.Ports
		if len(ports) == 0 {
			ports = []model.ServicePort{{Port: v.Port, TargetPort: v.TargetPort, Protocol: v.Protocol}}
		}
		names := make(map[string]bool)
		for _, port := range ports {
			if port.Port < 1 || port.Port > 65535 {
				return fmt.Errorf("service %s has invalid port", v.Name)
			}
			if len(ports) > 1 && (port.Name == "" || names[port.Name]) {
				return fmt.Errorf("service %s requires unique port names", v.Name)
			}
			names[port.Name] = true
			if target, ok := port.TargetPort.(string); ok {
				if target == "" || len(target) > 15 || !portName.MatchString(target) {
					return fmt.Errorf("service %s has invalid targetPort", v.Name)
				}
			} else if target, ok := model.ToInt32(port.TargetPort); !ok || target < 1 || target > 65535 {
				return fmt.Errorf("service %s has invalid targetPort", v.Name)
			}
			if port.Protocol != "" && port.Protocol != "TCP" && port.Protocol != "UDP" && port.Protocol != "SCTP" {
				return fmt.Errorf("service %s has invalid protocol", v.Name)
			}
		}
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

func imageRef(c model.Container) string {
	if strings.Contains(c.Image, "@") {
		return c.Image
	}
	tag := c.Tag
	if tag == "" {
		tag = "latest"
	}
	return c.Image + ":" + tag
}

func chartPath(output string) string {
	if filepath.IsAbs(output) {
		return filepath.Base(filepath.Clean(output))
	}
	return filepath.ToSlash(filepath.Clean(output))
}

func hasSourceVolumes(proj *model.Project) bool {
	for _, w := range proj.Workloads {
		if len(w.PodExtras) > 0 && w.PodExtras["volumes"] != nil {
			return true
		}
	}
	for _, c := range proj.CronJobs {
		if len(c.PodExtras) > 0 && c.PodExtras["volumes"] != nil {
			return true
		}
	}
	return false
}

// descend pins every directory component and verifies the opened directory is
// the one lstat inspected. A replacement with a symlink is rejected before writes.
func descend(parent *os.Root, path string, create bool) (*os.Root, error) {
	current, err := parent.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(filepath.Clean(path), string(os.PathSeparator)) {
		if part == "." {
			continue
		}
		if part == ".." || part == "" {
			_ = current.Close()
			return nil, fmt.Errorf("invalid output path")
		}
		if create {
			if err := current.Mkdir(part, 0o750); err != nil && !os.IsExist(err) {
				_ = current.Close()
				return nil, err
			}
		}
		info, err := current.Lstat(part)
		if err != nil {
			_ = current.Close()
			return nil, err
		}
		if !info.IsDir() {
			_ = current.Close()
			return nil, fmt.Errorf("output component %s is not a directory", part)
		}
		next, err := current.OpenRoot(part)
		if err != nil {
			_ = current.Close()
			return nil, err
		}
		pinned, err := next.Stat(".")
		_ = current.Close()
		if err != nil || !os.SameFile(info, pinned) {
			_ = next.Close()
			return nil, fmt.Errorf("output directory changed during open")
		}
		current = next
	}
	return current, nil
}

var portName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

//nolint:gocyclo // Explicit per-field validation and conversion branches are regression-tested together.
func validateContainer(c model.Container) error {
	if c.Name == "" || model.SanitizeName(c.Name) != c.Name || len(c.Name) > 63 {
		return fmt.Errorf("invalid container name %q", c.Name)
	}
	if strings.TrimSpace(c.Image) == "" {
		return fmt.Errorf("container %s requires image", c.Name)
	}
	names := make(map[string]bool)
	for _, p := range c.Ports {
		if p.ContainerPort < 1 || p.ContainerPort > 65535 {
			return fmt.Errorf("container %s has invalid port", c.Name)
		}
		if p.Protocol != "TCP" && p.Protocol != "UDP" && p.Protocol != "SCTP" && p.Protocol != "" {
			return fmt.Errorf("container %s has invalid protocol", c.Name)
		}
		if p.Name != "" && (len(p.Name) > 15 || !portName.MatchString(p.Name) || names[p.Name]) {
			return fmt.Errorf("container %s has invalid or duplicate port name", c.Name)
		}
		names[p.Name] = true
	}
	return model.ValidResources(map[string]any{"cpu": c.Resources.RequestsCPU, "memory": c.Resources.RequestsMemory}, map[string]any{"cpu": c.Resources.LimitsCPU, "memory": c.Resources.LimitsMemory}, false)
}

func resolveSelectors(proj *model.Project) error {
	if proj == nil {
		return nil
	}
	for i := range proj.Services {
		service := &proj.Services[i]
		if len(service.Selector) == 0 {
			continue
		}
		delete(service.Selector, "app.kubernetes.io/instance")
		name, reserved := service.Selector["app.kubernetes.io/name"]
		if !reserved {
			continue
		}
		matched := ""
		for _, w := range proj.Workloads {
			if w.PodLabels["app.kubernetes.io/name"] != name && model.SanitizeName(w.Name) != name {
				continue
			}
			if matched != "" {
				return fmt.Errorf("service %s selector matches multiple rewritten workload names; cannot preserve safely", service.Name)
			}
			matched = model.SanitizeName(w.Name)
		}
		if matched == "" {
			return fmt.Errorf("service %s selector has no matching workload", service.Name)
		}
		service.Selector["app.kubernetes.io/name"] = matched
	}
	return nil
}

func normalizeContainer(c *model.Container) {
	for i := range c.Ports {
		if c.Ports[i].Protocol == "" {
			c.Ports[i].Protocol = "TCP"
		}
		if c.Ports[i].Name == "" {
			c.Ports[i].Name = fmt.Sprintf("port-%d-%s", c.Ports[i].ContainerPort, strings.ToLower(c.Ports[i].Protocol))
		}
	}
}

// canonicalOutputPath resolves existing parent aliases (notably macOS /var)
// before pinning directory handles. The output directory itself is deliberately
// not resolved: descend must still reject a symlink at that boundary.
func canonicalOutputPath(output string) (string, error) {
	abs, err := filepath.Abs(output)
	if err != nil {
		return "", err
	}
	parent := filepath.Dir(abs)
	suffix := []string{filepath.Base(abs)}
	for {
		resolved, resolveErr := filepath.EvalSymlinks(parent)
		if resolveErr == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return resolved, nil
		}
		if !os.IsNotExist(resolveErr) || filepath.Dir(parent) == parent {
			return "", resolveErr
		}
		suffix = append(suffix, filepath.Base(parent))
		parent = filepath.Dir(parent)
	}
}

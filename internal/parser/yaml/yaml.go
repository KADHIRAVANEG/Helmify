// Package yaml parses raw Kubernetes manifest files (Deployment, Service,
// ConfigMap, Ingress) from a directory into the shared intermediate model.
package yaml

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/KADHIRAVANEG/helmify/internal/model"
	"github.com/KADHIRAVANEG/helmify/internal/safeio"
	goyaml "gopkg.in/yaml.v3"
)

// rawDoc is a loose representation of "some k8s manifest" before we know
// its kind. We only decode the bits we care about for v0.1.
type rawDoc struct {
	APIVersion string            `yaml:"apiVersion"`
	Kind       string            `yaml:"kind"`
	Metadata   rawMetadata       `yaml:"metadata"`
	Spec       map[string]any    `yaml:"spec"`
	Data       map[string]string `yaml:"data"`
}

type rawMetadata struct {
	Name        string            `yaml:"name"`
	Labels      map[string]string `yaml:"labels"`
	Annotations map[string]string `yaml:"annotations"`
}

// Parse walks inputDir, reads every *.yaml/*.yml file (supporting
// multi-document files separated by "---"), and builds a Project.
func Parse(inputDir string, projectName string) (*model.Project, error) {
	proj := &model.Project{Name: projectName}

	root, err := os.OpenRoot(inputDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("reading input dir %q: %w", inputDir, err)
	}

	total := 0
	if len(entries) > safeio.MaxDocuments {
		return nil, fmt.Errorf("too many input files")
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext != ".yaml" && ext != ".yml" {
			continue
		}

		raw, err := safeio.Read(root, e.Name())
		if err != nil {
			return nil, err
		}
		total += len(raw)
		if total > safeio.MaxTotalBytes {
			return nil, fmt.Errorf("input exceeds total byte limit")
		}
		if err := parseBytes(raw, proj); err != nil {
			return nil, fmt.Errorf("parsing %s: %w", e.Name(), err)
		}

	}

	if len(proj.Workloads) == 0 && len(proj.CronJobs) == 0 {
		return nil, fmt.Errorf("no Deployment/StatefulSet/DaemonSet/CronJob resources found in %s", inputDir)
	}

	return proj, nil
}

func parseBytes(raw []byte, proj *model.Project) error {
	return safeio.DecodeYAML(raw, func(n *goyaml.Node) error {
		var doc rawDoc
		if err := n.Decode(&doc); err != nil {
			return err
		}
		if doc.Kind == "" {
			return nil
		}
		if err := validateRaw(doc); err != nil {
			return fmt.Errorf("%s/%s: %w", doc.Kind, doc.Metadata.Name, err)
		}
		warnLosses(doc)
		applyDoc(doc, proj)
		return nil
	})
}

func applyDoc(doc rawDoc, proj *model.Project) {
	switch doc.Kind {
	case "Deployment", "StatefulSet", "DaemonSet":
		proj.Workloads = append(proj.Workloads, workloadFromRaw(doc))
	case "Service":
		proj.Services = append(proj.Services, serviceFromRaw(doc))
	case "ConfigMap":
		proj.ConfigMaps = append(proj.ConfigMaps, model.ConfigMap{
			Name: doc.Metadata.Name,
			Data: doc.Data,
		})
	case "Ingress":
		proj.Ingresses = append(proj.Ingresses, ingressFromRaw(doc))
	case "CronJob":
		proj.CronJobs = append(proj.CronJobs, cronJobFromRaw(doc))

	case "Secret":
		fmt.Fprintf(os.Stderr, "warning: skipping Secret %q (manage secrets via ExternalSecrets/SealedSecrets rather than plain Helm templates)\n", doc.Metadata.Name)
	default:
		fmt.Fprintf(os.Stderr, "warning: skipping unsupported resource kind %q\n", doc.Kind)
	}
}

func cronJobFromRaw(doc rawDoc) model.CronJob {
	cj := model.CronJob{
		Name:     doc.Metadata.Name,
		Schedule: "* * * * *",
	}

	if sched, ok := doc.Spec["schedule"].(string); ok {
		cj.Schedule = sched
	}

	jobTmpl, _ := doc.Spec["jobTemplate"].(map[string]any)
	jobSpec, _ := jobTmpl["spec"].(map[string]any)
	podTmpl, _ := jobSpec["template"].(map[string]any)
	podSpec, _ := podTmpl["spec"].(map[string]any)
	cj.PodExtras = extractPodExtras(podSpec)
	containers, _ := podSpec["containers"].([]any)

	if len(containers) > 0 {
		c, _ := containers[0].(map[string]any)
		cj.Container = containerFromRaw(c)
		for _, sc := range containers[1:] {
			if sm, ok := sc.(map[string]any); ok {
				cj.Sidecars = append(cj.Sidecars, containerFromRaw(sm))
			}
		}
	}

	return cj
}

func workloadFromRaw(doc rawDoc) model.Workload {
	w := model.Workload{
		Kind:     doc.Kind,
		Name:     doc.Metadata.Name,
		Labels:   doc.Metadata.Labels,
		Replicas: 1,
	}

	if r, ok := doc.Spec["replicas"]; ok {
		if n, ok := model.ToInt32(r); ok {
			w.Replicas = n
		}
	}

	tmplSpec, _ := doc.Spec["template"].(map[string]any)
	podSpec, _ := tmplSpec["spec"].(map[string]any)
	podMeta, _ := tmplSpec["metadata"].(map[string]any)
	if labels, ok := podMeta["labels"].(map[string]any); ok {
		w.PodLabels = make(map[string]string)
		for key, value := range labels {
			w.PodLabels[key] = fmt.Sprint(value)
		}
	}
	if doc.Kind == "StatefulSet" {
		w.ServiceName, _ = doc.Spec["serviceName"].(string)
		w.VolumeClaimTemplates, _ = doc.Spec["volumeClaimTemplates"].([]any)
	}
	w.PodExtras = extractPodExtras(podSpec)
	containers, _ := podSpec["containers"].([]any)

	if len(containers) > 0 {
		c, _ := containers[0].(map[string]any)
		w.Container = containerFromRaw(c)
		for _, sc := range containers[1:] {
			if sm, ok := sc.(map[string]any); ok {
				w.Sidecars = append(w.Sidecars, containerFromRaw(sm))
			}
		}
	}

	return w
}

//nolint:gocyclo // Explicit per-field validation and conversion branches are regression-tested together.
func containerFromRaw(c map[string]any) model.Container {
	cont := model.Container{Extras: make(map[string]any)}
	for _, key := range []string{"volumeMounts", "volumeDevices"} {
		if value, exists := c[key]; exists {
			cont.Extras[key] = value
		}
	}

	if name, ok := c["name"].(string); ok {
		cont.Name = name
	}
	if image, ok := c["image"].(string); ok {
		img, tag := model.SplitImage(image)
		cont.Image = img
		cont.Tag = tag
	}

	if cmdList, ok := c["command"].([]any); ok {
		for _, item := range cmdList {
			if s, ok := item.(string); ok {
				cont.Command = append(cont.Command, s)
			}
		}
	}
	if argList, ok := c["args"].([]any); ok {
		for _, item := range argList {
			if s, ok := item.(string); ok {
				cont.Args = append(cont.Args, s)
			}
		}
	}

	if envList, ok := c["env"].([]any); ok {
		for _, e := range envList {
			em, ok := e.(map[string]any)
			if !ok {
				continue
			}
			name, _ := em["name"].(string)
			ev := model.EnvVar{Name: name}
			if vf, ok := em["valueFrom"].(map[string]any); ok && len(vf) > 0 {
				ev.ValueFrom = vf
			} else if v, exists := em["value"]; exists && v != nil {
				ev.Value = fmt.Sprintf("%v", v)
			}
			cont.Env = append(cont.Env, ev)
		}
	}

	if portList, ok := c["ports"].([]any); ok {
		for _, p := range portList {
			pm, ok := p.(map[string]any)
			if !ok {
				continue
			}
			port := model.Port{Protocol: "TCP"}
			if n, ok := pm["name"].(string); ok {
				port.Name = n
			}
			if cp, ok := model.ToInt32(pm["containerPort"]); ok {
				port.ContainerPort = cp
			}
			if proto, ok := pm["protocol"].(string); ok {
				port.Protocol = proto
			}
			cont.Ports = append(cont.Ports, port)
		}
	}

	if resMap, ok := c["resources"].(map[string]any); ok {
		if reqs, ok := resMap["requests"].(map[string]any); ok {
			if value, ok := reqs["cpu"]; ok {
				cont.Resources.RequestsCPU = fmt.Sprint(value)
			}
			if value, ok := reqs["memory"]; ok {
				cont.Resources.RequestsMemory = fmt.Sprint(value)
			}
		}
		if lims, ok := resMap["limits"].(map[string]any); ok {
			if value, ok := lims["cpu"]; ok {
				cont.Resources.LimitsCPU = fmt.Sprint(value)
			}
			if value, ok := lims["memory"]; ok {
				cont.Resources.LimitsMemory = fmt.Sprint(value)
			}
		}
	}

	return cont
}

func serviceFromRaw(doc rawDoc) model.Service {
	svc := model.Service{
		Name: doc.Metadata.Name,
		Type: "ClusterIP",
	}
	if t, ok := doc.Spec["type"].(string); ok {
		svc.Type = t
	}
	if portList, ok := doc.Spec["ports"].([]any); ok && len(portList) > 0 {
		pm, _ := portList[0].(map[string]any)
		if p, ok := model.ToInt32(pm["port"]); ok {
			svc.Port = p
		}
		if tp, ok := model.ToInt32(pm["targetPort"]); ok {
			svc.TargetPort = tp
		}
		if proto, ok := pm["protocol"].(string); ok {
			svc.Protocol = proto
		} else {
			svc.Protocol = "TCP"
		}
	}
	svc.Headless = doc.Spec["clusterIP"] == "None"
	if selector, ok := doc.Spec["selector"].(map[string]any); ok {
		svc.Selector = make(map[string]string)
		for key, value := range selector {
			svc.Selector[key] = fmt.Sprint(value)
		}
	}
	if ports, ok := doc.Spec["ports"].([]any); ok {
		for _, item := range ports {
			raw, _ := item.(map[string]any)
			port, _ := model.ToInt32(raw["port"])
			target := raw["targetPort"]
			if target == nil {
				target = port
			}
			protocol, _ := raw["protocol"].(string)
			if protocol == "" {
				protocol = "TCP"
			}
			name, _ := raw["name"].(string)
			svc.Ports = append(svc.Ports, model.ServicePort{Name: name, Port: port, TargetPort: target, Protocol: protocol})
		}
	}
	return svc
}

//nolint:gocyclo // Explicit per-field validation and conversion branches are regression-tested together.
func ingressFromRaw(doc rawDoc) model.Ingress {
	ing := model.Ingress{Name: doc.Metadata.Name}
	if class, ok := doc.Spec["ingressClassName"].(string); ok {
		ing.Class = class
	}
	if rules, ok := doc.Spec["rules"].([]any); ok && len(rules) > 0 {
		rule, _ := rules[0].(map[string]any)
		if host, ok := rule["host"].(string); ok {
			ing.Host = host
		}
		if httpMap, ok := rule["http"].(map[string]any); ok {
			if paths, ok := httpMap["paths"].([]any); ok && len(paths) > 0 {
				pathMap, _ := paths[0].(map[string]any)
				if p, ok := pathMap["path"].(string); ok {
					ing.Path = p
				}
				if backend, ok := pathMap["backend"].(map[string]any); ok {
					if svc, ok := backend["service"].(map[string]any); ok {
						if name, ok := svc["name"].(string); ok {
							ing.ServiceName = name
						}
						if port, ok := svc["port"].(map[string]any); ok {
							if num, ok := model.ToInt32(port["number"]); ok {
								ing.Port = num
							}
						}
					}
				}
			}
		}
	}
	if ing.Path == "" {
		ing.Path = "/"
	}
	if ing.Port == 0 {
		ing.Port = 80
	}
	return ing
}

//nolint:gocyclo // Explicit per-field validation and conversion branches are regression-tested together.
func validateRaw(doc rawDoc) error {
	if doc.Metadata.Name == "" {
		return fmt.Errorf("metadata.name is required")
	}
	if doc.Kind == "Service" {
		if typ, _ := doc.Spec["type"].(string); typ == "ExternalName" {
			return fmt.Errorf("ExternalName Services are not supported")
		}
		if selector, ok := doc.Spec["selector"].(map[string]any); !ok || len(selector) == 0 {
			return fmt.Errorf("service requires a nonempty selector; selectorless Services are unsupported")
		}
	}
	if doc.Kind == "Deployment" || doc.Kind == "StatefulSet" || doc.Kind == "DaemonSet" || doc.Kind == "CronJob" {
		if value, exists := doc.Spec["replicas"]; exists {
			if n, ok := model.ToInt32(value); !ok || n < 0 {
				return fmt.Errorf("invalid replicas")
			}
		}
		spec := doc.Spec
		if doc.Kind == "CronJob" {
			schedule, _ := spec["schedule"].(string)
			if strings.TrimSpace(schedule) == "" {
				return fmt.Errorf("schedule is required")
			}
			job, _ := spec["jobTemplate"].(map[string]any)
			spec, _ = job["spec"].(map[string]any)
		}
		tmpl, _ := spec["template"].(map[string]any)
		pod, _ := tmpl["spec"].(map[string]any)
		containers, _ := pod["containers"].([]any)
		if len(containers) == 0 {
			return fmt.Errorf("at least one container is required")
		}
		seen := make(map[string]bool)
		for _, item := range containers {
			c, ok := item.(map[string]any)
			if !ok {
				return fmt.Errorf("invalid container")
			}
			name, _ := c["name"].(string)
			image, _ := c["image"].(string)
			if name == "" || image == "" || seen[name] {
				return fmt.Errorf("container requires a unique name and image")
			}
			seen[name] = true
			if err := validateContainerFields(c); err != nil {
				return fmt.Errorf("container %q: %w", name, err)
			}
			ports, _ := c["ports"].([]any)
			for _, item := range ports {
				port, _ := item.(map[string]any)
				n, ok := model.ToInt32(port["containerPort"])
				if !ok || n < 1 || n > 65535 {
					return fmt.Errorf("invalid containerPort")
				}
			}
			if resources, ok := c["resources"].(map[string]any); ok {
				requests, _ := resources["requests"].(map[string]any)
				limits, _ := resources["limits"].(map[string]any)
				if err := model.ValidResources(requests, limits, false); err != nil {
					return err
				}
			}
		}
		if doc.Kind == "StatefulSet" {
			if name, _ := doc.Spec["serviceName"].(string); name == "" {
				return fmt.Errorf("StatefulSet serviceName is required")
			}
		}
	}
	return nil
}

// Warn about every field discarded by the deliberately small conversion model.
// Only paths are logged, never source values (which may contain credentials).
//
//nolint:gocyclo // Explicit per-field validation and conversion branches are regression-tested together.
func warnLosses(doc rawDoc) {
	warn := func(path string) {
		fmt.Fprintf(os.Stderr, "warning: %s/%s: %s is not preserved by conversion\n", doc.Kind, doc.Metadata.Name, path)
	}
	if len(doc.Metadata.Annotations) > 0 {
		warn("metadata.annotations")
	}
	if doc.Kind == "Service" {
		for key := range doc.Spec {
			switch key {
			case "type", "selector", "ports", "clusterIP":
			default:
				warn("spec." + key)
			}
		}
	}
	if doc.Kind == "Ingress" {
		for key := range doc.Spec {
			if key != "rules" && key != "ingressClassName" {
				warn("spec." + key)
			}
		}
		rules, _ := doc.Spec["rules"].([]any)
		if len(rules) > 1 {
			warn("spec.rules[1:]")
		}
		if len(rules) > 0 {
			rule, _ := rules[0].(map[string]any)
			http, _ := rule["http"].(map[string]any)
			paths, _ := http["paths"].([]any)
			if len(paths) > 1 {
				warn("spec.rules[0].http.paths[1:]")
			}
		}
		return
	}
	switch doc.Kind {
	case "Deployment", "StatefulSet", "DaemonSet", "CronJob":
	default:
		return
	}
	spec := doc.Spec
	for key := range spec {
		switch key {
		case "replicas", "selector", "template", "schedule", "jobTemplate", "serviceName", "volumeClaimTemplates":
		default:
			warn("spec." + key)
		}
	}
	if doc.Kind == "CronJob" {
		jt, _ := spec["jobTemplate"].(map[string]any)
		spec, _ = jt["spec"].(map[string]any)
	}
	tmpl, _ := spec["template"].(map[string]any)
	meta, _ := tmpl["metadata"].(map[string]any)
	if _, exists := meta["annotations"]; exists {
		warn("pod metadata.annotations")
	}
	pod, _ := tmpl["spec"].(map[string]any)
	if _, exists := pod["automountServiceAccountToken"]; exists {
		warn("pod spec.automountServiceAccountToken (generated workloads disable token mounting)")
	}

	containers, _ := pod["containers"].([]any)
	for _, item := range containers {
		c, _ := item.(map[string]any)
		for key := range c {
			switch key {
			case "name", "image", "env", "ports", "resources", "command", "args":
			case "volumeMounts", "volumeDevices":
				if doc.Kind != "StatefulSet" {
					warn("container." + key + " (source volume relationship may be lost)")
				}
			default:
				warn("container." + key)
			}
		}
	}
}

func extractPodExtras(pod map[string]any) map[string]any {
	extras := make(map[string]any)
	for key, value := range pod {
		switch key {
		case "containers", "restartPolicy", "automountServiceAccountToken":
		default:
			extras[key] = value
		}
	}
	return extras
}

// Validate consumed field shapes before the lossy intermediate conversion so
// invalid lists cannot silently turn into omitted configuration.
func validateContainerFields(container map[string]any) error {
	for _, field := range []string{"command", "args", "env", "ports"} {
		raw := container[field]
		if raw == nil {
			continue
		}
		items, ok := raw.([]any)
		if !ok {
			return fmt.Errorf("%s must be a list", field)
		}
		if field == "command" || field == "args" {
			for _, item := range items {
				if _, ok := item.(string); !ok {
					return fmt.Errorf("%s entries must be strings", field)
				}
			}
		}
		if field == "env" {
			if err := validateEnvEntries(items); err != nil {
				return err
			}
		}
	}
	return validateResourceShape(container["resources"])
}

func validateEnvEntries(items []any) error {
	for _, item := range items {
		entry, ok := item.(map[string]any)
		if !ok {
			return fmt.Errorf("env entries must be objects")
		}
		name, ok := entry["name"].(string)
		if !ok || name == "" {
			return fmt.Errorf("env entries require a nonempty string name")
		}
		if raw := entry["valueFrom"]; raw != nil {
			source, ok := raw.(map[string]any)
			if !ok || len(source) == 0 {
				return fmt.Errorf("env valueFrom must be a nonempty object")
			}
			if value := entry["value"]; value != nil && fmt.Sprint(value) != "" {
				return fmt.Errorf("env value and valueFrom cannot both be set")
			}
		}
	}
	return nil
}

func validateResourceShape(raw any) error {
	if raw == nil {
		return nil
	}
	resources, ok := raw.(map[string]any)
	if !ok {
		return fmt.Errorf("resources must be an object")
	}
	for _, field := range []string{"requests", "limits"} {
		if value := resources[field]; value != nil {
			if _, ok := value.(map[string]any); !ok {
				return fmt.Errorf("resources.%s must be an object", field)
			}
		}
	}
	return nil
}

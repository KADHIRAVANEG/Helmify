// Package compose parses a docker-compose.yml file (version 2/3 style)
// into the shared intermediate model. Each compose "service" becomes one
// model.Workload (+ a matching model.Service when ports are published).
package compose

import (
	"fmt"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/KADHIRAVANEG/helmify/internal/safeio"

	"github.com/KADHIRAVANEG/helmify/internal/model"
	goyaml "gopkg.in/yaml.v3"
	"k8s.io/apimachinery/pkg/api/resource"
)

// rawCompose is a loose representation of a docker-compose file.
// We only decode the fields v0.2 needs.
type rawCompose struct {
	Services map[string]rawService `yaml:"services"`
}

type rawService struct {
	Image       string    `yaml:"image"`
	Ports       []any     `yaml:"ports"`       // can be "8080:80" strings or maps
	Environment any       `yaml:"environment"` // can be a map OR a list of "KEY=VALUE" strings
	Command     any       `yaml:"command"`     // string or list
	Deploy      rawDeploy `yaml:"deploy"`
}

type rawDeploy struct {
	Replicas  *int               `yaml:"replicas"`
	Resources rawDeployResources `yaml:"resources"`
}

type rawDeployResources struct {
	Limits       rawResourceSpec `yaml:"limits"`
	Reservations rawResourceSpec `yaml:"reservations"`
}

type rawResourceSpec struct {
	CPUs   string `yaml:"cpus"`
	Memory string `yaml:"memory"`
}

// Parse reads composePath and builds a Project. projectName defaults to
// the "name:" field if present, else the caller-supplied fallback.
//
//nolint:gocyclo // Explicit per-field validation and conversion branches are regression-tested together.
func Parse(composePath string, projectName string) (*model.Project, error) {
	raw, err := safeio.ReadFile(composePath)
	if err != nil {
		return nil, fmt.Errorf("reading compose file %q: %w", composePath, err)
	}

	var rc rawCompose
	documents := 0
	if err := safeio.DecodeYAML(raw, func(n *goyaml.Node) error {
		documents++
		if documents > 1 {
			return fmt.Errorf("compose input must contain one document")
		}
		return n.Decode(&rc)
	}); err != nil {
		return nil, fmt.Errorf("parsing compose YAML: %w", err)
	}

	if len(rc.Services) == 0 {
		return nil, fmt.Errorf("no services found in %s", composePath)
	}

	var rawMap map[string]any
	if err := goyaml.Unmarshal(raw, &rawMap); err != nil {
		return nil, err
	}
	if services, ok := rawMap["services"].(map[string]any); ok {
		for name, service := range services {
			if fields, ok := service.(map[string]any); ok {
				for field := range fields {
					switch field {
					case "image", "ports", "environment", "command", "deploy":
					default:
						fmt.Fprintf(os.Stderr, "warning: service %q: field %q is not converted\n", name, field)
					}
				}
			}
		}
	}
	proj := &model.Project{Name: projectName}

	serviceNames := make([]string, 0, len(rc.Services))
	for name := range rc.Services {
		serviceNames = append(serviceNames, name)
	}
	sort.Strings(serviceNames)

	for _, name := range serviceNames {
		svc := rc.Services[name]
		sanitized := model.SanitizeName(name)
		w := model.Workload{
			Kind:     "Deployment",
			Name:     sanitized,
			Replicas: 1,
		}
		if svc.Deploy.Replicas != nil {
			replicas, ok := model.ToInt32(*svc.Deploy.Replicas)
			if !ok || replicas < 0 {
				return nil, fmt.Errorf("service %q: replica count out of range", name)
			}
			w.Replicas = replicas
		}

		image, tag := model.SplitImage(svc.Image)
		container := model.Container{
			Name:  sanitized,
			Image: image,
			Tag:   tag,
		}

		container.Env = parseEnvironment(svc.Environment)
		container.Command, container.Args = parseCommand(svc.Command)
		container.Resources = parseResources(svc.Deploy.Resources)

		exposed := make(map[model.Port]bool)
		for _, p := range svc.Ports {
			containerPort, _, proto, ok := parsePortDetails(p)
			if !ok {
				return nil, fmt.Errorf("service %q: invalid port %v", name, p)
			}
			port := model.Port{Name: fmt.Sprintf("port-%d-%s", containerPort, strings.ToLower(proto)), ContainerPort: containerPort, Protocol: proto}
			if !exposed[port] {
				container.Ports = append(container.Ports, port)
				exposed[port] = true
			}
		}

		w.Container = container
		proj.Workloads = append(proj.Workloads, w)

		// Publish a Service for the first exposed port, if any -
		// mirrors how compose's "ports:" implies reachability.
		if len(container.Ports) > 0 {
			proj.Services = append(proj.Services, model.Service{
				Name:       sanitized,
				Type:       "ClusterIP",
				Port:       container.Ports[0].ContainerPort,
				TargetPort: container.Ports[0].ContainerPort,
				Protocol:   container.Ports[0].Protocol,
			})
		}
	}

	for i := range proj.Services {
		var ports []model.Port
		for _, w := range proj.Workloads {
			if w.Name == proj.Services[i].Name {
				ports = w.Container.Ports
			}
		}
		for _, port := range ports {
			proj.Services[i].Ports = append(proj.Services[i].Ports, model.ServicePort{Name: port.Name, Port: port.ContainerPort, TargetPort: port.ContainerPort, Protocol: port.Protocol})
		}
	}

	return proj, nil
}

// parsePort handles both compose port shapes:
//   - "8080:80" / "80" (string, "host:container" or just "container")
//   - {target: 80, published: 8080} (map form)
//
// Returns (containerPort, hostPort, ok).
func parsePort(p any) (int32, int32, bool) {
	target, published, _, ok := parsePortDetails(p)
	return target, published, ok
}

//nolint:gocyclo // Explicit per-field validation and conversion branches are regression-tested together.
func parsePortDetails(p any) (int32, int32, string, bool) {
	protocol := "TCP"
	number := func(v any) (int32, bool) {
		if text, ok := v.(string); ok {
			n, err := strconv.ParseInt(text, 10, 32)
			return int32(n), err == nil && n > 0 && n <= 65535
		}
		n, ok := model.ToInt32(v)
		return n, ok && n > 0 && n <= 65535
	}
	var target, published int32
	var ok bool
	switch v := p.(type) {
	case string:
		text := v
		if strings.Contains(text, "/") {
			parts := strings.Split(text, "/")
			if len(parts) != 2 {
				return 0, 0, "", false
			}
			text, protocol = parts[0], strings.ToUpper(parts[1])
		}
		// Brackets protect an IPv6 host address from colon splitting.
		if strings.HasPrefix(text, "[") {
			end := strings.Index(text, "]:")
			if end < 0 || net.ParseIP(text[1:end]) == nil {
				return 0, 0, "", false
			}
			text = text[end+2:]
		} else if strings.Count(text, ":") == 2 {
			host, rest, _ := strings.Cut(text, ":")
			if net.ParseIP(host) == nil {
				return 0, 0, "", false
			}
			text = rest
		}
		parts := strings.Split(text, ":")
		if len(parts) < 1 || len(parts) > 2 {
			return 0, 0, "", false
		}
		target, ok = number(parts[len(parts)-1])
		if !ok {
			return 0, 0, "", false
		}
		published = target
		if len(parts) == 2 {
			published, ok = number(parts[0])
			if !ok {
				return 0, 0, "", false
			}
		}
	case map[string]any:
		target, ok = number(v["target"])
		if !ok {
			return 0, 0, "", false
		}
		published = target
		if value, exists := v["published"]; exists {
			published, ok = number(value)
			if !ok {
				return 0, 0, "", false
			}
		}
		if value, exists := v["protocol"]; exists {
			protocol = strings.ToUpper(fmt.Sprint(value))
		}
	default:
		target, ok = number(p)
		if !ok {
			return 0, 0, "", false
		}
		published = target
	}
	if protocol != "TCP" && protocol != "UDP" && protocol != "SCTP" {
		return 0, 0, "", false
	}
	return target, published, protocol, true
}

// parseEnvironment handles both compose environment shapes:
//   - map: { KEY: value }
//   - list: ["KEY=value", "KEY2=value2"]
func parseEnvironment(env any) []model.EnvVar {
	var out []model.EnvVar
	switch v := env.(type) {
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			out = append(out, model.EnvVar{Name: k, Value: fmt.Sprintf("%v", v[k])})
		}
	case []any:
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				continue
			}
			parts := strings.SplitN(s, "=", 2)
			if len(parts) == 2 {
				out = append(out, model.EnvVar{Name: parts[0], Value: parts[1]})
			}
		}
	}
	return out
}

// parseCommand handles both compose command shapes: a single string
// (shell form) or a list of strings (exec form).
func parseCommand(cmd any) (command []string, args []string) {
	switch v := cmd.(type) {
	case string:
		return []string{"/bin/sh", "-c"}, []string{v}
	case []any:
		var parts []string
		for _, item := range v {
			if s, ok := item.(string); ok {
				parts = append(parts, s)
			}
		}
		if len(parts) > 0 {
			return []string{parts[0]}, parts[1:]
		}
	}
	return nil, nil
}

func parseResources(r rawDeployResources) model.Resources {
	res := model.Resources{}
	if r.Reservations.CPUs != "" {
		res.RequestsCPU = cpuToK8s(r.Reservations.CPUs)
	}
	if r.Reservations.Memory != "" {
		res.RequestsMemory = r.Reservations.Memory
	}
	if r.Limits.CPUs != "" {
		res.LimitsCPU = cpuToK8s(r.Limits.CPUs)
	}
	if r.Limits.Memory != "" {
		res.LimitsMemory = r.Limits.Memory
	}
	return res
}

// cpuToK8s converts compose's fractional-core notation ("0.5") into
// Kubernetes millicpu notation ("500m").
func cpuToK8s(cpus string) string {
	quantity, err := resource.ParseQuantity(cpus)
	if err != nil || quantity.Sign() < 0 || quantity.Cmp(resource.MustParse("1000000000")) > 0 {
		return cpus
	}
	return fmt.Sprintf("%dm", quantity.MilliValue())
}

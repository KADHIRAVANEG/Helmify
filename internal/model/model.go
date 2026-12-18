// Package model defines the intermediate representation that every parser
// (yaml, compose, dockerfile) produces and that the generator consumes.
// Keeping one shared shape means the generator doesn't need to know or care
// which input source it came from.
package model

// EnvVar is a single environment variable.
type EnvVar struct {
	Name      string
	Value     string
	ValueFrom map[string]any
}

// Port is a single container port.
type Port struct {
	Name          string
	ContainerPort int32
	Protocol      string // "TCP" or "UDP", defaults to "TCP"
}

// Resources mirrors a k8s ResourceRequirements, kept as plain strings
// (e.g. "250m", "256Mi") so we can pass them straight through to templates.
type Resources struct {
	RequestsCPU    string
	RequestsMemory string
	LimitsCPU      string
	LimitsMemory   string
}

// Container represents a single container within a workload.
type Container struct {
	Extras    map[string]any
	Name      string
	Image     string
	Tag       string
	Env       []EnvVar
	Ports     []Port
	Resources Resources
	Command   []string
	Args      []string
}

// Workload represents a Deployment/StatefulSet-like resource.
type Workload struct {
	Kind                 string // "Deployment", "StatefulSet", etc. Defaults to "Deployment".
	Name                 string
	Replicas             int32
	Labels               map[string]string
	PodLabels            map[string]string
	ServiceName          string
	VolumeClaimTemplates []any
	PodExtras            map[string]any
	Container            Container
	Sidecars             []Container
}

// Service represents a k8s Service to expose a Workload.
type Service struct {
	Name       string
	Type       string // ClusterIP, NodePort, LoadBalancer
	Selector   map[string]string
	Ports      []ServicePort
	Headless   bool
	Port       int32
	TargetPort int32
	Protocol   string
}

// ServicePort retains every source Service port and named target reference.
type ServicePort struct {
	Name       string `yaml:"name,omitempty"`
	Port       int32  `yaml:"port"`
	TargetPort any    `yaml:"targetPort"`
	Protocol   string `yaml:"protocol"`
}

// ConfigMap represents non-secret configuration data.
type ConfigMap struct {
	Name string
	Data map[string]string
}

// Ingress represents a minimal Ingress definition.
type Ingress struct {
	Name        string
	Host        string
	Path        string
	Port        int32
	ServiceName string
	Class       string
}

// CronJob represents a scheduled Kubernetes batch job.
type CronJob struct {
	PodExtras map[string]any
	Name      string
	Schedule  string
	Container Container
	Sidecars  []Container
}

// Project is the full intermediate model for one input source.
// Every parser (yaml/compose/dockerfile) builds one of these; the
// generator only ever reads from a Project.
type Project struct {
	Name       string
	Workloads  []Workload
	CronJobs   []CronJob
	Services   []Service
	ConfigMaps []ConfigMap
	Ingresses  []Ingress
}

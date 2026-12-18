// Package audit inspects Kubernetes YAML manifests or generated Helm chart
// templates for common CIS-aligned security hardening controls.
package audit

import (
	"context"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/KADHIRAVANEG/helmify/internal/model"
	"github.com/KADHIRAVANEG/helmify/internal/safeio"

	goyaml "gopkg.in/yaml.v3"
	klabels "k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"
)

// Finding represents the result of one security check on a resource.
type Finding struct {
	Resource string
	Check    string
	Passed   bool
	Message  string
}

// Report aggregates all findings for an audited directory.
type Report struct {
	Target   string
	Findings []Finding
	Passed   int
	Failed   int
}

// Run walks targetDir for *.yaml / *.yml files and evaluates CIS-aligned
// Kubernetes security controls on Workloads, CronJobs, and NetworkPolicies.
//
//nolint:gocyclo // Explicit per-field validation and conversion branches are regression-tested together.
func Run(targetDir string) (*Report, error) {
	info, err := os.Stat(targetDir)
	if err != nil {
		return nil, fmt.Errorf("reading %q: %w", targetDir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("audit target %q must be a directory", targetDir)
	}

	var docs []rawDoc
	if _, err := os.Stat(filepath.Join(targetDir, "Chart.yaml")); err == nil {
		// Evaluate the manifests Helm actually produces, including values,
		// conditionals and helpers, rather than guessing at template syntax.
		abs, absErr := filepath.Abs(targetDir)
		if absErr != nil {
			return nil, absErr
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "helm", "template", "helmify-audit", abs) // #nosec G204 -- fixed executable/arguments, absolute chart path, no shell.
		var stderr limitedBuffer
		cmd.Stderr = &stderr
		var stdout limitedBuffer
		cmd.Stdout = &stdout
		err = cmd.Run()
		raw := stdout.Bytes()
		if err != nil {
			return nil, fmt.Errorf("rendering Helm chart (helm is required): %w: %s", err, string(stderr.Bytes()))
		}
		docs, err = decodeYAML(raw)
		if err != nil {
			return nil, fmt.Errorf("parsing rendered Helm chart: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	} else {
		root, err := os.OpenRoot(targetDir)
		if err != nil {
			return nil, err
		}
		defer func() { _ = root.Close() }()
		total, count := 0, 0
		err = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			ext := strings.ToLower(filepath.Ext(d.Name()))
			if ext != ".yaml" && ext != ".yml" {
				return nil
			}
			count++
			if count > safeio.MaxDocuments {
				return fmt.Errorf("too many input files")
			}
			raw, readErr := safeio.Read(root, path)
			total += len(raw)
			if total > safeio.MaxTotalBytes {
				return fmt.Errorf("audit input exceeds total byte limit")
			}
			if readErr != nil {
				return readErr
			}
			parsed, parseErr := decodeYAML(raw)
			if parseErr != nil {
				return fmt.Errorf("parsing %s: %w", path, parseErr)
			}
			docs = append(docs, parsed...)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	report := &Report{Target: targetDir}
	var workloads, policies []rawDoc
	var collect func(rawDoc)
	collect = func(doc rawDoc) {
		switch doc.Kind {
		case "List":
			for _, item := range doc.Items {
				collect(item)
			}
		case "NetworkPolicy":
			policies = append(policies, doc)
		case "Deployment", "StatefulSet", "DaemonSet", "CronJob", "Pod", "Job", "ReplicaSet", "ReplicationController":
			workloads = append(workloads, doc)
			report.Findings = append(report.Findings, auditWorkload(doc)...)
		}
	}
	for _, doc := range docs {
		collect(doc)
	}
	if len(workloads) == 0 {
		return nil, fmt.Errorf("no supported workloads found in %s; no security checks performed", targetDir)
	}
	protected := true
	for _, workload := range workloads {
		covered := policiesProtect(policies, workload)
		if !covered {
			protected = false
		}
	}
	report.Findings = append(report.Findings, Finding{
		Resource: "chart/manifests", Check: "NetworkPolicy", Passed: protected,
		Message: boolMsg(protected, "every workload has a matching ingress/egress isolation policy", "missing matching ingress/egress isolation policy for one or more workloads"),
	})

	for _, f := range report.Findings {
		if f.Passed {
			report.Passed++
		} else {
			report.Failed++
		}
	}

	return report, nil
}

type rawDoc struct {
	Kind     string `yaml:"kind"`
	Metadata struct {
		Name      string            `yaml:"name"`
		Namespace string            `yaml:"namespace"`
		Labels    map[string]string `yaml:"labels"`
	} `yaml:"metadata"`
	Spec  map[string]any `yaml:"spec"`
	Items []rawDoc       `yaml:"items"`
}

func decodeYAML(raw []byte) ([]rawDoc, error) {
	var docs []rawDoc
	err := safeio.DecodeYAML(raw, func(n *goyaml.Node) error {
		var doc rawDoc
		if err := n.Decode(&doc); err != nil {
			return err
		}
		if doc.Kind != "" {
			docs = append(docs, doc)
		}
		return nil
	})
	return docs, err
}

// policiesProtect evaluates all policies selecting this workload: Kubernetes
// unions their permissions, so a second allow-all policy defeats a deny policy.
//
//nolint:gocyclo // Explicit per-field validation and conversion branches are regression-tested together.
func policiesProtect(policies []rawDoc, workload rawDoc) bool {
	ingress, egress := false, false
	for _, policy := range policies {
		if namespace(policy.Metadata.Namespace) != namespace(workload.Metadata.Namespace) {
			continue
		}
		selector, ok := policy.Spec["podSelector"].(map[string]any)
		if !ok {
			return false
		}
		selected, err := selectorMatches(selector, podLabels(workload))
		if err != nil {
			return false
		}
		if !selected {
			continue
		}
		types, explicit := policy.Spec["policyTypes"].([]any)
		in, out := false, false
		if !explicit || len(types) == 0 {
			in = true
			_, out = policy.Spec["egress"]
		} else {
			for _, typ := range types {
				in = in || typ == "Ingress"
				out = out || typ == "Egress"
			}
		}
		if in {
			ingress = true
			if !restrictedRules(policy.Spec["ingress"], "from") {
				return false
			}
		}
		if out {
			egress = true
			if !restrictedRules(policy.Spec["egress"], "to") {
				return false
			}
		}
	}
	return ingress && egress
}

func namespace(value string) string {
	if value == "" {
		return "default"
	}
	return value
}

func podLabels(doc rawDoc) map[string]string {
	if doc.Kind == "Pod" {
		return doc.Metadata.Labels
	}
	spec := doc.Spec
	if doc.Kind == "CronJob" {
		jt, _ := spec["jobTemplate"].(map[string]any)
		spec, _ = jt["spec"].(map[string]any)
	}
	tmpl, _ := spec["template"].(map[string]any)
	meta, _ := tmpl["metadata"].(map[string]any)
	raw, _ := meta["labels"].(map[string]any)
	labels := make(map[string]string)
	for key, val := range raw {
		labels[key], _ = val.(string)
	}
	return labels
}

//nolint:gocyclo // Explicit per-field validation and conversion branches are regression-tested together.
func selectorMatches(selector map[string]any, labels map[string]string) (bool, error) {
	sel := klabels.NewSelector()
	for field, raw := range selector {
		switch field {
		case "matchLabels":
			values, ok := raw.(map[string]any)
			if !ok {
				return false, fmt.Errorf("invalid matchLabels")
			}
			for key, value := range values {
				text, ok := value.(string)
				if !ok {
					return false, fmt.Errorf("invalid label value")
				}
				requirement, err := klabels.NewRequirement(key, selection.Equals, []string{text})
				if err != nil {
					return false, err
				}
				sel = sel.Add(*requirement)
			}
		case "matchExpressions":
			expressions, ok := raw.([]any)
			if !ok {
				return false, fmt.Errorf("invalid matchExpressions")
			}
			for _, item := range expressions {
				expr, ok := item.(map[string]any)
				if !ok {
					return false, fmt.Errorf("invalid selector expression")
				}
				key, _ := expr["key"].(string)
				operator, _ := expr["operator"].(string)
				var values []string
				if raw, exists := expr["values"]; exists {
					items, valuesOK := raw.([]any)
					if !valuesOK {
						return false, fmt.Errorf("invalid selector values")
					}
					for _, value := range items {
						text, textOK := value.(string)
						if !textOK {
							return false, fmt.Errorf("invalid selector value")
						}
						values = append(values, text)
					}
				}
				ops := map[string]selection.Operator{"In": selection.In, "NotIn": selection.NotIn, "Exists": selection.Exists, "DoesNotExist": selection.DoesNotExist}
				op, ok := ops[operator]
				if !ok {
					return false, fmt.Errorf("invalid selector operator")
				}
				requirement, err := klabels.NewRequirement(key, op, values)
				if err != nil {
					return false, err
				}
				sel = sel.Add(*requirement)
			}
		default:
			return false, fmt.Errorf("unknown selector field %s", field)
		}
	}
	return sel.Matches(klabels.Set(labels)), nil
}

func selectorConstrained(selector map[string]any) bool {
	matches, _ := selector["matchLabels"].(map[string]any)
	expressions, _ := selector["matchExpressions"].([]any)
	return len(matches) > 0 || len(expressions) > 0
}

//nolint:gocyclo // Explicit per-field validation and conversion branches are regression-tested together.
func restrictedRules(raw any, peerKey string) bool {
	if raw == nil {
		return true
	}
	rules, ok := raw.([]any)
	if !ok {
		return false
	}
	for _, item := range rules {
		rule, ruleOK := item.(map[string]any)
		if !ruleOK {
			return false
		}
		portsRestricted := false
		if value, exists := rule["ports"]; exists {
			ports, portsOK := value.([]any)
			if !portsOK && value != nil {
				return false
			}
			portsRestricted = len(ports) > 0
			for _, item := range ports {
				port, portOK := item.(map[string]any)
				if !portOK {
					return false
				}
				p, exists := port["port"]
				if !exists {
					portsRestricted = false
					continue
				}
				switch n := p.(type) {
				case string:
					if n == "" {
						return false
					}
				default:
					v, numberOK := model.ToInt32(n)
					if !numberOK || v < 1 || v > 65535 {
						return false
					}
					if end, exists := port["endPort"]; exists {
						last, endOK := model.ToInt32(end)
						if !endOK || last < v || last > 65535 {
							return false
						}
						if v == 1 && last == 65535 {
							portsRestricted = false
						}
					}
				}
			}
		}
		peers, ok := rule[peerKey].([]any)
		if rule[peerKey] != nil && !ok {
			return false
		}
		peersRestricted := len(peers) > 0
		for _, item := range peers {
			peer, ok := item.(map[string]any)
			if !ok {
				return false
			}
			constrained := false
			for key, value := range peer {
				switch key {
				case "ipBlock":
					block, ok := value.(map[string]any)
					if !ok {
						return false
					}
					cidr, ok := block["cidr"].(string)
					if !ok {
						return false
					}
					prefix, err := netip.ParsePrefix(cidr)
					// Broad internet/private network ranges are not evidence of
					// application isolation, even when another policy denies.
					if err != nil || prefix.Bits() < 16 || prefix.Addr().Is6() && prefix.Bits() < 48 {
						return false
					}
					constrained = true
				case "podSelector", "namespaceSelector":
					selector, ok := value.(map[string]any)
					if !ok {
						return false
					}
					if _, err := selectorMatches(selector, nil); err != nil {
						return false
					}
					if selectorConstrained(selector) {
						constrained = true
					}

				default:
					return false
				}
			}
			if !constrained {
				peersRestricted = false
			}
		}
		if !portsRestricted && !peersRestricted {
			return false
		}
	}
	return true
}

//nolint:gocyclo // Explicit per-field validation and conversion branches are regression-tested together.
func auditWorkload(doc rawDoc) []Finding {
	resName := fmt.Sprintf("%s/%s", doc.Kind, doc.Metadata.Name)
	podSpec := extractPodSpec(doc)
	if podSpec == nil {
		return []Finding{{Resource: resName, Check: "podSpec", Message: "missing pod spec"}}
	}

	var findings []Finding

	podSC, _ := podSpec["securityContext"].(map[string]any)
	containers, _ := podSpec["containers"].([]any)
	if len(containers) == 0 {
		findings = append(findings, Finding{Resource: resName, Check: "containers", Message: "no containers found"})
	}
	for _, key := range []string{"initContainers", "ephemeralContainers"} {
		extra, _ := podSpec[key].([]any)
		containers = append(containers, extra...)
	}
	nonRoot, seccomp := len(containers) > 0, len(containers) > 0
	for _, item := range containers {
		container, ok := item.(map[string]any)
		if !ok {
			nonRoot, seccomp = false, false
			continue
		}
		sc, _ := container["securityContext"].(map[string]any)
		inherit := func(key string) any {
			if value, exists := sc[key]; exists {
				return value
			}
			return podSC[key]
		}
		nr, _ := inherit("runAsNonRoot").(bool)
		uid := inherit("runAsUser")
		if uid != nil {
			if n, ok := model.ToInt32(uid); !ok || n <= 0 {
				nr = false
			}
		}
		nonRoot = nonRoot && nr
		profile, _ := inherit("seccompProfile").(map[string]any)
		profileOK := profile["type"] == "RuntimeDefault"
		if profile["type"] == "Localhost" {
			path, _ := profile["localhostProfile"].(string)
			profileOK = path != "" && filepath.IsLocal(path)
		}
		seccomp = seccomp && profileOK
	}
	findings = append(findings,
		Finding{Resource: resName, Check: "runAsNonRoot", Passed: nonRoot, Message: boolMsg(nonRoot, "every container has an effective non-root context", "missing or unsafe effective non-root context")},
		Finding{Resource: resName, Check: "seccompProfile", Passed: seccomp, Message: boolMsg(seccomp, "every container has an effective seccomp profile", "missing or unsafe effective seccomp profile")},
	)
	volumes, _ := podSpec["volumes"].([]any)
	for _, item := range volumes {
		if volume, ok := item.(map[string]any); ok {
			if _, exists := volume["hostPath"]; exists {
				findings = append(findings, Finding{Resource: resName, Check: "hostPath", Message: "hostPath volume exposes host filesystem"})
			}
		}
	}

	for _, field := range []string{"hostNetwork", "hostPID", "hostIPC"} {
		if enabled, _ := podSpec[field].(bool); enabled {
			findings = append(findings, Finding{Resource: resName, Check: field, Message: field + " must not be true"})
		}
	}
	for _, item := range containers {
		c, ok := item.(map[string]any)
		if !ok {
			findings = append(findings, Finding{Resource: resName, Check: "containers", Message: "invalid container entry"})
			continue
		}
		cname, _ := c["name"].(string)
		target := fmt.Sprintf("%s[%s]", resName, cname)
		sc, _ := c["securityContext"].(map[string]any)
		if privileged, _ := sc["privileged"].(bool); privileged {
			findings = append(findings, Finding{Resource: target, Check: "privileged", Message: "privileged container"})
		}
		if nonRoot, exists := sc["runAsNonRoot"].(bool); exists && !nonRoot {
			findings = append(findings, Finding{Resource: target, Check: "runAsNonRoot", Message: "container overrides non-root policy"})
		}
		if uid, exists := sc["runAsUser"]; exists && fmt.Sprint(uid) == "0" {
			findings = append(findings, Finding{Resource: target, Check: "runAsUser", Message: "container explicitly runs as UID 0"})
		}
		if profile, ok := sc["seccompProfile"].(map[string]any); ok && profile["type"] == "Unconfined" {
			findings = append(findings, Finding{Resource: target, Check: "seccompProfile", Message: "container overrides seccomp with Unconfined"})
		}

		ape, hasAPE := sc["allowPrivilegeEscalation"].(bool)
		apeOK := hasAPE && !ape
		findings = append(findings, Finding{
			Resource: target,
			Check:    "allowPrivilegeEscalation",
			Passed:   apeOK,
			Message:  boolMsg(apeOK, "allowPrivilegeEscalation is false", "allowPrivilegeEscalation should be false"),
		})

		rofs, _ := sc["readOnlyRootFilesystem"].(bool)
		findings = append(findings, Finding{
			Resource: target,
			Check:    "readOnlyRootFilesystem",
			Passed:   rofs,
			Message:  boolMsg(rofs, "readOnlyRootFilesystem is true", "readOnlyRootFilesystem is not true"),
		})

		dropAll := false
		if caps, ok := sc["capabilities"].(map[string]any); ok {
			if drop, ok := caps["drop"].([]any); ok {
				for _, d := range drop {
					if strings.EqualFold(fmt.Sprintf("%v", d), "ALL") {
						dropAll = true
						break
					}
				}
			}
		}
		if caps, ok := sc["capabilities"].(map[string]any); ok {
			if add, ok := caps["add"].([]any); ok && len(add) > 0 {
				dropAll = false
			}
		}
		findings = append(findings, Finding{
			Resource: target,
			Check:    "capabilities.drop",
			Passed:   dropAll,
			Message:  boolMsg(dropAll, "capabilities.drop includes ALL", "capabilities.drop does not include ALL"),
		})

		resOK := false
		if res, ok := c["resources"].(map[string]any); ok {
			req, hasReq := res["requests"].(map[string]any)
			lim, hasLim := res["limits"].(map[string]any)
			resOK = hasReq && hasLim && model.ValidResources(req, lim, true) == nil
		}
		findings = append(findings, Finding{
			Resource: target,
			Check:    "resources",
			Passed:   resOK,
			Message:  boolMsg(resOK, "CPU/memory requests and limits are defined", "missing resource requests and/or limits"),
		})
	}

	return findings
}

func extractPodSpec(doc rawDoc) map[string]any {
	if doc.Kind == "Pod" {
		return doc.Spec
	}
	if doc.Kind == "CronJob" {
		jt, _ := doc.Spec["jobTemplate"].(map[string]any)
		js, _ := jt["spec"].(map[string]any)
		pt, _ := js["template"].(map[string]any)
		ps, _ := pt["spec"].(map[string]any)
		return ps
	}
	pt, _ := doc.Spec["template"].(map[string]any)
	ps, _ := pt["spec"].(map[string]any)
	return ps
}

func boolMsg(ok bool, passMsg, failMsg string) string {
	if ok {
		return passMsg
	}
	return failMsg
}

// limitedBuffer prevents Helm rendering from allocating unbounded output.
type limitedBuffer struct{ data []byte }

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if len(b.data)+len(p) > safeio.MaxBytes {
		return 0, fmt.Errorf("helm output exceeds byte limit")
	}
	b.data = append(b.data, p...)
	return len(p), nil
}
func (b *limitedBuffer) Bytes() []byte { return b.data }

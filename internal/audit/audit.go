// Package audit inspects Kubernetes YAML manifests or generated Helm chart
// templates for common CIS-aligned security hardening controls.
package audit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	goyaml "gopkg.in/yaml.v3"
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
		abs, err := filepath.Abs(targetDir)
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "helm", "template", "helmify-audit", abs)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		raw, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("rendering Helm chart (helm is required): %w: %s", err, stderr.String())
		}
		docs, err = decodeYAML(raw)
		if err != nil {
			return nil, fmt.Errorf("parsing rendered Helm chart: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	} else {
		err := filepath.WalkDir(targetDir, func(path string, d fs.DirEntry, walkErr error) error {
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
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			parsed, err := decodeYAML(raw)
			if err != nil {
				return fmt.Errorf("parsing %s: %w", path, err)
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
		covered := false
		for _, policy := range policies {
			if policyCovers(policy, workload) {
				covered = true
				break
			}
		}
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
	dec := goyaml.NewDecoder(strings.NewReader(string(raw)))
	var docs []rawDoc
	for {
		var doc rawDoc
		if err := dec.Decode(&doc); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
		if doc.Kind != "" {
			docs = append(docs, doc)
		}
	}
	return docs, nil
}

// A policy must select the workload in the same namespace and isolate both
// directions. An allow-all rule must never count as isolation.
func policyCovers(policy, workload rawDoc) bool {
	if policy.Metadata.Namespace != workload.Metadata.Namespace {
		return false
	}
	selector, ok := policy.Spec["podSelector"].(map[string]any)
	if !ok {
		return false
	}
	labels := workload.Metadata.Labels
	if workload.Kind != "Pod" {
		spec := workload.Spec
		if workload.Kind == "CronJob" {
			jt, _ := spec["jobTemplate"].(map[string]any)
			spec, _ = jt["spec"].(map[string]any)
		}
		tmpl, _ := spec["template"].(map[string]any)
		meta, _ := tmpl["metadata"].(map[string]any)
		raw, _ := meta["labels"].(map[string]any)
		labels = make(map[string]string)
		for key, val := range raw {
			labels[key], _ = val.(string)
		}
	}
	if len(selector) > 0 {
		matches, ok := selector["matchLabels"].(map[string]any)
		if !ok || len(selector) != 1 {
			return false
		}
		for key, val := range matches {
			if actual, exists := labels[key]; !exists || actual != val {
				return false
			}
		}
	}
	types, _ := policy.Spec["policyTypes"].([]any)
	ingress, egress := false, false
	for _, kind := range types {
		ingress = ingress || kind == "Ingress"
		egress = egress || kind == "Egress"
	}
	if !ingress || !egress {
		return false
	}
	for direction, peerKey := range map[string]string{"ingress": "from", "egress": "to"} {
		if raw, exists := policy.Spec[direction]; exists && raw != nil {
			rules, ok := raw.([]any)
			if !ok {
				return false
			}
			for _, item := range rules {
				rule, ok := item.(map[string]any)
				if !ok {
					return false
				}
				peers, _ := rule[peerKey].([]any)
				ports, _ := rule["ports"].([]any)
				if len(peers) == 0 && len(ports) == 0 {
					return false
				}
				// An empty peer selector matches every pod. Require a port
				// restriction in that case (as in the generated DNS rule).
				for _, peer := range peers {
					pm, _ := peer.(map[string]any)
					if len(pm) == 0 && len(ports) == 0 {
						return false
					}
					for _, field := range []string{"namespaceSelector", "podSelector"} {
						if value, exists := pm[field]; exists {
							m, _ := value.(map[string]any)
							if len(m) == 0 && len(pm) == 1 && len(ports) == 0 {
								return false
							}
						}
					}
				}
			}
		}
	}
	return true
}

func auditWorkload(doc rawDoc) []Finding {
	resName := fmt.Sprintf("%s/%s", doc.Kind, doc.Metadata.Name)
	podSpec := extractPodSpec(doc)
	if podSpec == nil {
		return []Finding{{Resource: resName, Check: "podSpec", Message: "missing pod spec"}}
	}

	var findings []Finding

	// Pod-level checks: runAsNonRoot & seccompProfile
	podSC, _ := podSpec["securityContext"].(map[string]any)
	runAsNonRoot, _ := podSC["runAsNonRoot"].(bool)
	findings = append(findings, Finding{
		Resource: resName,
		Check:    "runAsNonRoot",
		Passed:   runAsNonRoot,
		Message:  boolMsg(runAsNonRoot, "pod securityContext.runAsNonRoot is true", "pod securityContext.runAsNonRoot is not set to true"),
	})

	seccompOK := false
	if sp, ok := podSC["seccompProfile"].(map[string]any); ok {
		if t, _ := sp["type"].(string); t == "RuntimeDefault" || t == "Localhost" {
			seccompOK = true
		}
	}
	findings = append(findings, Finding{
		Resource: resName,
		Check:    "seccompProfile",
		Passed:   seccompOK,
		Message:  boolMsg(seccompOK, "seccompProfile is RuntimeDefault/Localhost", "seccompProfile is not configured"),
	})

	// Inspect every container, including init and ephemeral containers.
	containers, _ := podSpec["containers"].([]any)
	if len(containers) == 0 {
		findings = append(findings, Finding{Resource: resName, Check: "containers", Message: "no containers found"})
	}
	for _, key := range []string{"initContainers", "ephemeralContainers"} {
		extra, _ := podSpec[key].([]any)
		containers = append(containers, extra...)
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
			resOK = hasReq && hasLim && hasCPUAndMemory(req) && hasCPUAndMemory(lim)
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

func hasCPUAndMemory(resources map[string]any) bool {
	for _, key := range []string{"cpu", "memory"} {
		val, ok := resources[key]
		if !ok || val == nil || strings.TrimSpace(fmt.Sprint(val)) == "" {
			return false
		}
	}
	return true
}

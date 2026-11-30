// Package audit inspects Kubernetes YAML manifests or generated Helm chart
// templates for common CIS-aligned security hardening controls.
package audit

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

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

	// If auditing a Helm chart root, inspect its templates/ directory.
	scanDir := targetDir
	tmplDir := filepath.Join(targetDir, "templates")
	if st, err := os.Stat(tmplDir); err == nil && st.IsDir() {
		scanDir = tmplDir
	}

	var files []string
	if err := filepath.WalkDir(scanDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if ext == ".yaml" || ext == ".yml" {
			files = append(files, path)
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("walking %q: %w", scanDir, err)
	}

	if len(files) == 0 {
		return nil, fmt.Errorf("no YAML files found in %s", scanDir)
	}

	report := &Report{Target: targetDir}
	hasNetworkPolicy := false
	workloadCount := 0

	for _, f := range files {
		docs, err := decodeYAMLDocs(f)
		if err != nil {
			return nil, fmt.Errorf("parsing %s: %w", f, err)
		}
		for _, doc := range docs {
			switch doc.Kind {
			case "NetworkPolicy":
				hasNetworkPolicy = true
			case "Deployment", "StatefulSet", "DaemonSet", "CronJob":
				workloadCount++
				report.Findings = append(report.Findings, auditWorkload(doc)...)
			}
		}
	}

	if workloadCount > 0 {
		if hasNetworkPolicy {
			report.Findings = append(report.Findings, Finding{
				Resource: "chart/manifests",
				Check:    "NetworkPolicy",
				Passed:   true,
				Message:  "NetworkPolicy resource present",
			})
		} else {
			report.Findings = append(report.Findings, Finding{
				Resource: "chart/manifests",
				Check:    "NetworkPolicy",
				Passed:   false,
				Message:  "no NetworkPolicy found (consider running helmify generate --secure)",
			})
		}
	}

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
		Name string `yaml:"name"`
	} `yaml:"metadata"`
	Spec map[string]any `yaml:"spec"`
}

func decodeYAMLDocs(path string) ([]rawDoc, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// Strip Helm template directives before YAML decoding so generated charts
	// can be audited without requiring a live Helm render pass.
	sanitized := stripHelmTemplates(string(raw))
	dec := goyaml.NewDecoder(strings.NewReader(sanitized))
	var docs []rawDoc
	for {
		var doc rawDoc
		if err := dec.Decode(&doc); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			// If a Helm template file still has non-YAML control lines, skip it gracefully.
			if strings.Contains(string(raw), "{{") {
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

var helmExprRe = regexp.MustCompile(`\{\{-?.*?-?\}\}`)

func stripHelmTemplates(src string) string {
	lines := strings.Split(src, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "{{") && strings.HasSuffix(trimmed, "}}") {
			continue
		}
		if strings.Contains(line, "{{") {
			line = helmExprRe.ReplaceAllString(line, "templated")
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func auditWorkload(doc rawDoc) []Finding {
	resName := fmt.Sprintf("%s/%s", doc.Kind, doc.Metadata.Name)
	podSpec := extractPodSpec(doc)
	if podSpec == nil {
		return nil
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

	// Container-level checks
	containers, _ := podSpec["containers"].([]any)
	for _, item := range containers {
		c, ok := item.(map[string]any)
		if !ok {
			continue
		}
		cname, _ := c["name"].(string)
		target := fmt.Sprintf("%s[%s]", resName, cname)
		sc, _ := c["securityContext"].(map[string]any)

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
		findings = append(findings, Finding{
			Resource: target,
			Check:    "capabilities.drop",
			Passed:   dropAll,
			Message:  boolMsg(dropAll, "capabilities.drop includes ALL", "capabilities.drop does not include ALL"),
		})

		resOK := false
		if res, ok := c["resources"].(map[string]any); ok {
			_, hasReq := res["requests"].(map[string]any)
			_, hasLim := res["limits"].(map[string]any)
			resOK = hasReq && hasLim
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

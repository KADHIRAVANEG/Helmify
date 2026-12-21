// Package dockerfile does minimal introspection of a single Dockerfile
// (no build required) to scaffold a bare-minimum model.Project: one
// Workload derived from FROM/ENV/EXPOSE/CMD/ENTRYPOINT, and a Service
// only when the Dockerfile actually declares EXPOSE.
//
// There's no replica count, resource limits, or real image tag available
// from a Dockerfile alone (the image doesn't exist until it's built), so
// this parser leaves those as sane generator-side defaults and expects
// the user to fill in image.repository/tag themselves before deploying.
package dockerfile

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/KADHIRAVANEG/helmify/internal/safeio"

	"github.com/KADHIRAVANEG/helmify/internal/model"
)

// Parse reads a single Dockerfile at path and builds a Project named
// projectName (falls back to "app" if empty).
//
//nolint:gocyclo // Explicit per-field validation and conversion branches are regression-tested together.
func Parse(path string, projectName string) (*model.Project, error) {
	raw, err := safeio.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading Dockerfile %q: %w", path, err)
	}

	if projectName == "" {
		projectName = "app"
	}

	w := model.Workload{
		Kind:     "Deployment",
		Name:     projectName,
		Replicas: 1,
	}
	container := model.Container{Name: projectName}

	var ports []model.Port
	exposed := make(map[model.Port]bool)
	var pendingLine strings.Builder
	var entrypoint, cmdDefault []string
	seenFrom := false
	type stageConfig struct {
		container       model.Container
		ports           []model.Port
		entrypoint, cmd []string
	}
	stages := make(map[string]stageConfig)
	stageName := ""
	stageIndex := 0
	stageCmdSet := false

	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasSuffix(line, "\\") {
			pendingLine.WriteString(strings.TrimSpace(strings.TrimSuffix(line, "\\")))
			pendingLine.WriteByte(' ')
			continue
		}
		if pendingLine.Len() > 0 {
			pendingLine.WriteString(line)
			line = strings.TrimSpace(pendingLine.String())
			pendingLine.Reset()
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		instr, rest, ok := splitInstruction(line)
		if !ok {
			continue
		}

		switch instr {
		case "FROM":
			if len(strings.Fields(rest)) == 0 {
				return nil, fmt.Errorf("FROM requires an image")
			}
			if seenFrom {
				saved := stageConfig{container: container, ports: ports, entrypoint: entrypoint, cmd: cmdDefault}
				stages[strconv.Itoa(stageIndex)] = saved
				if stageName != "" {
					stages[strings.ToLower(stageName)] = saved
				}
				stageIndex++
			}
			fields := strings.Fields(rest)
			if strings.HasPrefix(fields[0], "--platform=") {
				fields = fields[1:]
			}
			if len(fields) == 0 {
				return nil, fmt.Errorf("FROM requires an image")
			}
			container = model.Container{Name: projectName}
			ports, entrypoint, cmdDefault = nil, nil, nil
			if parent, exists := stages[strings.ToLower(fields[0])]; exists {
				container = parent.container
				container.Env = append([]model.EnvVar(nil), parent.container.Env...)
				ports = append([]model.Port(nil), parent.ports...)
				entrypoint = append([]string(nil), parent.entrypoint...)
				cmdDefault = append([]string(nil), parent.cmd...)
			}
			exposed = make(map[model.Port]bool)
			for _, port := range ports {
				exposed[port] = true
			}
			stageCmdSet = false
			stageName = ""
			if len(fields) == 3 && strings.EqualFold(fields[1], "AS") {
				stageName = fields[2]
			}
			seenFrom = true

		case "EXPOSE":
			for _, tok := range strings.Fields(rest) {
				proto := "TCP"
				if port, protocol, ok := strings.Cut(tok, "/"); ok {
					tok, proto = port, strings.ToUpper(protocol)
					if proto != "TCP" && proto != "UDP" {
						return nil, fmt.Errorf("invalid EXPOSE protocol %q", protocol)
					}
				}
				if p, err := strconv.ParseInt(tok, 10, 32); err == nil && p > 0 && p <= 65535 {
					port := model.Port{Name: fmt.Sprintf("port-%d-%s", p, strings.ToLower(proto)), ContainerPort: int32(p), Protocol: proto}
					if !exposed[port] {
						ports = append(ports, port)
						exposed[port] = true
					}
				} else {
					return nil, fmt.Errorf("invalid EXPOSE port %q", tok)
				}
			}

		case "ENV":
			for _, env := range parseEnvLine(rest) {
				replaced := false
				for i := range container.Env {
					if container.Env[i].Name == env.Name {
						container.Env[i] = env
						replaced = true
						break
					}
				}
				if !replaced {
					container.Env = append(container.Env, env)
				}
			}

		case "CMD", "ENTRYPOINT":
			command, args, err := parseExec(rest)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", instr, err)
			}
			parts := append(command, args...)
			if instr == "ENTRYPOINT" {
				if !stageCmdSet {
					cmdDefault = nil
				}
				entrypoint = parts
			} else {
				cmdDefault = parts
				stageCmdSet = true
			}

		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scanning Dockerfile: %w", err)
	}

	if pendingLine.Len() > 0 {
		return nil, fmt.Errorf("unterminated Dockerfile continuation")
	}
	if !seenFrom {
		return nil, fmt.Errorf("dockerfile requires a FROM instruction")
	}
	if len(entrypoint) > 0 {
		container.Command = entrypoint
		container.Args = cmdDefault
	} else if len(cmdDefault) > 0 {
		container.Command = cmdDefault[:1]
		container.Args = cmdDefault[1:]
	}

	// The image built from this Dockerfile doesn't exist under a pushed
	// name yet - the user needs to set the real repository/tag in values.yaml
	// before deploying.
	container.Image = fmt.Sprintf("REPLACE_ME/%s", projectName)
	container.Tag = "latest"
	container.Ports = ports
	w.Container = container

	proj := &model.Project{
		Name:      projectName,
		Workloads: []model.Workload{w},
	}

	if len(ports) > 0 {
		proj.Services = append(proj.Services, model.Service{
			Name:       projectName,
			Type:       "ClusterIP",
			Port:       ports[0].ContainerPort,
			TargetPort: ports[0].ContainerPort,
			Protocol:   ports[0].Protocol,
		})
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

// splitInstruction splits an instruction after Parse joins continuations and
// removes full-line comments.
func splitInstruction(line string) (instr string, rest string, ok bool) {
	pos := strings.IndexAny(line, " \t")
	if pos < 0 {
		return "", "", false
	}
	fields := []string{line[:pos], strings.TrimSpace(line[pos:])}
	if len(fields) < 2 {
		return "", "", false
	}
	instr = strings.ToUpper(fields[0])
	switch instr {
	case "FROM", "EXPOSE", "ENV", "CMD", "ENTRYPOINT":
		return instr, strings.TrimSpace(fields[1]), true
	default:
		return "", "", false
	}
}

// parseEnvLine handles both ENV forms:
//
//	ENV KEY=value KEY2=value2
//	ENV KEY value
func parseEnvLine(rest string) []model.EnvVar {
	var out []model.EnvVar
	if strings.Contains(rest, "=") {
		for _, tok := range splitEnvPairs(rest) {
			parts := strings.SplitN(tok, "=", 2)
			if len(parts) == 2 {
				out = append(out, model.EnvVar{
					Name:  parts[0],
					Value: strings.Trim(parts[1], `"'`),
				})
			}
		}
		return out
	}
	// legacy single "ENV KEY value" form
	fields := strings.SplitN(rest, " ", 2)
	if len(fields) == 2 {
		out = append(out, model.EnvVar{Name: fields[0], Value: strings.TrimSpace(fields[1])})
	}
	return out
}

// splitEnvPairs splits "KEY=val KEY2=val2" on whitespace while preserving
// quoted values that contain spaces (e.g. KEY="hello world").
func splitEnvPairs(s string) []string {
	var tokens []string
	var cur strings.Builder
	var quote byte

	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			cur.WriteByte(c)
			if c == quote && (i == 0 || s[i-1] != '\\') {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
			cur.WriteByte(c)
		case c == ' ' || c == '\t':
			if cur.Len() > 0 {
				tokens = append(tokens, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(c)
		}
	}
	if cur.Len() > 0 {
		tokens = append(tokens, cur.String())
	}
	return tokens
}

// parseExec handles CMD/ENTRYPOINT in either form:
//
//	CMD ["executable", "arg1", "arg2"]   (exec form, preferred)
//	CMD command arg1 arg2                (shell form)
func parseExec(rest string) ([]string, []string, error) {
	rest = strings.TrimSpace(rest)
	if strings.HasPrefix(rest, "[") {
		var elements []json.RawMessage
		if err := json.Unmarshal([]byte(rest), &elements); err != nil {
			return nil, nil, fmt.Errorf("invalid exec-form JSON: %w", err)
		}
		parts := make([]string, len(elements))
		for i, element := range elements {
			if len(element) == 0 || element[0] != '"' {
				return nil, nil, fmt.Errorf("exec-form arguments must be JSON strings")
			}
			if err := json.Unmarshal(element, &parts[i]); err != nil {
				return nil, nil, err
			}
		}
		if len(parts) == 0 {
			return nil, nil, nil
		}
		return parts[:1], parts[1:], nil
	}
	if rest == "" {
		return nil, nil, fmt.Errorf("empty command")
	}
	return []string{"/bin/sh", "-c"}, []string{rest}, nil
}

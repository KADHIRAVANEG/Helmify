package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/KADHIRAVANEG/helmify/internal/generator"
	"github.com/KADHIRAVANEG/helmify/internal/model"
	composeparser "github.com/KADHIRAVANEG/helmify/internal/parser/compose"
	dockerfileparser "github.com/KADHIRAVANEG/helmify/internal/parser/dockerfile"
	yamlparser "github.com/KADHIRAVANEG/helmify/internal/parser/yaml"
	"github.com/spf13/cobra"
)

var (
	input     string
	output    string
	name      string
	secure    bool
	lint      bool
	argocd    bool
	flux      bool
	rbac      bool
	repoURL   string
	namespace string
)

var generateCmd = &cobra.Command{
	Use:   "generate",
	Short: "Generate a Helm chart",
	Long:  `Generate a Helm chart from a directory of Kubernetes YAML manifests, a docker-compose.yml file, or a Dockerfile.`,
	RunE: func(_ *cobra.Command, _ []string) error {
		if input == "" {
			return fmt.Errorf("--input is required")
		}

		info, err := os.Stat(input)
		if err != nil {
			return fmt.Errorf("reading --input: %w", err)
		}

		chartName := name
		if chartName == "" {
			chartName = filepath.Base(strings.TrimRight(input, "/"))
		}
		chartName = model.SanitizeName(chartName)
		if chartName == "" {
			chartName = "app"
		}

		var proj *model.Project

		switch {
		case info.IsDir():
			proj, err = yamlparser.Parse(input, chartName)
			if err != nil {
				return fmt.Errorf("parsing YAML input: %w", err)
			}
		case isComposeFile(input):
			if name == "" {
				abs, _ := filepath.Abs(input)
				chartName = model.SanitizeName(filepath.Base(filepath.Dir(abs)))
			}
			proj, err = composeparser.Parse(input, chartName)
			if err != nil {
				return fmt.Errorf("parsing docker-compose input: %w", err)
			}
		case isDockerfile(input):
			if name == "" {
				abs, _ := filepath.Abs(input)
				chartName = model.SanitizeName(filepath.Base(filepath.Dir(abs)))
			}
			proj, err = dockerfileparser.Parse(input, chartName)
			if err != nil {
				return fmt.Errorf("parsing Dockerfile input: %w", err)
			}
		default:
			return fmt.Errorf("--input must be a directory of YAML manifests, a docker-compose.yml file, or a Dockerfile")
		}

		if (argocd || flux) && repoURL == "" {
			return fmt.Errorf("--repo-url is required when --argocd or --flux is enabled")
		}
		if repoURL != "" {
			if err := validateRepoURL(repoURL); err != nil {
				return err
			}
		}

		if err := generator.Generate(proj, generator.Options{
			OutputDir: output,
			Secure:    secure,
			ArgoCD:    argocd,
			Flux:      flux,
			RBAC:      rbac,
			RepoURL:   repoURL,
			Namespace: namespace,
		}); err != nil {
			return fmt.Errorf("generating chart: %w", err)
		}

		mode := "standard"
		if secure {
			mode = "secure (CIS-hardened)"
		}
		fmt.Printf("✓ Generated %s Helm chart %q at %s\n", mode, chartName, output)
		fmt.Printf("  workloads: %d  cronjobs: %d  services: %d  configmaps: %d  ingresses: %d\n",
			len(proj.Workloads), len(proj.CronJobs), len(proj.Services), len(proj.ConfigMaps), len(proj.Ingresses))
		fmt.Printf("  next: helm lint %s\n", output)

		if lint {
			if err := runHelmLint(output); err != nil {
				return err
			}
		}
		return nil
	},
}

func init() {
	rootCmd.AddCommand(generateCmd)

	generateCmd.Flags().StringVar(&input, "input", "", "path to input source (directory of YAML manifests)")
	generateCmd.Flags().StringVar(&output, "output", "./chart", "output directory for the generated Helm chart")
	generateCmd.Flags().StringVar(&name, "name", "", "chart/project name (defaults to the input directory name)")
	generateCmd.Flags().BoolVar(&secure, "secure", false, "apply CIS-aligned security hardening (securityContext, NetworkPolicy, etc.)")
	generateCmd.Flags().BoolVar(&lint, "lint", false, "run 'helm lint' on the generated chart automatically (requires helm on PATH)")
	generateCmd.Flags().BoolVar(&argocd, "argocd", false, "generate an ArgoCD Application manifest alongside the chart")
	generateCmd.Flags().BoolVar(&flux, "flux", false, "generate a Flux HelmRelease manifest alongside the chart")
	generateCmd.Flags().BoolVar(&rbac, "rbac", false, "generate ServiceAccount, Role, and RoleBinding manifests")
	generateCmd.Flags().StringVar(&repoURL, "repo-url", "", "Git repository URL for --argocd / --flux manifests")
	generateCmd.Flags().StringVar(&namespace, "namespace", "default", "target Kubernetes namespace for --argocd / --flux manifests")
}

func validateRepoURL(raw string) error {
	if strings.HasPrefix(raw, "git@") {
		if !strings.Contains(raw, ":") {
			return fmt.Errorf("invalid --repo-url %q", raw)
		}
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "ssh") || u.Host == "" {
		return fmt.Errorf("invalid --repo-url %q: must be an https://, http://, ssh://, or git@ URL", raw)
	}
	return nil
}

func runHelmLint(chartDir string) error {
	cleanDir, err := filepath.Abs(chartDir)
	if err != nil {
		return err
	}
	if cleanDir == "" || cleanDir == "/" || cleanDir == "." {
		return fmt.Errorf("refusing to run helm lint on unsafe path %q", chartDir)
	}
	if _, err := os.Stat(filepath.Join(cleanDir, "Chart.yaml")); err != nil {
		return fmt.Errorf("chart directory %q is missing Chart.yaml: %w", cleanDir, err)
	}

	if _, err := exec.LookPath("helm"); err != nil {
		return fmt.Errorf("--lint requires helm on PATH: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	fmt.Println("  running helm lint...")
	cmd := exec.CommandContext(ctx, "helm", "lint", cleanDir) // #nosec G204 -- fixed executable and subcommand, absolute path passed as one argument, no shell.
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("helm lint failed: %w", err)
	}
	return nil
}

func isComposeFile(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	switch base {
	case "docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml":
		return true
	}
	return false
}

func isDockerfile(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	return base == "dockerfile" || strings.HasPrefix(base, "dockerfile.")
}

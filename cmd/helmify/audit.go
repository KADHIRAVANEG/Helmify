package main

import (
	"fmt"

	"github.com/KADHIRAVANEG/helmify/internal/audit"
	"github.com/spf13/cobra"
)

var (
	auditInput  string
	auditStrict bool
)

var auditCmd = &cobra.Command{
	Use:   "audit",
	Short: "Audit Kubernetes manifests or a Helm chart for CIS security controls",
	Long:  `Inspect a directory of Kubernetes YAML manifests or a generated Helm chart against CIS-aligned security controls.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if auditInput == "" {
			return fmt.Errorf("--input is required")
		}

		report, err := audit.Run(auditInput)
		if err != nil {
			return err
		}

		fmt.Printf("Security Audit for %s\n", report.Target)
		for _, f := range report.Findings {
			status := "✓"
			if !f.Passed {
				status = "✗"
			}
			fmt.Printf("  %s %-26s %-28s %s\n", status, f.Check, f.Resource, f.Message)
		}

		total := report.Passed + report.Failed
		fmt.Printf("\nScore: %d/%d checks passed (%d failed)\n", report.Passed, total, report.Failed)

		if auditStrict && report.Failed > 0 {
			return fmt.Errorf("audit failed: %d security check(s) did not pass", report.Failed)
		}
		return nil
	},
}

func init() {
	rootCmd.AddCommand(auditCmd)

	auditCmd.Flags().StringVar(&auditInput, "input", "", "path to Kubernetes manifests directory or Helm chart directory")
	auditCmd.Flags().BoolVar(&auditStrict, "strict", false, "exit with non-zero status if any security check fails")
}

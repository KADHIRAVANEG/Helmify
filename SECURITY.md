# Security policy

Helmify processes local project files and produces Helm charts. Its audit checks
selected Kubernetes hardening controls; it is not a complete CIS assessment or
an image/dependency vulnerability scanner.

## Reporting a vulnerability

Use [GitHub's private vulnerability reporting](https://github.com/KADHIRAVANEG/Helmify/security/advisories/new)
when it is enabled for the repository. If unavailable, open an issue requesting
a private contact route without including exploit details, real secrets, or
sensitive manifests. Do not post credentials or kubeconfig files publicly.

Include the affected commit/version, operating system, Go/Helm versions, a minimal
sanitized input, reproduction steps, expected/actual behavior, and the impact.
Keep reproducers local and avoid contacting a production Kubernetes cluster.

## Maintenance scope

Fixes are developed on `Develop` and reach `main` through the repository's normal
integration process. There is currently no promised response deadline or
separately maintained older release series. Use the latest tested code and
review changes before deploying generated charts.

## Security checks

The CI pipeline runs the Go race-enabled tests, known-vulnerability checks,
static analysis, bounded fuzzing, Helm rendering/linting, and strict Kubernetes
schema checks. Native platform jobs cover Linux, macOS and Windows.

For local commands, filesystem protections, resource limits, NetworkPolicy
assumptions and unsupported conversion fields, see
[security checks and conversion limits](docs/SECURITY-CHECKS.md).

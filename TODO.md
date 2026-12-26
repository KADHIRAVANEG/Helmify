# Project TODO

Prioritized follow-ups from the repository review. Focus on correctness and
security first; the optional features can wait until after the college project
demo. Unchecked items are proposed work, not claims of confirmed vulnerabilities.

Priority 1 fixes have regression coverage. See [security checks and conversion
limits](docs/SECURITY-CHECKS.md) for behavior changes, scanner review, and manual
review required for unsupported source fields. No new CLI flags or optional
roadmap features were added.

## Completed bug fixes

- [x] Prevent resource names from writing files outside the chart directory.
- [x] Prevent output symlinks from overwriting unrelated files; write chart files atomically.
- [x] Preserve input Helm expressions as literal data instead of executing them.
- [x] Quote input strings safely in values, templates, and GitOps manifests.
- [x] Reject invalid, conflicting, and duplicate normalized resource names.
- [x] Render Helm charts before auditing; reject malformed input and scans with no supported workloads.
- [x] Audit Pods, Jobs, init containers, ephemeral containers, and unsafe security-context overrides.
- [x] Check NetworkPolicy selection and basic ingress/egress restrictions instead of presence alone.
- [x] Guard integer conversions and reject overflowing replica counts and invalid Compose/Dockerfile ports.
- [x] Preserve CronJob sidecar environment variables and ports.
- [x] Fail explicitly when `--lint` is requested without Helm installed.
- [x] Add security regression tests and install Helm before tests in CI.

## Priority 1 — Security fixes (completed)

- [x] Review the seven remaining `gosec` warnings about file reads and Helm subprocesses. Document justified findings individually; fix any reproducible bugs rather than disabling rules globally.
- [x] Test symlinked input files, special files, and concurrent output-directory changes. Strengthen filesystem containment where needed; current output directory checks do not guarantee protection against concurrent directory replacement.
- [x] Bound input sizes, document counts, and nesting; test oversized YAML, YAML aliases, and unusually long Dockerfile lines without exhausting the host.
- [x] Test additive NetworkPolicy behavior: an allow-all policy alongside a deny policy, unrestricted port entries, broad CIDRs, separate ingress/egress policies, and `matchExpressions` selectors.
- [x] Check effective pod/container security settings consistently, including pod-level UID 0, container-level non-root/seccomp settings, and hostPath volumes.
- [x] Validate resource quantities instead of checking only whether CPU/memory fields are present.
- [x] Remove unnecessary default Kubernetes API permissions from generated RBAC. The generated Role currently grants pod read/list/watch despite its comment saying it has no permissions.
- [x] Make service-account token mounting explicit; disable it by default for workloads that do not need Kubernetes API access.
- [x] Restrict generated DNS egress to the intended DNS pods/namespaces, and document the requirement for a NetworkPolicy-capable CNI.
- [x] Add `govulncheck` to CI and establish a process for reviewing dependency alerts. A clean scan is a point-in-time result, not a permanent security guarantee.

## Priority 1 — Conversion fixes (completed)

- [x] Preserve existing security contexts, service accounts, volumes, mounts, probes, and relevant annotations, or warn clearly when conversion drops them.
- [x] Warn explicitly when Ingress TLS configuration and additional hosts/paths are not converted; preserve the existing supported route conversion.
- [x] Preserve Service selectors instead of assuming the Service and workload share a name; support named target ports and multiple service ports.
- [x] Preserve UDP and other supported protocols from Dockerfile/Compose input; assign unique names to multiple container ports.
- [x] Handle Compose host-IP port bindings, protocol suffixes, numeric port entries, long-form published ports, and unsupported port ranges with clear errors.
- [x] Distinguish omitted Compose replica counts from explicit zero; reject negative counts rather than silently replacing them with one.
- [x] Preserve image digests such as `image@sha256:...` without appending or misinterpreting a tag.
- [x] Parse Dockerfile exec-form commands as JSON; test embedded commas, escaped quotes, and empty arguments.
- [x] Test Dockerfile multi-stage builds and both CMD/ENTRYPOINT orderings so only the final image's runtime configuration is generated.
- [x] Validate required workload fields and numeric ranges before generating output; report unsupported input kinds/fields instead of silently losing configuration.
- [x] Test repeated generation into an existing chart. Prevent obsolete templates from remaining active, while protecting files edited by the user.
- [x] Validate complete generated resource-name lengths, including release/chart/resource prefixes.
- [x] Verify StatefulSet output against the Kubernetes schema and preserve required service/storage relationships.
- [x] Test `--rbac` values such as custom service-account names and independently disabled Role/ServiceAccount creation; keep bindings and workload references consistent.
- [x] Fix retired Flux API versions and the hardcoded chart path; validate generated GitOps manifests. Path/revision configuration flags remain deferred as a feature; review scaffold defaults before applying.

## Follow-up correctness fixes

- [x] Reject malformed Kubernetes command/args/env/ports/resources field shapes before conversion can silently omit them, without logging input values.
- [x] Collapse duplicate Compose host bindings to unique container port/protocol pairs while retaining separate TCP and UDP entries.

- [x] Deduplicate Dockerfile EXPOSE declarations, including ports inherited from a named build stage, without collapsing TCP and UDP ports.
- [x] Reject JSON null and other non-string Dockerfile CMD/ENTRYPOINT arguments instead of silently converting null to an empty string.
- [x] Ignore full-line comments within continued Dockerfile instructions, matching Dockerfile parsing semantics.
- [x] Make `make install` respect Go's configured GOBIN/GOPATH rather than attempting a copy into `/bin` when GOPATH is unset.
- [x] Run the actual pinned static-analysis suite from `make lint`, matching CI.

## Priority 2 — Tests and CI reliability

End-to-end CLI regression tests and native Linux/macOS/Windows CI jobs are now
configured. Native platform results must be checked in GitHub Actions; local
cross-compilation does not establish native filesystem compatibility.

- [x] Run rendered-manifest schema validation in CI in addition to `helm lint`; lint alone does not validate all Kubernetes behavior.
- [ ] Add integration coverage for all supported workload kinds, multiple containers, secret references, TLS, protocols, and the remaining conversion cases above.
- [x] Add bounded Go fuzz tests for parsers, name normalization, numeric conversion, and audit decoding; retain discovered failures as regression fixtures.
- [x] Ensure security integration tests cannot silently skip in CI when Helm is unavailable.
- [x] Use a supported Go toolchain in CI; the workflow now selects stable Go and the module requires Go 1.25 for directory-scoped filesystem APIs.
- [ ] Pin compatible Helm and golangci-lint versions; verify the lint configuration matches the installed linter's major version.
- [x] Pin third-party Actions to reviewed commit SHAs and set minimal workflow token permissions.
- [ ] Add automated dependency-update PRs and secret scanning; verify alerts before treating them as vulnerabilities.
- [x] Add six-target archive/checksum/header validation and native packaged-executable smoke tests for Linux, macOS and Windows, including regeneration and edited-file protection. See docs/RELEASE-PACKAGING.md for scope and limitations.

## Priority 2 — Documentation and project demonstration

- [ ] Document supported fields, conversion losses, and audit limitations. Describe the audit as selected hardening checks, not complete CIS certification or a CVE scanner.
- [ ] Document that chart auditing currently checks rendered default values; consider accepting the same values files and namespace used for deployment.
- [ ] Explain that default-deny ingress needs explicit application allow rules before traffic can reach generated Services.
- [ ] Warn against storing real credentials in Compose/Dockerfile environment variables or committed Helm values; demonstrate existing secret references.
- [ ] Add a small reproducible demonstration covering input, generated chart, rendered manifests, and passing/failing audits.
- [x] Add a security reporting policy and document which checks run locally versus in GitHub Actions.

## Optional — Existing roadmap ideas

These are extensions, not prerequisites for fixing bugs or completing the demo.

- [ ] Add optional image vulnerability scanning using an established scanner.
- [ ] Add optional image signature verification.
- [ ] Add optional Kyverno/Gatekeeper policy examples.
- [ ] Add cloud workload-identity annotation support when a concrete deployment needs it.
- [ ] Consider an interactive CLI only after the existing commands are reliable.
- [ ] Consider machine-readable audit output for CI integration.
- [ ] Consider release SBOMs and signed release provenance.

- [ ] Consider configurable GitOps chart paths and source revisions after the bug-fix work.

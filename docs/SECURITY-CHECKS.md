# Security checks and conversion limits

The audit checks selected Kubernetes hardening controls. It is not complete CIS
certification, a CVE scanner, or proof of a running cluster's network enforcement.

## Local validation

Use Go 1.25 or newer and install Helm. The directory-scoped filesystem APIs
require Go 1.25. CI uses the stable Go toolchain.

```sh
go test -race -cover ./...
go vet ./...
go build ./...
go mod verify
go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...
go run github.com/securego/gosec/v2/cmd/gosec@v2.30.0 -quiet ./...
```

`govulncheck` reports known Go dependency vulnerabilities at scan time. Review
new findings for the affected module, fixed version and reachability, upgrade to
a compatible patched version, then rerun the full tests and scan. Do not suppress
an advisory merely because the CLI does not expose an HTTP server.

## Filesystem and process findings

The previously reported file-read and subprocess warnings were addressed as
follows. No scanner rules are disabled globally.

| Original location | Resolution |
| --- | --- |
| YAML parser file read | Bounded regular-file reads through `safeio`; reject file symlinks and special files. |
| Compose parser file read | Same bounded input reader; validate YAML syntax-tree limits before decoding. |
| Dockerfile parser file read | Same bounded input reader; bound physical lines to 1 MiB. |
| Audit WalkDir read / traversal race | Walk a pinned `os.Root` filesystem; read relative paths through that root. |
| Generator output writes | Pin directory handles for every output component; use exclusive temporary files and root-relative rename. |
| Audit Helm subprocess | Fixed executable and subcommand, absolute path as a single argument, no shell, 30-second timeout, bounded stdout/stderr. The local `#nosec G204` documents these conditions. |
| Lint Helm subprocess | Fixed executable and subcommand, absolute path as a single argument, no shell, 30-second timeout. The local `#nosec G204` documents these conditions. |

The sole `#nosec G304` in `safeio.ReadFile` identifies the parent directory the
caller explicitly selected. Descendant reads use `os.Root` instead of unchecked
path concatenation. Input files must be regular files; symlinks are rejected.

Existing parent-directory aliases (including macOS `/var`) are resolved before
output handles are pinned. The output directory itself and its `templates/`
subdirectory still cannot be symlinks.

YAML is limited to 8 MiB per file, 256 documents per file, 64 nesting levels and
100,000 syntax nodes. Directory scans accept at most 256 files and 32 MiB of
input. YAML aliases are explicitly unsupported and produce an error. Rendered
Helm stdout/stderr is bounded to 8 MiB each. These limits are deliberate errors,
not silent truncation.

## Audit semantics

Chart auditing renders default values with local Helm before checking the
result. Raw manifests do not require Helm. The audit accounts for all matching
NetworkPolicies together, including separate ingress/egress policies. It rejects
unrestricted rules and broad CIDRs as evidence of application isolation; this is
a conservative hardening check, not a full network reachability solver.

Container non-root/seccomp checks use effective container settings with pod-level
fallbacks. Init and ephemeral containers are checked too. CPU/memory quantities
are parsed with Kubernetes' quantity parser and requests must not exceed limits.

Generated DNS rules target `kube-system` pods labeled `k8s-app: kube-dns` on
TCP/UDP port 53. Deployments with different DNS labels, NodeLocal DNS, or a custom
DNS namespace must adapt that policy before installation. NetworkPolicy
requires a CNI that enforces it. Default-deny ingress requires explicit allow
rules for intended application traffic.

## Conversion and regeneration

Generation warns with field paths when it drops unsupported source fields,
including Ingress TLS/additional routes, annotations, and container probes or
security contexts. Treat these warnings as required manual review. `--secure`
replaces source pod security contexts with generated hardening defaults and
reports that replacement. Source pod settings and volume mounts are retained;
source init containers and host settings still require audit/review. API token
mounting is disabled explicitly, and generated RBAC grants no permissions.

Reusing an output directory removes obsolete files only when their recorded
hashes match the previous generation. A modified generated file or a conflicting
untracked file causes an error before replacement. Keep `.helmify-files.json`
with the working chart directory; it is excluded from Helm packages. For charts
created before this tracking file existed, generate into a fresh directory and
compare changes rather than overwriting manual edits.

StatefulSets require their governing headless Service in the input. Complete
resource names, including release/chart prefixes and suffixes, are checked at
Helm rendering time; shorten names if rendering reports the 63-character limit.

GitOps output remains a scaffold. The chart path follows the relative output
path (or basename for absolute output paths); verify it against your Git
repository. Review the Argo CD target revision and Flux source branch before
applying them. Adding path/revision flags is deferred as a feature. Flux output
uses `source.toolkit.fluxcd.io/v1` and `helm.toolkit.fluxcd.io/v2`.

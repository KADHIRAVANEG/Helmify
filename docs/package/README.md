# Helmify

Helmify generates Helm chart scaffolds from Kubernetes YAML, Docker Compose or a
Dockerfile, and audits selected Kubernetes hardening controls.

## Install this archive

Choose the archive matching your operating system and CPU architecture. Verify
its SHA-256 using `checksums.txt` from the same release, then extract it.

On Linux/macOS, put `helmify` in a directory on your PATH and ensure it is
executable. On Windows, put `helmify.exe` in a directory on your PATH. You do not
need Go to run this executable. Helm is an additional prerequisite only for
`--lint` and chart audits; raw-manifest audits do not require it.

```sh
helmify --help
helmify generate --input Dockerfile --output chart --name my-app --secure
helmify generate --input docker-compose.yml --output chart --secure --lint
helmify audit --input chart --strict
```

Review generated values, conversion warnings, security defaults and application
network rules before deployment. The output is a scaffold, not proof of CIS
compliance or a vulnerability-free application. The packaged
[security checks and conversion limits](docs/SECURITY-CHECKS.md) describe these
constraints. See [SECURITY.md](SECURITY.md) for reporting security issues.

Source, examples and contributor instructions:
https://github.com/KADHIRAVANEG/Helmify

Snapshot packages are test builds, not published stable releases. Checksums
verify archive integrity, not publisher identity; these packages are unsigned
and are not macOS-notarized or Windows Authenticode-signed.

# Contributing to Helmify

Use Go 1.25 or newer and install Helm 3 or newer. No Kubernetes cluster or Docker
daemon is required to develop or test the conversion pipeline.

## Verify a change

```sh
make check
make lint
make fuzz FUZZTIME=5s
go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...
```

The CLI integration tests build the executable once, then check all three example
input types through real subprocesses. They cover secure generation and Helm
lint/render, passing and failing strict audits, regeneration, and protection of
manual chart edits. Temporary directories hold generated files. Helm reads an
empty test kubeconfig; tests never install a chart into a cluster.

Tests that require Helm skip locally if it is unavailable. They fail in CI when
`CI` is nonempty. The CI platform matrix runs tests natively on Linux, macOS and
Windows; a successful cross-compile alone is not a native platform test.

Fuzz tests bound individual input lengths and run with two workers. The Go test
runner saves a failure under `testdata/fuzz/<target>/`; keep useful failures as
regression seeds. A bounded successful run is not proof that all inputs work.

## Scope and review

Keep each change focused. For a conversion bug, include a minimal source input
and verify the rendered manifest, including resource references and security
settings. For audit bugs, test both a failing unsafe configuration and a passing
safe one. Exercise standard and `--secure` output where relevant.

Read [security checks and conversion limits](docs/SECURITY-CHECKS.md) before
changing parsing, filesystem handling, hardening defaults, or audit semantics.
Do not remove input bounds or silently discard unsupported configuration.

Open feature branches from `Develop` and submit pull requests back to `Develop`.
Follow the existing `fix:`, `test:`, or `docs:` commit style. Avoid unrelated
formatting changes and never commit credentials, generated example output, or
machine-specific kubeconfig files.

## Release package checks

Use [release package validation](docs/RELEASE-PACKAGING.md) to build all six
archives, verify contents/checksums, and smoke-test the extracted native
executable. Package CI tests the same build artifacts on matching runners.

## Publishing

Publishing remains a deliberate maintainer step. Before tagging a release,
verify the target commit's GitHub checks, review compatibility changes and
conversion limitations, update release notes, and test the packaged artifacts
on their target platforms. Do not assume a green Linux build validates Windows
filesystem behavior. This contribution workflow does not publish releases.

## Local installation

`make install` delegates to `go install`, which honors `GOBIN`, or uses the first
configured GOPATH entry's `bin` directory. To keep a test installation isolated:

```sh
mkdir -p /tmp/helmify-install
GOBIN=/tmp/helmify-install make install
/tmp/helmify-install/helmify --help
```

The Dockerfile converter treats repeated `EXPOSE` declarations as a set of
port/protocol pairs and removes full-line comments before joining continued
instructions. Exec-form CMD/ENTRYPOINT arrays require JSON strings; `null` is
not an empty argument. For these syntax rules, see the
[Dockerfile reference](https://docs.docker.com/reference/dockerfile/).

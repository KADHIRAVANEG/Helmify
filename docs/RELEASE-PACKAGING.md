# Release package validation

The release configuration targets Linux, macOS (`Darwin`) and Windows on amd64
(`x86_64` in archive names) and arm64. Unix packages are `.tar.gz`; Windows
packages are `.zip`. Names include the version to distinguish release assets.
Each archive contains exactly the platform executable, LICENSE, README.md,
SECURITY.md and docs/SECURITY-CHECKS.md. The packaged README is deliberately
self-contained rather than linking to repository-only demo assets.

## Repeat the checks locally

Install GoReleaser **v2.20.7** from its official release and verify its download
checksum. Go and Helm must also be installed for the build and smoke test.
Python 3.13 or newer runs the standard-library-only verification scripts.

```sh
goreleaser check
python3 -m unittest discover -s scripts -p 'test_*.py'
goreleaser release --snapshot --skip=publish --clean
python3 scripts/verify_packages.py dist --native
```

`--clean` removes the generated `dist/` directory. Keep manual files elsewhere.
Snapshot mode uses a version containing `snapshot` and the Git commit, needs no
release tag and publishes nothing. The repository currently has no release tags;
the fallback snapshot base is not a claim that a stable version was published.

The inspector verifies that the SHA-256 manifest covers all six archives exactly,
that all packages share a version, and that executable headers identify the
intended OS/CPU. It rejects unexpected archive entries, missing documentation,
duplicate filenames, checksum mismatches, and missing Unix executable bits.
It reads archive contents into a temporary workspace rather than trusting archive
paths during extraction. The smoke test writes only the verified executable.

`--native` selects the matching executable using GitHub's `RUNNER_ARCH` in CI or
the Python host architecture locally. It runs help, secure generation with Helm
lint, strict chart auditing, an unsafe-manifest audit with exit status 1,
regeneration and protection of user edits. An empty temporary kubeconfig ensures
that these tests do not use a production Kubernetes context. No chart is deployed.

## Native CI checks

[Release packages](../.github/workflows/release-packages.yml) builds all archives
once, verifies them, and transfers those exact archives plus checksums to six
matching native runners. No Go rebuild occurs in the package smoke jobs. The
matrix uses Linux x86-64/ARM64, Intel/ARM macOS, and Windows x86-64/ARM64 runner
labels from the [GitHub-hosted runner reference](https://docs.github.com/en/actions/reference/runners/github-hosted-runners).
CI artifacts are retained for seven days for inspection, not published as a
GitHub Release. All workflow permissions are read-only for repository contents.

Configuration changes address the obsolete GoReleaser schema and singular archive
format fields, deprecated snapshot naming, unversioned archive names, and absent
package-specific verification. See the official
[archive](https://goreleaser.com/customization/package/archives/) and
[snapshot](https://goreleaser.com/customization/publish/snapshots/) configuration
references. Builds strip local source paths and omit CGO dependencies.

## Before publishing a real release

Use a clean, reviewed commit with passing source CI and package CI, choose a
semantic version tag, and prepare release notes before a maintainer explicitly
publishes. These changes create no tags and enable no automatic publishing.

These packages are unsigned and not notarized. Download checksums from the same
trusted source as the release; a checksum is not a publisher signature. OS trust
prompts, enterprise policies, and compatibility with older OS versions are not
covered by smoke tests on GitHub's current hosted runners.

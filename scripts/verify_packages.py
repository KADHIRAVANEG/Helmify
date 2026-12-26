#!/usr/bin/env python3
"""Inspect all release archives and optionally smoke-test the native package."""
import argparse
import hashlib
import os
import pathlib
import platform
import re
import struct
import subprocess
import tarfile
import tempfile
import zipfile

TARGETS = {(system, arch) for system in ("Linux", "Darwin", "Windows") for arch in ("x86_64", "arm64")}
DOCUMENTS = {"LICENSE", "README.md", "SECURITY.md", "docs/SECURITY-CHECKS.md"}
NAME = re.compile(r"helmify_(.+)_(Linux|Darwin|Windows)_(x86_64|arm64)\.(tar\.gz|zip)$")


def require(condition, message):
    if not condition:
        raise ValueError(message)


def check_binary(data, system, arch):
    """Check the actual executable header rather than trusting its filename."""
    if system == "Linux":
        require(len(data) >= 20 and data[:6] == b"\x7fELF\x02\x01", "expected little-endian ELF64")
        machine = struct.unpack_from("<H", data, 18)[0]
        require(machine == {"x86_64": 62, "arm64": 183}[arch], "ELF architecture mismatch")
    elif system == "Darwin":
        require(len(data) >= 8 and data[:4] == b"\xcf\xfa\xed\xfe", "expected little-endian Mach-O64")
        machine = struct.unpack_from("<I", data, 4)[0]
        require(machine == {"x86_64": 0x1000007, "arm64": 0x100000C}[arch], "Mach-O architecture mismatch")
    else:
        require(len(data) >= 64 and data[:2] == b"MZ", "expected Windows PE executable")
        offset = struct.unpack_from("<I", data, 60)[0]
        require(offset + 6 <= len(data) and data[offset:offset+4] == b"PE\0\0", "invalid PE header")
        machine = struct.unpack_from("<H", data, offset+4)[0]
        require(machine == {"x86_64": 0x8664, "arm64": 0xAA64}[arch], "PE architecture mismatch")


def inspect_archive(path, system, arch):
    binary = "helmify.exe" if system == "Windows" else "helmify"
    files = {}
    if system == "Windows":
        require(path.name.endswith(".zip"), "Windows package must be zip")
        with zipfile.ZipFile(path) as archive:
            for member in archive.infolist():
                require(not member.is_dir(), "unexpected archive directory entry")
                require((member.external_attr >> 16) & 0o170000 != 0o120000, "archive contains symlink")
                require(member.filename not in files, "duplicate archive entry")
                files[member.filename] = archive.read(member)
    else:
        require(path.name.endswith(".tar.gz"), "Unix package must be tar.gz")
        with tarfile.open(path) as archive:
            for member in archive:
                require(member.isfile(), "archive contains non-regular entry")
                require(member.name not in files, "duplicate archive entry")
                if member.name == binary:
                    require(member.mode & 0o111 != 0, "Unix executable bit missing")
                files[member.name] = archive.extractfile(member).read()
    require(set(files) == DOCUMENTS | {binary}, "unexpected or missing archive files: " + repr(set(files)))
    check_binary(files[binary], system, arch)
    require(all(files[name].strip() for name in DOCUMENTS), "empty release documentation")
    return files[binary]


def verify_dist(dist):
    lines = (dist / "checksums.txt").read_text().splitlines()
    checksums = {}
    for line in lines:
        match = re.fullmatch(r"([0-9a-fA-F]{64})\s+\*?([^/\\]+)", line)
        require(match is not None, "invalid checksum line")
        digest, name = match.groups()
        require(name not in checksums and name not in (".", ".."), "duplicate/invalid checksum filename")
        checksums[name] = digest.lower()
    archives = [path for path in dist.iterdir() if path.name.endswith((".tar.gz", ".zip"))]
    require(set(checksums) == {path.name for path in archives}, "checksum manifest does not exactly cover archives")
    packages, versions = {}, set()
    for path in archives:
        match = NAME.fullmatch(path.name)
        require(match is not None, "unrecognized package name: " + path.name)
        version, system, arch, _ = match.groups()
        target = (system, arch)
        require(target not in packages, "duplicate platform package")
        require(hashlib.sha256(path.read_bytes()).hexdigest() == checksums[path.name], "checksum mismatch: " + path.name)
        packages[target] = inspect_archive(path, system, arch)
        versions.add(version)
        print("Verified", path.name, flush=True)
    require(set(packages) == TARGETS and len(versions) == 1, "expected exactly six packages sharing one version")
    return packages


def native_smoke(packages):
    system = platform.system()
    arch = {"x64": "x86_64", "amd64": "x86_64", "x86_64": "x86_64", "arm64": "arm64", "aarch64": "arm64"}.get(os.environ.get("RUNNER_ARCH", platform.machine()).lower())
    require((system, arch) in packages, "native package not found")
    target = system.lower() + "-" + {"x86_64": "amd64", "arm64": "arm64"}[arch]
    require(os.environ.get("HELMIFY_PACKAGE_TARGET", target) == target, "runner does not match intended package target")
    with tempfile.TemporaryDirectory(prefix="helmify package smoke ") as directory:
        root = pathlib.Path(directory)
        executable = root / ("helmify.exe" if system == "Windows" else "helmify")
        executable.write_bytes(packages[(system, arch)])
        executable.chmod(0o755)
        env = dict(os.environ, KUBECONFIG=str(root / "kubeconfig"))
        (root / "kubeconfig").write_text("")
        (root / "kubeconfig").chmod(0o600)

        def run(args, expected=0):
            result = subprocess.run([str(executable), *args], capture_output=True, text=True, env=env, timeout=60)
            require(result.returncode == expected, f"packaged CLI {args} exited {result.returncode}: {result.stdout}{result.stderr}")
            return result.stdout + result.stderr

        require("generate" in run(["--help"]), "packaged CLI help missing commands")
        source = root / "Dockerfile"
        source.write_text('FROM alpine:3.20\nEXPOSE 8080\nCMD ["echo","hello"]\n')
        chart = root / "chart"
        args = ["generate", "--input", str(source), "--output", str(chart), "--name", "package-test", "--secure", "--rbac", "--lint"]
        run(args)
        run(args)  # Filesystem replacement must work in the shipped executable.
        run(["audit", "--input", str(chart), "--strict"])
        manifests = root / "unsafe"
        manifests.mkdir()
        (manifests / "pod.yaml").write_text("apiVersion: v1\nkind: Pod\nmetadata: {name: unsafe}\nspec:\n  containers:\n    - {name: app, image: nginx, securityContext: {privileged: true}}\n")
        require("audit failed" in run(["audit", "--input", str(manifests), "--strict"], expected=1), "strict audit exit status incorrect")
        values = chart / "values.yaml"
        values.write_text("# user edits\n")
        require("modified/untracked" in run(args, expected=1), "packaged CLI overwrote manual edits")
        require(values.read_text() == "# user edits\n", "manual edits were changed")
        print(f"Native packaged executable passed: {system}/{arch}", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("dist", type=pathlib.Path)
    parser.add_argument("--native", action="store_true")
    args = parser.parse_args()
    packages = verify_dist(args.dist)
    if args.native:
        native_smoke(packages)


if __name__ == "__main__":
    main()

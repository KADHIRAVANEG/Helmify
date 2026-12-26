"""Regression tests for the release validation gate, not the application CLI."""
import hashlib
import io
import pathlib
import struct
import tarfile
import tempfile
import unittest

import verify_packages as verifier


class PackageTests(unittest.TestCase):
    def archive(self, root, extra=None, mode=0o755, machine=62):
        path = root / 'helmify_0.0.1-snapshot-test_Linux_x86_64.tar.gz'
        executable = bytearray(64)
        executable[:6] = b'\x7fELF\x02\x01'
        struct.pack_into('<H', executable, 18, machine)
        files = {name: b'documentation' for name in verifier.DOCUMENTS}
        files['helmify'] = executable
        if extra:
            files.update(extra)
        with tarfile.open(path, 'w:gz') as archive:
            for name, data in files.items():
                member = tarfile.TarInfo(name)
                member.size = len(data)
                member.mode = mode if name == 'helmify' else 0o644
                archive.addfile(member, io.BytesIO(data))
        (root / 'checksums.txt').write_text(hashlib.sha256(path.read_bytes()).hexdigest() + '  ' + path.name + '\n')
        return path

    def test_complete_archive(self):
        with tempfile.TemporaryDirectory() as directory:
            path = self.archive(pathlib.Path(directory))
            self.assertTrue(verifier.inspect_archive(path, 'Linux', 'x86_64'))

    def test_rejects_unexpected_paths(self):
        with tempfile.TemporaryDirectory() as directory:
            path = self.archive(pathlib.Path(directory), {'../outside': b'bad'})
            with self.assertRaisesRegex(ValueError, 'unexpected or missing'):
                verifier.inspect_archive(path, 'Linux', 'x86_64')

    def test_rejects_wrong_architecture(self):
        with tempfile.TemporaryDirectory() as directory:
            path = self.archive(pathlib.Path(directory), machine=183)
            with self.assertRaisesRegex(ValueError, 'architecture mismatch'):
                verifier.inspect_archive(path, 'Linux', 'x86_64')

    def test_rejects_nonexecutable(self):
        with tempfile.TemporaryDirectory() as directory:
            path = self.archive(pathlib.Path(directory), mode=0o644)
            with self.assertRaisesRegex(ValueError, 'executable bit'):
                verifier.inspect_archive(path, 'Linux', 'x86_64')

    def test_rejects_modified_archive(self):
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            path = self.archive(root)
            with path.open('ab') as stream:
                stream.write(b'tampered')
            with self.assertRaisesRegex(ValueError, 'checksum mismatch'):
                verifier.verify_dist(root)

    def test_rejects_incomplete_platform_matrix(self):
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            self.archive(root)
            with self.assertRaisesRegex(ValueError, 'exactly six'):
                verifier.verify_dist(root)

    def test_checks_executable_formats(self):
        with self.assertRaisesRegex(ValueError, 'Mach-O'):
            verifier.check_binary(b'not a macOS executable', 'Darwin', 'arm64')
        with self.assertRaisesRegex(ValueError, 'PE'):
            verifier.check_binary(b'not a Windows executable', 'Windows', 'x86_64')


if __name__ == '__main__':
    unittest.main()

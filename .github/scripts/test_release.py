import io
import hashlib
import json
import os
from pathlib import Path
import subprocess
import tempfile
import tarfile
import unittest
import urllib.error
import zipfile
from unittest.mock import patch

import release


class Response(io.BytesIO):
    def __init__(self, body=b"", headers=None):
        super().__init__(body)
        self.headers = headers or {}


class ReleaseTests(unittest.TestCase):
    def test_versions_and_dynamic_owner(self):
        self.assertEqual(release.metadata("v1.2.3", "Fize/SoloQueue"), {
            "version": "1.2.3", "prerelease": "false", "image": "ghcr.io/fize/soloqueue"})
        self.assertEqual(release.metadata("v0.1.0-rc.1", "Org/Repo")["prerelease"], "true")
        for tag in ["v1", "1.2.3", "v01.2.3", "v1.2.3-01", "v1.2.3+build", "v1.2.3;echo bad"]:
            with self.subTest(tag=tag), self.assertRaises(ValueError):
                release.metadata(tag, "Org/Repo")

    def test_release_notes_extracts_only_the_tagged_section(self):
        changelog = ("# Changelog\n\n## [Unreleased]\n\n- next\n\n"
                     "## [1.2.0-rc.2] - 2026-12-10\n\n### Fixed\n\n- a\n\n"
                     "## [1.2.0-rc.1] - 2026-12-03\n\n- old\n")
        self.assertEqual(release.release_notes(changelog, "1.2.0-rc.2"),
                         "## [1.2.0-rc.2] - 2026-12-10\n\n### Fixed\n\n- a\n")
        # A heading without a date is accepted; a version prefix is not a match.
        self.assertIn("- old", release.release_notes(
            "## [1.2.0-rc.1]\n\n- old\n", "1.2.0-rc.1"))
        with self.assertRaises(ValueError):
            release.release_notes("## [1.2.0-rc.10] - 2026-12-10\n\n- x\n", "1.2.0-rc.1")

    def test_release_notes_rejects_missing_or_empty_sections(self):
        with self.assertRaisesRegex(ValueError, "Unreleased"):
            release.release_notes("## [Unreleased]\n\n- pending\n", "1.2.0")
        with self.assertRaisesRegex(ValueError, "empty"):
            release.release_notes("## [1.2.0] - 2026-12-10\n\n## [1.1.0]\n\n- x\n", "1.2.0")

    def lookup(self, result):
        with patch("urllib.request.urlopen") as opener:
            opener.side_effect = [Response(b'{"token":"test"}'), result]
            result = release.manifest_digest("ghcr.io/org/repo", "build-abc", "actor", "secret", opener)
            self.assertIn("pull%2Cpush", opener.call_args_list[0].args[0].full_url)
            return result

    def test_existing_image_reuses_digest(self):
        digest = "sha256:" + "a" * 64
        self.assertEqual(self.lookup(Response(headers={"Docker-Content-Digest": digest})), digest)

    def test_missing_image_builds(self):
        self.assertEqual(self.lookup(urllib.error.HTTPError("url", 404, "missing", {}, None)), "")

    def test_registry_failures_are_not_misses(self):
        for code in [401, 403, 429, 500, 503]:
            with self.subTest(code=code), self.assertRaises(urllib.error.HTTPError):
                self.lookup(urllib.error.HTTPError("url", code, "failure", {}, None))
        with self.assertRaises(urllib.error.URLError):
            self.lookup(urllib.error.URLError("offline"))
        with self.assertRaises(ValueError):
            self.lookup(Response())

    def test_token_failure_is_not_a_miss(self):
        with self.assertRaises(urllib.error.HTTPError):
            release.manifest_digest("ghcr.io/org/repo", "tag", "actor", "secret",
                opener=lambda *a, **k: (_ for _ in ()).throw(
                    urllib.error.HTTPError("url", 403, "denied", {}, None)))

    def test_fingerprint_ignores_docs_but_covers_build_inputs(self):
        with tempfile.TemporaryDirectory() as directory:
            previous = os.getcwd()
            try:
                os.chdir(directory)
                def git(*args):
                    return subprocess.check_output(["git", *args], stderr=subprocess.DEVNULL)
                git("init")
                git("config", "user.email", "test@example.invalid")
                git("config", "user.name", "Test")
                def commit(path, content):
                    Path(path).parent.mkdir(parents=True, exist_ok=True)
                    Path(path).write_text(content)
                    git("add", ".")
                    git("commit", "-m", "test")
                commit("go.mod", "module example.invalid/test")
                initial = release.fingerprint()
                commit("docs/release.md", "docs only")
                self.assertEqual(initial, release.fingerprint())
                for path in ["cmd/main.go", "internal/app.go", "web/src/app.tsx",
                             "status-ui/src/app.tsx", "web/pnpm-lock.yaml",
                             "LICENSE",
                             "deploy/docker/Dockerfile", ".dockerignore",
                             ".github/workflows/release.yml"]:
                    before = release.fingerprint()
                    commit(path, "changed")
                    self.assertNotEqual(before, release.fingerprint(), path)
                before = release.fingerprint()
                commit("docs/extra.md", "docs only")
                self.assertEqual(before, release.fingerprint())
            finally:
                os.chdir(previous)

    def test_archives_include_single_main_binary_and_notices(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            binary = root / "app"
            binary.write_bytes(b"app bytes")
            silk = root / "silk"
            silk.write_bytes(b"silk bytes")
            silk_license = root / "silk-license"
            silk_license.write_text("SILK decoder license notice")
            for system, arch in [("darwin", "arm64"), ("linux", "amd64"),
                                 ("windows", "amd64"), ("darwin", "amd64")]:
                with self.subTest(system=system, arch=arch):
                    extra = {"silk": silk, "silk_license": silk_license} if system == "windows" else {}
                    bundle = release.archive("1.2.3", system, arch, binary, root / "out", **extra)
                    if system == "windows":
                        with zipfile.ZipFile(bundle) as archive:
                            files = {name: archive.read(name) for name in archive.namelist()}
                    else:
                        with tarfile.open(bundle) as archive:
                            files = {member.name: archive.extractfile(member).read() for member in archive.getmembers()}
                            self.assertEqual(archive.getmember("soloqueue").mode, 0o755)
                    names = {"soloqueue.exe" if system == "windows" else "soloqueue", "LICENSE", "TOKENIZER_LICENSE.txt", "LAYA_LICENSE.txt", "LAYA_NOTICE.txt"}
                    if system == "windows":
                        names.update({"silk-decoder.exe", "SILK_LICENSES.txt"})
                        self.assertEqual(files["silk-decoder.exe"], b"silk bytes")
                    if (system, arch) == ("darwin", "amd64"):
                        names.add("LOCAL_ONNX_UNSUPPORTED.txt")
                    self.assertEqual(set(files), names)
                    self.assertIn(b"MIT License", files["TOKENIZER_LICENSE.txt"])
            release.checksums(root / "out")
            lines = (root / "out" / "SHA256SUMS").read_text().splitlines()
            self.assertEqual(len(lines), 4)
            for line in lines:
                digest, name = line.split("  ")
                self.assertEqual(digest, hashlib.sha256((root / "out" / name).read_bytes()).hexdigest())
            with self.assertRaises(ValueError):
                release.archive("1.2.3", "linux", "other", binary, root / "out")
            with self.assertRaises(ValueError):
                release.archive("1.2.3", "windows", "amd64", binary, root / "out")


if __name__ == "__main__":
    unittest.main()

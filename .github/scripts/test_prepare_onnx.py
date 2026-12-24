import hashlib
import io
import shutil
import urllib.error
from unittest.mock import patch
import prepare_onnx as prepare
from pathlib import Path
import tempfile
import unittest
import zipfile
from prepare_onnx import digest, download

class PreparationTests(unittest.TestCase):
    def test_verified_cache(self):
        with tempfile.TemporaryDirectory() as root:
            path = Path(root) / "cached"
            path.write_bytes(b"verified")
            expected = hashlib.sha256(b"verified").hexdigest()
            download("invalid://must-not-be-requested", path, expected)
            self.assertEqual(digest(path), expected)

    def test_temporary_failures_are_retried(self):
        def failure(code):
            return urllib.error.HTTPError("https://test.invalid", code, "error", {}, None)
        cases = [
            ([failure(504), urllib.error.URLError("offline"), io.BytesIO(b"ok")], 3, None),
            ([failure(504)] * 4, 4, 504),
            ([failure(404)], 1, 404),
        ]
        for replies, calls, code in cases:
            with self.subTest(code=code), patch.object(prepare.time, "sleep"), \
                 patch.object(prepare.urllib.request, "urlopen", side_effect=replies) as urlopen:
                if code is None:
                    self.assertEqual(prepare.fetch("https://test.invalid"), b"ok")
                else:
                    with self.assertRaises(urllib.error.HTTPError) as raised:
                        prepare.fetch("https://test.invalid")
                    self.assertEqual(raised.exception.code, code)
                self.assertEqual(urlopen.call_count, calls)

    def test_runtime_extracts_only_the_selected_identifier(self):
        with tempfile.TemporaryDirectory() as root:
            root = Path(root)
            package = root / "package.nupkg"
            with zipfile.ZipFile(package, "w") as output:
                output.writestr("runtimes/osx-arm64/native/libonnxruntime.dylib", "native runtime")
                output.writestr("runtimes/osx-arm64/native/libonnxruntime.dylib.dSYM/x", "debug symbols")
                output.writestr("runtimes/linux-x64/native/libonnxruntime.so", "other platform")
                output.writestr("runtimes/android/native/onnxruntime.aar", "other platform")
            prepare.unpack_runtime(package, root / "unpacked", "runtimes/osx-arm64/native/")
            library = root / "unpacked/runtimes/osx-arm64/native/libonnxruntime.dylib"
            self.assertEqual(library.read_text(), "native runtime")
            self.assertFalse((root / "unpacked/runtimes/linux-x64").exists())
            self.assertFalse((root / "unpacked/runtimes/android").exists())
            self.assertFalse((root / "unpacked/runtimes/osx-arm64/native/libonnxruntime.dylib.dSYM").exists())

    def test_prepare_runtime_reads_the_pinned_package(self):
        with tempfile.TemporaryDirectory() as root:
            root = Path(root)
            package = root / "fixture.nupkg"
            with zipfile.ZipFile(package, "w") as output:
                output.writestr("runtimes/osx-arm64/native/libonnxruntime.dylib", "native runtime")
            requested = []
            def cached_download(url, destination, sha):
                requested.append((url, sha))
                destination.parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(package, destination)
            with patch.object(prepare.platform, "system", return_value="Darwin"), \
                 patch.object(prepare.platform, "machine", return_value="arm64"), \
                 patch.object(prepare, "download", side_effect=cached_download):
                actual = prepare.prepare_runtime(root / "runtime", "cpu")
            expected = (root / "runtime/packages" / f"{prepare.FLAGSHIP}.{prepare.RUNTIME_VERSION}" / "runtimes/osx-arm64/native/libonnxruntime.dylib").resolve()
            self.assertEqual(actual, expected)
            self.assertEqual(actual.read_text(), "native runtime")
            # The pinned package, not a vanished GitHub release, is what gets fetched.
            self.assertEqual(requested[0][0], f"{prepare.NUGET}/{prepare.FLAGSHIP}/{prepare.RUNTIME_VERSION}/{prepare.FLAGSHIP}.{prepare.RUNTIME_VERSION}.nupkg")
            self.assertEqual(requested[0][1], prepare.CPU_DIGEST)

    def test_zip_traversal_rejected(self):
        with tempfile.TemporaryDirectory() as root:
            root = Path(root)
            archive = root / "unsafe.nupkg"
            with zipfile.ZipFile(archive, "w") as output:
                output.writestr("../escape", "bad")
            with self.assertRaises(ValueError):
                prepare.unpack_runtime(archive, root / "output", "runtimes/osx-arm64/native/")
            self.assertFalse((root / "escape").exists())

if __name__ == "__main__":
    unittest.main()

#!/usr/bin/env python3
"""Prepare verified, immutable model and ONNX Runtime artifacts outside the repo."""
import argparse
import hashlib
import http.client
import json
import os
from pathlib import Path
import platform
import shutil
import sys
import time
import urllib.error
import urllib.request
import zipfile

REVISION = "614241f622f53c4eeff9890bdc4f31cfecc418b3"
REPO = "intfloat/multilingual-e5-small"
RUNTIME_VERSION = "1.24.2"
FILES = {
    "onnx/model.onnx": "ca456c06b3a9505ddfd9131408916dd79290368331e7d76bb621f1cba6bc8665",
    "onnx/tokenizer.json": "0b44a9d7b51c3c62626640cda0e2c2f70fdacdc25bbbd68038369d14ebdf4c39",
    "model.safetensors": "1a55775f53449dac10a2bcbc312469fac40b96d53198c407081a831f81c98477",
}
# Official GitHub release assets are gone: github.com/microsoft/onnxruntime has
# returned 404 since 2026-11-17. The published flat-container NuGet packages carry
# the same Microsoft-signed binaries, so provisioning reads them instead.
NUGET = "https://api.nuget.org/v3-flatcontainer"
FLAGSHIP = "microsoft.ml.onnxruntime"
CPU_DIGEST = "782564d3d68e87269ea1812cc94710ad06fe014faf093f01a6f89d0bd58719d3"
GPU_LINUX = "microsoft.ml.onnxruntime.gpu.linux"
GPU_LINUX_DIGEST = "10b07b97e28c931f1c566c4ec6b21aa1e5e4ada96dbfb05aa7e78971f8d1d7ea"
# (system, machine, flavor) -> (package id, pinned package digest).
RUNTIMES = {
    ("Darwin", "arm64", "cpu"): (FLAGSHIP, CPU_DIGEST),
    ("Darwin", "arm64", "auto"): (FLAGSHIP, CPU_DIGEST),
    ("Linux", "x86_64", "cpu"): (FLAGSHIP, CPU_DIGEST),
    ("Linux", "aarch64", "cpu"): (FLAGSHIP, CPU_DIGEST),
    ("Linux", "aarch64", "auto"): (FLAGSHIP, CPU_DIGEST),
    ("Linux", "x86_64", "auto"): (GPU_LINUX, GPU_LINUX_DIGEST),
    ("Windows", "x86_64", "cpu"): (FLAGSHIP, CPU_DIGEST),
}
# Runtime identifier inside the package, and the library it must provide.
RIDS = {
    ("Darwin", "arm64"): "osx-arm64",
    ("Linux", "x86_64"): "linux-x64",
    ("Linux", "aarch64"): "linux-arm64",
    ("Windows", "x86_64"): "win-x64",
}
LIBRARIES = {"Darwin": "libonnxruntime.dylib", "Linux": "libonnxruntime.so", "Windows": "onnxruntime.dll"}
NATIVE_SUFFIXES = (".so", ".dylib", ".dll")

RETRY_DELAYS = (2, 10, 30)


def retry(action):
    """Run action again after temporary host failures (5xx, 408, 429, no connection)."""
    for delay in (*RETRY_DELAYS, None):
        try:
            return action()
        except (OSError, http.client.HTTPException) as error:
            permanent = isinstance(error, urllib.error.HTTPError) and error.code < 500 and error.code not in (408, 429)
            network = isinstance(error, (urllib.error.URLError, ConnectionError, TimeoutError, http.client.HTTPException))
            if delay is None or permanent or not network:
                raise
            print(f"temporary download failure, retrying in {delay}s: {error}", file=sys.stderr)
            time.sleep(delay)


def fetch(url):
    def read():
        with urllib.request.urlopen(url, timeout=120) as stream:
            return stream.read()
    return retry(read)


def digest(path):
    value = hashlib.sha256()
    with open(path, "rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            value.update(chunk)
    return value.hexdigest()


def download(url, destination, sha):
    destination.parent.mkdir(parents=True, exist_ok=True)
    if destination.is_file() and digest(destination) == sha:
        return
    temp = destination.with_suffix(destination.suffix + ".part")
    def save():
        with urllib.request.urlopen(url, timeout=120) as source, open(temp, "wb") as output:
            while chunk := source.read(1024 * 1024):
                output.write(chunk)
    try:
        retry(save)
        if digest(temp) != sha:
            raise ValueError(f"checksum mismatch for {destination.name}")
        os.replace(temp, destination)
    finally:
        temp.unlink(missing_ok=True)


def prepare_model(root, reference):
    # Resolve metadata for immutable revision, verifying revision and small-file git blob IDs.
    metadata = json.loads(fetch(f"https://huggingface.co/api/models/{REPO}/revision/{REVISION}?blobs=true"))
    if metadata["sha"] != REVISION:
        raise ValueError("unexpected model revision")
    entries = {entry["rfilename"]: entry for entry in metadata["siblings"]}
    files = ["onnx/model.onnx", "onnx/tokenizer.json"]
    if reference:
        files += ["model.safetensors", "config.json", "tokenizer_config.json", "special_tokens_map.json", "tokenizer.json", "sentencepiece.bpe.model"]
    for name in files:
        entry = entries[name]
        destination = root / name
        if name in FILES or "lfs" in entry:
            sha = FILES.get(name) or entry["lfs"]["sha256"]
            download(f"https://huggingface.co/{REPO}/resolve/{REVISION}/{name}", destination, sha)
            if destination.stat().st_size != entry["size"]:
                raise ValueError(f"size mismatch: {name}")
        else:
            # Git blob hashes identify non-LFS configuration files in the pinned tree.
            destination.parent.mkdir(parents=True, exist_ok=True)
            content = fetch(f"https://huggingface.co/{REPO}/resolve/{REVISION}/{name}")
            blob = hashlib.sha1(f"blob {len(content)}\0".encode() + content).hexdigest()
            if blob != entry["blobId"]:
                raise ValueError(f"git checksum mismatch: {name}")
            destination.write_bytes(content)
    (root / "provenance.json").write_text(json.dumps({"repo": REPO, "revision": REVISION, "sha256": {name: digest(root / name) for name in files}}, indent=2))


def unpack_runtime(archive, target, prefix):
    """Extract only the native libraries of one runtime identifier.

    A package carries every platform plus the Android and iOS bundles, so
    extracting all of it would spend hundreds of megabytes for one library.
    """
    target.mkdir(parents=True, exist_ok=True)
    with zipfile.ZipFile(archive) as source:
        for name in source.namelist():
            # Verify every path before extracting anything.
            if not (target / name).resolve().is_relative_to(target.resolve()):
                raise ValueError("unsafe archive path")
        for name in source.namelist():
            if not name.startswith(prefix) or not name.lower().endswith(NATIVE_SUFFIXES):
                continue
            destination = target / name
            destination.parent.mkdir(parents=True, exist_ok=True)
            with source.open(name) as data, open(destination, "wb") as output:
                shutil.copyfileobj(data, output)


def prepare_directml(root):
    packages = [
        ("microsoft.ml.onnxruntime.directml", "1.24.2", "c9b8adb96dfb5578097bea42a7d9b7ff8f300fb3c3a6f3052fe5b702628ab681"),
        ("microsoft.ai.directml", "1.15.4", "4e7cb7ddce8cf837a7a75dc029209b520ca0101470fcdf275c1f49736a3615b9"),
    ]
    target = root / "directml-1.24.2-win-x64"
    target.mkdir(parents=True, exist_ok=True)
    for package, version, sha in packages:
        name = f"{package}.{version}.nupkg"
        archive = root / "archives" / name
        download(f"https://api.nuget.org/v3-flatcontainer/{package}/{version}/{name}", archive, sha)
        with zipfile.ZipFile(archive) as source:
            names = [name for name in source.namelist() if (name.startswith("runtimes/win-x64/native/") or name == "bin/x64-win/DirectML.dll") and name.lower().endswith(".dll")]
            for name in names:
                with source.open(name) as data, open(target / Path(name).name, "wb") as output:
                    shutil.copyfileobj(data, output)
    if not (target / "onnxruntime.dll").is_file() or not (target / "DirectML.dll").is_file():
        raise ValueError("missing DirectML runtime dependency")
    return (target / "onnxruntime.dll").resolve()


def prepare_runtime(root, flavor):
    machine = platform.machine().lower()
    machine = {"amd64": "x86_64", "arm64": "arm64" if platform.system() == "Darwin" else "aarch64"}.get(machine, machine)
    if platform.system() == "Windows" and machine == "x86_64" and flavor == "auto":
        return prepare_directml(root)
    key = (platform.system(), machine, flavor)
    if key not in RUNTIMES:
        raise ValueError(f"no pinned runtime for {key}; use explicit --runtime path with a compatible provider-capable Runtime 1.24+")
    package, sha = RUNTIMES[key]
    rid = RIDS[(platform.system(), machine)]
    name = f"{package}.{RUNTIME_VERSION}.nupkg"
    archive = root / "archives" / name
    download(f"{NUGET}/{package}/{RUNTIME_VERSION}/{name}", archive, sha)
    target = root / "packages" / f"{package}.{RUNTIME_VERSION}"
    unpack_runtime(archive, target, f"runtimes/{rid}/native/")
    library = target / "runtimes" / rid / "native" / LIBRARIES[platform.system()]
    if not library.is_file():
        raise ValueError("runtime library missing from the pinned package")
    return library.resolve()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--reference", action="store_true")
    parser.add_argument("--runtime-flavor", choices=["cpu", "auto"], default="auto")
    parser.add_argument("--model-only", action="store_true")
    args = parser.parse_args()
    root = args.output.resolve()
    repo_root = Path(__file__).resolve().parents[2]
    if root.is_relative_to(repo_root):
        parser.error("artifacts must be staged outside the repository")
    prepare_model(root / "model", args.reference)
    runtime = None if args.model_only else prepare_runtime(root / "runtime", args.runtime_flavor)
    print(json.dumps({"modelDir": str(root / "model"), "runtime": str(runtime) if runtime else None}))

if __name__ == "__main__":
    main()

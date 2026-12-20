"""Prepare Windows x64 NAC dependencies without authenticating an account."""

import argparse
import hashlib
import importlib.metadata
import os
from pathlib import Path
import shutil
import struct
import subprocess
import sys
import tempfile
import urllib.request


ROOT = Path(__file__).resolve().parents[1]
PYPUSH = "https://raw.githubusercontent.com/JJTech0130/pypush/f205e86bdf1a4ea5414a78985721c721039ada97/emulated/"
ABSINTHE = "https://raw.githubusercontent.com/mosessupposeshis/imessage/be8d3f83be30a88dca26ee7ad1fb862b8af889e9/rustpush/open-absinthe/src/asm/"
RUNTIME = Path(".cache/mac-nac-runtime")
REVIEW = Path(".cache/activation-source-review")
ASSETS = {
    RUNTIME / "emulated/nac.py": (PYPUSH + "nac.py", "4690fadf1d46820d92fa28929478d5201bceb905820d07f8bc6d3a35efc343fc"),
    RUNTIME / "emulated/jelly.py": (PYPUSH + "jelly.py", "8335f45e9971566e9803a14270e65aa7a1b8db083456930f17ca467e155cbeb8"),
    RUNTIME / "emulated/mparser.py": (PYPUSH + "mparser.py", "c5365a6e225a9c69235e06aaad73e7b4a00c21292b4be3894c072607e7b4354c"),
    RUNTIME / "emulated/IMDAppleServices": (
        "https://raw.githubusercontent.com/JJTech0130/nacserver/0a2aa2406542fb09c14a37db17ff14865b8aea29/IMDAppleServices",
        "74c2a8fe826a478f14f6e17b3709a8b315e8c0e0e34e3fba6b9c4eee2f4516e9",
    ),
    REVIEW / "encrypt.s": (ABSINTHE + "encrypt.s", "5f6bf2de1d6add2f98513a06b47e2fca0bd643026bee00a2d2ded531c31e73d8"),
}
PACKAGES = {
    "requests": "2.34.2", "unicorn": "2.1.4", "certifi": "2026.11.20",
    "charset-normalizer": "3.5.3", "idna": "3.22", "urllib3": "2.8.1",
}

# Public functional test vectors from the pinned OpenAbsinthe nac.rs tests.
# These are never installed as an account profile or shared data.plist.
DLL_PROBE = r'''
import base64, ctypes, sys, uuid
ctypes.windll.kernel32.SetErrorMode(0x8003)
library = ctypes.CDLL(sys.argv[1])
encrypt = library.mac_io_encrypt
encrypt.argtypes = [ctypes.c_void_p, ctypes.c_uint64, ctypes.c_void_p]
encrypt.restype = None
vectors = [
    (b"C02YT1YMJK7M", "c3kZ7+WofxcjaBTInJCwSV0="),
    (uuid.UUID("11D299A5-CF0B-544D-BAD3-7AC7A6E452D7").bytes, "jGguP3mQH+Vw6dMAWrqZOnk="),
    (uuid.UUID("FCDB63B5-D208-4AEE-B368-3DE952B911FF").bytes, "VvJODAsuSRdGQlhB5kPgf2M="),
    (base64.b64decode("V9BNndaG"), "wWF12gciXzN/96bIt/ufTB0="),
    (b"C02923200KVKN3YAG", "CKp4ROiInBYAdvnbrbNjjkM="),
]
for data, expected in vectors:
    source, output = ctypes.create_string_buffer(data), ctypes.create_string_buffer(17)
    encrypt(source, len(data), output)
    assert output.raw == base64.b64decode(expected), "DLL known-vector mismatch"
print("DLL: five known vectors passed")
'''

RUNTIME_PROBE = r'''
import logging, os, pathlib, plistlib, shutil, socket, sys, tempfile
import requests
logging.disable(logging.CRITICAL)
def offline(*args, **kwargs):
    raise RuntimeError("network access attempted during offline validation")
socket.create_connection = offline
socket.socket.connect = offline
requests.sessions.Session.request = offline
source = pathlib.Path(sys.argv[1])
with tempfile.TemporaryDirectory(prefix="nac-offline-", dir=source.parent) as directory:
    root = pathlib.Path(directory)
    shutil.copytree(source / "emulated", root / "emulated")
    (root / "emulated/data.plist").write_bytes(plistlib.dumps({"iokit": {}, "root_disk_uuid": ""}))
    sys.path.insert(0, str(root))
    os.chdir(root)
    from emulated import nac
    assert len(nac.load_binary()) == 6222784, "unexpected Apple binary size"
    emulator = nac.load_nac()
    assert emulator.uc is not None, "NAC emulator did not initialize"
    os.chdir(source.parent)
print("Runtime: imports, binary hash and emulator load passed offline")
'''


class PrepareError(RuntimeError):
    pass


def digest(path):
    result = hashlib.sha256()
    with path.open("rb") as stream:
        for block in iter(lambda: stream.read(1024 * 1024), b""):
            result.update(block)
    return result.hexdigest()


def matching(path, expected):
    return path.is_file() and not path.is_symlink() and digest(path) == expected


def stage_asset(existing, destination, url, expected):
    destination.parent.mkdir(parents=True, exist_ok=True)
    if matching(existing, expected):
        shutil.copyfile(existing, destination)
        print("Reuse " + existing.name, flush=True)
        return
    print("Download " + destination.name, flush=True)
    request = urllib.request.Request(url, headers={"User-Agent": "AppleServices-NAC-Prepare/1"})
    try:
        with urllib.request.urlopen(request, timeout=30) as response, destination.open("xb") as output:
            total = 0
            while block := response.read(1024 * 1024):
                total += len(block)
                if total > 32 * 1024 * 1024:
                    raise PrepareError("Download exceeds the size limit: " + destination.name)
                output.write(block)
    except (OSError, TimeoutError) as error:
        raise PrepareError("Download failed: " + destination.name) from error
    if not matching(destination, expected):
        raise PrepareError("SHA-256 mismatch: " + destination.name)


def run(arguments, root, label, timeout=60):
    env = os.environ.copy()
    for key in list(env):
        if key.upper() in {"APPLESERVICES_APPLEID", "APPLESERVICES_PASSWORD", "APPLESERVICES_TARGET_PASSWORD"}:
            del env[key]
    env["PYTHONIOENCODING"] = "utf-8"
    env["PYTHONDONTWRITEBYTECODE"] = "1"
    try:
        result = subprocess.run(
            [str(argument) for argument in arguments], cwd=root, env=env,
            stdin=subprocess.DEVNULL, capture_output=True, text=True, encoding="utf-8", errors="replace",
            timeout=timeout, creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0),
        )
    except (OSError, subprocess.TimeoutExpired) as error:
        raise PrepareError(label + " could not finish") from error
    if result.returncode:
        log = root / ".cache/prepare-mac-nac.log"
        log.parent.mkdir(parents=True, exist_ok=True)
        with log.open("a", encoding="utf-8") as output:
            output.write(label + "\n" + result.stdout + result.stderr + "\n")
        raise PrepareError(label + " failed; see " + str(log))
    return result.stdout + result.stderr


def ensure_dependencies(root):
    missing = []
    for name, version in PACKAGES.items():
        try:
            installed = importlib.metadata.version(name)
        except importlib.metadata.PackageNotFoundError:
            installed = None
        if installed != version:
            missing.append(name + "==" + version)
    if missing:
        if sys.prefix == sys.base_prefix:
            raise PrepareError("Run this script with the project's existing .venv Python")
        print("Install pinned Python dependencies in the existing virtual environment", flush=True)
        run([sys.executable, "-m", "pip", "install", "--disable-pip-version-check", "--only-binary=:all:", *missing], root, "Python dependency installation", timeout=300)


def amd64_pe(path):
    try:
        with path.open("rb") as stream:
            header = stream.read(64)
            if header[:2] != b"MZ" or len(header) != 64:
                return False
            stream.seek(struct.unpack_from("<I", header, 60)[0])
            return stream.read(6) == b"PE\0\0\x64\x86"
    except OSError:
        return False


def check_dll(path, root):
    if not amd64_pe(path):
        raise PrepareError("Not a Windows x64 DLL: " + str(path))
    run([sys.executable, "-B", "-c", DLL_PROBE, path], root, "DLL functional validation", timeout=20)


def check_tool(path, root):
    if not amd64_pe(path):
        raise PrepareError("Not a Windows x64 executable: " + str(path))
    output = run([path, "-h"], root, "nacexchange offline startup", timeout=15)
    if "cert or initialize" not in output or "-out" not in output:
        raise PrepareError("nacexchange CLI does not match the expected tool")


def reusable(check, path, root):
    if not path.is_file():
        return False
    try:
        check(path, root)
        return True
    except PrepareError:
        return False


def find_compiler(root):
    compiler = root / ".cache/tools/w64devkit/bin/gcc.exe"
    if not compiler.is_file():
        found = shutil.which("gcc")
        if not found:
            raise PrepareError("64-bit MinGW GCC was not found in .cache/tools/w64devkit/bin or PATH")
        compiler = Path(found)
    if "x86_64-w64-mingw32" not in run([compiler, "-dumpmachine"], root, "GCC target check"):
        raise PrepareError("GCC must target x86_64-w64-mingw32")
    return compiler


def build_dll(root, stage):
    compiler = find_compiler(root)
    target = stage / REVIEW / "mac-io-encrypt.dll"
    print("Build Windows x64 mac-io-encrypt.dll", flush=True)
    run([
        compiler, "-shared", "-O2", "-static-libgcc", "-Wl,--no-insert-timestamp",
        "-o", target, root / "tools/mac-io-encrypt.c", stage / REVIEW / "encrypt.s",
    ], root, "DLL compilation", timeout=90)
    check_dll(target, root)
    return target


def build_tool(root, stage):
    go = shutil.which("go")
    if not go:
        raise PrepareError("Go was not found on PATH")
    target = stage / "nacexchange.exe"
    print("Build nacexchange.exe", flush=True)
    run([go, "build", "-mod=readonly", "-trimpath", "-o", target, "./tools/nacexchange"], root, "nacexchange build", timeout=300)
    check_tool(target, root)
    return target


def publish(source, destination):
    if matching(destination, digest(source)):
        return
    destination.parent.mkdir(parents=True, exist_ok=True)
    descriptor, temporary = tempfile.mkstemp(prefix=destination.name + ".prepare-", dir=destination.parent)
    os.close(descriptor)
    try:
        shutil.copyfile(source, temporary)
        os.replace(temporary, destination)
    finally:
        Path(temporary).unlink(missing_ok=True)


def prepare(root, bin_dir):
    cache = root / ".cache"
    cache.mkdir(parents=True, exist_ok=True)
    ensure_dependencies(root)
    with tempfile.TemporaryDirectory(prefix="prepare-mac-nac-", dir=cache) as temporary:
        stage = Path(temporary)
        for relative, (url, expected) in ASSETS.items():
            stage_asset(root / relative, stage / relative, url, expected)
        dll = root / REVIEW / "mac-io-encrypt.dll"
        if reusable(check_dll, dll, root):
            print("Reuse verified mac-io-encrypt.dll", flush=True)
        else:
            dll = build_dll(root, stage)
        helper = bin_dir / "nacexchange.exe"
        if reusable(check_tool, helper, root):
            print("Reuse verified nacexchange.exe", flush=True)
        else:
            helper = build_tool(root, stage)
        print("Validate NAC module and emulator offline", flush=True)
        run([sys.executable, "-B", "-c", RUNTIME_PROBE, stage / RUNTIME], root, "NAC runtime offline validation", timeout=60)
        # No destination is changed until all downloads, builds and probes pass.
        for relative in ASSETS:
            publish(stage / relative, root / relative)
        publish(dll, root / REVIEW / "mac-io-encrypt.dll")
        publish(helper, bin_dir / "nacexchange.exe")
    print("NAC dependencies ready; no account activation or Apple session exchange was performed.", flush=True)
    print("Runtime: " + str(root / RUNTIME))
    print("DLL: " + str(root / REVIEW / "mac-io-encrypt.dll"))
    print("Tool: " + str(bin_dir / "nacexchange.exe"))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bin-dir", type=Path, default=Path("bin"), help="helper output directory, relative to the repository root")
    args = parser.parse_args()
    if os.name != "nt" or struct.calcsize("P") != 8:
        parser.error("Windows with a 64-bit Python interpreter is required")
    destination = args.bin_dir if args.bin_dir.is_absolute() else ROOT / args.bin_dir
    try:
        prepare(ROOT, destination.resolve())
    except (PrepareError, OSError) as error:
        print("NAC preparation failed: " + str(error), file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

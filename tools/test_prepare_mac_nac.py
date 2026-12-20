"""Offline regression tests for preparing NAC build dependencies."""

from contextlib import ExitStack
import hashlib
import importlib.util
import io
from pathlib import Path
import struct
import tempfile
import unittest
from unittest.mock import patch


SCRIPT = Path(__file__).with_name("prepare-mac-nac.py")
spec = importlib.util.spec_from_file_location("prepare_mac_nac", SCRIPT)
prepare = importlib.util.module_from_spec(spec)
spec.loader.exec_module(prepare)


class PreparationTests(unittest.TestCase):
    def test_cached_assets_need_no_network_and_do_not_change_the_original(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            existing, staged = root / "cache/nac.py", root / "stage/nac.py"
            existing.parent.mkdir()
            existing.write_bytes(b"pinned source")
            before = existing.stat().st_mtime_ns
            with patch.object(prepare.urllib.request, "urlopen") as download:
                prepare.stage_asset(existing, staged, "https://example.test/nac.py", prepare.digest(existing))
            download.assert_not_called()
            self.assertEqual(staged.read_bytes(), b"pinned source")
            self.assertEqual(existing.stat().st_mtime_ns, before)

    def test_bad_download_never_overwrites_an_existing_asset(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            existing, staged = root / "source", root / "stage/source"
            existing.write_bytes(b"keep this existing source")
            with patch.object(prepare.urllib.request, "urlopen", return_value=io.BytesIO(b"bad download")):
                with self.assertRaisesRegex(prepare.PrepareError, "SHA-256 mismatch"):
                    prepare.stage_asset(existing, staged, "https://example.test/source", hashlib.sha256(b"expected").hexdigest())
            self.assertEqual(existing.read_bytes(), b"keep this existing source")

    def fixture(self, stack, root):
        files = {prepare.RUNTIME / "emulated/nac.py": b"runtime fixture", prepare.REVIEW / "encrypt.s": b"assembly fixture"}
        assets = {path: ("https://example.test/" + path.name, hashlib.sha256(data).hexdigest()) for path, data in files.items()}
        responses = {url: data for (url, _), data in zip(assets.values(), files.values())}
        stack.enter_context(patch.object(prepare, "ASSETS", assets))
        stack.enter_context(patch.object(prepare, "ensure_dependencies"))
        download = stack.enter_context(patch.object(prepare.urllib.request, "urlopen", side_effect=lambda request, **kwargs: io.BytesIO(responses[request.full_url])))
        def dll_check(path, _root):
            if path.read_bytes() != b"dll fixture":
                raise prepare.PrepareError("bad DLL")
        def tool_check(path, _root):
            if path.read_bytes() != b"tool fixture":
                raise prepare.PrepareError("bad executable")
        stack.enter_context(patch.object(prepare, "check_dll", side_effect=dll_check))
        stack.enter_context(patch.object(prepare, "check_tool", side_effect=tool_check))
        def dll_build(_root, stage):
            path = stage / prepare.REVIEW / "mac-io-encrypt.dll"
            path.write_bytes(b"dll fixture")
            return path
        def tool_build(_root, stage):
            path = stage / "nacexchange.exe"
            path.write_bytes(b"tool fixture")
            return path
        dll = stack.enter_context(patch.object(prepare, "build_dll", side_effect=dll_build))
        tool = stack.enter_context(patch.object(prepare, "build_tool", side_effect=tool_build))
        probe = stack.enter_context(patch.object(prepare, "run", return_value="offline probe passed"))
        return files, download, dll, tool, probe

    def test_first_preparation_and_repeat_reuse_the_same_files(self):
        with tempfile.TemporaryDirectory() as directory, ExitStack() as stack:
            root = Path(directory)
            state = root / "state/accounts/fixture/session.json"
            state.parent.mkdir(parents=True)
            state.write_text("untouched account data", encoding="utf-8")
            files, download, dll, tool, _ = self.fixture(stack, root)
            prepare.prepare(root, root / "bin/release")
            for relative, data in files.items():
                self.assertEqual((root / relative).read_bytes(), data)
            artifacts = [root / relative for relative in files] + [root / prepare.REVIEW / "mac-io-encrypt.dll", root / "bin/release/nacexchange.exe"]
            before = {path: path.stat().st_mtime_ns for path in artifacts}
            prepare.prepare(root, root / "bin/release")
            self.assertEqual(download.call_count, len(files))
            self.assertEqual(dll.call_count, 1)
            self.assertEqual(tool.call_count, 1)
            self.assertEqual({path: path.stat().st_mtime_ns for path in artifacts}, before)
            self.assertEqual(state.read_text(encoding="utf-8"), "untouched account data")
            self.assertFalse((root / prepare.RUNTIME / "emulated/data.plist").exists())

    def test_build_or_offline_probe_failure_preserves_installed_files(self):
        for failure_stage in ("build", "probe"):
            with self.subTest(stage=failure_stage), tempfile.TemporaryDirectory() as directory, ExitStack() as stack:
                root = Path(directory)
                files, _, dll, _, probe = self.fixture(stack, root)
                for path in files:
                    target = root / path
                    target.parent.mkdir(parents=True, exist_ok=True)
                    target.write_bytes(b"previous source")
                old_dll = root / prepare.REVIEW / "mac-io-encrypt.dll"
                old_dll.write_bytes(b"previous DLL")
                if failure_stage == "build":
                    dll.side_effect = prepare.PrepareError("compiler failed")
                else:
                    probe.side_effect = prepare.PrepareError("offline validation failed")
                with self.assertRaises(prepare.PrepareError):
                    prepare.prepare(root, root / "bin")
                for path in files:
                    self.assertEqual((root / path).read_bytes(), b"previous source")
                self.assertEqual(old_dll.read_bytes(), b"previous DLL")
                self.assertFalse((root / "bin/nacexchange.exe").exists())

    def test_publish_replacement_failure_preserves_the_installed_file(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source, destination = root / "new", root / "installed"
            source.write_bytes(b"new file")
            destination.write_bytes(b"old file")
            with patch.object(prepare.os, "replace", side_effect=PermissionError("file locked")):
                with self.assertRaises(PermissionError):
                    prepare.publish(source, destination)
            self.assertEqual(destination.read_bytes(), b"old file")
            self.assertEqual(sorted(path.name for path in root.iterdir()), ["installed", "new"])

    def test_wrong_architecture_and_wrong_helper_are_rejected_offline(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            tool = root / "tool.exe"
            header = bytearray(70)
            header[:2] = b"MZ"
            struct.pack_into("<I", header, 60, 64)
            header[64:70] = b"PE\0\0\x4c\x01"
            tool.write_bytes(header)
            with patch.object(prepare, "run") as run:
                with self.assertRaisesRegex(prepare.PrepareError, "Windows x64"):
                    prepare.check_tool(tool, root)
                run.assert_not_called()
            header[68:70] = b"\x64\x86"
            tool.write_bytes(header)
            with patch.object(prepare, "run", return_value="unrelated program"):
                with self.assertRaisesRegex(prepare.PrepareError, "CLI"):
                    prepare.check_tool(tool, root)


if __name__ == "__main__":
    unittest.main()

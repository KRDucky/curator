import io
import tarfile
import unittest
from unittest.mock import patch
from subprocess import CompletedProcess

from decision_probe import archive_file, get, validate_isolation


class DecisionProbeTests(unittest.TestCase):
    def test_only_disposable_no_network_containers_are_accepted(self):
        def fixture():
            return {"Image": "pinned", "HostConfig": {"NetworkMode": "none"},
                    "Config": {"Labels": {"curator-test": "1"}}, "Mounts": [{"Type": "volume"}]}
        validate_isolation(fixture(), "pinned")
        for key, value in (("NetworkMode", "bridge"), ("PortBindings", {"8989/tcp": [{}]}),
                           ("Binds", ["/media:/media"]), ("Privileged", True)):
            with self.subTest(key=key):
                info = fixture()
                info["HostConfig"][key] = value
                with self.assertRaises(RuntimeError):
                    validate_isolation(info, "pinned")
        info = fixture()
        info["Mounts"] = [{"Type": "bind"}]
        with self.assertRaises(RuntimeError):
            validate_isolation(info, "pinned")
        with self.assertRaises(RuntimeError):
            validate_isolation(fixture(), "wrong")

    def test_tar_only_reads_exact_regular_file(self):
        def archive(name, kind=tarfile.REGTYPE):
            buf = io.BytesIO()
            with tarfile.open(fileobj=buf, mode="w") as tar:
                item = tarfile.TarInfo(name)
                item.type = kind
                item.size = 3
                tar.addfile(item, io.BytesIO(b"abc"))
            return buf.getvalue()
        self.assertEqual(archive_file(archive("sonarr.db"), "sonarr.db"), b"abc")
        for name, kind in (("../sonarr.db", tarfile.REGTYPE), ("sonarr.db", tarfile.SYMTYPE)):
            with self.subTest(name=name, kind=kind), self.assertRaises(RuntimeError):
                archive_file(archive(name, kind), "sonarr.db")

    @patch("decision_probe.docker_bytes")
    def test_get_uses_container_loopback_and_secret_stdin(self, docker):
        docker.return_value = CompletedProcess([], 0, b'{"version":"5"}\n200', b"")
        self.assertEqual(get("fixture", 8989, "dummykey", "system/status"), {"version": "5"})
        args, kwargs = docker.call_args
        self.assertEqual(args[:4], ("exec", "-i", "fixture", "curl"))
        self.assertEqual(args[-1], "http://127.0.0.1:8989/api/v3/system/status")
        self.assertNotIn("dummykey", " ".join(args))
        self.assertIn(b"dummykey", kwargs["data"])
        docker.return_value = CompletedProcess([], 0, b"\n302", b"")
        with self.assertRaises(RuntimeError):
            get("fixture", 8989, "dummykey", "system/status")

    @patch("decision_probe.docker_bytes")
    def test_optional_route_only_ignores_not_found(self, docker):
        docker.return_value = CompletedProcess([], 0, b"\n404", b"")
        self.assertIsNone(get("fixture", 8989, "dummykey", "language", optional=True))
        docker.return_value = CompletedProcess([], 0, b"\n500", b"")
        with self.assertRaises(RuntimeError):
            get("fixture", 8989, "dummykey", "language", optional=True)

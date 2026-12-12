#!/usr/bin/env python3
"""通过 Docker / HTTP 替身验证接收器的真实 stdin、摘要和切换行为。"""

import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
import unittest


PUBLIC_URL = "http://sit.example.invalid:18081"
UNIT = "material-master"
ACTIVE = "i3-sit-material-master"
OLD_SHA = "1" * 40
NEW_SHA = "2" * 40
ROLLBACK_SHA = "3" * 40


def mock_docker(args, state):
    kind, command, *args = args
    containers = state["containers"]
    images = state["images"]

    def value(option):
        return args[args.index(option) + 1]

    if (kind, command) == ("image", "build"):
        labels = dict(args[i + 1].split("=", 1) for i, arg in enumerate(args) if arg == "--label")
        payload = (Path(args[-1]) / "pbc").read_bytes()
        digest = "sha256:" + hashlib.sha256(payload + json.dumps(labels).encode()).hexdigest()
        images[digest] = labels
        state["tags"][value("--tag")] = digest
    elif (kind, command) == ("image", "inspect"):
        digest = state["tags"].get(args[-1], args[-1])
        image = images[digest]
        format_string = value("--format")
        print(digest if format_string == "{{.Id}}" else image.get(format_string.split('"')[1], ""))
    elif (kind, command) == ("container", "ls"):
        name = value("--filter").removeprefix("name=^/").removesuffix("$")
        if name in containers:
            print(name)
    elif (kind, command) == ("container", "run"):
        name = value("--name")
        mount = value("--mount").split(",")[1].split("=", 1)[1]
        env = dict(args[i + 1].split("=", 1) for i, arg in enumerate(args) if arg == "--env")
        assert name not in containers
        labels = dict(args[i + 1].split("=", 1) for i, arg in enumerate(args) if arg == "--label")
        containers[name] = {
            "image": args[-1], "version": env["COMMIT"], "data": mount, "running": True,
            "env": env,
            "labels": {**images[args[-1]], **labels},
        }
        # 模拟首启初始化，已有业务文件由服务重放。
        data = Path(mount) / "master-data.json"
        if not data.exists():
            data.write_text('{"seeded":true}')
        if name == ACTIVE and env["COMMIT"] == os.getenv("TEST_MUTATE_ON_FIXED_START"):
            data.write_text('{"unaccepted":"row-002"}')
        print("simulated-container-id")
    elif (kind, command) == ("container", "port"):
        assert args[0] in containers
        print("127.0.0.1:20937")
    elif (kind, command) == ("container", "inspect"):
        container = containers[args[-1]]
        format_string = value("--format")
        fields = {"{{.Image}}": container["image"], "{{.State.Running}}": str(container["running"]).lower()}
        if format_string in fields:
            print(fields[format_string])
        else:
            print(container["labels"].get(format_string.split('"')[1], ""))
    elif (kind, command) == ("container", "rename"):
        assert args[1] not in containers
        containers[args[1]] = containers.pop(args[0])
    elif (kind, command) == ("container", "start"):
        containers[args[-1]]["running"] = True
    elif (kind, command) == ("container", "stop"):
        stop_time = value("--time") if "--time" in args else None
        state.setdefault("stops", []).append({"name": args[-1], "time": stop_time})
        containers[args[-1]]["running"] = False
    elif (kind, command) == ("container", "rm"):
        del containers[args[-1]]
    else:
        raise AssertionError((kind, command, args))


def mock_curl(args, state):
    url = args[-1]
    is_candidate = ":20937/" in url
    container = state["containers"].get(ACTIVE + "-candidate" if is_candidate else ACTIVE)
    if not container or not container["running"]:
        print("000", end="")
        return 7
    version = container["version"]
    body = {"unit": UNIT, "commit": version, "ok": True}
    status = "200"
    if is_candidate and version == os.getenv("TEST_CANDIDATE_FAILURE"):
        status = "503"
    if not is_candidate and version == os.getenv("TEST_WRONG_FIXED_IDENTITY"):
        body["commit"] = "unexpected-version"
    Path(args[args.index("--output") + 1]).write_text(json.dumps(body))
    print(status, end="")
    return 0


class ReceiveTest(unittest.TestCase):
    def setUp(self):
        self.workspace = tempfile.TemporaryDirectory()
        self.addCleanup(self.workspace.cleanup)
        self.root = Path(self.workspace.name)
        self.bin = self.root / "bin"
        self.bin.mkdir()
        for command in ("docker", "curl", "flock", "timeout", "sleep", "install"):
            (self.bin / command).symlink_to(Path(__file__).resolve())
        self.state = self.root / "state.json"
        self.state.write_text('{"images":{},"tags":{},"containers":{}}')
        self.config = self.root / "target.conf"
        self.config.write_text(
            f"UNIT={UNIT}\nNAME={ACTIVE}\nPUBLISH_PORT=18081\nBIND_IP=0.0.0.0\n"
            f"PUBLIC_URL={PUBLIC_URL}\nSTATE_DIR={self.root / 'target'}\n"
        )
        self.data = self.root / "target" / "data" / "master-data.json"
        self.data.parent.parent.mkdir()

    def receive(self, sha, version, binary=b"linux executable", *, image="-", original="-", checksum=None, **env):
        if image != "-":
            binary = b""
        if checksum is None:
            checksum = hashlib.sha256(binary).hexdigest() if image == "-" else "-"
        header = "\n".join((sha, version, PUBLIC_URL, original, image, checksum, "")).encode()
        return subprocess.run(
            ["bash", str(Path(__file__).with_name("receive.sh")), str(self.config)],
            input=header + binary,
            env={**os.environ, "PATH": f"{self.bin}:{os.environ['PATH']}", "TEST_STATE": str(self.state), **env},
            capture_output=True,
        )

    def release(self, sha=OLD_SHA, version="1.0.1", **kwargs):
        result = self.receive(sha, version, **kwargs)
        self.assertEqual(result.returncode, 0, result.stderr.decode())
        return json.loads(result.stdout)

    def containers(self):
        return json.loads(self.state.read_text())["containers"]

    def test_switch_reports_running_image_and_preserves_data(self):
        first = self.release()
        self.data.write_text('{"accepted":"row-001"}')
        second = self.release(NEW_SHA, "1.0.2")
        self.assertEqual(second, {"commitSha": NEW_SHA, "imageDigest": self.containers()[ACTIVE]["image"], "url": PUBLIC_URL})
        self.assertNotEqual(first["imageDigest"], second["imageDigest"])
        self.assertEqual(self.data.read_text(), '{"accepted":"row-001"}')

    def test_digest_mismatch_leaves_the_current_container_untouched(self):
        first = self.release()
        result = self.receive(NEW_SHA, "1.0.2", checksum="0" * 64)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"SHA-256", result.stderr)
        self.assertEqual(self.containers()[ACTIVE]["image"], first["imageDigest"])

    def test_candidate_health_failure_leaves_the_current_container_running(self):
        first = self.release()
        result = self.receive(NEW_SHA, "1.0.2", TEST_CANDIDATE_FAILURE="1.0.2")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"candidate health", result.stderr)
        self.assertEqual(json.loads(result.stdout), {"commitSha": NEW_SHA, "url": PUBLIC_URL, "status": "rejected"})
        self.assertEqual(set(self.containers()), {ACTIVE})
        self.assertTrue(self.containers()[ACTIVE]["running"])
        self.assertEqual(self.containers()[ACTIVE]["image"], first["imageDigest"])

    def test_wrong_fixed_version_restores_the_previous_container(self):
        first = self.release()
        self.data.write_text('{"accepted":"row-001"}')
        result = self.receive(
            NEW_SHA, "1.0.2", TEST_WRONG_FIXED_IDENTITY="1.0.2", TEST_MUTATE_ON_FIXED_START="1.0.2",
        )
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"fixed-port health", result.stderr)
        self.assertEqual(set(self.containers()), {ACTIVE})
        self.assertTrue(self.containers()[ACTIVE]["running"])
        self.assertEqual(self.containers()[ACTIVE]["image"], first["imageDigest"])
        self.assertEqual(self.data.read_text(), '{"accepted":"row-001"}')

    def test_rollback_uses_exact_previous_image_and_reports_trigger_sha(self):
        first = self.release()
        self.release(NEW_SHA, "1.0.2")
        self.data.write_text('{"accepted":"row-001"}')
        result = self.release(ROLLBACK_SHA, "1.0.1", image=first["imageDigest"], original=OLD_SHA)
        self.assertEqual(result, {"commitSha": ROLLBACK_SHA, "imageDigest": first["imageDigest"], "url": PUBLIC_URL})
        self.assertEqual(self.containers()[ACTIVE]["version"], "1.0.1")
        self.assertEqual(self.data.read_text(), '{"accepted":"row-001"}')

    def test_rollback_rejects_image_with_a_different_source_sha(self):
        first = self.release()
        result = self.receive(ROLLBACK_SHA, "1.0.1", image=first["imageDigest"], original=NEW_SHA)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"rollback image source", result.stderr)
        self.assertEqual(self.containers()[ACTIVE]["image"], first["imageDigest"])

    def test_retry_reuses_the_accepted_running_container(self):
        first = self.release()
        container = self.containers()[ACTIVE]
        self.assertEqual(self.release(), first)
        self.assertEqual(self.containers()[ACTIVE], container)

    def test_retry_of_superseded_release_cannot_replace_active_image(self):
        self.release()
        second = self.release(NEW_SHA, "1.0.2")
        result = self.receive(OLD_SHA, "1.0.1")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"superseded", result.stderr)
        self.assertEqual(self.containers()[ACTIVE]["image"], second["imageDigest"])

    def test_recovers_interrupted_switch_without_another_deploy_request(self):
        first = self.release()
        state = json.loads(self.state.read_text())
        previous = state["containers"].pop(ACTIVE)
        previous["running"] = False
        state["containers"][ACTIVE + "-previous"] = previous
        self.state.write_text(json.dumps(state))
        (self.root / "target" / "switch-pending").write_text("interrupted-attempt\n")
        result = subprocess.run(
            ["bash", str(Path(__file__).with_name("receive.sh")), str(self.config), "--recover"],
            stdin=subprocess.DEVNULL, capture_output=True,
            env={**os.environ, "PATH": f"{self.bin}:{os.environ['PATH']}", "TEST_STATE": str(self.state)},
        )
        self.assertEqual(result.returncode, 0, result.stderr.decode())
        self.assertTrue(self.containers()[ACTIVE]["running"])
        self.assertEqual(self.containers()[ACTIVE]["image"], first["imageDigest"])

    def test_graceful_stop_timeout_30s_data_dir_and_rolling_five_backups(self):
        # 连续发布 7 个版本，验证优雅停机 --time 30、I3_DATA_DIR=/data 以及滚动保留最新 5 代快照。
        for idx in range(1, 8):
            sha = f"{idx:040x}"
            if idx > 1:
                self.data.write_text(f'{{"ver":{idx - 1}}}')
            self.release(sha, f"1.0.{idx}")

        state = json.loads(self.state.read_text())
        self.assertEqual(state["containers"][ACTIVE]["env"]["I3_DATA_DIR"], "/data")
        self.assertEqual(state["containers"][ACTIVE]["env"]["I3_SPEC_DATA_DIR"], "/data")
        self.assertTrue(state["stops"])
        self.assertTrue(all(s["time"] == "30" for s in state["stops"]), state["stops"])

        backups_dir = self.root / "target" / "backups"
        archives = sorted(backups_dir.glob("*.tar.gz"))
        self.assertEqual(len(archives), 5, [a.name for a in archives])
        contents = []
        for arch in archives:
            with tarfile.open(arch, "r:gz") as tf:
                member = tf.extractfile("./master-data.json") or tf.extractfile("master-data.json")
                self.assertIsNotNone(member)
                contents.append(member.read().decode("utf-8"))
        self.assertEqual(
            contents,
            ['{"ver":2}', '{"ver":3}', '{"ver":4}', '{"ver":5}', '{"ver":6}'],
        )


if __name__ == "__main__":
    command = Path(sys.argv[0]).name
    if command == "sleep":
        sys.exit(0)
    if command == "flock":
        import fcntl

        fcntl.flock(int(sys.argv[-1]), fcntl.LOCK_EX)
        sys.exit(0)
    if command == "timeout":
        os.execvp(sys.argv[2], sys.argv[2:])
    if command == "install":
        Path(sys.argv[-1]).mkdir(mode=0o700, parents=True, exist_ok=True)
        sys.exit(0)
    if command in ("docker", "curl"):
        state_path = Path(os.environ["TEST_STATE"])
        state = json.loads(state_path.read_text())
        if command == "curl":
            sys.exit(mock_curl(sys.argv[1:], state))
        mock_docker(sys.argv[1:], state)
        state_path.write_text(json.dumps(state))
        sys.exit(0)
    unittest.main()

#!/usr/bin/env python3
import hashlib
import json
import os
import stat
import subprocess
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent / "receive-app.sh"


def write_executable(path: Path, content: str) -> None:
    path.write_text(content, encoding="utf-8")
    path.chmod(path.stat().st_mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)


class ReceiveAppTests(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = Path(tempfile.mkdtemp(prefix="i3-ssh-sit-test-"))
        self.bin_dir = self.tmp / "bin"
        self.bin_dir.mkdir()
        self.state_dir = self.tmp / "state"
        self.state_dir.mkdir()
        self.mock_db = self.tmp / "docker-db.json"
        self.mock_db.write_text(
            json.dumps(
                {
                    "networks": [],
                    "images": {"i3-sit-jre21:local": {"id": "sha256:" + "0" * 64, "labels": {}}},
                    "containers": {},
                }
            ),
            encoding="utf-8",
        )

        # 兼容 macOS 本地验证：补齐 flock 与 sha256sum 替身。
        write_executable(self.bin_dir / "flock", "#!/bin/sh\nexit 0\n")
        write_executable(
            self.bin_dir / "sha256sum",
            "#!/usr/bin/env python3\nimport hashlib,sys\n"
            "data=sys.stdin.buffer.read() if len(sys.argv)<2 else open(sys.argv[1],'rb').read()\n"
            "print(hashlib.sha256(data).hexdigest()+'  -')\n",
        )

        # 替身 docker：支持 single 与 path 多应用网关模式（含 network / exec）。
        write_executable(
            self.bin_dir / "docker",
            f"""#!/usr/bin/env python3
import hashlib, json, sys
from pathlib import Path

DB = Path({str(self.mock_db)!r})
db = json.loads(DB.read_text())
args = sys.argv[1:]

def save():
    DB.write_text(json.dumps(db))

def find_image(ref):
    if ref in db["images"]:
        return db["images"][ref]
    for info in db["images"].values():
        if info["id"] == ref:
            return info
    return None

if args[:2] == ["network", "inspect"]:
    sys.exit(0 if args[2] in db["networks"] else 1)

if args[:2] == ["network", "create"]:
    if args[2] not in db["networks"]:
        db["networks"].append(args[2])
        save()
    print(args[2])
    sys.exit(0)

if args[0] == "exec":
    sys.exit(0)

if args[:2] == ["image", "inspect"]:
    fmt = None
    ref = args[-1]
    for i, a in enumerate(args):
        if a == "--format":
            fmt = args[i + 1]
    info = find_image(ref)
    if not info:
        sys.exit(1)
    if fmt == "{{{{.Id}}}}":
        print(info["id"])
    elif fmt and "Config.Labels" in fmt:
        key = fmt.split('"')[1]
        print(info["labels"].get(key, ""))
    sys.exit(0)

if args[0] == "build":
    labels = {{}}
    tag = ""
    i = 1
    while i < len(args):
        if args[i] == "--label":
            k, v = args[i + 1].split("=", 1)
            labels[k] = v
            i += 2
        elif args[i] == "-t":
            tag = args[i + 1]
            i += 2
        else:
            i += 1
    img_id = "sha256:" + hashlib.sha256((tag + labels.get("com.i3.sit.digest", "")).encode()).hexdigest()
    db["images"][tag] = {{"id": img_id, "labels": labels}}
    save()
    print(img_id)
    sys.exit(0)

if args[0] == "run":
    name = ""
    labels = {{}}
    port = "18082"
    i = 1
    while i < len(args):
        if args[i] == "--name":
            name = args[i + 1]; i += 2
        elif args[i] == "--label":
            k, v = args[i + 1].split("=", 1); labels[k] = v; i += 2
        elif args[i] == "-p":
            if args[i + 1].startswith("127.0.0.1:0:"):
                port = "39999"
            i += 2
        elif args[i] in ("-e", "-v", "--restart", "--network"):
            i += 2
        else:
            i += 1
    image = args[-1]
    db["containers"][name] = {{"image": image, "labels": labels, "port": port, "running": True}}
    save()
    print("cid-" + name)
    sys.exit(0)

if args[0] == "port":
    cname = args[1]
    c = db["containers"].get(cname)
    if not c:
        sys.exit(1)
    print(f"127.0.0.1:{{c['port']}}")
    sys.exit(0)

if args[0] == "logs":
    print("mock container log")
    sys.exit(0)

if args[:2] == ["container", "ls"]:
    target = ""
    need_running = False
    for i, a in enumerate(args):
        if a == "--filter" and args[i + 1].startswith("name=^/"):
            target = args[i + 1][len("name=^/"):-1]
        if a == "--filter" and args[i + 1] == "status=running":
            need_running = True
    c = db["containers"].get(target)
    if c and (not need_running or c.get("running")):
        print(target)
    sys.exit(0)

if args[:2] == ["container", "inspect"]:
    cname = args[-1]
    c = db["containers"].get(cname)
    if not c:
        sys.exit(1)
    fmt = args[args.index("--format") + 1]
    key = fmt.split('"')[1]
    print(c["labels"].get(key, ""))
    sys.exit(0)

if args[:2] == ["container", "rm"]:
    cname = args[-1]
    db["containers"].pop(cname, None)
    save()
    sys.exit(0)

if args[:2] == ["container", "stop"]:
    cname = args[-1]
    if cname in db["containers"]:
        db["containers"][cname]["running"] = False
        save()
    sys.exit(0)

if args[:2] == ["container", "start"]:
    cname = args[-1]
    if cname in db["containers"]:
        db["containers"][cname]["running"] = True
        save()
    sys.exit(0)

if args[:2] == ["container", "rename"]:
    old, new = args[2], args[3]
    db["containers"][new] = db["containers"].pop(old)
    save()
    sys.exit(0)

sys.exit(1)
""",
        )

        # 替身 curl：按 URL 区分候选端口（39999）、path 网关路由（/app/<unit>/healthz）和单应用模式。
        write_executable(
            self.bin_dir / "curl",
            f"""#!/usr/bin/env python3
import json, sys
from pathlib import Path

DB = Path({str(self.mock_db)!r})
db = json.loads(DB.read_text())
args = sys.argv[1:]
out_file = args[args.index("--output") + 1]
url = args[-1]
c = None
if ":39999/" in url:
    for name, info in db["containers"].items():
        if name.endswith("-candidate") and info.get("running"):
            c = info
            break
elif "/app/" in url:
    unit = url.split("/app/", 1)[1].split("/", 1)[0]
    for name, info in db["containers"].items():
        if not name.endswith("-candidate") and info["labels"].get("com.i3.sit.unit") == unit and info.get("running"):
            c = info
            break
else:
    c = db["containers"].get("i3-sit-supervision")
    if c and not c.get("running"):
        c = None

if not c:
    sys.stdout.write("000")
    sys.exit(7)
body = {{"ok": True, "unit": c["labels"]["com.i3.sit.unit"], "commit": c["labels"]["com.i3.sit.commit"]}}
Path(out_file).write_text(json.dumps(body))
sys.stdout.write("200")
""",
        )

    def write_conf(self, mode: str) -> Path:
        conf = self.tmp / f"sit-{mode}.conf"
        conf.write_text(
            "\n".join(
                [
                    f"ROUTING_MODE={mode}",
                    "NAME=i3-sit-supervision",
                    "GATEWAY_NAME=i3-sit-gateway",
                    "DOCKER_NETWORK=i3-sit-apps",
                    "PUBLISH_PORT=18082",
                    "BIND_IP=0.0.0.0",
                    "PUBLIC_URL=http://58.87.67.254:18082",
                    f"STATE_DIR={self.state_dir}",
                    "JRE_IMAGE=i3-sit-jre21:local",
                    "ALLOWED_UNITS=*",
                    "HEALTH_TIMEOUT=3",
                ]
            )
            + "\n",
            encoding="utf-8",
        )
        return conf

    def run_receiver(self, conf: Path, header: dict, payload: bytes = b""):
        env = os.environ.copy()
        env["PATH"] = f"{self.bin_dir}:{env['PATH']}"
        data = (json.dumps(header) + "\n").encode("utf-8") + payload
        return subprocess.run(
            ["bash", str(SCRIPT), str(conf)],
            input=data,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            env=env,
            check=False,
        )

    def test_single_mode_deploy_rollback_stop(self) -> None:
        conf = self.write_conf("single")
        jar1 = b"PK\x03\x04jar-version-1"
        dig1 = "sha256:" + hashlib.sha256(jar1).hexdigest()
        r1 = self.run_receiver(
            conf,
            {"action": "deploy", "unit": "pbc-sup", "commit": "1.0.8", "digest": dig1, "kind": "jar", "env": "SIT"},
            jar1,
        )
        self.assertEqual(r1.returncode, 0, r1.stderr.decode())
        res1 = json.loads(r1.stdout.decode().strip())
        self.assertEqual(res1["url"], "http://58.87.67.254:18082")
        img1 = res1["imageDigest"]

        # SHA-256 不匹配必须被拒
        bad = self.run_receiver(
            conf,
            {"action": "deploy", "unit": "pbc-sup", "commit": "1.0.9", "digest": "sha256:" + "a" * 64, "kind": "jar"},
            b"PK\x03\x04tampered",
        )
        self.assertNotEqual(bad.returncode, 0)
        self.assertIn("sha256 mismatch", bad.stderr.decode())

        jar2 = b"PK\x03\x04jar-version-2"
        dig2 = "sha256:" + hashlib.sha256(jar2).hexdigest()
        r2 = self.run_receiver(
            conf,
            {"action": "deploy", "unit": "pbc-sup", "commit": "1.0.9", "digest": dig2, "kind": "jar", "env": "SIT"},
            jar2,
        )
        self.assertEqual(r2.returncode, 0, r2.stderr.decode())

        rb = self.run_receiver(
            conf,
            {"action": "rollback", "unit": "pbc-sup", "commit": "1.0.8", "imageDigest": img1, "env": "SIT"},
        )
        self.assertEqual(rb.returncode, 0, rb.stderr.decode())
        self.assertEqual(json.loads(rb.stdout.decode().strip())["imageDigest"], img1)

        st = self.run_receiver(conf, {"action": "stop", "unit": "pbc-sup"})
        self.assertEqual(st.returncode, 0, st.stderr.decode())

    def test_path_mode_multi_app_coexistence_and_isolation(self) -> None:
        conf = self.write_conf("path")
        jar_a = b"PK\x03\x04app-alpha-v1"
        dig_a = "sha256:" + hashlib.sha256(jar_a).hexdigest()
        jar_b = b"PK\x03\x04app-beta-v1"
        dig_b = "sha256:" + hashlib.sha256(jar_b).hexdigest()

        ra = self.run_receiver(
            conf,
            {"action": "deploy", "unit": "pbc-alpha", "name": "系统A", "commit": "1.0.1", "digest": dig_a, "kind": "jar"},
            jar_a,
        )
        self.assertEqual(ra.returncode, 0, ra.stderr.decode())
        res_a = json.loads(ra.stdout.decode().strip())
        self.assertEqual(res_a["url"], "http://58.87.67.254:18082/app/pbc-alpha/")

        rb = self.run_receiver(
            conf,
            {"action": "deploy", "unit": "pbc-beta", "name": "系统B", "commit": "1.0.1", "digest": dig_b, "kind": "jar"},
            jar_b,
        )
        self.assertEqual(rb.returncode, 0, rb.stderr.decode())
        res_b = json.loads(rb.stdout.decode().strip())
        self.assertEqual(res_b["url"], "http://58.87.67.254:18082/app/pbc-beta/")

        # 两个容器与两份路由同时存在，且导航门户同时展示两个应用。
        db = json.loads(self.mock_db.read_text())
        self.assertIn("i3-sit-gateway", db["containers"])
        self.assertIn("i3-sit-pbc-alpha", db["containers"])
        self.assertIn("i3-sit-pbc-beta", db["containers"])
        portal = (self.state_dir / "gateway" / "html" / "index.html").read_text(encoding="utf-8")
        self.assertIn("系统A", portal)
        self.assertIn("系统B", portal)
        self.assertTrue((self.state_dir / "gateway" / "conf.d" / "pbc-alpha.conf").exists())
        self.assertTrue((self.state_dir / "gateway" / "conf.d" / "pbc-beta.conf").exists())

        # 停掉系统A不影响系统B。
        stop_a = self.run_receiver(conf, {"action": "stop", "unit": "pbc-alpha"})
        self.assertEqual(stop_a.returncode, 0, stop_a.stderr.decode())
        db2 = json.loads(self.mock_db.read_text())
        self.assertNotIn("i3-sit-pbc-alpha", db2["containers"])
        self.assertIn("i3-sit-pbc-beta", db2["containers"])
        self.assertFalse((self.state_dir / "gateway" / "conf.d" / "pbc-alpha.conf").exists())
        self.assertTrue((self.state_dir / "gateway" / "conf.d" / "pbc-beta.conf").exists())


if __name__ == "__main__":
    unittest.main()

#!/usr/bin/env python3
from __future__ import annotations

import hashlib
import io
import json
import os
import stat
import subprocess
import tarfile
import tempfile
import unittest
import zipfile
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent / "receive-app.sh"
ENTRYPOINT_SCRIPT = Path(__file__).resolve().parent / "entrypoint-dapr.sh"


def write_executable(path: Path, content: str) -> None:
    path.write_text(content, encoding="utf-8")
    path.chmod(path.stat().st_mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)


def make_zip(entries: dict[str, bytes]) -> bytes:
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w", compression=zipfile.ZIP_STORED) as zf:
        for name, data in entries.items():
            zf.writestr(name, data)
    return buf.getvalue()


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
                    "runs": [],
                    "stops": [],
                    "rms": [],
                    "execs": [],
                    "events": [],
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

        # 替身 docker：支持 single/path 网关、Dockerfile 捕获、容器环境变量/挂载快照与 stop 超时记录。
        write_executable(
            self.bin_dir / "docker",
            f"""#!/usr/bin/env python3
import hashlib, json, os, sys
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

if args[:2] == ["network", "connect"]:
    db["containers"][args[-1]]["mesh"] = args[-2]
    db["containers"][args[-1]]["alias"] = args[args.index("--alias")+1]
    save()
    sys.exit(0)

if args[:2] == ["network", "inspect"]:
    if args[2] == "ginloop-mesh":
        print("true")
        sys.exit(0)
    sys.exit(0 if args[2] in db["networks"] else 1)

if args[:2] == ["network", "create"]:
    if args[2] not in db["networks"]:
        db["networks"].append(args[2])
        save()
    print(args[2])
    sys.exit(0)

if args[0] == "exec":
    db["execs"].append(args[1:])
    save()
    cmd_str = " ".join(args[1:])
    if "mariadb-dump" in cmd_str or "pg_dump" in cmd_str:
        if os.environ.get("MOCK_DUMP_FAIL") == "1":
            sys.stderr.write("mock dump failed\\n")
            sys.exit(1)
        sql = os.environ.get("MOCK_DUMP_SQL", "")
        if sql:
            sys.stdout.write(sql)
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
    ctx_dir = args[-1]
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
    df_path = Path(ctx_dir) / "Dockerfile"
    dockerfile = df_path.read_text(encoding="utf-8") if df_path.exists() else ""
    img_id = "sha256:" + hashlib.sha256((tag + labels.get("com.i3.sit.digest", "")).encode()).hexdigest()
    db["images"][tag] = {{"id": img_id, "labels": labels, "dockerfile": dockerfile}}
    save()
    print(img_id)
    sys.exit(0)

if args[0] == "run":
    name = ""
    labels = {{}}
    envs = {{}}
    volumes = []
    data_files = []
    port = "18082"
    i = 1
    while i < len(args):
        if args[i] == "--name":
            name = args[i + 1]; i += 2
        elif args[i] == "--label":
            k, v = args[i + 1].split("=", 1); labels[k] = v; i += 2
        elif args[i] == "--env-file":
            for line in Path(args[i + 1]).read_text().splitlines():
                k, v = line.split("=", 1)
                envs[k] = v
            i += 2
        elif args[i] == "-e":
            k, v = args[i + 1].split("=", 1); envs[k] = v; i += 2
        elif args[i] == "-v":
            vol = args[i + 1]
            volumes.append(vol)
            if vol.endswith(":/data"):
                host_dir = Path(vol[:-len(":/data")])
                if host_dir.exists():
                    for root, _, files in os.walk(host_dir):
                        for fn in files:
                            rel = os.path.relpath(os.path.join(root, fn), host_dir)
                            data_files.append(rel.replace("\\\\", "/"))
            i += 2
        elif args[i] == "-p":
            if args[i + 1].startswith("127.0.0.1:0:"):
                port = "39999"
            i += 2
        elif args[i] in ("--restart", "--network"):
            i += 2
        else:
            i += 1
    image = args[-1]
    record = {{
        "name": name,
        "image": image,
        "labels": labels,
        "env": envs,
        "volumes": volumes,
        "data_files": sorted(data_files),
        "port": port,
        "running": True,
    }}
    db["containers"][name] = record
    db["runs"].append(record)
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
    force = "--force" in args
    c = db["containers"].get(cname)
    was_running = bool(c and c.get("running"))
    db["rms"].append({{"name": cname, "force": force, "was_running": was_running}})
    db["events"].append({{"op": "rm", "name": cname, "force": force}})
    if not force and os.environ.get("MOCK_FAIL_NONFORCE_RM") == "1":
        save()
        sys.stderr.write("mock container still running\\n")
        sys.exit(1)
    db["containers"].pop(cname, None)
    save()
    sys.exit(0)

if args[:2] == ["container", "stop"]:
    cname = args[-1]
    stop_time = None
    if "--time" in args:
        stop_time = args[args.index("--time") + 1]
    db["stops"].append({{"name": cname, "time": stop_time}})
    db["events"].append({{"op": "stop", "name": cname, "time": stop_time}})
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

    def seed_runtime_dapr_image(self) -> None:
        db = json.loads(self.mock_db.read_text())
        db["images"]["i3-sit-runtime-dapr:local"] = {"id": "sha256:" + "1" * 64, "labels": {}}
        self.mock_db.write_text(json.dumps(db))

    def write_conf(self, mode: str, extra: list[str] | None = None) -> Path:
        conf = self.tmp / f"sit-{mode}.conf"
        lines = [
            f"ROUTING_MODE={mode}",
            "NAME=i3-sit-supervision",
            "GATEWAY_NAME=i3-sit-gateway",
            "DOCKER_NETWORK=i3-sit-apps",
            "PUBLISH_PORT=18082",
            "BIND_IP=0.0.0.0",
            "PUBLIC_URL=http://58.87.67.254:18082",
            f"STATE_DIR={self.state_dir}",
            "JRE_IMAGE=i3-sit-jre21:local",
            "RUNTIME_DAPR_IMAGE=i3-sit-runtime-dapr:local",
            "DEFAULT_DATA_STORE=mysql",
            "ENABLE_DAPR=true",
            "ALLOWED_UNITS=*",
            "HEALTH_TIMEOUT=3",
        ]
        if extra:
            lines.extend(extra)
        conf.write_text("\n".join(lines) + "\n", encoding="utf-8")
        return conf

    def run_receiver(
        self,
        conf: Path,
        header: dict,
        payload: bytes = b"",
        extra_args: list[str] | None = None,
        extra_env: dict[str, str] | None = None,
    ):
        env = os.environ.copy()
        env["PATH"] = f"{self.bin_dir}:{env['PATH']}"
        if extra_env:
            env.update(extra_env)
        data = (json.dumps(header) + "\n").encode("utf-8") + payload
        cmd = ["bash", str(SCRIPT), str(conf)]
        if extra_args:
            cmd.extend(extra_args)
        return subprocess.run(
            cmd,
            input=data,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            env=env,
            check=False,
        )

    def find_image_by_id(self, db: dict, img_id: str) -> dict:
        for info in db["images"].values():
            if info["id"] == img_id:
                return info
        raise AssertionError(f"image {img_id} not found")

    def test_extra_env(self) -> None:
        conf = self.write_conf("single")
        jar = b"PK\x03\x04jar-version-1"
        header = {"action": "deploy", "unit": "pbc-sup", "commit": "1.0.8", "kind": "jar",
                  "digest": "sha256:" + hashlib.sha256(jar).hexdigest()}
        secret = "hidden-value= $test"
        for key in ("PATH", "LD_PRELOAD", "LD_LIBRARY_PATH", "JAVA_TOOL_OPTIONS", "BASH_ENV",
                    "PG_bad", "TSDB_A\n", "PATH=bad\nPG_A", "MINIO_" + "A" * 59):
            result = self.run_receiver(conf, dict(header, extraEnv={key: secret}), jar)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn(b"invalid extraEnv", result.stdout + result.stderr)
            self.assertNotIn(secret.encode(), result.stdout + result.stderr)
        for bad in ([], None, {"PG_HOST": 1}, {"PG_HOST": "x\nPATH=a"}, {"PG_HOST": "x\x00"}):
            self.assertNotEqual(self.run_receiver(conf, dict(header, extraEnv=bad), jar).returncode, 0)
        extra = {"EMQX_BROKER_URL": "mqtt://broker", "TSDB_DSN": secret, "MINIO_BUCKET": "reports"}
        result = self.run_receiver(conf, dict(header, extraEnv=extra), jar)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertNotIn(secret.encode(), result.stdout + result.stderr)
        runs = json.loads(self.mock_db.read_text())["runs"]
        self.assertEqual(len(runs), 2)
        for run in runs:
            for key, value in extra.items():
                self.assertEqual(run["env"][key], value)

    def test_single_mode_deploy_rollback_stop(self) -> None:
        # 未预装 i3-sit-runtime-dapr:local 且未显式声明 dataStore 时，向后兼容旧版 JRE_IMAGE。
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
        self.assertEqual(res1["dataStore"], "none")
        self.assertFalse(res1["dapr"])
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

    def test_shared_mesh_receiver(self) -> None:
        self.seed_runtime_dapr_image()
        conf = self.write_conf("path")
        binary = b"\x7fELFgo"
        req = {"action": "deploy", "unit": "meter", "commit": "v1", "kind": "go",
               "digest": "sha256:" + hashlib.sha256(binary).hexdigest(),
               "meshMode": "shared", "daprAppId": "pbc02", "meshNetwork": "ginloop-mesh",
               "daprPlacementHost": "placement:50005", "daprPubsubRedisHost": "redis:6379"}
        result = self.run_receiver(conf, req, binary)
        self.assertEqual(result.returncode, 0, result.stderr.decode())
        container = json.loads(self.mock_db.read_text())["containers"]["i3-sit-meter"]
        self.assertEqual(container["mesh"], "ginloop-mesh")
        self.assertEqual(container["alias"], "pbc02")
        self.assertEqual(container["env"]["DAPR_APP_ID"], "pbc02")
        self.assertEqual(container["env"]["I3_DAPR_PLACEMENT_HOST"], "placement:50005")
        self.assertEqual(container["env"]["I3_DAPR_PUBSUB_REDIS_HOST"], "redis:6379")
        req["meshNetwork"] = "dmz"
        self.assertNotEqual(self.run_receiver(conf, req, binary).returncode, 0)

    def test_runtime_dapr_go_jar_node_deploy_and_rollback(self) -> None:
        self.seed_runtime_dapr_image()
        conf = self.write_conf("path")

        # 1. Go 默认走 i3-sit-runtime-dapr:local + mysql + dapr
        go_v1 = b"\x7fELFgo-binary-v1"
        go_dig1 = "sha256:" + hashlib.sha256(go_v1).hexdigest()
        r_go = self.run_receiver(
            conf,
            {"action": "deploy", "unit": "pbc-go", "name": "Go服务", "commit": "1.0.1", "digest": go_dig1, "kind": "go"},
            go_v1,
        )
        self.assertEqual(r_go.returncode, 0, r_go.stderr.decode())
        res_go = json.loads(r_go.stdout.decode().strip())
        self.assertEqual(res_go["dataStore"], "mysql")
        self.assertTrue(res_go["dapr"])

        db = json.loads(self.mock_db.read_text())
        go_img = self.find_image_by_id(db, res_go["imageDigest"])
        self.assertIn("FROM i3-sit-runtime-dapr:local", go_img["dockerfile"])
        self.assertIn('ENTRYPOINT ["/usr/local/bin/i3-entrypoint-dapr", "/app/app.bin"]', go_img["dockerfile"])
        go_c = db["containers"]["i3-sit-pbc-go"]
        self.assertEqual(go_c["env"]["I3_DATA_STORE"], "mysql")
        self.assertEqual(go_c["env"]["I3_DAPR_ENABLED"], "true")
        self.assertEqual(go_c["env"]["I3_UNIT_ID"], "pbc-go")
        self.assertEqual(go_c["env"]["DAPR_HTTP_PORT"], "3500")
        self.assertEqual(go_c["env"]["DAPR_STATE_STORE"], "statestore")
        meta = json.loads((self.state_dir / "units" / "pbc-go" / "meta.json").read_text(encoding="utf-8"))
        self.assertEqual(meta["dataStore"], "mysql")
        self.assertTrue(meta["dapr"])

        # 2. Java JAR 切换 postgres
        jar = b"PK\x03\x04spring-boot-app"
        jar_dig = "sha256:" + hashlib.sha256(jar).hexdigest()
        r_jar = self.run_receiver(
            conf,
            {
                "action": "deploy",
                "unit": "pbc-java",
                "commit": "1.0.1",
                "digest": jar_dig,
                "kind": "jar",
                "dataStore": "postgres",
            },
            jar,
        )
        self.assertEqual(r_jar.returncode, 0, r_jar.stderr.decode())
        res_jar = json.loads(r_jar.stdout.decode().strip())
        self.assertEqual(res_jar["dataStore"], "postgres")
        db = json.loads(self.mock_db.read_text())
        jar_img = self.find_image_by_id(db, res_jar["imageDigest"])
        self.assertIn("FROM i3-sit-runtime-dapr:local", jar_img["dockerfile"])
        self.assertIn('"/usr/local/bin/i3-entrypoint-dapr", "java"', jar_img["dockerfile"])
        self.assertEqual(db["containers"]["i3-sit-pbc-java"]["env"]["I3_DATA_STORE"], "postgres")

        # 3. Node/TypeScript (node-zip-v1) 切换 redis
        node_zip = make_zip(
            {
                "package.json": b'{"type":"module"}\n',
                "src/main.js": b'console.log("ok");\n',
                "src/httpapi/handler.js": b"export const ok = true;\n",
            }
        )
        node_dig = "sha256:" + hashlib.sha256(node_zip).hexdigest()
        r_node = self.run_receiver(
            conf,
            {
                "action": "deploy",
                "unit": "pbc-ts",
                "commit": "1.0.1",
                "digest": node_dig,
                "kind": "node",
                "dataStore": "redis",
            },
            node_zip,
        )
        self.assertEqual(r_node.returncode, 0, r_node.stderr.decode())
        res_node = json.loads(r_node.stdout.decode().strip())
        self.assertEqual(res_node["dataStore"], "redis")
        db = json.loads(self.mock_db.read_text())
        node_img = self.find_image_by_id(db, res_node["imageDigest"])
        self.assertIn("FROM i3-sit-runtime-dapr:local", node_img["dockerfile"])
        self.assertIn("COPY app/ /app/", node_img["dockerfile"])
        self.assertIn('ENTRYPOINT ["/usr/local/bin/i3-entrypoint-dapr", "node", "/app/src/main.js"]', node_img["dockerfile"])
        self.assertEqual(db["containers"]["i3-sit-pbc-ts"]["env"]["I3_DATA_STORE"], "redis")

        # 4. Go 升级至 sqlite 再回滚回 mysql，核对标签还原 dataStore/dapr。
        go_v2 = b"\x7fELFgo-binary-v2"
        go_dig2 = "sha256:" + hashlib.sha256(go_v2).hexdigest()
        r_go2 = self.run_receiver(
            conf,
            {
                "action": "deploy",
                "unit": "pbc-go",
                "commit": "1.0.2",
                "digest": go_dig2,
                "kind": "go",
                "dataStore": "sqlite",
            },
            go_v2,
        )
        self.assertEqual(r_go2.returncode, 0, r_go2.stderr.decode())
        self.assertEqual(json.loads(r_go2.stdout.decode().strip())["dataStore"], "sqlite")

        r_rb = self.run_receiver(
            conf,
            {"action": "rollback", "unit": "pbc-go", "commit": "1.0.1", "imageDigest": res_go["imageDigest"]},
        )
        self.assertEqual(r_rb.returncode, 0, r_rb.stderr.decode())
        res_rb = json.loads(r_rb.stdout.decode().strip())
        self.assertEqual(res_rb["imageDigest"], res_go["imageDigest"])
        self.assertEqual(res_rb["dataStore"], "mysql")
        self.assertTrue(res_rb["dapr"])
        db = json.loads(self.mock_db.read_text())
        self.assertEqual(db["containers"]["i3-sit-pbc-go"]["env"]["I3_DATA_STORE"], "mysql")

    def test_candidate_data_isolation_for_embedded_db_and_graceful_stop(self) -> None:
        self.seed_runtime_dapr_image()
        conf = self.write_conf("path")

        # 预先写入模拟的活跃 MySQL 数据文件，验证候选容器不会热拷贝 InnoDB 文件。
        mysql_dir = self.state_dir / "units" / "pbc-db" / "data" / "mysql"
        mysql_dir.mkdir(parents=True, exist_ok=True)
        (mysql_dir / "ibdata1").write_bytes(b"live-innodb-page")

        go_v1 = b"\x7fELFgo-db-v1"
        dig1 = "sha256:" + hashlib.sha256(go_v1).hexdigest()
        r1 = self.run_receiver(
            conf,
            {"action": "deploy", "unit": "pbc-db", "commit": "1.0.1", "digest": dig1, "kind": "go", "dataStore": "mysql"},
            go_v1,
        )
        self.assertEqual(r1.returncode, 0, r1.stderr.decode())

        db = json.loads(self.mock_db.read_text())
        cand_runs = [r for r in db["runs"] if r["name"] == "i3-sit-pbc-db-candidate"]
        self.assertEqual(len(cand_runs), 1)
        self.assertEqual(cand_runs[0]["data_files"], [])

        # 发布 v2 验证先以 --time 35 优雅停旧容器，再切换新容器并导出 I3_DATA_DIR=/data。
        go_v2 = b"\x7fELFgo-db-v2"
        dig2 = "sha256:" + hashlib.sha256(go_v2).hexdigest()
        r2 = self.run_receiver(
            conf,
            {"action": "deploy", "unit": "pbc-db", "commit": "1.0.2", "digest": dig2, "kind": "go", "dataStore": "mysql"},
            go_v2,
        )
        self.assertEqual(r2.returncode, 0, r2.stderr.decode())
        db2 = json.loads(self.mock_db.read_text())
        self.assertTrue(any(s["name"] == "i3-sit-pbc-db" and s["time"] == "35" for s in db2["stops"]))
        self.assertEqual(db2["containers"]["i3-sit-pbc-db"]["env"]["I3_DATA_DIR"], "/data")
        self.assertEqual(db2["containers"]["i3-sit-pbc-db"]["env"]["I3_SPEC_DATA_DIR"], "/data")

    def test_explicit_none_datastore_fallback_to_scratch_and_jre(self) -> None:
        self.seed_runtime_dapr_image()
        conf = self.write_conf("path")

        go_bin = b"\x7fELFgo-plain"
        go_dig = "sha256:" + hashlib.sha256(go_bin).hexdigest()
        r_go = self.run_receiver(
            conf,
            {
                "action": "deploy",
                "unit": "pbc-plain-go",
                "commit": "1.0.1",
                "digest": go_dig,
                "kind": "go",
                "dataStore": "none",
                "dapr": False,
            },
            go_bin,
        )
        self.assertEqual(r_go.returncode, 0, r_go.stderr.decode())
        db = json.loads(self.mock_db.read_text())
        go_img = self.find_image_by_id(db, json.loads(r_go.stdout.decode().strip())["imageDigest"])
        self.assertIn("FROM scratch", go_img["dockerfile"])

        jar = b"PK\x03\x04jar-plain"
        jar_dig = "sha256:" + hashlib.sha256(jar).hexdigest()
        r_jar = self.run_receiver(
            conf,
            {
                "action": "deploy",
                "unit": "pbc-plain-jar",
                "commit": "1.0.1",
                "digest": jar_dig,
                "kind": "jar",
                "dataStore": "none",
                "dapr": False,
            },
            jar,
        )
        self.assertEqual(r_jar.returncode, 0, r_jar.stderr.decode())
        db2 = json.loads(self.mock_db.read_text())
        jar_img = self.find_image_by_id(db2, json.loads(r_jar.stdout.decode().strip())["imageDigest"])
        self.assertIn("FROM i3-sit-jre21:local", jar_img["dockerfile"])

    def test_node_bundle_validation_and_missing_runtime_image_guards(self) -> None:
        # 未导入 i3-sit-runtime-dapr:local 时，node 或显式声明 dataStore 必须清晰报错。
        conf = self.write_conf("path")
        valid_zip = make_zip({"package.json": b'{"type":"module"}\n', "src/main.js": b"console.log(1);\n"})
        r_missing_node = self.run_receiver(
            conf,
            {"action": "deploy", "unit": "pbc-ts", "commit": "1.0.1", "digest": "sha256:" + hashlib.sha256(valid_zip).hexdigest(), "kind": "node"},
            valid_zip,
        )
        self.assertNotEqual(r_missing_node.returncode, 0)
        self.assertIn("missing Dapr runtime base image", r_missing_node.stderr.decode())

        go_bin = b"\x7fELFgo"
        r_missing_ds = self.run_receiver(
            conf,
            {
                "action": "deploy",
                "unit": "pbc-go",
                "commit": "1.0.1",
                "digest": "sha256:" + hashlib.sha256(go_bin).hexdigest(),
                "kind": "go",
                "dataStore": "mysql",
            },
            go_bin,
        )
        self.assertNotEqual(r_missing_ds.returncode, 0)
        self.assertIn("missing Dapr runtime base image", r_missing_ds.stderr.decode())

        # 导入镜像后校验恶意/不完整 node-zip-v1 均被拦截。
        self.seed_runtime_dapr_image()
        for bad_entries, expected_err in [
            ({"package.json": b"{}", "../escape.js": b"bad"}, "unsafe path"),
            ({"package.json": b"{}", "src/main.js": b"ok", "evil.sh": b"#!/bin/sh"}, "disallowed file"),
            ({"package.json": b"{}"}, "missing package.json or src/main.js"),
        ]:
            payload = make_zip(bad_entries)
            r = self.run_receiver(
                conf,
                {
                    "action": "deploy",
                    "unit": "pbc-bad-ts",
                    "commit": "1.0.1",
                    "digest": "sha256:" + hashlib.sha256(payload).hexdigest(),
                    "kind": "node",
                },
                payload,
            )
            self.assertNotEqual(r.returncode, 0)
            self.assertIn(expected_err, r.stderr.decode())

    def test_stop_action_graceful_stop_before_rm_and_force_fallback(self) -> None:
        self.seed_runtime_dapr_image()
        conf = self.write_conf("path")

        go_v1 = b"\x7fELFgo-stop-v1"
        dig1 = "sha256:" + hashlib.sha256(go_v1).hexdigest()
        r1 = self.run_receiver(
            conf,
            {"action": "deploy", "unit": "pbc-stop", "commit": "1.0.1", "digest": dig1, "kind": "go", "dataStore": "mysql"},
            go_v1,
        )
        self.assertEqual(r1.returncode, 0, r1.stderr.decode())

        # 正常 stop：必须先 docker container stop --time 35，再常规 rm（不带 --force）。
        st = self.run_receiver(conf, {"action": "stop", "unit": "pbc-stop"})
        self.assertEqual(st.returncode, 0, st.stderr.decode())
        db = json.loads(self.mock_db.read_text())
        target_events = [e for e in db["events"] if e["name"] == "i3-sit-pbc-stop"]
        self.assertEqual(len(target_events), 2, target_events)
        self.assertEqual(target_events[0], {"op": "stop", "name": "i3-sit-pbc-stop", "time": "35"})
        self.assertEqual(target_events[1], {"op": "rm", "name": "i3-sit-pbc-stop", "force": False})

        # 模拟 stop 超时后常规 rm 失败，验证先尝试 stop --time 35 + 非强删，再回退 --force 清理。
        r2 = self.run_receiver(
            conf,
            {"action": "deploy", "unit": "pbc-stop", "commit": "1.0.2", "digest": dig1, "kind": "go", "dataStore": "mysql"},
            go_v1,
        )
        self.assertEqual(r2.returncode, 0, r2.stderr.decode())
        st2 = self.run_receiver(conf, {"action": "stop", "unit": "pbc-stop"}, extra_env={"MOCK_FAIL_NONFORCE_RM": "1"})
        self.assertEqual(st2.returncode, 0, st2.stderr.decode())
        db2 = json.loads(self.mock_db.read_text())
        recent = [e for e in db2["events"] if e["name"] == "i3-sit-pbc-stop"][-3:]
        self.assertEqual(recent[0], {"op": "stop", "name": "i3-sit-pbc-stop", "time": "35"})
        self.assertEqual(recent[1], {"op": "rm", "name": "i3-sit-pbc-stop", "force": False})
        self.assertEqual(recent[2], {"op": "rm", "name": "i3-sit-pbc-stop", "force": True})
        self.assertNotIn("i3-sit-pbc-stop", db2["containers"])

    def _run_entrypoint_and_capture_env(
        self,
        data_store: str,
        extra_env: dict[str, str] | None = None,
    ) -> tuple[dict[str, str], Path, Path]:
        ep_tmp = Path(tempfile.mkdtemp(prefix=f"i3-ep-{data_store}-", dir=self.tmp))
        ep_bin = ep_tmp / "bin"
        ep_bin.mkdir()
        data_dir = ep_tmp / "data"
        sql_log = ep_tmp / "sql.log"

        write_executable(ep_bin / "su-exec", '#!/usr/bin/env bash\nshift\nexec "$@"\n')
        write_executable(
            ep_bin / "mariadb-install-db",
            '#!/usr/bin/env bash\nfor a in "$@"; do case "$a" in --datadir=*) mkdir -p "${a#--datadir=}/mysql" ;; esac; done\n',
        )
        write_executable(ep_bin / "mariadbd", '#!/usr/bin/env bash\nsleep 30\n')
        write_executable(ep_bin / "mariadb-admin", '#!/usr/bin/env bash\nexit 0\n')
        write_executable(
            ep_bin / "mariadb",
            f'#!/usr/bin/env bash\nprintf "MARIADB %s\\n" "$*" >> "{sql_log}"\ncat >> "{sql_log}"\n',
        )
        write_executable(
            ep_bin / "initdb",
            '#!/usr/bin/env bash\nwhile [[ $# -gt 0 ]]; do if [[ $1 == -D ]]; then touch "$2/PG_VERSION"; shift 2; else shift; fi; done\n',
        )
        write_executable(ep_bin / "postgres", '#!/usr/bin/env bash\nsleep 30\n')
        write_executable(ep_bin / "pg_isready", '#!/usr/bin/env bash\nexit 0\n')
        write_executable(ep_bin / "pg_ctl", '#!/usr/bin/env bash\nexit 0\n')
        write_executable(
            ep_bin / "psql",
            f'#!/usr/bin/env bash\nprintf "PSQL %s\\n" "$*" >> "{sql_log}"\n'
            'for a in "$@"; do if [[ $a == *"pg_database"* ]]; then echo "1"; fi; done\n',
        )

        env = os.environ.copy()
        for k in (
            "DM_JDBC_URL",
            "SPRING_DATASOURCE_URL",
            "DM_DRIVER_CLASS_NAME",
            "SPRING_DATASOURCE_DRIVER_CLASS_NAME",
            "DM_USERNAME",
            "SPRING_DATASOURCE_USERNAME",
            "DM_PASSWORD",
            "SPRING_DATASOURCE_PASSWORD",
            "DB_HOST",
            "DB_PORT",
            "DB_NAME",
            "DB_USER",
            "DB_PASS",
            "SQLITE_DB_PATH",
            "I3_DATA_DIR",
            "I3_SPEC_DATA_DIR",
            "I3_INIT_SQL_FILE",
        ):
            env.pop(k, None)
        env.update(
            {
                "PATH": f"{ep_bin}:{env['PATH']}",
                "I3_DATA_STORE": data_store,
                "I3_DAPR_ENABLED": "false",
                "I3_SPEC_DATA_DIR": str(data_dir),
                "I3_DAPR_COMPONENTS_DIR": str(ep_tmp / "components"),
                "I3_MYSQL_RUN_DIR": str(ep_tmp / "mysqld"),
                "I3_PG_RUN_DIR": str(ep_tmp / "postgresql"),
                "I3_DB_NAME": "i3_unit_db",
                "I3_DB_USER": "i3user",
                "I3_DB_PASS": "s3cret",
            }
        )
        if extra_env:
            env.update(extra_env)

        proc = subprocess.run(
            [
                "bash",
                str(ENTRYPOINT_SCRIPT),
                "python3",
                "-c",
                "import json, os; print(json.dumps(dict(os.environ)))",
            ],
            env=env,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            check=False,
        )
        self.assertEqual(proc.returncode, 0, proc.stderr.decode())
        captured = json.loads(proc.stdout.decode().strip().splitlines()[-1])
        return captured, data_dir, sql_log

    def test_entrypoint_mesh_and_fallback(self) -> None:
        args_file = self.tmp / "args"
        write_executable(self.bin_dir / "daprd", f'#!/bin/sh\nprintf "%s\\n" "$@" > "{args_file}"\nexec sleep 30\n')
        write_executable(self.bin_dir / "curl", f'#!/bin/sh\n[ -s "{args_file}" ] && echo 204\n')
        extra = self.tmp / "extra"
        (extra / "subscriptions").mkdir(parents=True)
        (extra / "subscriptions/pbc02.yaml").write_text("kind: Subscription")
        (extra / "resiliency.yaml").write_text("kind: Resiliency\n---\nkind: Resiliency")
        for mode, host in [("shared", "placement:50005"), ("shared", ""), ("standalone", "unused:50005")]:
            args_file.unlink(missing_ok=True)
            _, data_dir, _ = self._run_entrypoint_and_capture_env("sqlite", {
                "PATH": f"{self.bin_dir}:{os.environ['PATH']}",
                "I3_DAPRD_BIN": str(self.bin_dir / "daprd"), "I3_DAPR_ENABLED": "true",
                "I3_DAPR_MESH_MODE": mode, "I3_DAPR_PLACEMENT_HOST": host,
                "I3_DAPR_EXTRA_COMPONENTS_DIR": str(extra), "I3_UNIT_ID": "meter",
                "DAPR_APP_ID": "pbc02", "I3_DAPR_SCHEDULER_HOST": "scheduler:50006",
                "I3_DAPR_PUBSUB_REDIS_HOST": "redis:6379",
            })
            args = args_file.read_text().splitlines()
            shared = mode == "shared" and bool(host)
            self.assertEqual(args[args.index("--placement-host-address")+1], host if shared else "")
            self.assertEqual(args[args.index("--scheduler-host-address")+1], "scheduler:50006" if shared else "")
            self.assertEqual(args[args.index("--app-id")+1], "pbc02" if shared else "meter")
            components = data_dir.parent / "components"
            self.assertEqual((components / "pubsub.yaml").exists(), shared)
            if shared:
                self.assertIn("ginloop-pubsub", (components / "pubsub.yaml").read_text())
                self.assertIn("pbc02", (components / "pubsub.yaml").read_text())
                self.assertTrue((components / "sub-pbc02.yaml").exists())
                self.assertTrue((components / "resiliency.yaml").exists())
                self.assertTrue((components / "resiliency-1.yaml").exists())
                self.assertEqual(args[args.index("--dapr-internal-grpc-port")+1], "50002")
                self.assertIn("{{.ID}}:50002", Path(args[args.index("--config")+1]).read_text())

    def test_entrypoint_jdbc_exports_for_all_engines_and_override(self) -> None:
        # 1. mysql + preflight SQL 导入
        init_sql = self.tmp / "mysql-init.sql"
        init_sql.write_text("CREATE TABLE t_demo (id INT);\n", encoding="utf-8")
        mysql_env, _, mysql_log = self._run_entrypoint_and_capture_env(
            "mysql", extra_env={"I3_INIT_SQL_FILE": str(init_sql)}
        )
        expected_mysql_url = (
            "jdbc:mysql://127.0.0.1:3306/i3_unit_db"
            "?useUnicode=true&characterEncoding=utf8&useSSL=false&allowPublicKeyRetrieval=true"
        )
        self.assertEqual(mysql_env["I3_DATA_DIR"], mysql_env["I3_SPEC_DATA_DIR"])
        self.assertEqual(mysql_env["DM_JDBC_URL"], expected_mysql_url)
        self.assertEqual(mysql_env["SPRING_DATASOURCE_URL"], expected_mysql_url)
        self.assertEqual(mysql_env["DM_DRIVER_CLASS_NAME"], "com.mysql.cj.jdbc.Driver")
        self.assertEqual(mysql_env["SPRING_DATASOURCE_DRIVER_CLASS_NAME"], "com.mysql.cj.jdbc.Driver")
        self.assertEqual(mysql_env["DM_USERNAME"], "i3user")
        self.assertEqual(mysql_env["SPRING_DATASOURCE_USERNAME"], "i3user")
        self.assertEqual(mysql_env["DM_PASSWORD"], "s3cret")
        self.assertEqual(mysql_env["SPRING_DATASOURCE_PASSWORD"], "s3cret")
        self.assertEqual(mysql_env["DB_HOST"], "127.0.0.1")
        self.assertEqual(mysql_env["DB_PORT"], "3306")
        self.assertEqual(mysql_env["DB_NAME"], "i3_unit_db")
        self.assertEqual(mysql_env["DB_USER"], "i3user")
        self.assertEqual(mysql_env["DB_PASS"], "s3cret")
        self.assertIn("CREATE TABLE t_demo", mysql_log.read_text(encoding="utf-8"))

        # 2. postgres + preflight SQL 导入
        pg_init_sql = self.tmp / "pg-init.sql"
        pg_init_sql.write_text("CREATE TABLE t_pg (id INT);\n", encoding="utf-8")
        pg_env, _, pg_log = self._run_entrypoint_and_capture_env(
            "postgres", extra_env={"I3_INIT_SQL_FILE": str(pg_init_sql)}
        )
        self.assertEqual(pg_env["DM_JDBC_URL"], "jdbc:postgresql://127.0.0.1:5432/i3_unit_db")
        self.assertEqual(pg_env["SPRING_DATASOURCE_URL"], "jdbc:postgresql://127.0.0.1:5432/i3_unit_db")
        self.assertEqual(pg_env["DM_DRIVER_CLASS_NAME"], "org.postgresql.Driver")
        self.assertEqual(pg_env["SPRING_DATASOURCE_DRIVER_CLASS_NAME"], "org.postgresql.Driver")
        self.assertEqual(pg_env["DM_USERNAME"], "postgres")
        self.assertEqual(pg_env["SPRING_DATASOURCE_USERNAME"], "postgres")
        self.assertEqual(pg_env["DM_PASSWORD"], "s3cret")
        self.assertEqual(pg_env["SPRING_DATASOURCE_PASSWORD"], "s3cret")
        self.assertEqual(pg_env["DB_HOST"], "127.0.0.1")
        self.assertEqual(pg_env["DB_PORT"], "5432")
        self.assertEqual(pg_env["DB_NAME"], "i3_unit_db")
        self.assertEqual(pg_env["DB_USER"], "postgres")
        self.assertEqual(pg_env["DB_PASS"], "s3cret")
        self.assertIn(f"-f {pg_init_sql}", pg_log.read_text(encoding="utf-8"))

        # 3. sqlite
        sqlite_env, sqlite_dir, _ = self._run_entrypoint_and_capture_env("sqlite")
        expected_sqlite = f"{sqlite_dir}/sqlite/state.db"
        self.assertEqual(sqlite_env["SQLITE_DB_PATH"], expected_sqlite)
        self.assertEqual(sqlite_env["DM_JDBC_URL"], f"jdbc:sqlite:{expected_sqlite}")
        self.assertEqual(sqlite_env["SPRING_DATASOURCE_URL"], f"jdbc:sqlite:{expected_sqlite}")
        self.assertEqual(sqlite_env["DM_DRIVER_CLASS_NAME"], "org.sqlite.JDBC")
        self.assertTrue((sqlite_dir / "sqlite").is_dir())

        # 4. none -> 持久化 H2 到 /data/h2/app 并确保目录存在
        none_env, none_dir, _ = self._run_entrypoint_and_capture_env("none")
        expected_h2 = f"jdbc:h2:file:{none_dir}/h2/app;MODE=Oracle;DATABASE_TO_UPPER=false;AUTO_SERVER=FALSE"
        self.assertEqual(none_env["DM_JDBC_URL"], expected_h2)
        self.assertEqual(none_env["SPRING_DATASOURCE_URL"], expected_h2)
        self.assertEqual(none_env["DM_DRIVER_CLASS_NAME"], "org.h2.Driver")
        self.assertEqual(none_env["SPRING_DATASOURCE_DRIVER_CLASS_NAME"], "org.h2.Driver")
        self.assertEqual(none_env["DM_USERNAME"], "sa")
        self.assertEqual(none_env["SPRING_DATASOURCE_USERNAME"], "sa")
        self.assertTrue((none_dir / "h2").is_dir())

        # 5. 外部显式 DM_JDBC_URL 覆写必须被尊重
        custom_url = "jdbc:dm://10.0.0.88:5236/PROD_DB"
        override_env, _, _ = self._run_entrypoint_and_capture_env(
            "mysql",
            extra_env={
                "DM_JDBC_URL": custom_url,
                "DM_DRIVER_CLASS_NAME": "dm.jdbc.driver.DmDriver",
                "DM_USERNAME": "SYSDBA",
                "DM_PASSWORD": "dm-password",
            },
        )
        self.assertEqual(override_env["DM_JDBC_URL"], custom_url)
        self.assertEqual(override_env["SPRING_DATASOURCE_URL"], custom_url)
        self.assertEqual(override_env["DM_DRIVER_CLASS_NAME"], "dm.jdbc.driver.DmDriver")
        self.assertEqual(override_env["SPRING_DATASOURCE_DRIVER_CLASS_NAME"], "dm.jdbc.driver.DmDriver")
        self.assertEqual(override_env["DM_USERNAME"], "SYSDBA")
        self.assertEqual(override_env["SPRING_DATASOURCE_USERNAME"], "SYSDBA")

        # 6. receive-app.sh 对纯 JRE / dataStore=none 也会注入持久化 H2 JDBC 环境变量并创建 /data/h2
        conf = self.write_conf("path")
        jar = b"PK\x03\x04legacy-jre-jar"
        r_jar = self.run_receiver(
            conf,
            {
                "action": "deploy",
                "unit": "pbc-legacy-jar",
                "commit": "1.0.1",
                "digest": "sha256:" + hashlib.sha256(jar).hexdigest(),
                "kind": "jar",
                "dataStore": "none",
                "dapr": False,
            },
            jar,
        )
        self.assertEqual(r_jar.returncode, 0, r_jar.stderr.decode())
        db = json.loads(self.mock_db.read_text())
        c_env = db["containers"]["i3-sit-pbc-legacy-jar"]["env"]
        self.assertEqual(c_env["I3_DATA_DIR"], "/data")
        self.assertEqual(c_env["I3_SPEC_DATA_DIR"], "/data")
        self.assertEqual(
            c_env["DM_JDBC_URL"],
            "jdbc:h2:file:/data/h2/app;MODE=Oracle;DATABASE_TO_UPPER=false;AUTO_SERVER=FALSE",
        )
        self.assertEqual(c_env["SPRING_DATASOURCE_URL"], c_env["DM_JDBC_URL"])
        self.assertTrue((self.state_dir / "units" / "pbc-legacy-jar" / "data" / "h2").is_dir())

    def _read_tar_member(self, archive: Path, member: str) -> str:
        with tarfile.open(archive, "r:gz") as tf:
            for name in (member, f"./{member}"):
                try:
                    f = tf.extractfile(name)
                    if f is not None:
                        return f.read().decode("utf-8")
                except KeyError:
                    continue
        raise AssertionError(f"member {member} not found in {archive}")

    def test_rolling_five_generation_snapshots_and_rollback_restore(self) -> None:
        self.seed_runtime_dapr_image()
        conf = self.write_conf("path")
        unit_root = self.state_dir / "units" / "pbc-snap"
        data_file = unit_root / "data" / "app.txt"
        backups_dir = unit_root / "backups"

        # 连续发布 7 个版本，每次更新数据文件，验证停旧容器后滚动归档保留最新 5 代且发版成功不销毁。
        images: dict[int, str] = {}
        for ver in range(1, 8):
            if ver > 1:
                data_file.write_text(f"data-v{ver - 1}", encoding="utf-8")
            payload = f"\x7fELFgo-snap-v{ver}".encode("utf-8")
            dig = "sha256:" + hashlib.sha256(payload).hexdigest()
            r = self.run_receiver(
                conf,
                {
                    "action": "deploy",
                    "unit": "pbc-snap",
                    "commit": f"1.0.{ver}",
                    "digest": dig,
                    "kind": "go",
                    "dataStore": "none",
                    "dapr": False,
                },
                payload,
            )
            self.assertEqual(r.returncode, 0, r.stderr.decode())
            images[ver] = json.loads(r.stdout.decode().strip())["imageDigest"]

        self.assertFalse((unit_root / "previous-data").exists())
        archives = sorted(backups_dir.glob("*.tar.gz"))
        self.assertEqual(len(archives), 5, [a.name for a in archives])
        # 6 次替换产生 6 份快照，最旧的 v1 快照应被轮转清理，仅留 v2..v6。
        contents = [self._read_tar_member(a, "app.txt") for a in archives]
        self.assertEqual(contents, ["data-v2", "data-v3", "data-v4", "data-v5", "data-v6"])
        self.assertIn("-1.0.6-", archives[-1].name)

        # 默认 rollback 保留当前数据前滚。
        data_file.write_text("data-v7-live", encoding="utf-8")
        rb_default = self.run_receiver(
            conf,
            {"action": "rollback", "unit": "pbc-snap", "commit": "1.0.2", "imageDigest": images[2]},
        )
        self.assertEqual(rb_default.returncode, 0, rb_default.stderr.decode())
        self.assertEqual(data_file.read_text(encoding="utf-8"), "data-v7-live")

        # 显式 --restore-snapshot <file> 恢复到指定历史快照（v3），并先将当前目录安全归档备份。
        v3_archive = next(a for a in sorted(backups_dir.glob("*.tar.gz")) if "-1.0.3-" in a.name)
        rb_specific = self.run_receiver(
            conf,
            {"action": "rollback", "unit": "pbc-snap", "commit": "1.0.3", "imageDigest": images[3]},
            extra_args=["--restore-snapshot", v3_archive.name],
        )
        self.assertEqual(rb_specific.returncode, 0, rb_specific.stderr.decode())
        rb_specific_json = json.loads(rb_specific.stdout.decode().strip())
        self.assertEqual(rb_specific_json["restoredSnapshot"], v3_archive.name)
        self.assertEqual(data_file.read_text(encoding="utf-8"), "data-v3")
        pre_restore_archives = [a for a in sorted(backups_dir.glob("*.tar.gz")) if "pre-restore-" in a.name]
        self.assertTrue(pre_restore_archives, "expected pre-restore safety snapshot")
        self.assertEqual(self._read_tar_member(pre_restore_archives[-1], "app.txt"), "data-v7-live")

        # 通过环境变量 I3_ROLLBACK_RESTORE_DATA=true 恢复到最新快照（即刚保留的 pre-restore data-v7-live）。
        data_file.write_text("mutated-after-v3", encoding="utf-8")
        rb_env = self.run_receiver(
            conf,
            {"action": "rollback", "unit": "pbc-snap", "commit": "1.0.7", "imageDigest": images[7]},
            extra_env={"I3_ROLLBACK_RESTORE_DATA": "true"},
        )
        self.assertEqual(rb_env.returncode, 0, rb_env.stderr.decode())
        self.assertEqual(data_file.read_text(encoding="utf-8"), "data-v7-live")

        # 拒绝路径穿越快照参数。
        rb_bad = self.run_receiver(
            conf,
            {"action": "rollback", "unit": "pbc-snap", "commit": "1.0.1", "imageDigest": images[1]},
            extra_args=["--restore-snapshot", "../escape.tar.gz"],
        )
        self.assertNotEqual(rb_bad.returncode, 0)
        self.assertIn("invalid snapshot", rb_bad.stderr.decode())

    def test_datastore_cross_engine_switch_guard_and_explicit_override(self) -> None:
        self.seed_runtime_dapr_image()
        conf = self.write_conf("path")
        unit_root = self.state_dir / "units" / "pbc-switch"

        go_v1 = b"\x7fELFgo-switch-v1"
        r1 = self.run_receiver(
            conf,
            {
                "action": "deploy",
                "unit": "pbc-switch",
                "commit": "1.0.1",
                "digest": "sha256:" + hashlib.sha256(go_v1).hexdigest(),
                "kind": "go",
                "dataStore": "mysql",
            },
            go_v1,
        )
        self.assertEqual(r1.returncode, 0, r1.stderr.decode())

        # 写入旧引擎数据目录，验证未确认时跨引擎切换被拦截。
        mysql_dir = unit_root / "data" / "mysql"
        mysql_dir.mkdir(parents=True, exist_ok=True)
        (mysql_dir / "ibdata1").write_bytes(b"real-mysql-data")

        go_v2 = b"\x7fELFgo-switch-v2"
        dig2 = "sha256:" + hashlib.sha256(go_v2).hexdigest()
        r_blocked = self.run_receiver(
            conf,
            {"action": "deploy", "unit": "pbc-switch", "commit": "1.0.2", "digest": dig2, "kind": "go", "dataStore": "postgres"},
            go_v2,
        )
        self.assertNotEqual(r_blocked.returncode, 0)
        err_msg = r_blocked.stderr.decode()
        self.assertIn("mysql -> postgres", err_msg)
        self.assertIn("I3_ALLOW_DATA_STORE_SWITCH=true", err_msg)
        meta_still_mysql = json.loads((unit_root / "meta.json").read_text(encoding="utf-8"))
        self.assertEqual(meta_still_mysql["dataStore"], "mysql")

        # 通过环境变量 I3_ALLOW_DATA_STORE_SWITCH=true 显式确认放行。
        r_allowed_env = self.run_receiver(
            conf,
            {"action": "deploy", "unit": "pbc-switch", "commit": "1.0.2", "digest": dig2, "kind": "go", "dataStore": "postgres"},
            go_v2,
            extra_env={"I3_ALLOW_DATA_STORE_SWITCH": "true"},
        )
        self.assertEqual(r_allowed_env.returncode, 0, r_allowed_env.stderr.decode())
        self.assertEqual(json.loads((unit_root / "meta.json").read_text(encoding="utf-8"))["dataStore"], "postgres")

        # 再次写入 postgres 数据，验证 JSON 请求头 allowDataStoreSwitch=true 也可显式放行。
        pg_dir = unit_root / "data" / "postgres"
        pg_dir.mkdir(parents=True, exist_ok=True)
        (pg_dir / "PG_VERSION").write_text("16\n", encoding="utf-8")

        go_v3 = b"\x7fELFgo-switch-v3"
        dig3 = "sha256:" + hashlib.sha256(go_v3).hexdigest()
        r_blocked2 = self.run_receiver(
            conf,
            {"action": "deploy", "unit": "pbc-switch", "commit": "1.0.3", "digest": dig3, "kind": "go", "dataStore": "sqlite"},
            go_v3,
        )
        self.assertNotEqual(r_blocked2.returncode, 0)
        r_allowed_json = self.run_receiver(
            conf,
            {
                "action": "deploy",
                "unit": "pbc-switch",
                "commit": "1.0.3",
                "digest": dig3,
                "kind": "go",
                "dataStore": "sqlite",
                "allowDataStoreSwitch": True,
            },
            go_v3,
        )
        self.assertEqual(r_allowed_json.returncode, 0, r_allowed_json.stderr.decode())
        self.assertEqual(json.loads((unit_root / "meta.json").read_text(encoding="utf-8"))["dataStore"], "sqlite")

    def test_builtin_db_candidate_preflight_sqlite_and_logical_snapshots(self) -> None:
        self.seed_runtime_dapr_image()
        conf = self.write_conf("path")

        # 1. SQLite：存在 $data_dir/sqlite 时直接拷贝至候选目录跑真实旧数据预检。
        go_sq1 = b"\x7fELFgo-sq-v1"
        r_sq1 = self.run_receiver(
            conf,
            {
                "action": "deploy",
                "unit": "pbc-sq",
                "commit": "1.0.1",
                "digest": "sha256:" + hashlib.sha256(go_sq1).hexdigest(),
                "kind": "go",
                "dataStore": "sqlite",
            },
            go_sq1,
        )
        self.assertEqual(r_sq1.returncode, 0, r_sq1.stderr.decode())
        sq_dir = self.state_dir / "units" / "pbc-sq" / "data" / "sqlite"
        sq_dir.mkdir(parents=True, exist_ok=True)
        (sq_dir / "state.db").write_bytes(b"SQLite format 3\x00")

        go_sq2 = b"\x7fELFgo-sq-v2"
        r_sq2 = self.run_receiver(
            conf,
            {
                "action": "deploy",
                "unit": "pbc-sq",
                "commit": "1.0.2",
                "digest": "sha256:" + hashlib.sha256(go_sq2).hexdigest(),
                "kind": "go",
                "dataStore": "sqlite",
            },
            go_sq2,
        )
        self.assertEqual(r_sq2.returncode, 0, r_sq2.stderr.decode())
        self.assertIn("mode=sqlite-copy", r_sq2.stderr.decode())
        db = json.loads(self.mock_db.read_text())
        sq_cands = [r for r in db["runs"] if r["name"] == "i3-sit-pbc-sq-candidate"]
        self.assertIn("sqlite/state.db", sq_cands[-1]["data_files"])

        # 2. MySQL：在线旧容器通过 mariadb-dump 导出逻辑快照初始化候选预检，绝不热拷贝 ibdata1。
        go_my1 = b"\x7fELFgo-my-v1"
        r_my1 = self.run_receiver(
            conf,
            {
                "action": "deploy",
                "unit": "pbc-my",
                "commit": "1.0.1",
                "digest": "sha256:" + hashlib.sha256(go_my1).hexdigest(),
                "kind": "go",
                "dataStore": "mysql",
            },
            go_my1,
        )
        self.assertEqual(r_my1.returncode, 0, r_my1.stderr.decode())
        my_dir = self.state_dir / "units" / "pbc-my" / "data" / "mysql"
        my_dir.mkdir(parents=True, exist_ok=True)
        (my_dir / "ibdata1").write_bytes(b"live-innodb")

        go_my2 = b"\x7fELFgo-my-v2"
        r_my2 = self.run_receiver(
            conf,
            {
                "action": "deploy",
                "unit": "pbc-my",
                "commit": "1.0.2",
                "digest": "sha256:" + hashlib.sha256(go_my2).hexdigest(),
                "kind": "go",
                "dataStore": "mysql",
            },
            go_my2,
            extra_env={"MOCK_DUMP_SQL": "CREATE TABLE orders (id INT);\n"},
        )
        self.assertEqual(r_my2.returncode, 0, r_my2.stderr.decode())
        self.assertIn("mode=logical-snapshot", r_my2.stderr.decode())
        db = json.loads(self.mock_db.read_text())
        my_cands = [r for r in db["runs"] if r["name"] == "i3-sit-pbc-my-candidate"]
        self.assertIn(".i3-preflight-init/init.sql", my_cands[-1]["data_files"])
        self.assertNotIn("mysql/ibdata1", my_cands[-1]["data_files"])
        self.assertEqual(my_cands[-1]["env"].get("I3_INIT_SQL_FILE"), "/data/.i3-preflight-init/init.sql")
        self.assertTrue(any("mariadb-dump" in " ".join(ex) for ex in db["execs"]))

        # 3. MySQL 逻辑导出失败时不阻断发版，记录降级告警并清空 I3_INIT_SQL_FILE。
        go_my3 = b"\x7fELFgo-my-v3"
        r_my3 = self.run_receiver(
            conf,
            {
                "action": "deploy",
                "unit": "pbc-my",
                "commit": "1.0.3",
                "digest": "sha256:" + hashlib.sha256(go_my3).hexdigest(),
                "kind": "go",
                "dataStore": "mysql",
            },
            go_my3,
            extra_env={"MOCK_DUMP_FAIL": "1"},
        )
        self.assertEqual(r_my3.returncode, 0, r_my3.stderr.decode())
        self.assertIn("degrading to clean-init preflight", r_my3.stderr.decode())
        db = json.loads(self.mock_db.read_text())
        my_cands = [r for r in db["runs"] if r["name"] == "i3-sit-pbc-my-candidate"]
        self.assertNotIn("I3_INIT_SQL_FILE", my_cands[-1]["env"])
        self.assertEqual(my_cands[-1]["data_files"], [])

        # 4. PostgreSQL：在线旧容器通过 pg_dump 导出逻辑快照初始化候选预检。
        go_pg1 = b"\x7fELFgo-pg-v1"
        r_pg1 = self.run_receiver(
            conf,
            {
                "action": "deploy",
                "unit": "pbc-pg",
                "commit": "1.0.1",
                "digest": "sha256:" + hashlib.sha256(go_pg1).hexdigest(),
                "kind": "go",
                "dataStore": "postgres",
            },
            go_pg1,
        )
        self.assertEqual(r_pg1.returncode, 0, r_pg1.stderr.decode())
        go_pg2 = b"\x7fELFgo-pg-v2"
        r_pg2 = self.run_receiver(
            conf,
            {
                "action": "deploy",
                "unit": "pbc-pg",
                "commit": "1.0.2",
                "digest": "sha256:" + hashlib.sha256(go_pg2).hexdigest(),
                "kind": "go",
                "dataStore": "postgres",
            },
            go_pg2,
            extra_env={"MOCK_DUMP_SQL": "CREATE TABLE pg_orders (id INT);\n"},
        )
        self.assertEqual(r_pg2.returncode, 0, r_pg2.stderr.decode())
        self.assertIn("mode=logical-snapshot", r_pg2.stderr.decode())
        db = json.loads(self.mock_db.read_text())
        pg_cands = [r for r in db["runs"] if r["name"] == "i3-sit-pbc-pg-candidate"]
        self.assertIn(".i3-preflight-init/init.sql", pg_cands[-1]["data_files"])
        self.assertEqual(pg_cands[-1]["env"].get("I3_INIT_SQL_FILE"), "/data/.i3-preflight-init/init.sql")
        self.assertTrue(any("pg_dump" in " ".join(ex) for ex in db["execs"]))


if __name__ == "__main__":
    unittest.main()

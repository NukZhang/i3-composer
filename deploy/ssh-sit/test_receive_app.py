#!/usr/bin/env python3
from __future__ import annotations

import hashlib
import io
import json
import os
import stat
import subprocess
import tempfile
import unittest
import zipfile
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent / "receive-app.sh"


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
    db["containers"].pop(cname, None)
    save()
    sys.exit(0)

if args[:2] == ["container", "stop"]:
    cname = args[-1]
    stop_time = None
    if "--time" in args:
        stop_time = args[args.index("--time") + 1]
    db["stops"].append({{"name": cname, "time": stop_time}})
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

    def find_image_by_id(self, db: dict, img_id: str) -> dict:
        for info in db["images"].values():
            if info["id"] == img_id:
                return info
        raise AssertionError(f"image {img_id} not found")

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

        # 发布 v2 验证先以 --time 15 优雅停旧容器，再切换新容器。
        go_v2 = b"\x7fELFgo-db-v2"
        dig2 = "sha256:" + hashlib.sha256(go_v2).hexdigest()
        r2 = self.run_receiver(
            conf,
            {"action": "deploy", "unit": "pbc-db", "commit": "1.0.2", "digest": dig2, "kind": "go", "dataStore": "mysql"},
            go_v2,
        )
        self.assertEqual(r2.returncode, 0, r2.stderr.decode())
        db2 = json.loads(self.mock_db.read_text())
        self.assertTrue(any(s["name"] == "i3-sit-pbc-db" and s["time"] == "15" for s in db2["stops"]))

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


if __name__ == "__main__":
    unittest.main()

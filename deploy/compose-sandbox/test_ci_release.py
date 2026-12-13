#!/usr/bin/env python3
"""脱离真实宿主机/Docker Daemon 验证 deploy/compose-sandbox/ci-release.sh 的磁盘预检、临时镜像回收与双端滚动清理。"""

from __future__ import annotations

import hashlib
import io
import json
import os
from pathlib import Path
import shutil
import stat
import subprocess
import sys
import tarfile
import tempfile
import unittest


REPO_DIR = Path(__file__).resolve().parent
CI_RELEASE_SH = REPO_DIR / "ci-release.sh"
PREPARE_SH = REPO_DIR / "prepare.sh"
ENGINE_YML = REPO_DIR / "engine.yml"
APP_YML = REPO_DIR / "app.yml"

ENGINE_IMG = "sha256:" + "e" * 64
SHA_PREV = "1" * 40
SHA_NEW = "2" * 40
SHA_DEMO_18089 = "3" * 40
SHA_DEMO_18090 = "4" * 40
SHA_STALE_1 = "5" * 40
SHA_STALE_2 = "6" * 40
SHA_VERIFY = "7" * 40


def sha256_id(seed: str) -> str:
    return "sha256:" + hashlib.sha256(seed.encode("utf-8")).hexdigest()


def expected_sandbox_project() -> str:
    cfg_digest = hashlib.sha256(ENGINE_YML.read_bytes()).hexdigest()
    eng_digest = ENGINE_IMG.split("sha256:", 1)[1]
    return f"i3-composer-test-{eng_digest[:12]}-{cfg_digest[:12]}"


def build_git_archive_tar(sha: str) -> bytes:
    """构造包含 pax comment=<sha> 头的最小合法 git archive tar，满足 git get-tar-commit-id 校验。"""
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode="w", format=tarfile.PAX_FORMAT, pax_headers={"comment": sha}) as tf:
        files = {
            "docker-compose.local-build.yml": (
                "services:\n"
                "  app:\n"
                "    build:\n"
                "      context: ${I3_COMPOSER_BUILD_CONTEXT}\n"
                "  go-test:\n"
                "    build:\n"
                "      context: ${I3_COMPOSER_BUILD_CONTEXT}\n"
            ),
            "README.txt": f"commit={sha}\n",
        }
        for name, content in files.items():
            raw = content.encode("utf-8")
            info = tarfile.TarInfo(name=name)
            info.size = len(raw)
            info.mode = 0o644
            tf.addfile(info, io.BytesIO(raw))
    return buf.getvalue()


# ---------------- Mock 桩命令入口（由临时 bin 目录软链到本文件触发） ----------------

def load_state(path: Path) -> dict:
    return json.loads(path.read_text(encoding="utf-8"))


def save_state(path: Path, state: dict) -> None:
    tmp = path.with_suffix(".tmp")
    tmp.write_text(json.dumps(state, indent=2), encoding="utf-8")
    os.replace(tmp, path)


def daemon_image_lookup(daemon: dict, ref: str) -> str | None:
    if ref in daemon["images"]:
        return ref
    for entry in daemon["tags"]:
        if entry["ref"] == ref:
            return entry["id"]
    return None


def daemon_remove_ref(daemon: dict, ref: str, state: dict, engine_name: str) -> tuple[int, str]:
    used_ids = {c["image"] for c in daemon["containers"].values()}
    # 1. 按 repo:tag 查找
    tag_matches = [e for e in daemon["tags"] if e["ref"] == ref]
    if tag_matches:
        img_id = tag_matches[0]["id"]
        remaining_tags = [e for e in daemon["tags"] if e["ref"] != ref]
        still_tagged = any(e["id"] == img_id for e in remaining_tags)
        if not still_tagged and img_id in used_ids:
            return 1, f"Error response from daemon: conflict: unable to remove repository reference {ref!r} (image {img_id} is in use)"
        daemon["tags"] = remaining_tags
        if not still_tagged and img_id in daemon["images"]:
            size_kb = daemon["images"].pop(img_id).get("size_kb", 0)
            state["disk_avail_kb"] += size_kb
        state["removed"][engine_name].append(ref)
        return 0, f"Untagged: {ref}"

    # 2. 按完整 Image ID 查找（用于删除悬空镜像）
    if ref in daemon["images"]:
        if ref in used_ids:
            return 1, f"Error response from daemon: conflict: unable to delete {ref} (image is in use)"
        still_tagged = [e for e in daemon["tags"] if e["id"] == ref]
        if still_tagged:
            return 1, f"Error response from daemon: conflict: unable to delete {ref} (must be forced - image is referenced in multiple repositories)"
        size_kb = daemon["images"].pop(ref).get("size_kb", 0)
        state["disk_avail_kb"] += size_kb
        state["removed"][engine_name].append(ref)
        return 0, f"Deleted: {ref}"

    return 1, f"Error: No such image: {ref}"


def handle_daemon_docker(engine_name: str, daemon: dict, args: list[str], state: dict) -> int:
    state["commands"].append({"engine": engine_name, "args": args})

    # 当启用 stdin 隔离探测时，非 image load 子命令主动试读 fd 0，验证 preflight/cleanup 已重定向 </dev/null 不吞噬 tar 流。
    if state.get("probe_stdin") and engine_name == "host" and args[:2] != ["image", "load"] and args[:1] != ["compose"]:
        leaked = sys.stdin.buffer.read(16)
        if leaked:
            state.setdefault("stdin_leaks", []).append({"cmd": "docker", "args": args, "bytes": len(leaked)})

    if not args:
        return 1

    # 绝对红线：记录任何 volume prune 或 system prune --volumes 调用，便于测试强断言
    if (args[0] == "volume" and len(args) > 1 and args[1] == "prune") or "--volumes" in args:
        state["forbidden_calls"].append({"engine": engine_name, "args": args})

    if args[0] == "info":
        fmt = args[args.index("--format") + 1] if "--format" in args else ""
        if "{{.DockerRootDir}}" in fmt:
            print(state.get("docker_root_dir", "/var/lib/docker"))
            return 0
        if "{{.ServerVersion}}" in fmt:
            if engine_name != "host" and state.get("dind_unreachable"):
                print("Cannot connect to the Docker daemon", file=sys.stderr)
                return 1
            print("27.5.1")
            return 0
        print("Server Version: 27.5.1")
        return 0

    if args[0] == "system" and len(args) > 1 and args[1] == "df":
        print("TYPE            TOTAL     ACTIVE    SIZE      RECLAIMABLE")
        print(f"Images          {len(daemon['images'])}         1         12.4GB    4.2GB")
        print(f"Build Cache     12        0         {state['buildkit_cache_kb'] / 1048576:.2f}GB    {state['buildkit_cache_kb'] / 1048576:.2f}GB")
        return 0

    if args[0] == "ps":
        all_flag = "-a" in args or "-aq" in args or "--all" in args
        quiet = "-q" in args or "-aq" in args
        fmt = args[args.index("--format") + 1] if "--format" in args else ""
        filters = [args[i + 1] for i, a in enumerate(args) if a == "--filter"]
        matched = []
        for cid, info in daemon["containers"].items():
            if not all_flag and not info.get("running", False):
                continue
            ok = True
            for flt in filters:
                if flt.startswith("label="):
                    kv = flt[len("label="):]
                    k, v = kv.split("=", 1)
                    if info.get("labels", {}).get(k) != v:
                        ok = False
            if ok:
                matched.append((cid, info))
        for cid, info in matched:
            if quiet:
                print(cid)
            elif fmt == '{{.ID}}|{{.Label "com.docker.compose.project"}}':
                print(f"{cid}|{info.get('labels', {}).get('com.docker.compose.project', '')}")
            else:
                print(cid)
        return 0

    if args[0] == "inspect":
        fmt = args[args.index("--format") + 1] if "--format" in args else ""
        targets = []
        i = 1
        while i < len(args):
            if args[i] == "--format":
                i += 2
                continue
            targets.append(args[i])
            i += 1
        for t in targets:
            if t in daemon["containers"]:
                if fmt == "{{.Image}}":
                    print(daemon["containers"][t]["image"])
                else:
                    print(json.dumps(daemon["containers"][t]))
            else:
                print(f"Error: No such object: {t}", file=sys.stderr)
                return 1
        return 0

    if args[0] == "images":
        dangling_only = any(
            args[i] == "--filter" and i + 1 < len(args) and args[i + 1] == "dangling=true"
            for i in range(len(args))
        )
        fmt = args[args.index("--format") + 1] if "--format" in args else ""
        tagged_ids = {e["id"] for e in daemon["tags"]}

        if dangling_only:
            for img_id in daemon["images"]:
                if img_id not in tagged_ids:
                    print(img_id)
            return 0

        # 按 daemon["tags"] 顺序（模拟 docker images 默认新到旧）输出带标签镜像，再输出无标签镜像
        for entry in daemon["tags"]:
            repo, tag = entry["ref"].rsplit(":", 1)
            if fmt == "{{.Repository}}|{{.Tag}}|{{.ID}}":
                print(f"{repo}|{tag}|{entry['id']}")
            else:
                print(f"{repo}:{tag} {entry['id']}")
        for img_id in daemon["images"]:
            if img_id not in tagged_ids:
                if fmt == "{{.Repository}}|{{.Tag}}|{{.ID}}":
                    print(f"<none>|<none>|{img_id}")
                else:
                    print(f"<none>:<none> {img_id}")
        return 0

    if args[0] == "image" and len(args) >= 2:
        sub = args[1]
        if sub == "inspect":
            fmt = args[args.index("--format") + 1] if "--format" in args else ""
            ref = args[-1]
            img_id = daemon_image_lookup(daemon, ref)
            if not img_id or img_id not in daemon["images"]:
                print(f"Error: No such image: {ref}", file=sys.stderr)
                return 1
            if fmt == "{{.Id}}":
                print(img_id)
            elif fmt == "{{json .RootFS.Layers}}":
                print(json.dumps(daemon["images"][img_id].get("layers", [img_id])))
            else:
                print(img_id)
            return 0

        if sub == "rm":
            refs = [a for a in args[2:] if not a.startswith("-")]
            rc = 0
            for ref in refs:
                code, msg = daemon_remove_ref(daemon, ref, state, engine_name)
                if code != 0:
                    print(msg, file=sys.stderr)
                    rc = 1
                else:
                    print(msg)
            return rc

        if sub == "prune":
            state["image_prune_calls"].append({"engine": engine_name, "args": args})
            used_ids = {c["image"] for c in daemon["containers"].values()}
            tagged_ids = {e["id"] for e in daemon["tags"]}
            removed_any = []
            for img_id in list(daemon["images"].keys()):
                if img_id not in tagged_ids and img_id not in used_ids:
                    size_kb = daemon["images"].pop(img_id).get("size_kb", 0)
                    state["disk_avail_kb"] += size_kb
                    removed_any.append(img_id)
            print(f"Total reclaimed space: {len(removed_any)} images")
            return 0

        if sub == "save":
            ref = args[-1]
            img_id = daemon_image_lookup(daemon, ref)
            if not img_id:
                print(f"Error: No such image: {ref}", file=sys.stderr)
                return 1
            payload = {
                "ref": ref,
                "id": img_id,
                "layers": daemon["images"][img_id].get("layers", [img_id]),
                "size_kb": daemon["images"][img_id].get("size_kb", 2 * 1024 * 1024),
            }
            print(json.dumps(payload))
            return 0

        if sub == "load":
            raw = sys.stdin.read().strip()
            payload = json.loads(raw)
            img_id = payload["id"]
            ref = payload["ref"]
            daemon["images"][img_id] = {
                "layers": payload["layers"],
                "size_kb": payload["size_kb"],
            }
            daemon["tags"] = [e for e in daemon["tags"] if e["ref"] != ref]
            daemon["tags"].insert(0, {"ref": ref, "id": img_id})
            state["disk_avail_kb"] = max(0, state["disk_avail_kb"] - payload["size_kb"])
            print(f"Loaded image: {ref}")
            return 0

    if args[0] == "tag" and len(args) == 3:
        src, dst = args[1], args[2]
        img_id = daemon_image_lookup(daemon, src)
        if not img_id:
            print(f"Error: No such image: {src}", file=sys.stderr)
            return 1
        daemon["tags"] = [e for e in daemon["tags"] if e["ref"] != dst]
        daemon["tags"].insert(0, {"ref": dst, "id": img_id})
        return 0

    if args[0] == "builder" and len(args) >= 2 and args[1] == "prune":
        mode = state.get("builder_prune_mode", "ok")
        has_keep = any(a.startswith("--keep-storage") for a in args)
        has_until = "until=24h" in args
        if mode == "fail_always":
            print("ERROR: failed to prune build cache: daemon busy", file=sys.stderr)
            return 1
        if mode == "unsupported_keep_storage" and has_keep:
            print("unknown flag: --keep-storage", file=sys.stderr)
            return 125
        if mode == "unsupported_keep_and_until" and (has_keep or has_until):
            if has_keep:
                print("unknown flag: --keep-storage", file=sys.stderr)
            else:
                print("invalid filter 'until'", file=sys.stderr)
            return 125
        reclaimed = state.get("buildkit_cache_kb", 0)
        state["disk_avail_kb"] += reclaimed
        state["buildkit_cache_kb"] = 0
        print(f"Total: {reclaimed / 1048576:.2f}GB")
        return 0

    if args[0] == "run":
        if engine_name == "host":
            if state.get("fail_go_test"):
                print("FAIL\tgithub.com/example/i3-composer/internal/bff", file=sys.stderr)
                return 1
            print("ok  \tgithub.com/example/i3-composer/internal/bff\t0.10s")
            return 0
        # DinD prepare.sh 工具链核验容器
        print("go version go1.24.0 linux/amd64")
        return 0

    if args[0] == "exec":
        # 宿主机 docker exec <dind_cid> docker --host unix:///sandbox/docker.sock ...
        cid = args[1]
        dind_engine_name = state["dind_container_map"].get(cid)
        if not dind_engine_name:
            print(f"Error: No such container: {cid}", file=sys.stderr)
            return 1
        inner = args[2:]
        if inner[:3] == ["docker", "--host", "unix:///sandbox/docker.sock"]:
            inner = inner[3:]
        elif inner[:1] == ["docker"]:
            inner = inner[1:]
        return handle_daemon_docker(dind_engine_name, state["dinds"][dind_engine_name], inner, state)

    if args[0] == "compose":
        # 解析 -p <project> 与子命令
        project = ""
        i = 1
        sub_idx = None
        while i < len(args):
            tok = args[i]
            if tok in ("-p", "-f", "--project-directory", "--env-file", "--progress"):
                if tok == "-p" and i + 1 < len(args):
                    project = args[i + 1]
                i += 2
                continue
            if tok.startswith("-"):
                i += 1
                continue
            sub_idx = i
            break
        if sub_idx is None:
            return 0
        sub = args[sub_idx]
        rest = args[sub_idx + 1:]

        if sub == "config":
            if "--environment" in rest:
                print("VITE_DOCMOST_URL=http://127.0.0.1:3080/")
            return 0

        if sub == "build":
            app_ref = os.environ["I3_APP_IMAGE"]
            go_test_ref = os.environ["I3_GO_TEST_IMAGE"]
            app_id = state.get("forced_build_app_id") or sha256_id(f"app:{app_ref}")
            test_id = sha256_id(f"go-test:{go_test_ref}")
            daemon["images"][app_id] = {"layers": [f"layer-{app_id[:16]}"], "size_kb": 2 * 1024 * 1024}
            daemon["tags"] = [e for e in daemon["tags"] if e["ref"] != app_ref]
            daemon["tags"].insert(0, {"ref": app_ref, "id": app_id})
            daemon["images"][test_id] = {"layers": [f"layer-{test_id[:16]}"], "size_kb": 1 * 1024 * 1024}
            daemon["tags"] = [e for e in daemon["tags"] if e["ref"] != go_test_ref]
            daemon["tags"].insert(0, {"ref": go_test_ref, "id": test_id})
            return 0

        if sub == "up":
            if project == "i3-composer":
                app_ref = os.environ.get("I3_APP_IMAGE", "")
                app_id = daemon_image_lookup(daemon, app_ref)
                if not app_id:
                    print(f"Error: image {app_ref} not found for compose up", file=sys.stderr)
                    return 1
                daemon["containers"]["i3-composer-app-1"] = {
                    "image": app_id,
                    "image_ref": app_ref,
                    "running": True,
                    "labels": {"com.docker.compose.project": "i3-composer", "com.docker.compose.service": "app"},
                }
                state["active_app_ref"] = app_ref
            return 0

        if sub == "exec":
            # 处理 prepare.sh 或 compose exec -T engine docker --host unix:///sandbox/docker.sock ...
            # 以及 ci-release.sh 中 compose "$release" "$image" exec -T app /bin/sh -ec ...
            if "engine" in rest:
                idx = rest.index("engine")
                inner = rest[idx + 1:]
                if inner[:3] == ["docker", "--host", "unix:///sandbox/docker.sock"]:
                    inner = inner[3:]
                # 按 compose project 映射到对应 DinD
                dind_name = state["dind_project_map"].get(project)
                if not dind_name:
                    print(f"Error: no sandbox engine for project {project}", file=sys.stderr)
                    return 1
                return handle_daemon_docker(dind_name, state["dinds"][dind_name], inner, state)
            if "app" in rest:
                if state.get("fail_exec_check"):
                    return 1
                return 0
            return 0

        return 0

    print(f"Unhandled mock docker args ({engine_name}): {args}", file=sys.stderr)
    return 1


def mock_df(args: list[str], state: dict) -> int:
    if state.get("probe_stdin"):
        leaked = sys.stdin.buffer.read(16)
        if leaked:
            state.setdefault("stdin_leaks", []).append({"cmd": "df", "args": args, "bytes": len(leaked)})
    avail_kb = int(state["disk_avail_kb"])
    total_kb = 100 * 1024 * 1024
    used_kb = max(0, total_kb - avail_kb)
    pct = int((used_kb * 100) / total_kb) if total_kb else 0
    target = args[-1] if args and args[-1].startswith("/") else "/"
    if state.get("df_fail_docker_root") and target == state.get("docker_root_dir", "/var/lib/docker"):
        print(f"df: {target}: No such file or directory", file=sys.stderr)
        return 1
    if "-Pk" in args:
        print("Filesystem     1024-blocks      Used Available Capacity Mounted on")
        print(f"/dev/vda1      {total_kb}  {used_kb}  {avail_kb}      {pct}% {target}")
        return 0
    if "-h" in args:
        print("Filesystem      Size  Used Avail Use% Mounted on")
        print(f"/dev/vda1       100G  {used_kb / 1048576:.1f}G  {avail_kb / 1048576:.1f}G  {pct}% {target}")
        return 0
    print(f"/dev/vda1 {total_kb} {used_kb} {avail_kb} {pct}% {target}")
    return 0


def mock_curl(args: list[str], state: dict) -> int:
    url = args[-1]
    active_ref = state.get("active_app_ref", "")
    fail_ref = state.get("fail_health_for_ref", "")
    if fail_ref and active_ref == fail_ref:
        return 22
    if "/api/health" in url:
        print(json.dumps({"ok": True, "pubsub": {"checked": True, "ok": True}}))
        return 0
    return 0


def mock_mv(args: list[str]) -> int:
    # 在 macOS 上兼容 GNU mv -T / -Tf
    cleaned = [a for a in args if a not in ("-T", "-Tf", "-fT", "--")]
    if len(cleaned) != 2:
        return subprocess.call(["/bin/mv", *args])
    src, dst = cleaned
    if os.path.islink(dst) or os.path.isfile(dst):
        os.unlink(dst)
    elif os.path.isdir(dst) and not os.path.islink(dst):
        shutil.rmtree(dst)
    os.rename(src, dst)
    return 0


def mock_sha256sum(args: list[str]) -> int:
    if not args or args == ["-"]:
        data = sys.stdin.buffer.read()
        print(f"{hashlib.sha256(data).hexdigest()}  -")
        return 0
    for path in args:
        data = Path(path).read_bytes()
        print(f"{hashlib.sha256(data).hexdigest()}  {path}")
    return 0


def dispatch_mock(prog: str, args: list[str]) -> int:
    if prog in ("flock", "sleep"):
        return 0
    if prog == "mv":
        return mock_mv(args)
    if prog == "sha256sum":
        return mock_sha256sum(args)
    state_file = Path(os.environ["I3_TEST_STATE_FILE"])
    state = load_state(state_file)
    try:
        if prog == "docker":
            rc = handle_daemon_docker("host", state["host"], args, state)
        elif prog == "df":
            rc = mock_df(args, state)
        elif prog == "curl":
            rc = mock_curl(args, state)
        else:
            print(f"Unknown mock command: {prog}", file=sys.stderr)
            rc = 127
    finally:
        save_state(state_file, state)
    return rc


# ---------------- 测试夹具与用例 ----------------

class CiReleaseDiskPruneTest(unittest.TestCase):
    def setUp(self) -> None:
        self.tmpdir = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmpdir.cleanup)
        self.base = Path(self.tmpdir.name).resolve()
        self.mock_bin = self.base / "bin"
        self.mock_bin.mkdir()
        self.srv = self.base / "srv-i3-composer"
        self.state_file = self.base / "state.json"

        self.script_path = self.base / "ci-release-test.sh"
        self._prepare_testable_script()
        self._install_mock_bins()
        self._setup_srv_layout()

    def _prepare_testable_script(self) -> None:
        text = CI_RELEASE_SH.read_text(encoding="utf-8")
        path_line = "export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin"
        root_line = "root=/srv/i3-composer"
        self.assertIn(path_line, text)
        self.assertIn(root_line, text)
        patched = text.replace(
            path_line,
            f'export PATH="{self.mock_bin}:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/bin"',
            1,
        ).replace(
            root_line,
            f'root="{self.srv}"',
            1,
        )
        self.script_path.write_text(patched, encoding="utf-8")
        self.script_path.chmod(0o755)

    def _install_mock_bins(self) -> None:
        self_path = Path(__file__).resolve()
        for cmd in ("docker", "df", "curl", "flock", "sleep", "mv", "sha256sum"):
            wrapper = self.mock_bin / cmd
            wrapper.write_text(
                f"#!/usr/bin/env python3\n"
                f"import sys\n"
                f"sys.path.insert(0, {str(self_path.parent)!r})\n"
                f"import test_ci_release\n"
                f"raise SystemExit(test_ci_release.dispatch_mock({cmd!r}, sys.argv[1:]))\n",
                encoding="utf-8",
            )
            wrapper.chmod(stat.S_IRWXU)

    def _setup_srv_layout(self) -> None:
        ci_dir = self.srv / "ci"
        sb_dir = ci_dir / "sandbox"
        releases = self.srv / "releases"
        sb_dir.mkdir(parents=True)
        releases.mkdir(parents=True)

        (self.srv / "runtime.env").write_text("VITE_DOCMOST_URL=http://127.0.0.1:3080/\n", encoding="utf-8")
        for fname in ("compose.yml", "provision.yml", "app-channel.conf"):
            (ci_dir / fname).write_text(f"# {fname}\n", encoding="utf-8")
        (ci_dir / "sandbox-engine-image").write_text(ENGINE_IMG + "\n", encoding="utf-8")
        shutil.copy2(PREPARE_SH, sb_dir / "prepare.sh")
        shutil.copy2(ENGINE_YML, sb_dir / "engine.yml")
        shutil.copy2(APP_YML, sb_dir / "app.yml")

        self.prod_project = expected_sandbox_project()
        self.prev_dir = releases / SHA_PREV
        (self.prev_dir / "docker-local").mkdir(parents=True)
        for fname in ("compose.yml", "provision.yml", "app-channel.conf"):
            (self.prev_dir / "docker-local" / fname).write_text(f"# {fname}\n", encoding="utf-8")
        shutil.copy2(APP_YML, self.prev_dir / "docker-local" / "sandbox-app.yml")

        # 模拟 58.87.67.254 真实布局：
        # 1) 仅有 current 软链，无 previous 软链；
        # 2) sandbox.env 中含无 tag 工具链 sha256 ID（I3_SANDBOX_TEST_IMAGE + BACKLOG_TEST_GO_IMAGE + DELIVERY_TEST_NODE_IMAGE）。
        self.prev_go_toolchain_id = sha256_id("dind-untagged-prev-go-toolchain")
        self.prev_node_toolchain_id = sha256_id("dind-untagged-prev-node-toolchain")
        self.prev_sandbox_test_id = sha256_id("app:i3-composer:ci-" + SHA_PREV)
        (self.prev_dir / "sandbox.env").write_text(
            f"I3_SANDBOX_TEST_IMAGE={self.prev_sandbox_test_id}\n"
            f"BACKLOG_TEST_GO_IMAGE={self.prev_go_toolchain_id}\n"
            f"DELIVERY_TEST_NODE_IMAGE={self.prev_node_toolchain_id}\n"
            f"I3_SANDBOX_SOCKET_VOLUME={self.prod_project}_socket\n",
            encoding="utf-8",
        )
        os.symlink(str(self.prev_dir), str(self.srv / "current"))

    def _base_state(self, disk_avail_gb: int = 25, buildkit_cache_gb: int = 5) -> dict:
        id_prev = self.prev_sandbox_test_id
        id_demo_18089 = sha256_id("app:demo-18089")
        id_demo_18090 = sha256_id("app:demo-18090")
        id_stale_1 = sha256_id("app:stale-1")
        id_stale_2 = sha256_id("app:stale-2")
        id_go_test_stale = sha256_id("go-test:stale")
        id_dangling_unprot = sha256_id("host-dangling-unprotected")
        id_redis = sha256_id("base:redis:7-alpine")
        id_golang = sha256_id("base:golang:1.24")
        id_node = sha256_id("base:node:24")
        id_dind_busy = sha256_id("dind:busy-old")
        id_dind_stale_1 = sha256_id("dind:stale-1")
        id_dind_stale_2 = sha256_id("dind:stale-2")
        id_demo_dind_old = sha256_id("demo-dind:old-app")

        gb = 1024 * 1024
        return {
            "docker_root_dir": "/var/lib/docker",
            "disk_avail_kb": disk_avail_gb * gb,
            "buildkit_cache_kb": buildkit_cache_gb * gb,
            "active_app_ref": f"i3-composer:{SHA_PREV[:12]}",
            "commands": [],
            "forbidden_calls": [],
            "image_prune_calls": [],
            "removed": {"host": [], "prod_dind": [], "demo_dind": []},
            "dind_container_map": {
                "cid-prod-dind": "prod_dind",
                "cid-demo-dind": "demo_dind",
            },
            "dind_project_map": {
                self.prod_project: "prod_dind",
                "i3-composer-agent-demo-sandbox": "demo_dind",
            },
            "host": {
                "containers": {
                    "i3-composer-app-1": {
                        "image": id_prev,
                        "running": True,
                        "labels": {"com.docker.compose.project": "i3-composer", "com.docker.compose.service": "app"},
                    },
                    "i3-composer-agent-demo-app-1": {
                        "image": id_demo_18089,
                        "running": True,
                        "labels": {"com.docker.compose.project": "i3-composer-agent-demo", "com.docker.compose.service": "app"},
                    },
                    "i3-composer-public-demo-app-1": {
                        "image": id_demo_18090,
                        "running": False,  # 已停止的 18090 演示容器也必须保护！
                        "labels": {"com.docker.compose.project": "i3-composer-public-demo", "com.docker.compose.service": "app"},
                    },
                    "i3-composer-redis-1": {
                        "image": id_redis,
                        "running": True,
                        "labels": {"com.docker.compose.project": "i3-composer", "com.docker.compose.service": "redis"},
                    },
                    "cid-prod-dind": {
                        "image": ENGINE_IMG,
                        "running": True,
                        "labels": {"com.docker.compose.project": self.prod_project, "com.docker.compose.service": "engine"},
                    },
                    "cid-demo-dind": {
                        "image": ENGINE_IMG,
                        "running": True,
                        "labels": {"com.docker.compose.project": "i3-composer-agent-demo-sandbox", "com.docker.compose.service": "engine"},
                    },
                },
                "images": {
                    id_prev: {"layers": ["l-prev"], "size_kb": 2 * gb},
                    id_demo_18089: {"layers": ["l-18089"], "size_kb": 2 * gb},
                    id_demo_18090: {"layers": ["l-18090"], "size_kb": 2 * gb},
                    id_stale_1: {"layers": ["l-s1"], "size_kb": 2 * gb},
                    id_stale_2: {"layers": ["l-s2"], "size_kb": 2 * gb},
                    id_go_test_stale: {"layers": ["l-gt"], "size_kb": 1 * gb},
                    id_dangling_unprot: {"layers": ["l-dang"], "size_kb": 1 * gb},
                    ENGINE_IMG: {"layers": ["l-eng"], "size_kb": 1 * gb},
                    id_redis: {"layers": ["l-redis"], "size_kb": 1 * gb},
                    id_golang: {"layers": ["l-go"], "size_kb": 1 * gb},
                    id_node: {"layers": ["l-node"], "size_kb": 1 * gb},
                },
                # 从新到旧排列（docker images 默认顺序）
                "tags": [
                    {"ref": f"i3-composer:{SHA_PREV[:12]}", "id": id_prev},
                    {"ref": f"i3-composer:{SHA_DEMO_18089[:12]}", "id": id_demo_18089},
                    {"ref": f"i3-composer:{SHA_DEMO_18090[:12]}", "id": id_demo_18090},
                    {"ref": f"i3-composer:{SHA_STALE_1[:12]}", "id": id_stale_1},
                    {"ref": f"i3-composer:{SHA_STALE_2[:12]}", "id": id_stale_2},
                    {"ref": f"i3-composer-go-test:ci-{SHA_STALE_1}", "id": id_go_test_stale},
                    {"ref": "redis:7-alpine", "id": id_redis},
                    {"ref": "golang:1.24", "id": id_golang},
                    {"ref": "node:24", "id": id_node},
                ],
            },
            "dinds": {
                "prod_dind": {
                    "containers": {
                        "dind-stopped-task": {"image": id_dind_busy, "running": False, "labels": {}},
                    },
                    "images": {
                        id_prev: {"layers": ["l-prev"], "size_kb": 2 * gb},
                        # 关键实机场景：无容器引用且无 repo:tag 的工具链 sha256 镜像！
                        self.prev_go_toolchain_id: {"layers": ["l-prev-go-tc"], "size_kb": 1 * gb},
                        self.prev_node_toolchain_id: {"layers": ["l-prev-node-tc"], "size_kb": 1 * gb},
                        id_dind_busy: {"layers": ["l-dind-busy"], "size_kb": 2 * gb},
                        id_dind_stale_1: {"layers": ["l-dind-s1"], "size_kb": 2 * gb},
                        id_dind_stale_2: {"layers": ["l-dind-s2"], "size_kb": 2 * gb},
                        id_golang: {"layers": ["l-go"], "size_kb": 1 * gb},
                        id_node: {"layers": ["l-node"], "size_kb": 1 * gb},
                    },
                    "tags": [
                        {"ref": f"i3-composer:ci-{SHA_PREV}", "id": id_prev},
                        {"ref": f"i3-composer:ci-{SHA_STALE_1}", "id": id_dind_stale_1},
                        {"ref": f"i3-composer:ci-{SHA_STALE_2}", "id": id_dind_stale_2},
                        {"ref": "i3-composer:ci-busy-container", "id": id_dind_busy},
                        {"ref": "golang:1.24", "id": id_golang},
                        {"ref": "node:24", "id": id_node},
                    ],
                },
                "demo_dind": {
                    "containers": {},
                    "images": {
                        id_demo_dind_old: {"layers": ["l-demo-old"], "size_kb": 2 * gb},
                    },
                    "tags": [
                        {"ref": "i3-composer:ci-demo-old", "id": id_demo_dind_old},
                    ],
                },
            },
        }

    def _run_release(
        self,
        sha: str,
        state: dict,
        *,
        verify: bool = False,
        extra_env: dict[str, str] | None = None,
    ) -> tuple[subprocess.CompletedProcess, dict]:
        save_state(self.state_file, state)
        tar_bytes = build_git_archive_tar(sha)
        stdin_bytes = f"{sha}\n".encode("utf-8") + tar_bytes
        cmd = ["bash", str(self.script_path)]
        if verify:
            cmd.append("--verify")
        env = os.environ.copy()
        env["I3_TEST_STATE_FILE"] = str(self.state_file)
        # 清理宿主可能残留的环境变量，避免干扰测试默认值
        for k in ("I3_CI_MIN_FREE_GB", "I3_CI_AUTO_PRUNE", "I3_CI_KEEP_RELEASES", "I3_CI_BUILDKIT_KEEP_STORAGE"):
            env.pop(k, None)
        if extra_env:
            env.update(extra_env)
        proc = subprocess.run(cmd, input=stdin_bytes, capture_output=True, env=env, timeout=30)
        return proc, load_state(self.state_file)

    def test_00_shell_syntax(self) -> None:
        for script in (CI_RELEASE_SH, PREPARE_SH):
            res = subprocess.run(["bash", "-n", str(script)], capture_output=True, text=True)
            self.assertEqual(res.returncode, 0, f"bash -n failed for {script}: {res.stderr}")

    def test_01_sufficient_disk_and_post_release_dual_prune_without_previous_symlink(self) -> None:
        """场景 1 & 3：磁盘充足放行 + 无 previous 软链时保护切换前上一版 + 保护 18089/18090 + 保护 DinD 无 tag 工具链 + 隔离独立 demo DinD。"""
        state = self._base_state(disk_avail_gb=25, buildkit_cache_gb=5)
        self.assertFalse((self.srv / "previous").exists(), "线上前提：无 previous 软链接")

        proc, after = self._run_release(SHA_NEW, state)
        stdout = proc.stdout.decode("utf-8", errors="replace")
        stderr = proc.stderr.decode("utf-8", errors="replace")
        self.assertEqual(proc.returncode, 0, f"stdout:\n{stdout}\nstderr:\n{stderr}")

        # 确认预检直接放行，未触发预检清理
        self.assertIn("preflight-before", stdout)
        self.assertIn("Preflight disk check passed", stdout)
        self.assertNotIn("preflight-after", stdout)
        # 确认发布后输出清理前后 df -h 对比
        self.assertIn("post-release-before", stdout)
        self.assertIn("post-release-after", stdout)
        self.assertEqual(os.path.realpath(self.srv / "current"), str(self.srv / "releases" / SHA_NEW))
        self.assertFalse((self.srv / "previous").exists(), "不额外创建 previous 软链也能保护切换前上一版")

        # 绝对禁止项：零 volume prune，DinD 内严禁全局 docker image prune -f
        self.assertEqual(after["forbidden_calls"], [])
        self.assertEqual([c for c in after["image_prune_calls"] if c["engine"] != "host"], [])

        # 宿主机保护断言
        host_refs = {t["ref"] for t in after["host"]["tags"]}
        host_ids = set(after["host"]["images"].keys())
        self.assertIn(f"i3-composer:{SHA_NEW[:12]}", host_refs)
        self.assertNotIn(f"i3-composer:ci-{SHA_NEW}", host_refs, "临时构建标签应已摘除")
        self.assertNotIn(f"i3-composer-go-test:ci-{SHA_NEW}", host_refs, "本次临时单测镜像应已回收")
        self.assertIn(f"i3-composer:{SHA_PREV[:12]}", host_refs, "无 previous 软链时必须保护切换前上一版")
        self.assertIn(f"i3-composer:{SHA_DEMO_18089[:12]}", host_refs, "必须保护运行中的 18089 演示容器镜像")
        self.assertIn(f"i3-composer:{SHA_DEMO_18090[:12]}", host_refs, "必须保护已停止的 18090 演示容器镜像")
        self.assertIn("redis:7-alpine", host_refs)
        self.assertIn("golang:1.24", host_refs)
        self.assertIn("node:24", host_refs)
        self.assertIn(ENGINE_IMG, host_ids, "宿主机无 tag 沙箱引擎镜像 ID 必须存活")

        # 宿主机清理断言
        self.assertNotIn(f"i3-composer:{SHA_STALE_1[:12]}", host_refs)
        self.assertNotIn(f"i3-composer:{SHA_STALE_2[:12]}", host_refs)
        self.assertNotIn(f"i3-composer-go-test:ci-{SHA_STALE_1}", host_refs)
        self.assertNotIn(sha256_id("host-dangling-unprotected"), host_ids, "宿主机未受保护悬空镜像应被清理")
        self.assertEqual(after["buildkit_cache_kb"], 0, "BuildKit 缓存应被按配额清理")

        # 生产 DinD 保护与清理断言
        dind_refs = {t["ref"] for t in after["dinds"]["prod_dind"]["tags"]}
        dind_ids = set(after["dinds"]["prod_dind"]["images"].keys())
        self.assertIn(f"i3-composer:ci-{SHA_NEW}", dind_refs, "新 current DinD 镜像必须存活")
        self.assertIn(f"i3-composer:ci-{SHA_PREV}", dind_refs, "切换前上一版 DinD 镜像必须存活")
        self.assertIn(self.prev_go_toolchain_id, dind_ids, "DinD 无容器引用且无 tag 的 BACKLOG_TEST_GO_IMAGE 必须 100% 存活")
        self.assertIn(self.prev_node_toolchain_id, dind_ids, "DinD 无容器引用且无 tag 的 DELIVERY_TEST_NODE_IMAGE 必须 100% 存活")
        self.assertIn("i3-composer:ci-busy-container", dind_refs, "DinD 容器引用的镜像必须存活")
        self.assertIn("golang:1.24", dind_refs)
        self.assertIn("node:24", dind_refs)
        self.assertNotIn(f"i3-composer:ci-{SHA_STALE_1}", dind_refs, "DinD 过期旧镜像必须被精准清理")
        self.assertNotIn(f"i3-composer:ci-{SHA_STALE_2}", dind_refs, "DinD 过期旧镜像必须被精准清理")

        # 独立演示 DinD（18089）严禁被触碰
        demo_dind_cmds = [c for c in after["commands"] if c["engine"] == "demo_dind"]
        self.assertEqual(demo_dind_cmds, [], "严禁向独立演示 DinD（18089）发送任何命令")
        self.assertEqual({t["ref"] for t in after["dinds"]["demo_dind"]["tags"]}, {"i3-composer:ci-demo-old"})

    def test_02_low_disk_preflight_recovers_and_continues(self) -> None:
        """场景 2a：构建前可用空间低于 I3_CI_MIN_FREE_GB，触发安全预清理后恢复达标并继续完成发布。"""
        # 初始 4 GiB < 10 GiB；预清理回收 BuildKit 5 GiB + stale1 2 GiB + stale2 2 GiB + go-test 1 GiB + dangling 1 GiB + DinD 4 GiB -> 达标
        state = self._base_state(disk_avail_gb=4, buildkit_cache_gb=5)
        proc, after = self._run_release(SHA_NEW, state, extra_env={"I3_CI_MIN_FREE_GB": "10"})
        stdout = proc.stdout.decode("utf-8", errors="replace")
        stderr = proc.stderr.decode("utf-8", errors="replace")
        self.assertEqual(proc.returncode, 0, f"stdout:\n{stdout}\nstderr:\n{stderr}")
        self.assertIn("below I3_CI_MIN_FREE_GB=10GiB; running safe preflight prune", stderr)
        self.assertIn("preflight-after", stdout)
        self.assertIn("Disk space recovered", stdout)
        self.assertIn(f"Release {SHA_NEW} deployed and healthy", stdout)
        self.assertEqual(after["forbidden_calls"], [])
        self.assertIn(self.prev_go_toolchain_id, after["dinds"]["prod_dind"]["images"])
        self.assertIn(self.prev_node_toolchain_id, after["dinds"]["prod_dind"]["images"])
        self.assertIn(f"i3-composer:{SHA_DEMO_18089[:12]}", {t["ref"] for t in after["host"]["tags"]})

    def test_03_low_disk_preflight_fail_fast_with_diagnostics(self) -> None:
        """场景 2b：预清理后仍低于阈值时立即 Fail-Fast，打印 df -h 与 docker system df，绝不进入构建。"""
        state = self._base_state(disk_avail_gb=1, buildkit_cache_gb=1)
        # 移除多余可回收镜像，使预清理后仍远低于 10 GiB
        state["host"]["tags"] = [t for t in state["host"]["tags"] if SHA_STALE_1[:12] not in t["ref"] and SHA_STALE_2[:12] not in t["ref"]]
        for stale in (sha256_id("app:stale-1"), sha256_id("app:stale-2"), sha256_id("go-test:stale"), sha256_id("host-dangling-unprotected")):
            state["host"]["images"].pop(stale, None)
        state["dinds"]["prod_dind"]["tags"] = [t for t in state["dinds"]["prod_dind"]["tags"] if SHA_STALE_1 not in t["ref"] and SHA_STALE_2 not in t["ref"]]
        for stale in (sha256_id("dind:stale-1"), sha256_id("dind:stale-2")):
            state["dinds"]["prod_dind"]["images"].pop(stale, None)

        proc, after = self._run_release(SHA_NEW, state, extra_env={"I3_CI_MIN_FREE_GB": "10"})
        stderr = proc.stderr.decode("utf-8", errors="replace")
        self.assertNotEqual(proc.returncode, 0, "磁盘仍不足必须返回非零退出码")
        self.assertIn("failing fast before build", stderr)
        self.assertIn("--- df -h ---", stderr)
        self.assertIn("--- docker system df ---", stderr)
        self.assertIn("/dev/vda1", stderr)
        self.assertIn("Build Cache", stderr)
        # 确认从未触发 docker compose build
        build_cmds = [c for c in after["commands"] if c["args"][:1] == ["compose"] and "build" in c["args"]]
        self.assertEqual(build_cmds, [], "Fail-Fast 后绝不能进入构建阶段")

    def test_04_min_free_zero_skips_threshold_but_logs_snapshot(self) -> None:
        """I3_CI_MIN_FREE_GB=0 时跳过阈值拦截与预清理，但仍输出空间快照。"""
        state = self._base_state(disk_avail_gb=1, buildkit_cache_gb=0)
        proc, after = self._run_release(SHA_VERIFY, state, verify=True, extra_env={"I3_CI_MIN_FREE_GB": "0"})
        stdout = proc.stdout.decode("utf-8", errors="replace")
        self.assertEqual(proc.returncode, 0, proc.stderr.decode("utf-8", errors="replace"))
        self.assertIn("preflight-before", stdout)
        self.assertIn("I3_CI_MIN_FREE_GB=0; skipping disk threshold check", stdout)
        self.assertEqual(after["forbidden_calls"], [])

    def test_05_health_failure_rollback_cleans_candidate_on_host_and_dind(self) -> None:
        """场景 4a：健康检查失败回滚时，回收本次临时测试镜像及宿主机/DinD 未晋升候选镜像，绝不误删生产与既有历史镜像。"""
        state = self._base_state(disk_avail_gb=25, buildkit_cache_gb=2)
        state["fail_health_for_ref"] = f"i3-composer:{SHA_NEW[:12]}"

        proc, after = self._run_release(SHA_NEW, state)
        stderr = proc.stderr.decode("utf-8", errors="replace")
        self.assertNotEqual(proc.returncode, 0)
        self.assertIn(f"restoring release {SHA_PREV}", stderr)
        self.assertEqual(os.path.realpath(self.srv / "current"), str(self.prev_dir))

        host_refs = {t["ref"] for t in after["host"]["tags"]}
        dind_refs = {t["ref"] for t in after["dinds"]["prod_dind"]["tags"]}
        # 本次失败候选与单测镜像全部回收
        self.assertNotIn(f"i3-composer-go-test:ci-{SHA_NEW}", host_refs)
        self.assertNotIn(f"i3-composer:ci-{SHA_NEW}", host_refs)
        self.assertNotIn(f"i3-composer:{SHA_NEW[:12]}", host_refs)
        self.assertNotIn(f"i3-composer:ci-{SHA_NEW}", dind_refs)
        # 既有生产与历史镜像 100% 保留（未执行 post_release_prune）
        self.assertIn(f"i3-composer:{SHA_PREV[:12]}", host_refs)
        self.assertIn(f"i3-composer:{SHA_STALE_1[:12]}", host_refs)
        self.assertIn(f"i3-composer:ci-{SHA_PREV}", dind_refs)
        self.assertIn(self.prev_go_toolchain_id, after["dinds"]["prod_dind"]["images"])
        self.assertIn(self.prev_node_toolchain_id, after["dinds"]["prod_dind"]["images"])

    def test_06_go_test_failure_cleans_temp_images_only(self) -> None:
        """场景 4b：Go 单测失败时自动回收本次 go-test 与候选 app 镜像，保留全部既有镜像。"""
        state = self._base_state(disk_avail_gb=25, buildkit_cache_gb=2)
        state["fail_go_test"] = True
        proc, after = self._run_release(SHA_NEW, state)
        self.assertNotEqual(proc.returncode, 0)
        host_refs = {t["ref"] for t in after["host"]["tags"]}
        self.assertNotIn(f"i3-composer-go-test:ci-{SHA_NEW}", host_refs)
        self.assertNotIn(f"i3-composer:ci-{SHA_NEW}", host_refs)
        self.assertIn(f"i3-composer:{SHA_PREV[:12]}", host_refs)
        self.assertIn(f"i3-composer:{SHA_STALE_1[:12]}", host_refs)

    def test_07_verify_mode_never_deletes_production_history_even_under_low_disk(self) -> None:
        """场景 4c：--verify 模式仅回收本次临时 verify 镜像，即使低磁盘触发预清理也绝不删除任何生产 i3-composer:* 历史镜像。"""
        state = self._base_state(disk_avail_gb=7, buildkit_cache_gb=5)
        proc, after = self._run_release(SHA_VERIFY, state, verify=True, extra_env={"I3_CI_MIN_FREE_GB": "10"})
        stdout = proc.stdout.decode("utf-8", errors="replace")
        stderr = proc.stderr.decode("utf-8", errors="replace")
        self.assertEqual(proc.returncode, 0, f"stdout:\n{stdout}\nstderr:\n{stderr}")
        self.assertIn(f"Pre-merge verification passed for {SHA_VERIFY}", stdout)

        host_refs = {t["ref"] for t in after["host"]["tags"]}
        dind_refs = {t["ref"] for t in after["dinds"]["prod_dind"]["tags"]}
        # 本次 verify 临时镜像被回收
        self.assertNotIn(f"i3-composer-go-test:ci-verify-{SHA_VERIFY}", host_refs)
        self.assertNotIn(f"i3-composer:ci-verify-{SHA_VERIFY}", host_refs)
        # 所有生产 i3-composer:* 历史镜像（含旧版本与 DinD）必须全部保留
        self.assertIn(f"i3-composer:{SHA_PREV[:12]}", host_refs)
        self.assertIn(f"i3-composer:{SHA_STALE_1[:12]}", host_refs)
        self.assertIn(f"i3-composer:{SHA_STALE_2[:12]}", host_refs)
        self.assertIn(f"i3-composer:ci-{SHA_STALE_1}", dind_refs)
        self.assertIn(f"i3-composer:ci-{SHA_STALE_2}", dind_refs)

    def test_08_post_release_builder_prune_error_does_not_fail_release(self) -> None:
        """场景 5a：发布已健康通过后 docker builder prune 报错时只告警，不回滚且返回 exit 0。"""
        state = self._base_state(disk_avail_gb=25, buildkit_cache_gb=4)
        state["builder_prune_mode"] = "fail_always"
        proc, after = self._run_release(SHA_NEW, state)
        stdout = proc.stdout.decode("utf-8", errors="replace")
        stderr = proc.stderr.decode("utf-8", errors="replace")
        self.assertEqual(proc.returncode, 0, f"发布后清理报错不应影响成功返回:\nstdout:\n{stdout}\nstderr:\n{stderr}")
        self.assertIn("WARNING: docker builder prune failed", stderr)
        self.assertIn("non-fatal warnings; release", stderr)
        self.assertNotIn("restoring release", stderr)
        self.assertEqual(os.path.realpath(self.srv / "current"), str(self.srv / "releases" / SHA_NEW))
        # 即使 builder prune 报错，DinD 清理仍应继续执行
        self.assertNotIn(f"i3-composer:ci-{SHA_STALE_1}", {t["ref"] for t in after["dinds"]["prod_dind"]["tags"]})

    def test_09_builder_prune_keep_storage_fallback(self) -> None:
        """场景 5b：旧版 Docker 不支持 --keep-storage 时自动降级为 --filter until=24h。"""
        state = self._base_state(disk_avail_gb=25, buildkit_cache_gb=4)
        state["builder_prune_mode"] = "unsupported_keep_storage"
        proc, after = self._run_release(SHA_NEW, state)
        stderr = proc.stderr.decode("utf-8", errors="replace")
        self.assertEqual(proc.returncode, 0, stderr)
        self.assertIn("falling back to --filter until=24h", stderr)
        self.assertEqual(after["buildkit_cache_kb"], 0)
        builder_cmds = [c["args"] for c in after["commands"] if c["args"][:2] == ["builder", "prune"]]
        self.assertTrue(any("--keep-storage=4GB" in cmd for cmd in builder_cmds))
        self.assertTrue(any("until=24h" in cmd for cmd in builder_cmds))

    def test_10_auto_prune_disabled_and_keep_releases_clamped(self) -> None:
        """场景 5c & 5d：I3_CI_AUTO_PRUNE=0 跳过发布后滚动清理；I3_CI_KEEP_RELEASES=1 自动钳制为 2。"""
        state = self._base_state(disk_avail_gb=25, buildkit_cache_gb=3)
        proc, after = self._run_release(
            SHA_NEW,
            state,
            extra_env={"I3_CI_AUTO_PRUNE": "0", "I3_CI_KEEP_RELEASES": "1"},
        )
        stdout = proc.stdout.decode("utf-8", errors="replace")
        stderr = proc.stderr.decode("utf-8", errors="replace")
        self.assertEqual(proc.returncode, 0, stderr)
        self.assertIn("clamping to 2", stderr)
        self.assertIn("I3_CI_AUTO_PRUNE=0; skipping post-release rolling prune", stdout)
        # 过期旧镜像未被清理，而本次临时单测与构建标签仍已清理
        host_refs = {t["ref"] for t in after["host"]["tags"]}
        self.assertIn(f"i3-composer:{SHA_STALE_1[:12]}", host_refs)
        self.assertNotIn(f"i3-composer-go-test:ci-{SHA_NEW}", host_refs)
        self.assertNotIn(f"i3-composer:ci-{SHA_NEW}", host_refs)

    def test_11_untagged_toolchain_ids_protected_on_both_host_and_dind(self) -> None:
        """实机红线：宿主机与 DinD 内无容器引用且无 repo:tag 的工具链 sha256 ID（来自 runtime.env 与新旧 sandbox.env）必须 100% 存活。"""
        state = self._base_state(disk_avail_gb=25, buildkit_cache_gb=2)
        rt_go_id = sha256_id("runtime-untagged-backlog-go-image")
        rt_node_id = sha256_id("runtime-untagged-delivery-node-image")
        (self.srv / "runtime.env").write_text(
            "VITE_DOCMOST_URL=http://127.0.0.1:3080/\n"
            f"BACKLOG_TEST_GO_IMAGE={rt_go_id}\n"
            f"DELIVERY_TEST_NODE_IMAGE={rt_node_id}\n",
            encoding="utf-8",
        )
        # 在宿主机和 DinD 同时放入无 tag 且无容器引用的工具链 ID，外加宿主机一个未受保护悬空镜像
        for daemon in (state["host"], state["dinds"]["prod_dind"]):
            daemon["images"][rt_go_id] = {"layers": ["l-rt-go"], "size_kb": 1024 * 1024}
            daemon["images"][rt_node_id] = {"layers": ["l-rt-node"], "size_kb": 1024 * 1024}

        proc, after = self._run_release(SHA_NEW, state)
        self.assertEqual(proc.returncode, 0, proc.stderr.decode("utf-8", errors="replace"))

        # 受保护的无 tag 工具链 ID 在宿主机和 DinD 均 100% 存活
        for name, daemon in (("host", after["host"]), ("prod_dind", after["dinds"]["prod_dind"])):
            self.assertIn(rt_go_id, daemon["images"], f"{name} 必须保留无 tag BACKLOG_TEST_GO_IMAGE")
            self.assertIn(rt_node_id, daemon["images"], f"{name} 必须保留无 tag DELIVERY_TEST_NODE_IMAGE")
        self.assertIn(self.prev_go_toolchain_id, after["dinds"]["prod_dind"]["images"])
        self.assertIn(self.prev_node_toolchain_id, after["dinds"]["prod_dind"]["images"])
        # 宿主机未受保护的悬空镜像与 DinD 过期 i3-composer:* 仍被精准回收
        self.assertNotIn(sha256_id("host-dangling-unprotected"), after["host"]["images"])
        self.assertNotIn(f"i3-composer:ci-{SHA_STALE_1}", {t["ref"] for t in after["dinds"]["prod_dind"]["tags"]})

    def test_12_docker_root_dir_unreachable_falls_back_to_root_fs(self) -> None:
        """DockerRootDir 不可访问时自动回退到 / 分区执行 df -Pk 预检。"""
        state = self._base_state(disk_avail_gb=25, buildkit_cache_gb=0)
        state["df_fail_docker_root"] = True
        proc, _ = self._run_release(SHA_VERIFY, state, verify=True)
        stdout = proc.stdout.decode("utf-8", errors="replace")
        self.assertEqual(proc.returncode, 0, proc.stderr.decode("utf-8", errors="replace"))
        self.assertIn("preflight-before target=/ avail=25.00GiB", stdout)

    def test_13_preflight_and_cleanup_isolate_stdin_tar_stream(self) -> None:
        """复审加固 1：preflight_disk_check 与 EXIT cleanup 均隔离 </dev/null，子命令试读 stdin 绝不吞噬 git archive 二进制 tar 流。"""
        # 1) 低磁盘触发预清理后恢复并正常解包构建发布
        state = self._base_state(disk_avail_gb=4, buildkit_cache_gb=5)
        state["probe_stdin"] = True
        proc, after = self._run_release(SHA_NEW, state, extra_env={"I3_CI_MIN_FREE_GB": "10"})
        self.assertEqual(proc.returncode, 0, proc.stderr.decode("utf-8", errors="replace"))
        self.assertEqual(after.get("stdin_leaks", []), [], f"preflight/cleanup 期间存在 stdin 泄漏: {after.get('stdin_leaks')}")
        self.assertIn(f"Release {SHA_NEW} deployed and healthy", proc.stdout.decode("utf-8", errors="replace"))

        # 2) Fail-Fast 场景：在 cat > archive 尚未消费 fd 0 时即触发 EXIT cleanup，同样不能读取 tar 流
        state_ff = self._base_state(disk_avail_gb=1, buildkit_cache_gb=0)
        state_ff["probe_stdin"] = True
        state_ff["host"]["tags"] = [t for t in state_ff["host"]["tags"] if SHA_STALE_1[:12] not in t["ref"] and SHA_STALE_2[:12] not in t["ref"]]
        for stale in (sha256_id("app:stale-1"), sha256_id("app:stale-2"), sha256_id("go-test:stale"), sha256_id("host-dangling-unprotected")):
            state_ff["host"]["images"].pop(stale, None)
        state_ff["dinds"]["prod_dind"]["tags"] = [t for t in state_ff["dinds"]["prod_dind"]["tags"] if SHA_STALE_1 not in t["ref"] and SHA_STALE_2 not in t["ref"]]
        for stale in (sha256_id("dind:stale-1"), sha256_id("dind:stale-2")):
            state_ff["dinds"]["prod_dind"]["images"].pop(stale, None)
        proc_ff, after_ff = self._run_release(SHA_NEW, state_ff, extra_env={"I3_CI_MIN_FREE_GB": "10"})
        self.assertNotEqual(proc_ff.returncode, 0)
        self.assertEqual(after_ff.get("stdin_leaks", []), [], f"Fail-Fast 退出清理期间存在 stdin 泄漏: {after_ff.get('stdin_leaks')}")

    def test_14_rollback_dind_cleanup_protects_pointer_sha_without_sandbox_env(self) -> None:
        """复审加固 2：指针目录缺少 sandbox.env 时，cleanup_unpromoted_dind_candidate 仍按 SHA/REF 保护 DinD 内当前/上一版镜像 ID。"""
        # 删除上一版发布目录中的 sandbox.env，模拟旧目录尚无 sandbox.env 的场景
        (self.prev_dir / "sandbox.env").unlink()
        state = self._base_state(disk_avail_gb=25, buildkit_cache_gb=2)
        # 构造宿主机 previous_image 与 DinD 内 i3-composer:ci-<SHA_PREV> 具有不同 ID，且本次候选镜像恰好命中 DinD 内上一版 ID
        dind_only_prev_id = sha256_id("dind-only-prev-id-without-sandbox-env")
        state["dinds"]["prod_dind"]["images"][dind_only_prev_id] = {"layers": [f"layer-{dind_only_prev_id[:16]}"], "size_kb": 2 * 1024 * 1024}
        state["dinds"]["prod_dind"]["tags"] = [
            {"ref": f"i3-composer:ci-{SHA_PREV}", "id": dind_only_prev_id}
            if t["ref"] == f"i3-composer:ci-{SHA_PREV}"
            else t
            for t in state["dinds"]["prod_dind"]["tags"]
        ]
        state["forced_build_app_id"] = dind_only_prev_id
        state["fail_health_for_ref"] = f"i3-composer:{SHA_NEW[:12]}"

        proc, after = self._run_release(SHA_NEW, state)
        self.assertNotEqual(proc.returncode, 0)
        dind_ids = set(after["dinds"]["prod_dind"]["images"].keys())
        dind_refs = {t["ref"] for t in after["dinds"]["prod_dind"]["tags"]}
        self.assertIn(dind_only_prev_id, dind_ids, "缺少 sandbox.env 时必须按 SHA/REF 保护 DinD 内上一版镜像 ID")
        self.assertIn(f"i3-composer:ci-{SHA_PREV}", dind_refs)
        self.assertIn(f"i3-composer:ci-{SHA_NEW}", dind_refs, "当候选镜像 ID 与受保护 SHA 镜像 ID 相同时不应误删")


if __name__ == "__main__":
    unittest.main(verbosity=2)

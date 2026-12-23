#!/usr/bin/env python3
"""Validate the GinCode EBC scope and complexity profile against an AD contract.

Usage:
  python3 scripts/validate_gincode.py contract.json gincode-profile.json [schema.json]

The script first runs validate_contract.py, then checks the profile's EBC scope,
PBC limit, component ownership/counts, and seven-dimension declaration.
Exit status: 0=pass, 1=block, 2=confirm/review.
"""
from __future__ import annotations

import argparse
import json
import subprocess
import sys
from collections import Counter
from pathlib import Path

MAX_PBCS = 5
PREFERRED_COMPONENTS = 4
MAX_COMPONENTS = 9
DIMENSIONS = ("G", "i", "n", "C", "o", "d", "e")
NON_DELIVERY_TYPES = {
    "frontend", "client", "portal", "web", "mobile", "ui", "end", "endpoint",
    "api", "event", "table", "datastore", "database", "db", "middleware", "cache", "mq", "replica",
    "前端", "端", "门户", "页面", "接口", "事件", "数据表", "数据库", "存储", "中间件", "副本",
}


def is_delivery_component(comp: dict) -> bool:
    ctype = str(comp.get("type") or "").strip().lower()
    return ctype not in NON_DELIVERY_TYPES


def evaluate_contract_dimensions(contract: dict) -> dict[str, bool]:
    pbcs = contract.get("pbcs") or []
    comps = [c for c in (contract.get("components") or []) if is_delivery_component(c)]
    apis = contract.get("apis") or []
    api_specs = contract.get("apiSpecs") or []
    aggs = contract.get("aggregates") or []
    has_ns = any((a.get("direction") or "").strip() == "north_south" for a in apis) or any(
        (s.get("direction") or "").strip() == "north_south" for s in api_specs
    )
    has_ew = any((a.get("direction") or "").strip() == "east_west" for a in apis) or any(
        (s.get("direction") or "").strip() == "east_west" for s in api_specs
    )
    has_agg_inv = bool(contract.get("invariants")) or any(bool(a.get("invariants")) for a in aggs)
    has_agg_dev = bool(contract.get("domainEvents")) or any(bool(a.get("domainEvents")) for a in aggs)
    has_events = bool(contract.get("events")) or bool(contract.get("eventSpecs")) or has_agg_dev
    has_sync_async_decision = any((d.get("kind") or "").strip() == "sync_async" for d in (contract.get("decisions") or []))
    interservice_ok = has_ew or (len(pbcs) <= 1 and (has_events or has_sync_async_decision))
    return {
        "G": bool(pbcs) and bool(comps) and bool((contract.get("deployments") or []) or (contract.get("domains") or []) or (contract.get("boundedContexts") or [])),
        "i": interservice_ok,
        "n": has_ns,
        "C": bool(aggs) and (bool(contract.get("concepts")) or has_agg_inv),
        "o": bool((contract.get("systemSequences") or []) or (contract.get("pbcSequences") or []) or (contract.get("activityFlows") or []) or (contract.get("useCases") or [])),
        "d": bool(contract.get("tables")) and bool((contract.get("datastores") or []) or (contract.get("migrations") or [])),
        "e": has_events,
    }


def component_level(count: int) -> str:
    if count == 0 or count > MAX_COMPONENTS:
        return "block"
    if count <= PREFERRED_COMPONENTS:
        return "preferred"
    if count == 5:
        return "review"
    return "confirm"


def issue(code: str, severity: str, path: str, text: str) -> dict[str, str]:
    return {"code": code, "severity": severity, "path": path, "text": text}


def validate_profile(contract: dict, profile: dict) -> tuple[str, list[dict[str, str]], dict]:
    issues: list[dict[str, str]] = []
    pbcs = contract.get("pbcs") or []
    components = contract.get("components") or []
    pbc_ids = [p.get("id", "") for p in pbcs]
    pbc_set = set(pbc_ids)
    ebc = profile.get("ebc") or {}
    scope = profile.get("scope", "project")

    if profile.get("schemaVersion") != "gincode-profile/v1":
        issues.append(issue("GINCODE_PROFILE_VERSION", "block", "schemaVersion", "profile 必须使用 gincode-profile/v1"))
    if scope not in {"project", "enterprise"}:
        issues.append(issue("GINCODE_SCOPE_INVALID", "block", "scope", "scope 只能是 project"))
    elif scope == "enterprise":
        issues.append(issue("GINCODE_SCOPE_UNSUPPORTED", "block", "scope", "一次 AD/AT 运行只生成一个产品级 EBC；企业级多个 EBC 必须拆成多次设计运行"))
    if not ebc.get("id") or not ebc.get("name") or not ebc.get("value"):
        issues.append(issue("EBC_IDENTITY_MISSING", "block", "ebc", "必须说明本次设计所属的 EBC、名称和产品价值"))
    if profile.get("ebcs"):
        issues.append(issue("EBC_PROJECT_MULTIPLE", "block", "ebcs", "一次设计运行只能有一个 EBC；多个产品领域应拆分设计范围"))

    limits = profile.get("limits") or {}
    if limits.get("maxPbcsPerProject", MAX_PBCS) != MAX_PBCS:
        issues.append(issue("GINCODE_LIMIT_MUTATED", "block", "limits.maxPbcsPerProject", "项目 PBC 上限固定为 5，不能由模型自行放宽"))
    if limits.get("maxComponentsPerPbc", MAX_COMPONENTS) != MAX_COMPONENTS:
        issues.append(issue("GINCODE_LIMIT_MUTATED", "block", "limits.maxComponentsPerPbc", "PBC 交付组件上限固定为 9，不能由模型自行放宽"))

    if len(pbcs) > MAX_PBCS:
        issues.append(issue("PBC_LIMIT_EXCEEDED", "block", "pbcs", f"项目有 {len(pbcs)} 个 PBC，超过上限 5"))
    elif len(pbcs) == MAX_PBCS:
        issues.append(issue("PBC_LIMIT_REVIEW", "confirm", "pbcs", "项目使用了 5 个 PBC，必须在 profile 中写边界复核理由"))

    owners = []
    for index, component in enumerate(components):
        if not is_delivery_component(component):
            continue
        owner = component.get("ownerPbcId", "")
        if not owner:
            issues.append(issue("COMPONENT_OWNER_MISSING", "block", f"components[{index}].ownerPbcId", "每个独立交付组件必须有唯一 ownerPbcId"))
        elif owner not in pbc_set:
            issues.append(issue("COMPONENT_OWNER_UNKNOWN", "block", f"components[{index}].ownerPbcId", f"组件归属 {owner} 不存在于 pbcs"))
        owners.append(owner)

    counts = Counter(owners)
    for pbc_id in pbc_ids:
        count = counts.get(pbc_id, 0)
        path = f"components[ownerPbcId={pbc_id}]"
        if count == 0:
            issues.append(issue("PBC_COMPONENT_EMPTY", "block", path, "PBC 没有可独立构建、发布和验收的交付组件"))
        elif count > MAX_COMPONENTS:
            issues.append(issue("COMPONENT_LIMIT_EXCEEDED", "block", path, f"PBC 有 {count} 个独立交付组件，超过上限 9"))
        elif count >= 6:
            issues.append(issue("COMPONENT_COUNT_CONFIRM", "confirm", path, f"PBC 有 {count} 个组件，必须说明独立发布与验收的必要性"))
        elif count == 5:
            issues.append(issue("COMPONENT_COUNT_REVIEW", "confirm", path, "PBC 有 5 个组件，必须复核是否能由现有组件承接"))

    profile_counts = profile.get("counts") or {}
    expected_counts = profile_counts.get("componentsByPbc")
    actual_counts = {k: counts[k] for k in sorted(pbc_set)}
    if expected_counts != actual_counts:
        issues.append(issue("GINCODE_COUNT_MISMATCH", "block", "counts.componentsByPbc", f"profile={expected_counts}，contract={actual_counts}"))
    if profile_counts.get("pbcs") != len(pbcs):
        issues.append(issue("GINCODE_COUNT_MISMATCH", "block", "counts.pbcs", f"profile={profile_counts.get('pbcs')}，contract={len(pbcs)}"))

    dimensions = profile.get("dimensions") or {}
    actual_dims = evaluate_contract_dimensions(contract)
    missing_dims = [d for d in DIMENSIONS if dimensions.get(d) is not True]
    if missing_dims:
        issues.append(issue("GINCODE_DIMENSION_MISSING", "block", "dimensions", "缺少 GinCode 维度：" + ", ".join(missing_dims)))
    for d in DIMENSIONS:
        if dimensions.get(d) is True and not actual_dims.get(d, False):
            issues.append(issue("GINCODE_DIMENSION_UNBACKED", "block", f"dimensions.{d}", f"profile 声明维度 {d} 已覆盖，但 AD 契约缺少该维度的真实设计对象"))

    pbc_checks = {x.get("pbcId"): x for x in (profile.get("pbcChecks") or [])}
    for pbc_id in pbc_ids:
        if pbc_id not in pbc_checks:
            issues.append(issue("GINCODE_PBC_CHECK_MISSING", "block", "pbcChecks", f"PBC {pbc_id} 没有拆分理由与交付组件检查"))
            continue
        check = pbc_checks[pbc_id]
        if check.get("componentCount") != actual_counts[pbc_id]:
            issues.append(issue("GINCODE_COUNT_MISMATCH", "block", f"pbcChecks[{pbc_id}].componentCount", "PBC 检查中的组件数与契约不一致"))
        if not check.get("rationale"):
            issues.append(issue("GINCODE_PBC_CHECK_INCOMPLETE", "block", f"pbcChecks[{pbc_id}].rationale", "PBC 检查必须说明为什么保持当前边界和组件数量"))
        level = check.get("level")
        if level not in {"preferred", "review", "confirm", "block"}:
            issues.append(issue("GINCODE_PBC_CHECK_INCOMPLETE", "block", f"pbcChecks[{pbc_id}].level", "PBC 检查 level 必须是 preferred、review、confirm 或 block"))
        elif level != component_level(actual_counts[pbc_id]):
            issues.append(issue("GINCODE_PBC_CHECK_INCOMPLETE", "block", f"pbcChecks[{pbc_id}].level", f"PBC 有 {actual_counts[pbc_id]} 个组件时 level 应为 {component_level(actual_counts[pbc_id])}"))

    has_block = any(x["severity"] == "block" for x in issues)
    has_confirm = any(x["severity"] == "confirm" for x in issues)
    status = "block" if has_block else "confirm" if has_confirm else "pass"
    summary = {"ebc": ebc.get("id", ""), "scope": scope, "pbcs": len(pbcs), "componentsByPbc": actual_counts, "dimensions": {d: dimensions.get(d) is True for d in DIMENSIONS}, "actualDimensions": actual_dims}
    return status, issues, summary


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("contract")
    parser.add_argument("profile")
    parser.add_argument("schema", nargs="?", default=None)
    parser.add_argument("--allow-confirm", action="store_true", help="review/confirm issues do not fail the command")
    args = parser.parse_args()
    root = Path(__file__).resolve().parent
    validator = root / "validate_contract.py"
    cmd = [sys.executable, str(validator), args.contract]
    if args.schema:
        cmd.append(args.schema)
    structural = subprocess.run(cmd, capture_output=True, text=True)
    if structural.returncode != 0:
        print(structural.stdout, end="")
        print(structural.stderr, end="", file=sys.stderr)
        print(json.dumps({"status": "block", "issues": [issue("AD_CONTRACT_INVALID", "block", "contract", "AD 契约未通过 schema 校验")]}, ensure_ascii=False, sort_keys=True))
        return 1
    try:
        contract = json.loads(Path(args.contract).read_text(encoding="utf-8"))
        profile = json.loads(Path(args.profile).read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError) as exc:
        print(json.dumps({"status": "block", "issues": [issue("GINCODE_INPUT_INVALID", "block", "input", str(exc))]}, ensure_ascii=False, sort_keys=True))
        return 1
    status, issues, summary = validate_profile(contract, profile)
    result = {"status": status, "summary": summary, "issues": issues}
    print(json.dumps(result, ensure_ascii=False, indent=2, sort_keys=True))
    if status == "block":
        return 1
    if status == "confirm" and not args.allow_confirm:
        return 2
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

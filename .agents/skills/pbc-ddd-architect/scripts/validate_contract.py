#!/usr/bin/env python3
"""按 AD 设计 Schema 校验一份契约 JSON（技能独立执行时的最后一步）。

只用标准库：schema 里用到的关键字只有 type / properties / items / required /
enum / additionalProperties / $ref / pattern / minimum / maximum，够用。

用法：
  python3 -I scripts/validate_contract.py <契约.json> [schema.json]

schema 缺省时依次找：$SKILL_DIR/references/ad-design-model-v2.schema.json、
当前目录 docs/ad-design-model-v2.schema.json。找不到就报错退出，不静默放过。

退出码：0 = 结构通过；1 = 有结构错误；2 = 用法或文件问题。
"""

import json
import os
import re
import sys

TYPES = {
    "object": dict,
    "array": list,
    "string": str,
    "boolean": bool,
    "integer": int,
    "number": (int, float),
}


def resolve(root, ref):
    if not ref.startswith("#/"):
        raise ValueError("只支持本地 $ref：" + ref)
    node = root
    for part in ref[2:].split("/"):
        node = node[part.replace("~1", "/").replace("~0", "~")]
    return node


def check(root, schema, value, path, errors):
    if "$ref" in schema:
        check(root, resolve(root, schema["$ref"]), value, path, errors)
        return
    want = schema.get("type")
    if want:
        allowed = TYPES[want]
        # bool 是 int 的子类：integer 不接受 True/False。
        if want in ("integer", "number") and isinstance(value, bool):
            errors.append(path + "：应为 " + want + "，实际是布尔")
            return
        if not isinstance(value, allowed):
            errors.append(path + "：应为 " + want + "，实际是 " + type(value).__name__)
            return
    if "enum" in schema and value not in schema["enum"]:
        errors.append(path + "：取值 " + repr(value) + " 不在枚举 " + repr(schema["enum"]) + " 内")
    if "pattern" in schema and isinstance(value, str):
        if not re.search(schema["pattern"], value):
            errors.append(path + "：值 " + repr(value) + " 不符合 " + schema["pattern"])
    if "minimum" in schema and isinstance(value, (int, float)) and not isinstance(value, bool):
        if value < schema["minimum"]:
            errors.append(path + "：小于最小值 " + str(schema["minimum"]))
    if "maximum" in schema and isinstance(value, (int, float)) and not isinstance(value, bool):
        if value > schema["maximum"]:
            errors.append(path + "：大于最大值 " + str(schema["maximum"]))
    if isinstance(value, dict):
        props = schema.get("properties", {})
        for key in schema.get("required", []):
            if key not in value:
                errors.append(path + "：缺少必填字段 " + key)
        if schema.get("additionalProperties") is False:
            for key in value:
                if key not in props:
                    errors.append(path + "：多出字段 " + key)
        for key, sub in props.items():
            if key in value:
                check(root, sub, value[key], path + "." + key, errors)
    if isinstance(value, list) and "items" in schema:
        for i, item in enumerate(value):
            check(root, schema["items"], item, path + "[" + str(i) + "]", errors)


def find_schema(argv):
    if len(argv) > 2:
        return argv[2]
    here = os.path.dirname(os.path.abspath(__file__))
    skill = os.path.dirname(here)
    candidates = [
        os.path.join(skill, "references", "ad-design-model-v2.schema.json"),
        os.path.join(os.getcwd(), "docs", "ad-design-model-v2.schema.json"),
    ]
    for c in candidates:
        if os.path.isfile(c):
            return c
    return ""


def main(argv):
    if len(argv) < 2 or len(argv) > 3:
        print(__doc__.strip(), file=sys.stderr)
        return 2
    schema_path = find_schema(argv)
    if not schema_path:
        print("找不到 schema：把 docs/ad-design-model-v2.schema.json 作为第二个参数传入", file=sys.stderr)
        return 2
    with open(schema_path, encoding="utf-8") as f:
        schema = json.load(f)
    with open(argv[1], encoding="utf-8") as f:
        contract = json.load(f)
    errors = []
    check(schema, schema, contract, "$", errors)
    if errors:
        for e in errors:
            print(e)
        print("结构错误 %d 处（schema：%s）" % (len(errors), schema_path))
        return 1
    print("结构通过（schema：%s）" % schema_path)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))

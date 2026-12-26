#!/usr/bin/env python3
"""Static coverage and consistency audit for the k9w Helm chart.

Verifies that:
  1. Every key in deploy/helm/k9w/values.yaml is present in values.schema.json
     with a compatible type/enum/bounds/pattern, and every schema key maps to
     values.yaml (or an explicitly listed deprecated/Helm-standard/K8s entry).
  2. Every regex in values.schema.json is valid ECMA-262 and Python syntax, and
     object schemas use additionalProperties: false except open K8s objects.
  3. Every key in values.yaml is referenced by at least one chart template.
  4. Every key in values.yaml is documented in docs/deploy.md (## Values table)
     with the right default, and every entry in deploy/helm/k9w/README.md
     (## Main values) exists in values.yaml with the right default.
  5. Every K9W_* / POD_* env var emitted by templates is read by internal/config
     (or cmd/k9w/uninstall.go), every `k9w serve` flag is mapped or in the
     explicit deliberately-unmapped list, and Helm defaults match Go defaults.
  6. Chart state Secret list (k9w.secretNames) and RBAC rules (history, pulses)
     stay in sync with Go source definitions.

Called from hack/helm-lint.sh. Requires only Python 3 stdlib (+ PyYAML if
installed; otherwise falls back to `go` using the repo's sigs.k8s.io/yaml).
"""
from __future__ import annotations

import glob
import json
import os
import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
CHART = ROOT / "deploy" / "helm" / "k9w"

errors: list[str] = []


def err(msg: str) -> None:
    errors.append(msg)
    print(f"FAIL  audit   {msg}", file=sys.stderr)


def load_yaml(path: Path):
    try:
        import yaml  # type: ignore
        with path.open("r", encoding="utf-8") as f:
            return yaml.safe_load(f)
    except ImportError:
        # Fallback using the repository's own sigs.k8s.io/yaml dependency.
        code = (
            'package main\n'
            'import ("fmt"; "os"; "sigs.k8s.io/yaml")\n'
            'func main() {\n'
            '  b, err := os.ReadFile(os.Args[1])\n'
            '  if err != nil { panic(err) }\n'
            '  j, err := yaml.YAMLToJSON(b)\n'
            '  if err != nil { panic(err) }\n'
            '  fmt.Print(string(j))\n'
            '}\n'
        )
        import tempfile
        with tempfile.TemporaryDirectory() as td:
            p = Path(td) / "y2j.go"
            p.write_text(code, encoding="utf-8")
            out = subprocess.check_output(["go", "run", str(p), str(path)], cwd=str(ROOT))
            return json.loads(out.decode("utf-8"))


def resolve_ref(node: dict, root: dict) -> dict:
    if isinstance(node, dict) and "$ref" in node:
        ref = node["$ref"]
        if not ref.startswith("#/definitions/"):
            raise ValueError(f"unsupported $ref: {ref}")
        return root["definitions"][ref.split("/")[-1]]
    return node


def walk_values_leaves(obj, prefix: str = "") -> dict[str, object]:
    out: dict[str, object] = {}
    if isinstance(obj, dict):
        if not obj:
            if prefix:
                out[prefix] = obj
            return out
        for k, v in obj.items():
            p = f"{prefix}.{k}" if prefix else str(k)
            if isinstance(v, dict) and v:
                out.update(walk_values_leaves(v, p))
            else:
                out[p] = v
    return out


def walk_values_nodes(obj, prefix: str = "") -> set[str]:
    out: set[str] = set()
    if isinstance(obj, dict):
        for k, v in obj.items():
            p = f"{prefix}.{k}" if prefix else str(k)
            out.add(p)
            if isinstance(v, dict):
                out |= walk_values_nodes(v, p)
    return out


def walk_schema(node: dict, root: dict, prefix: str = "", out: dict | None = None, open_objs: list | None = None):
    if out is None:
        out = {}
    if open_objs is None:
        open_objs = []
    node = resolve_ref(node, root)
    if not isinstance(node, dict):
        return out, open_objs
    t = node.get("type")
    is_obj = (t == "object") or (isinstance(t, list) and "object" in t) or ("properties" in node)
    if is_obj and "properties" in node:
        if node.get("additionalProperties") is not False:
            open_objs.append(prefix or "<root>")
        for k, v in node["properties"].items():
            p = f"{prefix}.{k}" if prefix else k
            v_res = resolve_ref(v, root)
            out[p] = v_res
            walk_schema(v_res, root, p, out, open_objs)
    if is_obj and isinstance(node.get("additionalProperties"), dict):
        ap = resolve_ref(node["additionalProperties"], root)
        walk_schema(ap, root, f"{prefix}.*" if prefix else "*", out, open_objs)
    if "items" in node and isinstance(node["items"], dict):
        it = resolve_ref(node["items"], root)
        walk_schema(it, root, f"{prefix}[]", out, open_objs)
        for sub in it.get("anyOf", []):
            walk_schema(sub, root, f"{prefix}[]", out, open_objs)
    return out, open_objs


def check_value_matches_schema(path: str, val, sch: dict, root: dict) -> None:
    sch = resolve_ref(sch, root)
    if "const" in sch and val != sch["const"]:
        err(f"values.yaml {path}={val!r} does not match schema const {sch['const']!r}")
    if "enum" in sch and val not in sch["enum"]:
        err(f"values.yaml {path}={val!r} not in schema enum {sch['enum']!r}")
    if "type" in sch:
        types = sch["type"] if isinstance(sch["type"], list) else [sch["type"]]
        py_ok = False
        for t in types:
            if t == "boolean" and isinstance(val, bool):
                py_ok = True
            elif t == "integer" and isinstance(val, int) and not isinstance(val, bool):
                py_ok = True
            elif t == "number" and isinstance(val, (int, float)) and not isinstance(val, bool):
                py_ok = True
            elif t == "string" and isinstance(val, str):
                py_ok = True
            elif t == "array" and isinstance(val, list):
                py_ok = True
            elif t == "object" and isinstance(val, dict):
                py_ok = True
            elif t == "null" and val is None:
                py_ok = True
        if not py_ok:
            err(f"values.yaml {path}={val!r} has wrong type for schema type={sch['type']!r}")
    if isinstance(val, (int, float)) and not isinstance(val, bool):
        if "minimum" in sch and val < sch["minimum"]:
            err(f"values.yaml {path}={val} < schema minimum {sch['minimum']}")
        if "maximum" in sch and val > sch["maximum"]:
            err(f"values.yaml {path}={val} > schema maximum {sch['maximum']}")
    if isinstance(val, str):
        if "minLength" in sch and len(val) < sch["minLength"]:
            err(f"values.yaml {path}={val!r} shorter than minLength {sch['minLength']}")
        if "maxLength" in sch and len(val) > sch["maxLength"]:
            err(f"values.yaml {path}={val!r} longer than maxLength {sch['maxLength']}")
        if "pattern" in sch and not re.search(sch["pattern"], val):
            err(f"values.yaml {path}={val!r} does not match schema pattern {sch['pattern']!r}")
        if "not" in sch and isinstance(sch["not"], dict) and "pattern" in sch["not"]:
            if re.search(sch["not"]["pattern"], val):
                err(f"values.yaml {path}={val!r} matches forbidden pattern {sch['not']['pattern']!r}")


def check_regexes(obj, path: str = "") -> None:
    if isinstance(obj, dict):
        if "pattern" in obj:
            pat = obj["pattern"]
            # Inline mode flags like (?i) are invalid in JSON Schema ECMA-262 regexes.
            if re.search(r'\(\?[imsuxaL-]+\)', pat):
                err(f"values.schema.json {path}.pattern uses non-ECMA-262 inline flag: {pat!r}")
            try:
                re.compile(pat)
            except re.error as e:
                err(f"values.schema.json {path}.pattern invalid regex {pat!r}: {e}")
        for k, v in obj.items():
            check_regexes(v, f"{path}.{k}" if path else k)
    elif isinstance(obj, list):
        for i, v in enumerate(obj):
            check_regexes(v, f"{path}[{i}]")


def extract_go_flags() -> list[dict]:
    flags = []
    cfg_files = sorted(
        f for f in glob.glob(str(ROOT / "internal" / "config" / "*.go"))
        if not f.endswith("_test.go")
    )
    pat = re.compile(r'\bfs\.(String|Bool|Int|Int64|Duration|StringVar|BoolVar|IntVar|Int64Var|DurationVar|Var)\(')
    for cf in cfg_files:
        txt = Path(cf).read_text(encoding="utf-8")
        for m in pat.finditer(txt):
            kind = m.group(1)
            i = m.end()
            depth = 1
            in_str = None
            esc = False
            while i < len(txt) and depth > 0:
                ch = txt[i]
                if in_str:
                    if esc:
                        esc = False
                    elif ch == "\\" and in_str == '"':
                        esc = True
                    elif ch == in_str:
                        in_str = None
                else:
                    if ch in ('"', '`'):
                        in_str = ch
                    elif ch == "(":
                        depth += 1
                    elif ch == ")":
                        depth -= 1
                i += 1
            body = txt[m.end():i - 1]
            args, cur, d, in_s, esc = [], [], 0, None, False
            for ch in body:
                if in_s:
                    cur.append(ch)
                    if esc:
                        esc = False
                    elif ch == "\\" and in_s == '"':
                        esc = True
                    elif ch == in_s:
                        in_s = None
                else:
                    if ch in ('"', '`'):
                        in_s = ch
                        cur.append(ch)
                    elif ch in "({[":
                        d += 1
                        cur.append(ch)
                    elif ch in ")}]":
                        d -= 1
                        cur.append(ch)
                    elif ch == "," and d == 0:
                        args.append("".join(cur).strip())
                        cur = []
                    else:
                        cur.append(ch)
            if cur:
                args.append("".join(cur).strip())
            if kind == "Var":
                fname, usage = args[1].strip('"'), args[2]
            elif kind.endswith("Var"):
                fname, usage = args[1].strip('"'), args[3]
            else:
                fname, usage = args[0].strip('"'), args[2]
            # Some flags are registered in a loop over a table of name/env
            # pairs. Audit each pair just as a literal flag registration.
            selector = re.fullmatch(r'(\w+)\.flag', fname)
            if selector and f"{selector[1]}.env" in usage:
                pairs = re.findall(r'^\s*\{\s*"([a-z][a-z0-9-]*)",\s*"(K9W_[A-Z0-9_]+)",', txt, re.M)
                if pairs:
                    for flag, env in pairs:
                        flags.append({"flag": flag, "envs": [env], "file": os.path.basename(cf)})
                    continue
            envs = sorted(set(re.findall(r'K9W_[A-Z0-9_]+', usage)))
            flags.append({"flag": fname, "envs": envs, "file": os.path.basename(cf)})
    return flags


def parse_md_table(path: Path, heading: str) -> list[tuple[int, str, str]]:
    lines = path.read_text(encoding="utf-8").splitlines()
    in_sec = False
    rows: list[tuple[int, str, str]] = []
    for idx, line in enumerate(lines, 1):
        if line.strip() == heading:
            in_sec = True
            continue
        if in_sec:
            if line.startswith("|"):
                cols = [c.strip() for c in line.strip("|").split("|")]
                if len(cols) >= 2:
                    rows.append((idx, cols[0], cols[1]))
            elif rows:
                break
    return rows[2:]  # skip header + separator


def expand_table_keys(val_col: str, top_keys: set[str]) -> list[str]:
    tokens = re.findall(r'`([^`]+)`', val_col)
    expanded: list[str] = []
    prefix = ""
    for t in tokens:
        t_clean = t.lstrip(".")
        if "." in t_clean:
            parts = t_clean.split(".")
            if not expanded or parts[0] in top_keys or parts[0] == "persistence":
                prefix = ".".join(parts[:-1])
                expanded.append(t_clean)
            elif prefix:
                expanded.append(f"{prefix}.{t_clean}")
            else:
                expanded.append(t_clean)
        else:
            if t_clean in top_keys:
                prefix = ""
                expanded.append(t_clean)
            elif prefix:
                expanded.append(f"{prefix}.{t_clean}")
            else:
                expanded.append(t_clean)
    return expanded


def norm_doc_default(val) -> list[str]:
    """Return acceptable string representations for a YAML default in docs."""
    if isinstance(val, bool):
        return [str(val).lower()]
    if isinstance(val, int):
        return [str(val)]
    if val == "":
        return ['""', "empty", "appVersion"]
    if val == []:
        return ["[]", "empty"]
    if val == {}:
        return ["{}", "empty"]
    if isinstance(val, list):
        if all(isinstance(x, (str, int)) for x in val):
            inner = ", ".join(str(x) for x in val)
            return [f"[{inner}]"]
        return [str(val)]
    return [str(val)]


def get_by_path(obj, path: str):
    cur = obj
    for part in path.split("."):
        if isinstance(cur, dict) and part in cur:
            cur = cur[part]
        else:
            return None, False
    return cur, True


def main() -> int:
    values = load_yaml(CHART / "values.yaml")
    schema = json.loads((CHART / "values.schema.json").read_text(encoding="utf-8"))
    val_leaves = walk_values_leaves(values)
    val_nodes = walk_values_nodes(values)
    schema_paths, open_objs = walk_schema(schema, schema)

    # 1. Regex validity and additionalProperties discipline
    check_regexes(schema)
    allowed_open_objs = {
        "extraEnv[]",
        "ai.env[]",
        "podSecurityContext",
        "podSecurityContext.seccompProfile",
        "securityContext",
        "securityContext.capabilities",
    }
    for o in sorted(set(open_objs) - allowed_open_objs):
        err(f"values.schema.json object {o!r} has properties without additionalProperties: false")

    # 2. values.yaml leaves -> values.schema.json
    # Dynamic-key maps whose children are checked by parent additionalProperties:
    dynamic_map_parents = {"rbac.defaultBindings", "resources.requests", "resources.limits",
                           "trafficMap.obi.resources.requests", "trafficMap.obi.resources.limits",
                           "security.scanner.resources.requests", "security.scanner.resources.limits"}
    for p, v in sorted(val_leaves.items()):
        parent = ".".join(p.split(".")[:-1])
        if p in schema_paths:
            check_value_matches_schema(p, v, schema_paths[p], schema)
        elif parent in dynamic_map_parents and parent in schema_paths:
            psch = resolve_ref(schema_paths[parent], schema)
            if isinstance(psch.get("additionalProperties"), dict):
                check_value_matches_schema(p, v, psch["additionalProperties"], schema)
        else:
            err(f"values.yaml key {p!r} is missing from values.schema.json")

    # 3. values.schema.json static keys -> values.yaml (no orphan schema entries)
    allowed_schema_only_prefixes = (
        "global",
        "persistence",              # deprecated legacy audit/data volume
        "ai.metrics",               # deprecated legacy Prometheus source
        "ai.config.",               # optional subfields of empty ai.config: {}
        "alerts.mattermost",        # deprecated alias for alerts.mattermostCompatible
        "networkPolicy.prometheus", # deprecated legacy Prometheus egress
        "networkPolicy.mattermost", # deprecated alias for networkPolicy.mattermostCompatible
        "resources.claims",         # optional K8s DRA field
        "securityContext.capabilities.add",
        "securityContext.runAsNonRoot",
        "securityContext.runAsUser",
        "strategy.",                # optional subfields of empty strategy: {}
    )
    for p in sorted(schema_paths):
        if "[]" in p or ".*" in p:
            continue
        if p in val_nodes:
            continue
        if any(p == pre or p.startswith(pre + ".") or (pre.endswith(".") and p.startswith(pre)) for pre in allowed_schema_only_prefixes):
            continue
        err(f"values.schema.json has orphan entry {p!r} not in values.yaml")

    # 4. values.yaml leaves -> templates usage
    tpl_dir = CHART / "templates"
    tpl_texts = {p.name: p.read_text(encoding="utf-8") for p in sorted(tpl_dir.iterdir()) if p.is_file()}
    all_tpl = "\n".join(tpl_texts.values())
    # Parent objects passed wholesale to Kubernetes manifests via toYaml:
    wholesale_parents = {"podSecurityContext", "securityContext", "resources", "rbac.defaultBindings"}
    for p in sorted(val_leaves):
        parts = p.split(".")
        if any(".".join(parts[:i]) in wholesale_parents for i in range(1, len(parts))):
            continue
        leaf = parts[-1]
        if leaf not in all_tpl:
            err(f"values.yaml key {p!r} (token {leaf!r}) does not appear in any chart template")

    # 5. Env vars emitted by templates <-> internal/config flags
    tpl_envs: dict[str, set[str]] = {}
    for name, txt in tpl_texts.items():
        for m in re.finditer(r'name:\s*(K9W_[A-Z0-9_]+|POD_[A-Z0-9_]+)', txt):
            tpl_envs.setdefault(m.group(1), set()).add(name)

    cfg_files = [
        Path(f) for f in sorted(glob.glob(str(ROOT / "internal" / "config" / "*.go")))
        if not f.endswith("_test.go")
    ]
    cfg_envs: set[str] = set()
    for cf in cfg_files:
        txt = cf.read_text(encoding="utf-8")
        for m in re.finditer(r'"(K9W_[A-Z0-9_]+|POD_[A-Z0-9_]+)"', txt):
            cfg_envs.add(m.group(1))

    for e in sorted(tpl_envs):
        if e not in cfg_envs:
            err(f"template emits unknown env var {e} (in {sorted(tpl_envs[e])}) not read by internal/config")

    deliberately_unmapped_flags = {
        "dev-kubeconfig",           # dev mode only (local kubeconfig, loopback, no login)
        "kubeconfig",               # local mode only (outside cluster)
        "context",                  # dev/local kubeconfig context only
        "users-file",               # local mode file-backed user store only
        "ignore-settings",          # local mode settings.json override only
        "require-2fa",              # removed flag (kept only to refuse =false)
        "volume-stats-token-file",  # local alternative to K9W_VOLUME_STATS_SERVICE_ACCOUNT
        "backup-enabled",           # controlled by backup.objectStorage.enabled in Helm
    }
    go_flags = extract_go_flags()
    actual_flag_names = {f["flag"] for f in go_flags}
    for fl in go_flags:
        name = fl["flag"]
        envs = fl["envs"]
        expected = "K9W_" + name.upper().replace("-", "_")
        mapped = any(e in tpl_envs for e in envs) or (expected in tpl_envs)
        if not mapped and name not in deliberately_unmapped_flags:
            err(f"k9w serve flag --{name} ({fl['file']}, env {envs}) is not mapped in Helm templates or deliberately_unmapped_flags")
        if mapped and name in deliberately_unmapped_flags:
            err(f"k9w serve flag --{name} is mapped in Helm templates; remove it from deliberately_unmapped_flags")

    # 6. docs/deploy.md ## Values table coverage & default consistency
    deploy_rows = parse_md_table(ROOT / "docs" / "deploy.md", "## Values")
    top_keys = set(values.keys())
    deploy_docs: dict[str, tuple[int, str, str]] = {}
    for ln, vcol, dcol in deploy_rows:
        keys = expand_table_keys(vcol, top_keys)
        # Split slash-separated defaults when counts match
        d_parts = [d.strip() for d in dcol.split(" / ")] if " / " in dcol else [dcol.strip()]
        for i, k in enumerate(keys):
            d_val = d_parts[i] if len(d_parts) == len(keys) else dcol.strip()
            deploy_docs[k] = (ln, vcol, d_val)

    for p, v in sorted(val_leaves.items()):
        parts = p.split(".")
        found = p in deploy_docs or any(".".join(parts[:i]) in deploy_docs for i in range(1, len(parts)))
        if not found:
            err(f"values.yaml key {p!r} (default={v!r}) is missing from docs/deploy.md ## Values table")
        elif p in deploy_docs:
            ln, _, d_str = deploy_docs[p]
            # Strip backticks for direct scalar default comparison
            d_clean = d_str.strip("`").strip()
            if isinstance(v, (bool, int)) or (isinstance(v, str) and v != "") or v in ("", [], {}):
                expected_forms = norm_doc_default(v)
                if d_clean not in expected_forms and not (p == "image.tag" and "appVersion" in d_clean):
                    err(f"docs/deploy.md:{ln} default for {p} is {d_str!r}, values.yaml has {v!r}")

    # 7. deploy/helm/k9w/README.md ## Main values table accuracy
    readme_rows = parse_md_table(CHART / "README.md", "## Main values")
    for ln, vcol, dcol in readme_rows:
        keys = expand_table_keys(vcol, top_keys)
        d_parts = [d.strip() for d in dcol.split(",")] if len(keys) > 1 and "," in dcol else [dcol.strip()]
        for i, k in enumerate(keys):
            if k.endswith(".*"):
                base = k[:-2]
                if base not in values:
                    err(f"deploy/helm/k9w/README.md:{ln} references unknown key {k!r}")
                continue
            val, ok = get_by_path(values, k)
            if not ok:
                err(f"deploy/helm/k9w/README.md:{ln} references unknown key {k!r}")
                continue
            if len(d_parts) == len(keys):
                d_clean = d_parts[i].strip("`").strip()
                if isinstance(val, (bool, int)) or val in ("", [], {}):
                    if d_clean not in norm_doc_default(val):
                        err(f"deploy/helm/k9w/README.md:{ln} default for {k} is {d_parts[i]!r}, values.yaml has {val!r}")
                elif isinstance(val, str) and d_clean != val:
                    err(f"deploy/helm/k9w/README.md:{ln} default for {k} is {d_parts[i]!r}, values.yaml has {val!r}")

    # 8. docs/configuration.md has no invalid serve flag names
    conf_txt = (ROOT / "docs" / "configuration.md").read_text(encoding="utf-8")
    for fl in sorted(set(re.findall(r'`--([a-z0-9-]+)`', conf_txt))):
        if fl not in actual_flag_names:
            err(f"docs/configuration.md references unknown k9w serve flag --{fl}")

    # 9. State Secrets parity: internal/store/secret.go <-> _helpers.tpl k9w.secretNames
    secret_go = (ROOT / "internal" / "store" / "secret.go").read_text(encoding="utf-8")
    go_secrets = set(re.findall(r'SecretName\s*=\s*"(k9w-[a-z0-9-]+)"', secret_go))
    conv_m = re.search(r'ConvShards\s*=\s*(\d+)', secret_go)
    hist_m = re.search(r'HistoryShards\s*=\s*(\d+)', secret_go)
    events_m = re.search(r'EventsShards\s*=\s*(\d+)', secret_go)
    if conv_m:
        go_secrets |= {f"k9w-conv-{i}" for i in range(int(conv_m.group(1)))}
    if hist_m:
        go_secrets |= {f"k9w-history-{i}" for i in range(int(hist_m.group(1)))}
    if events_m:
        go_secrets |= {f"k9w-events-{i}" for i in range(int(events_m.group(1)))}

    helpers_txt = tpl_texts["_helpers.tpl"]
    sn_m = re.search(r'define "k9w\.secretNames" -\}\}\n([^\n]+)', helpers_txt)
    if not sn_m:
        err("could not locate k9w.secretNames in templates/_helpers.tpl")
    else:
        line = sn_m.group(1)
        fixed_part = re.sub(r'\{\{\s*range\b.*?\}\}.*?\{\{\s*end\s*\}\}', '', line)
        helm_secrets = set(re.findall(r'\bk9w-[a-z0-9-]+\b', fixed_part))
        for m in re.finditer(r'until\s+(\d+)\s*\}\}\s*(k9w-[a-z0-9-]+-)\{\{', line):
            helm_secrets |= {f"{m.group(2)}{i}" for i in range(int(m.group(1)))}
        if go_secrets != helm_secrets:
            err(f"state Secrets mismatch: only in Go={sorted(go_secrets - helm_secrets)}, only in Helm={sorted(helm_secrets - go_secrets)}")

    # 10. RBAC resources parity for history and pulses
    hist_go = (ROOT / "internal" / "history" / "kinds.go").read_text(encoding="utf-8")
    hist_resources = set(re.findall(r'kind\([^,]+,\s*[^,]+,\s*"([a-z]+)"', hist_go))
    rbac_txt = tpl_texts["rbac.yaml"]
    hist_sec = re.search(r'name: \{\{ \$cluster \}\}-history(.*?)kind: ClusterRoleBinding', rbac_txt, re.S)
    if not hist_sec:
        err("could not locate history ClusterRole in templates/rbac.yaml")
    else:
        rbac_hist_res: set[str] = set()
        for m in re.finditer(r'resources:\s*\[([^\]]+)\]', hist_sec.group(1)):
            rbac_hist_res |= {x.strip() for x in m.group(1).split(",")}
        if hist_resources != rbac_hist_res:
            err(f"history RBAC mismatch: Go={sorted(hist_resources - rbac_hist_res)}, Helm={sorted(rbac_hist_res - hist_resources)}")

    pulses_go = (ROOT / "internal" / "pulses" / "classify.go").read_text(encoding="utf-8")
    pulses_resources = set(re.findall(r'Resource:\s*"([a-z]+)"', pulses_go))
    pulses_sec = re.search(r'name: \{\{ \$cluster \}\}-pulses(.*?)kind: ClusterRoleBinding', rbac_txt, re.S)
    if not pulses_sec:
        err("could not locate pulses ClusterRole in templates/rbac.yaml")
    else:
        rbac_pulses_res: set[str] = set()
        for m in re.finditer(r'resources:\s*\[([^\]]+)\]', pulses_sec.group(1)):
            rbac_pulses_res |= {x.strip() for x in m.group(1).split(",")}
        if pulses_resources != rbac_pulses_res:
            err(f"pulses RBAC mismatch: Go={sorted(pulses_resources - rbac_pulses_res)}, Helm={sorted(rbac_pulses_res - pulses_resources)}")

    # 11. Defaults parity between values.yaml and internal/config/*.go
    # Parse defaults directly from internal/config constants/defaults using Go `serve -h` if go is available
    # or exact checks on the key Go defaults via `go run`? No, check statically + via config defaults.
    default_checks = [
        ("auth.totpIssuer", "DefaultTOTPIssuer", "internal/config/config.go", "str"),
        ("auth.sessionIdleTimeout", "DefaultSessionIdle", "internal/config/config.go", "dur"),
        ("auth.sessionAbsoluteTimeout", "DefaultSessionAbsolute", "internal/config/config.go", "dur"),
        ("execIdleTimeout", "DefaultExecIdle", "internal/config/config.go", "dur"),
        ("execMaxLifetime", "DefaultExecMaxLifetime", "internal/config/config.go", "dur"),
        ("terminal.maxSessions", "DefaultTerminalMaxSessions", "internal/config/config.go", "int"),
        ("streamRecheckInterval", "DefaultStreamRecheck", "internal/config/config.go", "dur"),
        ("state.readTimeout", "DefaultStateReadTimeout", "internal/config/config.go", "dur"),
        ("state.unreadableAfter", "DefaultStateUnreadableAfter", "internal/config/config.go", "dur"),
        ("debug.node.namespace", "DefaultDebugNodeNamespace", "internal/config/debug.go", "str"),
        ("debug.nodeRole", "DefaultDebugNodeRole", "internal/config/debug.go", "str"),
        ("debug.podTTL", "DefaultDebugPodTTL", "internal/config/debug.go", "dur"),
        ("rightsizing.sampleInterval", "DefaultRightSizingInterval", "internal/config/rightsizing.go", "dur"),
        ("rightsizing.retentionDays", "DefaultRightSizingRetention", "internal/config/rightsizing.go", "int"),
        ("trafficMap.source", "DefaultTrafficMapSource", "internal/config/trafficmap.go", "str"),
        ("volumeStats.port", "DefaultVolumeStatsPort", "internal/config/volumestats.go", "int"),
        ("volumeStats.interval", "DefaultVolumeStatsInterval", "internal/config/volumestats.go", "dur"),
        ("alerts.telegram.pollTimeout", "DefaultAlertsPollTimeout", "internal/config/alerts.go", "dur"),
        ("alerts.rateLimit.questionsPerHour", "DefaultAlertsPerHour", "internal/config/alerts.go", "int"),
        ("alerts.rateLimit.questionsPerUserPerMinute", "DefaultAlertsPerMinute", "internal/config/alerts.go", "int"),
        ("alerts.mattermostCompatible.requestsPerMinute", "DefaultAlertsMMRequestsPerMin", "internal/config/alerts.go", "int"),
        ("alerts.mattermostCompatible.burst", "DefaultAlertsMMBurst", "internal/config/alerts.go", "int"),
        ("alerts.mattermostCompatible.postsPerMinute", "DefaultAlertsMMPostsPerMin", "internal/config/alerts.go", "int"),
        ("alerts.mattermostCompatible.editInterval", "DefaultAlertsMMEditInterval", "internal/config/alerts.go", "dur"),
        ("alerts.mattermostCompatible.suspendDuration", "DefaultAlertsMMSuspendDuration", "internal/config/alerts.go", "dur"),
        ("backup.objectStorage.prefix", "DefaultBackupPrefix", "internal/config/objectbackup.go", "str"),
        ("backup.objectStorage.region", "DefaultBackupRegion", "internal/config/objectbackup.go", "str"),
        ("backup.objectStorage.schedule", "DefaultBackupSchedule", "internal/config/objectbackup.go", "str"),
        ("backup.objectStorage.keep", "DefaultBackupKeep", "internal/config/objectbackup.go", "int"),
        ("backup.objectStorage.catchup", "DefaultBackupCatchup", "internal/config/objectbackup.go", "dur"),
    ]

    def dur_to_sec(s: str) -> int | None:
        s = s.strip()
        go_expr = {
            "time.Second": 1,
            "time.Minute": 60,
            "time.Hour": 3600,
        }
        if s in go_expr:
            return go_expr[s]
        m = re.fullmatch(r'(\d+)\s*\*\s*(time\.(?:Second|Minute|Hour))', s)
        if m:
            return int(m.group(1)) * go_expr[m.group(2)]
        m = re.fullmatch(r'(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?', s)
        if m and any(m.groups()):
            h, mi, se = [int(x or 0) for x in m.groups()]
            return h * 3600 + mi * 60 + se
        return None

    file_cache: dict[str, str] = {}
    for vpath, const_name, rel_file, kind in default_checks:
        src = file_cache.setdefault(rel_file, (ROOT / rel_file).read_text(encoding="utf-8"))
        m = re.search(rf'\b{re.escape(const_name)}\s*=\s*([^\n]+)', src)
        if not m:
            err(f"could not find constant {const_name} in {rel_file}")
            continue
        raw_go = re.sub(r'\s*//.*$', '', m.group(1)).strip()
        vval, ok = get_by_path(values, vpath)
        if not ok:
            err(f"missing {vpath} in values.yaml")
            continue
        if kind == "str":
            if raw_go.strip('"') != str(vval):
                err(f"default mismatch for {vpath}: values.yaml={vval!r}, Go {const_name}={raw_go}")
        elif kind == "int":
            if int(raw_go) != int(vval):
                err(f"default mismatch for {vpath}: values.yaml={vval!r}, Go {const_name}={raw_go}")
        elif kind == "dur":
            if dur_to_sec(raw_go) != dur_to_sec(str(vval)):
                err(f"default mismatch for {vpath}: values.yaml={vval!r}, Go {const_name}={raw_go}")

    # DefaultDebugImages parity between internal/config/debug.go and values.yaml
    dbg_go = file_cache.setdefault("internal/config/debug.go", (ROOT / "internal/config/debug.go").read_text(encoding="utf-8"))
    dbg_imgs_m = re.search(r'var DefaultDebugImages = \[\]DebugImage\{(.*?)\n\}', dbg_go, re.S)
    if dbg_imgs_m:
        go_imgs = [
            {"image": m.group(1), "description": m.group(2)}
            for m in re.finditer(r'\{Image:\s*"([^"]+)",\s*Description:\s*"([^"]*)"\}', dbg_imgs_m.group(1))
        ]
        if go_imgs != values.get("debug", {}).get("images"):
            err(f"default mismatch for debug.images: values.yaml={values.get('debug', {}).get('images')!r}, Go DefaultDebugImages={go_imgs!r}")

    if errors:
        print(f"helm-audit: {len(errors)} issue(s) found", file=sys.stderr)
        return 1
    print(
        f"ok    audit   {len(val_leaves)} values, {len(tpl_envs)} env vars, "
        f"{len(go_flags)} serve flags, {len(go_secrets)} state Secrets, RBAC & docs consistent"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())

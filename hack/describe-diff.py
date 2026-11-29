#!/usr/bin/env python3
"""Diff k9w describe against kubectl describe for live objects.

Usage: hack/describe-diff.py [--base http://127.0.0.1:18095] [--kubeconfig F]
       [--show] [kind/ns/name ...]

k9w must be serving (dev mode is easiest) against the same cluster as the
kubeconfig. Without arguments every object of the covered kinds in the
namespaces of NAMESPACES, the nodes and a few cluster objects are compared.
Ages and times that move between the two reads are masked, and runs of
spaces are folded so a wider age column does not show as a diff. Prints one
line per object (same / N lines differ) and, with --show, the diffs.
"""
import argparse
import difflib
import json
import re
import subprocess
import sys
import urllib.request

NAMESPACES = ["k9w-test", "k9w-e2e", "kube-system", "k9w-desc"]

# kubectl resource -> (group or "core", version, plural, namespaced)
KINDS = {
    "pods": ("core", "v1", "pods", True),
    "deployments": ("apps", "v1", "deployments", True),
    "replicasets": ("apps", "v1", "replicasets", True),
    "statefulsets": ("apps", "v1", "statefulsets", True),
    "daemonsets": ("apps", "v1", "daemonsets", True),
    "services": ("core", "v1", "services", True),
    "endpointslices": ("discovery.k8s.io", "v1", "endpointslices", True),
    "ingresses": ("networking.k8s.io", "v1", "ingresses", True),
    "configmaps": ("core", "v1", "configmaps", True),
    "secrets": ("core", "v1", "secrets", True),
    "persistentvolumeclaims": ("core", "v1", "persistentvolumeclaims", True),
    "jobs": ("batch", "v1", "jobs", True),
    "cronjobs": ("batch", "v1", "cronjobs", True),
    "horizontalpodautoscalers": ("autoscaling", "v2", "horizontalpodautoscalers", True),
    "serviceaccounts": ("core", "v1", "serviceaccounts", True),
    "roles": ("rbac.authorization.k8s.io", "v1", "roles", True),
    "rolebindings": ("rbac.authorization.k8s.io", "v1", "rolebindings", True),
    "poddisruptionbudgets": ("policy", "v1", "poddisruptionbudgets", True),
    "resourcequotas": ("core", "v1", "resourcequotas", True),
    "limitranges": ("core", "v1", "limitranges", True),
    "leases": ("coordination.k8s.io", "v1", "leases", True),
    "crontabs.stable.example.com": ("stable.example.com", "v1", "crontabs", True),
    "widgets.stable.example.com": ("stable.example.com", "v1", "widgets", True),
    "nodes": ("core", "v1", "nodes", False),
    "namespaces": ("core", "v1", "namespaces", False),
    "persistentvolumes": ("core", "v1", "persistentvolumes", False),
    "storageclasses": ("storage.k8s.io", "v1", "storageclasses", False),
    "priorityclasses": ("scheduling.k8s.io", "v1", "priorityclasses", False),
    "clusterroles": ("rbac.authorization.k8s.io", "v1", "clusterroles", False),
    "clusterrolebindings": ("rbac.authorization.k8s.io", "v1", "clusterrolebindings", False),
    "customresourcedefinitions": ("apiextensions.k8s.io", "v1", "customresourcedefinitions", False),
}

# Cluster objects compared besides every node, namespace, PV and storage class.
CLUSTER = {
    "clusterroles": ["view", "system:node-proxier", "k9w-desc-viewer"],
    "clusterrolebindings": ["k9w-desc-viewer", "system:kube-proxy"],
    "priorityclasses": ["k9w-desc-low", "system-node-critical"],
    "customresourcedefinitions": ["crontabs.stable.example.com"],
}

AGE = re.compile(r"(?<![\w.:/-])(\d+(?:y|d|h|m|s))(\d+(?:d|h|m|s))?(?![\w%/.-])")
DATE = re.compile(r"\w{3}, \d\d \w{3} \d{4} \d\d:\d\d:\d\d [+-]\d{4}")


def kubectl(kc, *args):
    return subprocess.run(["kubectl", "--kubeconfig", kc, *args], capture_output=True, text=True)


def names(kc, kind, ns):
    args = ["get", kind, "-o", "name"] + (["-n", ns] if ns else [])
    r = kubectl(kc, *args)
    return [l.split("/", 1)[1] for l in r.stdout.split() if "/" in l]


def normalize(text, volatile_dates):
    out = []
    for line in text.rstrip("\n").split("\n"):
        line = AGE.sub("<age>", line)
        if volatile_dates and any(k in line for k in ("RenewTime", "Ready ", "MemoryPressure", "DiskPressure", "PIDPressure", "Resource Version")):
            line = DATE.sub("<date>", line)
        if "Resource Version" in line or "Generation" in line:
            line = re.sub(r"\d+", "<n>", line)
        out.append(re.sub(r" {2,}", "  ", line.rstrip()))
    return out


def ours(base, kind, ns, name):
    g, v, r, _ = KINDS[kind]
    url = f"{base}/api/describe/{g}/{v}/{r}/{ns or '_'}/{name}"
    try:
        with urllib.request.urlopen(url) as resp:
            return json.load(resp)["text"]
    except Exception as e:  # noqa: BLE001
        return f"<k9w error: {e}>"


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--base", default="http://127.0.0.1:18095")
    ap.add_argument("--kubeconfig", default="/tmp/k9w-kind.kubeconfig")
    ap.add_argument("--show", action="store_true")
    ap.add_argument("targets", nargs="*", help="kind/ns/name, kind/_/name for cluster objects")
    a = ap.parse_args()

    targets = []
    if a.targets:
        for t in a.targets:
            kind, ns, name = t.split("/", 2)
            targets.append((kind, "" if ns == "_" else ns, name))
    else:
        for kind, (_, _, _, namespaced) in KINDS.items():
            if namespaced:
                for ns in NAMESPACES:
                    targets += [(kind, ns, n) for n in names(a.kubeconfig, kind, ns)]
        for kind in ("nodes", "namespaces", "persistentvolumes", "storageclasses"):
            targets += [(kind, "", n) for n in names(a.kubeconfig, kind, "")]
        for kind, ns_names in CLUSTER.items():
            targets += [(kind, "", n) for n in ns_names]

    total = same = 0
    summary = {}
    for kind, ns, name in targets:
        mine = ours(a.base, kind, ns, name)
        args = ["describe", kind, name] + (["-n", ns] if ns else [])
        theirs = kubectl(a.kubeconfig, *args).stdout
        volatile = kind in ("nodes", "leases", "customresourcedefinitions")
        diff = list(difflib.unified_diff(normalize(theirs, volatile), normalize(mine, volatile), "kubectl", "k9w", n=1, lineterm=""))
        changed = [l for l in diff if l[:1] in "+-" and not l.startswith(("+++", "---"))]
        total += 1
        label = f"{kind}/{ns or '_'}/{name}"
        if not changed:
            same += 1
            print(f"same  {label}")
        else:
            print(f"DIFF  {label}: {len(changed)} lines")
            if a.show:
                print("\n".join(diff))
        summary.setdefault(kind, [0, 0])
        summary[kind][0] += 1
        summary[kind][1] += 0 if changed else 1
    print(f"\n{same}/{total} identical after masking ages")
    for kind, (n, ok) in sorted(summary.items()):
        print(f"  {kind:28} {ok}/{n}")
    return 0


if __name__ == "__main__":
    sys.exit(main())

#!/usr/bin/env bash
# Puts the sample clusters and accounts of the multi-cluster authorization test (hack/e2e/local-authz.spec.mjs)
# on a k9w server in local mode, so that the cases can be tried by hand. Idempotent: run it again to bring
# everything back to the sample state; nothing that is not part of the sample is changed.
#
#   hack/authz-lab-seed.sh --users-file PATH --lab-kubeconfig PATH [--install-name NAME] [--k9w BIN]
#                          [--out FILE] [--reset-passwords] [--replace-lab] [--external-url URL]
#
# --users-file      the users file of the k9w server (clusters.json and the keys sit next to it)
# --lab-kubeconfig  an admin kubeconfig of the second (lab) cluster: the script makes ServiceAccounts there
# --install-name    the server's --install-name (default $K9W_INSTALL_NAME, else "local")
# --k9w             the k9w binary (default: bin/k9w of this checkout, else k9w on the PATH)
# --out             where the passwords and the enrollment link go (mode 0600; default ./authz-lab-accounts.txt)
# --reset-passwords give existing sample accounts a new password (they must enroll their second factor again)
# --replace-lab     re-add a cluster "lab" that already exists with the sample ServiceAccount (default: keep its
#                   connection and only set its access rows)
# --external-url    the server's address, for the enrollment link of "pending" (default $K9W_EXTERNAL_URL)
#
# What it makes
#   On the lab cluster (kubectl, the admin kubeconfig):
#     namespaces team-a, team-b, staging (only when missing) and k9w-seed;
#     in k9w-seed the ServiceAccounts imp, ro, ns and dead, each with a long-lived token Secret;
#     imp: impersonate k9w:install:<name>, its user extra and the sample role groups (ClusterRole k9w-seed-impersonator);
#     ro: ClusterRole view; ns: edit in team-a, view in team-b, list namespaces; dead: view;
#     sample objects in team-a, team-b and staging (Deployment seed-web, CronJob seed-cron, ConfigMap seed-cm,
#     Secret seed-secret), labelled app.kubernetes.io/part-of=k9w-authz-seed;
#     the role bindings of the access tables (k9w cluster rbac lab | the bindings; never k9w-remote's).
#   In k9w (the CLI, on the users file):
#     clusters lab (impersonation), lab-ro and lab-ns (shared identity), dead (shared identity; revoke it with
#       kubectl -n k9w-seed delete secret dead-token);
#     accounts super (only when no super-admin exists), ca-lab, ca-labns, ed-a, vw-b, multi, none (passwords) and
#       pending (an enrollment link nobody uses);
#     access rows: multi viewer on the primary; on lab ca-lab cluster-admin, ed-a editor team-a, vw-b viewer team-b,
#       multi editor, pending viewer team-b; on lab-ro vw-b viewer team-b; on lab-ns ed-a editor team-a,
#       vw-b viewer team-b, ca-labns cluster-admin (above lab-ns's ceiling: saved while the ServiceAccount
#       briefly has wide rights, then kept and capped, as after a downgrade);
#       on dead vw-b viewer team-b. Rows of other accounts and groups are kept.
#   A running k9w reads clusters when it starts: restart it afterwards.
#
# Remove it all: hack/authz-lab-seed.sh --users-file PATH --lab-kubeconfig PATH --remove
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
users="" lab="" install="${K9W_INSTALL_NAME:-local}" bin="" out="./authz-lab-accounts.txt" reset=0 replace=0 remove=0
url="${K9W_EXTERNAL_URL:-}"
while [ $# -gt 0 ]; do
  case "$1" in
    --users-file) users="$2"; shift 2 ;;
    --lab-kubeconfig) lab="$2"; shift 2 ;;
    --install-name) install="$2"; shift 2 ;;
    --k9w) bin="$2"; shift 2 ;;
    --out) out="$2"; shift 2 ;;
    --external-url) url="$2"; shift 2 ;;
    --reset-passwords) reset=1; shift ;;
    --replace-lab) replace=1; shift ;;
    --remove) remove=1; shift ;;
    -h|--help) sed -n '2,40p' "$0"; exit 0 ;;
    *) echo "unknown argument $1" >&2; exit 2 ;;
  esac
done
[ -n "$users" ] && [ -n "$lab" ] || { echo "usage: $0 --users-file PATH --lab-kubeconfig PATH (see --help)" >&2; exit 2; }
if [ -z "$bin" ]; then
  if [ -x "$here/../bin/k9w" ]; then bin="$here/../bin/k9w"; else bin="$(command -v k9w)"; fi
fi
[ -x "$bin" ] || { echo "error: no k9w binary (--k9w)" >&2; exit 1; }
command -v python3 >/dev/null || { echo "error: python3 is needed" >&2; exit 1; }
export K9W_INSTALL_NAME="$install"
k() { kubectl --kubeconfig "$lab" "$@"; }
kw() { "$bin" "$@" --users-file "$users"; }
NS=k9w-seed
PART="app.kubernetes.io/part-of=k9w-authz-seed"
CLUSTERS=(lab lab-ro lab-ns dead)
ACCOUNTS=(ca-lab ca-labns ed-a vw-b multi none pending)

if [ "$remove" = 1 ]; then
  for id in "${CLUSTERS[@]}"; do kw cluster delete "$id" >/dev/null 2>&1 || true; done
  for u in "${ACCOUNTS[@]}"; do kw user delete "$u" >/dev/null 2>&1 || true; done
  for ns in team-a team-b staging; do k -n "$ns" delete deploy,cronjob,job,configmap,secret,rolebinding -l "$PART" --ignore-not-found >/dev/null; done
  k delete clusterrole,clusterrolebinding -l "$PART" --ignore-not-found >/dev/null
  k delete ns "$NS" --ignore-not-found >/dev/null
  echo "removed (the sample's role bindings labelled app.kubernetes.io/managed-by=k9w-access stay; the namespaces team-a, team-b and staging stay)"
  echo "restart k9w to drop the clusters it has loaded"
  exit 0
fi

echo "== lab cluster: namespaces, ServiceAccounts, sample objects"
for ns in team-a team-b staging; do k get ns "$ns" >/dev/null 2>&1 || k create ns "$ns" >/dev/null; done
groups='"k9w:viewer","k9w:editor","k9w:admin","k9w:cluster-admin"'
for ns in team-a team-b staging; do for r in viewer editor admin; do groups+=",\"k9w:ns:$ns:$r\""; done; done
k apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Namespace
metadata: {name: $NS, labels: {app.kubernetes.io/part-of: k9w-authz-seed}}
$(for sa in imp ro ns dead; do cat <<SA
---
apiVersion: v1
kind: ServiceAccount
metadata: {name: $sa, namespace: $NS}
---
apiVersion: v1
kind: Secret
type: kubernetes.io/service-account-token
metadata: {name: $sa-token, namespace: $NS, annotations: {kubernetes.io/service-account.name: $sa}}
SA
done)
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: k9w-seed-impersonator, labels: {app.kubernetes.io/part-of: k9w-authz-seed}}
rules:
- {apiGroups: [""], resources: [users], verbs: [impersonate], resourceNames: ["k9w:install:$install"]}
- {apiGroups: [authentication.k8s.io], resources: [userextras/k9w.io/user], verbs: [impersonate]}
- {apiGroups: [""], resources: [groups], verbs: [impersonate], resourceNames: [$groups]}
- {apiGroups: [""], resources: [nodes], verbs: [get, list]}
- {apiGroups: [metrics.k8s.io], resources: [nodes], verbs: [get, list]}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: k9w-seed-impersonator, labels: {app.kubernetes.io/part-of: k9w-authz-seed}}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: k9w-seed-impersonator}
subjects: [{kind: ServiceAccount, name: imp, namespace: $NS}]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: k9w-seed-ro-view, labels: {app.kubernetes.io/part-of: k9w-authz-seed}}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}
subjects: [{kind: ServiceAccount, name: ro, namespace: $NS}]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: k9w-seed-ns-list, labels: {app.kubernetes.io/part-of: k9w-authz-seed}}
rules: [{apiGroups: [""], resources: [namespaces], verbs: [get, list, watch]}]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: k9w-seed-ns-list, labels: {app.kubernetes.io/part-of: k9w-authz-seed}}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: k9w-seed-ns-list}
subjects: [{kind: ServiceAccount, name: ns, namespace: $NS}]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: k9w-seed-ns-edit, namespace: team-a, labels: {app.kubernetes.io/part-of: k9w-authz-seed}}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: edit}
subjects: [{kind: ServiceAccount, name: ns, namespace: $NS}]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: k9w-seed-ns-view, namespace: team-b, labels: {app.kubernetes.io/part-of: k9w-authz-seed}}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}
subjects: [{kind: ServiceAccount, name: ns, namespace: $NS}]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: k9w-seed-dead-view, labels: {app.kubernetes.io/part-of: k9w-authz-seed}}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}
subjects: [{kind: ServiceAccount, name: dead, namespace: $NS}]
YAML
for ns in team-a team-b staging; do
  k apply -f - >/dev/null <<YAML
apiVersion: apps/v1
kind: Deployment
metadata: {name: seed-web, namespace: $ns, labels: {app.kubernetes.io/part-of: k9w-authz-seed}}
spec:
  replicas: 2
  selector: {matchLabels: {app: seed-web}}
  template:
    metadata: {labels: {app: seed-web}}
    spec:
      terminationGracePeriodSeconds: 1
      containers:
      - name: main
        image: busybox:1.36
        command: [sh, -c, "echo seed-log-line; mkdir -p /tmp/www; echo seed-pf-ok > /tmp/www/index.html; httpd -f -p 8080 -h /tmp/www"]
        ports: [{containerPort: 8080}]
---
apiVersion: batch/v1
kind: CronJob
metadata: {name: seed-cron, namespace: $ns, labels: {app.kubernetes.io/part-of: k9w-authz-seed}}
spec:
  schedule: "0 0 1 1 *"
  suspend: true
  jobTemplate:
    spec:
      ttlSecondsAfterFinished: 300
      template:
        spec:
          restartPolicy: Never
          containers: [{name: main, image: busybox:1.36, command: ["true"]}]
---
apiVersion: v1
kind: ConfigMap
metadata: {name: seed-cm, namespace: $ns, labels: {app.kubernetes.io/part-of: k9w-authz-seed}}
data: {a: b}
---
apiVersion: v1
kind: Secret
metadata: {name: seed-secret, namespace: $ns, labels: {app.kubernetes.io/part-of: k9w-authz-seed}}
stringData: {k: sample-secret-value}
YAML
done

# A kubeconfig per ServiceAccount, from its token Secret (the token controller fills it in a moment).
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
server="$(k config view --raw --minify -o jsonpath='{.clusters[0].cluster.server}')"
ca="$(k config view --raw --minify -o jsonpath='{.clusters[0].cluster.certificate-authority-data}')"
kubeconfig() { # sa -> file
  local t=""
  for _ in $(seq 60); do
    t="$(k -n "$NS" get secret "$1-token" -o jsonpath='{.data.token}' 2>/dev/null | base64 -d || true)"
    [ -n "$t" ] && break
    sleep 1
  done
  [ -n "$t" ] || { echo "error: no token for $1" >&2; exit 1; }
  umask 077
  cat >"$work/$1.kubeconfig" <<KC
apiVersion: v1
kind: Config
clusters: [{name: lab, cluster: {server: "$server", certificate-authority-data: "$ca"}}]
contexts: [{name: $1, context: {cluster: lab, user: $1, namespace: $NS}}]
current-context: $1
users: [{name: $1, user: {token: "$t"}}]
KC
  echo "$work/$1.kubeconfig"
}

echo "== k9w: clusters"
have() { kw cluster list 2>/dev/null | awk 'NR>1 {print $1}' | grep -qx "$1"; }
add_cluster() { # id sa name
  if have "$1"; then
    if [ "$1" != lab ] || [ "$replace" = 1 ]; then
      kw cluster delete "$1" >/dev/null
    else
      echo "   lab exists: its connection is kept (--replace-lab re-adds it with the sample ServiceAccount)"
      return 0
    fi
  fi
  kw cluster add --id "$1" --name "$3" --kubeconfig "$(kubeconfig "$2")" >/dev/null
  echo "   $1 added"
}
add_cluster lab imp "Lab"
add_cluster lab-ro ro "Lab read-only"
add_cluster lab-ns ns "Lab namespaces"
add_cluster dead dead "Dead token"

echo "== k9w: accounts"
umask 077
: >"$out.new"
pw() { head -c 18 /dev/urandom | base64 | tr -d '/+=' | head -c 20; }
exists() { kw user list 2>/dev/null | awk 'NR>1 {print $1}' | grep -qx "$1"; }
if ! kw user list 2>/dev/null | grep -q 'k9w:super-admin'; then ACCOUNTS=(super "${ACCOUNTS[@]}"); fi
for u in "${ACCOUNTS[@]}"; do
  case "$u" in
    super) g=k9w:super-admin ;;
    ed-a|multi) g=k9w:editor ;;
    *) g=k9w:viewer ;;
  esac
  if [ "$u" = pending ]; then
    if ! exists pending; then
      link="$(kw user add pending --group "$g" ${url:+--url "$url"} </dev/null 2>/dev/null | grep -o 'http[^ ]*' | head -1)"
      echo "pending: enrollment link (leave it unused): $link" >>"$out.new"
    fi
    continue
  fi
  if exists "$u"; then
    if [ "$reset" = 1 ]; then
      p="Seed-$(pw)"
      printf '%s\n' "$p" | kw user passwd "$u" >/dev/null
      kw user reset-2fa "$u" </dev/null >/dev/null
      echo "$u: $p (groups $g)" >>"$out.new"
    fi
    continue
  fi
  p="Seed-$(pw)"
  printf '%s\n' "$p" | kw user add "$u" --group "$g" --password >/dev/null
  echo "$u: $p (groups $g)" >>"$out.new"
done
if [ -s "$out.new" ]; then
  { echo "# $(date -u +%FT%TZ) hack/authz-lab-seed.sh (accounts made or reset in this run)"; cat "$out.new"; } >>"$out"
  chmod 600 "$out"
fi
rm -f "$out.new"

echo "== k9w: access rows"
# set_rows <id> <json rows>: the sample accounts' rows replace their old ones; every other row stays.
cat >"$work/merge.py" <<'PY'
import json, sys
rows, sample = json.loads(sys.argv[1]), set(sys.argv[2].split())
keep = []
for line in sys.stdin.read().splitlines()[1:]:
    f = line.split()
    if len(f) < 4:
        continue
    subject, name, role, ns = f[0], f[1], f[2], f[3]
    if subject == "user" and name in sample:
        continue
    if subject == "group" and name == "k9w:super-admin" and role == "admin" and ns == "all":
        continue  # the implicit row
    e = {"subject": subject, "name": name, "role": role, "namespaces": [] if ns in ("all", "none") else ns.split(",")}
    if ns == "none":
        e["none"] = True
    keep.append(e)
print(json.dumps(keep + rows))
PY
set_rows() {
  kw cluster access "$1" | python3 "$work/merge.py" "$2" "${ACCOUNTS[*]} super" >"$work/access.json"
  if ! kw cluster access "$1" --set "$work/access.json" >/dev/null 2>"$work/err"; then
    echo "   $1: $(tail -1 "$work/err")" >&2
    return 1
  fi
  echo "   $1: $(python3 -c 'import json,sys; print(len(json.load(open(sys.argv[1]))))' "$work/access.json") rows"
}
row() { printf '{"subject":"user","name":"%s","role":"%s","namespaces":%s}' "$1" "$2" "$3"; }
set_rows default "[$(row multi viewer '[]')]"
set_rows lab "[$(row ca-lab cluster-admin '[]'),$(row ed-a editor '["team-a"]'),$(row vw-b viewer '["team-b"]'),$(row multi editor '[]'),$(row pending viewer '["team-b"]')]"
set_rows lab-ro "[$(row vw-b viewer '["team-b"]')]"
# ca-labns's cluster-admin row is above lab-ns's ceiling, so k9w refuses to save it. As after a real
# downgrade of the kubeconfig, it is saved while the ServiceAccount briefly has every right but
# impersonation (k9w-seed-ns-wide), then the right goes: k9w keeps the row, marks it and caps it.
k apply -f - >/dev/null <<YAML
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: k9w-seed-ns-wide, labels: {app.kubernetes.io/part-of: k9w-authz-seed}}
rules:
- {apiGroups: ["*"], resources: ["*"], verbs: [get, list, watch, create, update, patch, delete, deletecollection]}
- {nonResourceURLs: ["*"], verbs: [get]}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: k9w-seed-ns-wide, labels: {app.kubernetes.io/part-of: k9w-authz-seed}}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: k9w-seed-ns-wide}
subjects: [{kind: ServiceAccount, name: ns, namespace: $NS}]
YAML
ok=0
for _ in 1 2 3 4 5; do # RBAC takes a moment to apply
  if set_rows lab-ns "[$(row ed-a editor '["team-a"]'),$(row vw-b viewer '["team-b"]'),$(row ca-labns cluster-admin '[]')]" 2>/dev/null; then ok=1; break; fi
  sleep 2
done
k delete clusterrolebinding,clusterrole k9w-seed-ns-wide --ignore-not-found >/dev/null
if [ "$ok" = 0 ]; then
  echo "   lab-ns: the cluster-admin row was refused; ca-labns gets no row"
  set_rows lab-ns "[$(row ed-a editor '["team-a"]'),$(row vw-b viewer '["team-b"]')]"
fi
set_rows dead "[$(row vw-b viewer '["team-b"]')]"

echo "== lab cluster: the bindings of lab's access table"
# Only the role bindings and the roles they name: the impersonator is the sample's own (k9w-seed-impersonator),
# and k9w-remote's ClusterRole and binding are never touched.
kw cluster rbac lab | python3 -c '
import sys
docs = sys.stdin.read().split("\n---\n")
keep = [d for d in docs if any(f"kind: {k}\n" in d for k in ("ClusterRoleBinding", "RoleBinding", "ClusterRole"))
        and "name: k9w-impersonator\n" not in d and "name: k9w-remote\n" not in d]
print("\n---\n".join(keep))' | k apply -f - >/dev/null
echo "   applied"

echo
echo "Done. Restart the k9w server so it loads the clusters. Accounts and passwords: $out"
echo "Every account enrolls its second factor at the first sign-in; pending is meant to stay unenrolled."

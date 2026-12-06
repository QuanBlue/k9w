#!/usr/bin/env bash
# Integration test of the scheduled backups to object storage (ADR 0017)
# against a MinIO container of its own:
#   a scheduled run (every minute, keep 2), list, retention, an upload to a
#   missing bucket (log, audit, status), `k9w backup --to` with an age-keygen
#   key, a restore from the bucket into a fresh local data directory and, with
#   kind, into a namespace of a kind cluster made for the run.
# Everything it starts it removes. The current kubectl context is not used.
# Needs docker, go, curl (with --aws-sigv4); kind and helm unless NO_KIND=1.
# PORT (default 9115) is the port of the k9w server it runs.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
port="${PORT:-9115}"
image="${MINIO_IMAGE:-pgsty/minio:RELEASE.2026-08-04T00-00-00Z}"
name="k9w-objbackup-it-$$"
w="$(mktemp -d)"
chmod 700 "$w"
fail=0
cleanup() {
  docker rm -f "$name" >/dev/null 2>&1 || true
  [ "${NO_KIND:-}" = 1 ] || kind delete cluster --name "$name" --kubeconfig "$w/kind.kubeconfig" >/dev/null 2>&1 || true
  rm -rf "$w"
}
trap cleanup EXIT
ok() { echo "ok    $1"; }
bad() { echo "FAIL  $1"; fail=1; }

k="$w/k9w"
(cd "$root" && go build -o "$k" ./cmd/k9w)

# MinIO with random credentials on a free port.
mport=$(python3 -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')
mkdir "$w/creds"
user="it$(openssl rand -hex 4)" pass="$(openssl rand -hex 20)"
printf %s "$user" >"$w/creds/access-key-id"
printf %s "$pass" >"$w/creds/secret-access-key"
docker run -d --name "$name" -p "127.0.0.1:$mport:9000" -e MINIO_ROOT_USER="$user" -e MINIO_ROOT_PASSWORD="$pass" "$image" server /data >/dev/null
for _ in $(seq 60); do curl -sf "http://127.0.0.1:$mport/minio/health/live" && break; sleep 1; done
curl -sf --aws-sigv4 "aws:amz:us-east-1:s3" --user "$user:$pass" -X PUT "http://127.0.0.1:$mport/backups" || { echo "cannot create the bucket"; exit 1; }
export K9W_BACKUP_S3_ENDPOINT="http://127.0.0.1:$mport" K9W_BACKUP_S3_ALLOW_HTTP=true K9W_BACKUP_S3_PATH_STYLE=true K9W_BACKUP_S3_CREDENTIALS_DIR="$w/creds"

if [ "${NO_KIND:-}" != 1 ]; then
  kind create cluster --name "$name" --kubeconfig "$w/kind.kubeconfig" --wait 120s >/dev/null 2>&1 &
  kindpid=$!
fi

# An installation with two accounts, and an identity.
mkdir "$w/src" "$w/fresh"
"$k" backup keygen --out "$w/id.txt" 2>"$w/pub"
pub=$(sed 's/Public key: //' "$w/pub")
pw=$(openssl rand -hex 16)
printf '%s\n' "$pw" | "$k" user add alice --group k9w:super-admin --password --users-file "$w/src/users.json" >/dev/null 2>&1
printf '%s\n' "$pw" | "$k" user add carol --group k9w:viewer --password --users-file "$w/src/users.json" >/dev/null 2>&1

# Local mode wants a kubeconfig; the backups do not need the cluster.
cat >"$w/kubeconfig" <<KC
apiVersion: v1
kind: Config
clusters: [{name: none, cluster: {server: "https://127.0.0.1:1"}}]
contexts: [{name: none, context: {cluster: none, user: none}}]
users: [{name: none, user: {token: none}}]
current-context: none
KC
serve() { # bucket seconds log
  "$k" serve --users-file "$w/src/users.json" --kubeconfig "$w/kubeconfig" --listen "127.0.0.1:$port" --external-url "http://127.0.0.1:$port" \
    --backup-s3-bucket "$1" --backup-recipients "$pub" --backup-schedule '* * * * *' --backup-keep 2 --backup-catchup 1m >"$3" 2>&1 &
  local pid=$!
  sleep "$2"
  kill "$pid" 2>/dev/null || { echo "the server exited:"; tail -5 "$3"; }
  wait "$pid" 2>/dev/null || true
}
state() { python3 -c 'import json,base64,sys;d=json.load(open(sys.argv[1]));s=json.loads(base64.b64decode(d["data"]["backup-schedule"]));print(json.dumps(s["last"]))' "$w/src/backup-schedule.json"; }

echo "== scheduled runs (every minute, keep 2)"
serve backups 150 "$w/serve1.log"
n=$(grep -c '"action":"backup_upload".*"outcome":"success"' "$w/serve1.log" || true)
[ "$n" -ge 3 ] && ok "scheduled: $n uploads" || bad "scheduled: $n uploads, expected 3 or more"
grep -q '"name":"k9w-backup-[0-9-]*\.k9wb".*"outcome":"success","detail":"trigger=schedule' "$w/serve1.log" && ok "audit backup_upload" || bad "audit backup_upload"
grep -qF -- "$pass" "$w/serve1.log" && bad "the secret key is in the log" || ok "no secret in the log"
"$k" backup list s3://backups/k9w/ >"$w/list"
[ "$(grep -c ' scheduled ' "$w/list")" = 2 ] && ok "retention: 2 kept" || { bad "retention"; cat "$w/list"; }
state | grep -q '"ok": true' && ok "status: last run ok" || bad "status"
key=$(awk 'NR==2{print $1}' "$w/list")

echo "== an upload to a missing bucket"
serve missing 40 "$w/serve2.log"
grep -q '"action":"backup_upload".*"outcome":"failure","detail":"trigger=schedule error=NoSuchBucket"' "$w/serve2.log" && ok "audit failure" || bad "audit failure"
grep -q 'the backup to object storage failed' "$w/serve2.log" && ok "logged" || bad "not logged"
state | grep -q 'NoSuchBucket' && ok "status: the error" || bad "status: the error"

echo "== k9w backup --to, an age-keygen key"
# renovate: datasource=go depName=filippo.io/age
if (cd /tmp && GOFLAGS=-mod=mod go run filippo.io/age/cmd/age-keygen@v1.4.0 -o "$w/age-id.txt") >/dev/null 2>&1; then
  apub=$(sed -n 's/^# public key: //p' "$w/age-id.txt")
  "$k" backup --users-file "$w/src/users.json" --to s3://backups/manual/ --recipient "$apub" >/dev/null 2>&1 && ok "backup --to" || bad "backup --to"
  mkey=$("$k" backup list s3://backups/manual/ | awk 'NR==2{print $1}')
  "$k" restore --users-file "$w/fresh/users.json" --from "s3://backups/$mkey" --identity "$w/age-id.txt" --dry-run >/dev/null 2>&1 &&
    ok "an age-keygen identity opens it" || bad "age-keygen identity"
  "$k" restore --users-file "$w/fresh/users.json" --from "s3://backups/$mkey" --identity "$w/id.txt" --dry-run >/dev/null 2>&1 &&
    bad "another identity opens it" || ok "another identity is refused"
else
  echo "skip  age-keygen (no network for go run)"
fi

echo "== restore from the bucket into a fresh local data directory"
"$k" restore --users-file "$w/fresh/users.json" --from "s3://backups/$key" --identity "$w/id.txt" --yes-i-typed restore >"$w/restore1.log" 2>&1 && ok "restore" || { bad "restore"; tail "$w/restore1.log"; }
grep -q '"action":"backup_restore".*"detail":"source=s3' "$w/restore1.log" && ok "audit source=s3" || bad "audit source=s3"
[ "$("$k" user list --users-file "$w/fresh/users.json" 2>/dev/null | grep -cE '^(alice|carol) ')" = 2 ] && ok "the accounts are back" || bad "accounts"
"$k" backup list s3://backups/k9w/safety/ | grep -q 'k9w-safety-' && ok "safety backup in the bucket" || bad "safety backup"

if [ "${NO_KIND:-}" != 1 ]; then
  echo "== restore from the bucket into a namespace of a kind cluster"
  wait "$kindpid" || { bad "kind create cluster"; exit 1; }
  export KUBECONFIG="$w/kind.kubeconfig"
  kubectl create namespace k9w-restore >/dev/null
  helm template k9w "$root/deploy/helm/k9w" -n k9w-restore --set externalURL=https://k9w.example.com -s templates/secrets.yaml | kubectl apply -f - >/dev/null
  "$k" restore --namespace k9w-restore --kubeconfig "$w/kind.kubeconfig" --from "s3://backups/$key" --identity "$w/id.txt" \
    --no-cluster-check --yes-i-typed k9w-restore >"$w/restore2.log" 2>&1 && ok "restore" || { bad "restore"; tail "$w/restore2.log"; }
  "$k" restore --namespace k9w-restore --kubeconfig "$w/kind.kubeconfig" --from "s3://backups/$key" --identity "$w/id.txt" \
    --no-cluster-check --dry-run 2>&1 | grep -qE 'users \(admins\) +2 \(1\) +2 \(1\)' && ok "the accounts are in the Secrets" || bad "accounts in the cluster"
fi

[ "$fail" = 0 ] && echo "objbackup-it: all checks passed" || echo "objbackup-it: FAILED"
exit "$fail"

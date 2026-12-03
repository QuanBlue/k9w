{{/* Name of namespaced objects. */}}
{{- define "k9w.fullname" -}}
{{- if contains .Chart.Name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name .Chart.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{/* Prefix of cluster-scoped objects: unique per namespace and release. */}}
{{- define "k9w.clusterName" -}}
{{- printf "%s-%s" .Release.Namespace (include "k9w.fullname" .) | trunc 50 | trimSuffix "-" -}}
{{- end -}}

{{/*
The user k9w impersonates for every account (--install-name): one release per
namespace, so the namespace names the install.
*/}}
{{- define "k9w.installUser" -}}
{{- printf "k9w:install:%s" .Release.Namespace -}}
{{- end -}}

{{- define "k9w.selectorLabels" -}}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "k9w.labels" -}}
{{ include "k9w.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" }}
{{- end -}}

{{- define "k9w.image" -}}
{{- $repo := .Values.image.repository -}}
{{- if .Values.image.digest -}}
{{- printf "%s@%s" $repo .Values.image.digest -}}
{{- else -}}
{{- printf "%s:%s" $repo (.Values.image.tag | default .Chart.AppVersion) -}}
{{- end -}}
{{- end -}}

{{/*
Parsed external URL as a dict: scheme, host (no port), path (base path, "" at the
root). Fails with a clear message on bad input.
*/}}
{{- define "k9w.url" -}}
{{- $raw := .Values.externalURL | default "" | trim -}}
{{- if not $raw -}}
{{- fail "externalURL is required: the URL browsers use to reach k9w, e.g. --set externalURL=https://k9w.example.com (a path such as https://admin.example.com/a/k9w serves k9w under that sub path)" -}}
{{- end -}}
{{- $u := urlParse $raw -}}
{{- if not (has $u.scheme (list "https" "http")) -}}
{{- fail (printf "externalURL %q: scheme must be https" $raw) -}}
{{- end -}}
{{- if or $u.query $u.fragment $u.userinfo -}}
{{- fail (printf "externalURL %q: no query, fragment or credentials allowed" $raw) -}}
{{- end -}}
{{- $hostport := $u.host -}}
{{- $host := regexReplaceAll ":[0-9]+$" $hostport "" -}}
{{- if not $host -}}
{{- fail (printf "externalURL %q: missing host" $raw) -}}
{{- end -}}
{{- $loopback := or (eq (lower $host) "localhost") (hasPrefix "127." $host) (eq $host "[::1]") -}}
{{- if and (eq $u.scheme "http") (not $loopback) -}}
{{- fail (printf "externalURL %q: http is accepted only for a loopback host; use https" $raw) -}}
{{- end -}}
{{- $path := trimSuffix "/" $u.path -}}
{{- if gt (len $path) 128 -}}
{{- fail (printf "externalURL %q: path longer than 128 characters" $raw) -}}
{{- end -}}
{{- if $path -}}
{{- range $seg := rest (splitList "/" $path) -}}
{{- if or (eq $seg ".") (eq $seg "..") (not (regexMatch "^[A-Za-z0-9._~-]+$" $seg)) -}}
{{- fail (printf "externalURL %q: path segments must be [A-Za-z0-9._~-]+, not empty, \".\" or \"..\"" $raw) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- dict "scheme" $u.scheme "host" $host "path" $path "loopback" $loopback | toJson -}}
{{- end -}}

{{/* Path prefix for Ingress and HTTPRoute: the base path, or "/". */}}
{{- define "k9w.routePath" -}}
{{- $u := include "k9w.url" . | fromJson -}}
{{- $u.path | default "/" -}}
{{- end -}}

{{/* Second line of defence after the schema: no system:* groups. */}}
{{- define "k9w.checkGroups" -}}
{{- range .Values.auth.groups -}}
{{- if or (hasPrefix "system:" (lower .)) (hasPrefix "kubeadm:" (lower .)) -}}
{{- fail (printf "auth.groups: %q is reserved by Kubernetes" .) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
rbac.namespaces must not list the release namespace: it holds k9w's own Secrets
(session and TOTP keys, user records), which editors must never be able to
touch. Also refuses duplicates.
*/}}
{{- define "k9w.checkRBAC" -}}
{{- range .Values.rbac.namespaces -}}
{{- if eq . $.Release.Namespace -}}
{{- fail (printf "rbac.namespaces: %q is the release namespace; k9w's own Secrets live there and editors must not be bound in it (list the namespaces editors may change, or set rbac.editorClusterWide)" .) -}}
{{- end -}}
{{- end -}}
{{- if ne (len .Values.rbac.namespaces) (len (uniq .Values.rbac.namespaces)) -}}
{{- fail "rbac.namespaces: duplicate namespace" -}}
{{- end -}}
{{- end -}}

{{/*
k9w's own Secrets: its state, wherever the pod runs. The chart creates them
empty and the Role lets k9w get and update these names only, so the two lists
are one. Fixed names: one release per namespace. k9w-conv-0 to k9w-conv-15 hold the
assistant's conversations, sealed (ADR 0014).
*/}}
{{- define "k9w.secretNames" -}}
k9w-users k9w-keys k9w-ai k9w-clusters k9w-logins k9w-activity k9w-stats k9w-ai-usage k9w-portforwards k9w-challenges{{ range $i := until 16 }} k9w-conv-{{ $i }}{{ end }}
{{- end -}}

{{/*
Several pods keep nothing on a volume: their state is in the Secrets, and no pod
has the whole audit log, which is their stdout and the webhook.
*/}}
{{- define "k9w.checkReplicas" -}}
{{- if gt (int .Values.replicaCount) 1 -}}
{{- if ((.Values.audit).persistence).enabled -}}
{{- fail "audit.persistence: an audit file is for one replica; with replicaCount above 1 the full audit log is the stdout of the pods and audit.webhook" -}}
{{- end -}}
{{- if .Values.persistence.enabled -}}
{{- fail "persistence: with replicaCount above 1 k9w keeps nothing on a volume (statistics are in the Secret k9w-stats, the full audit log is stdout and audit.webhook). To keep the statistics of a stats.json on an existing volume, upgrade once with replicaCount=1 first" -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* Namespaces only k9w:admin may reach through k9w: the release namespace and protectedNamespaces. */}}
{{- define "k9w.protectedNamespaces" -}}
{{- concat (list .Release.Namespace) .Values.protectedNamespaces | uniq | join "," -}}
{{- end -}}

{{- /*
Scheduled backups to object storage (backup.objectStorage, ADR 0017), nil-safe with
`helm upgrade --reuse-values` from a chart without it. Refuses an incomplete configuration.
JSON: on, webIdentity, port and stsPort (the ports of the endpoint and of STS, for the
NetworkPolicy).
*/ -}}
{{- define "k9w.objectStorage" -}}
{{- $ob := ((.Values.backup).objectStorage) | default dict -}}
{{- $r := dict "on" false "webIdentity" false "port" 443 "stsPort" 443 -}}
{{- if $ob.enabled -}}
{{- if not $ob.endpoint }}{{ fail "backup.objectStorage.enabled needs backup.objectStorage.endpoint, e.g. https://s3.eu-west-1.amazonaws.com" }}{{ end -}}
{{- if not $ob.bucket }}{{ fail "backup.objectStorage.enabled needs backup.objectStorage.bucket" }}{{ end -}}
{{- if not $ob.recipients }}{{ fail "backup.objectStorage.enabled needs backup.objectStorage.recipients: the age public keys (age1...) the backups are encrypted to" }}{{ end -}}
{{- $secret := ($ob.credentials).existingSecret -}}
{{- $role := ($ob.webIdentity).roleArn -}}
{{- if and $secret $role }}{{ fail "backup.objectStorage: credentials.existingSecret and webIdentity.roleArn exclude each other" }}{{ end -}}
{{- if not (or $secret $role) }}{{ fail "backup.objectStorage needs credentials.existingSecret (a Secret with an access key) or webIdentity.roleArn (IRSA)" }}{{ end -}}
{{- $u := urlParse $ob.endpoint -}}
{{- if and (eq $u.scheme "http") (not $ob.allowHTTP) }}{{ fail "backup.objectStorage.endpoint is http: set backup.objectStorage.allowHTTP (the requests are signed, not encrypted)" }}{{ end -}}
{{- $port := 443 -}}
{{- if eq $u.scheme "http" }}{{ $port = 80 }}{{ end -}}
{{- with regexFind ":[0-9]+$" $u.host }}{{ $port = trimPrefix ":" . | atoi }}{{ end -}}
{{- $_ := set $r "on" true -}}
{{- $_ := set $r "webIdentity" (not (empty $role)) -}}
{{- $_ := set $r "port" $port -}}
{{- with ($ob.webIdentity).stsEndpoint -}}
{{- $su := urlParse . -}}
{{- if ne $su.scheme "https" }}{{ fail "backup.objectStorage.webIdentity.stsEndpoint must be an https URL (the web identity token and the credentials go through it)" }}{{ end -}}
{{- with regexFind ":[0-9]+$" $su.host }}{{ $_ := set $r "stsPort" (trimPrefix ":" . | atoi) }}{{ end -}}
{{- end -}}
{{- if and (($ob.webIdentity).stsCaConfigMap) (not $role) }}{{ fail "backup.objectStorage.webIdentity.stsCaConfigMap needs webIdentity.roleArn: it is the CA of the STS endpoint (caConfigMap is the storage's)" }}{{ end -}}
{{- end -}}
{{- toJson $r -}}
{{- end -}}

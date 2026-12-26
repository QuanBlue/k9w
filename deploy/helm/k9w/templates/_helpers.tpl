{{/* Name of namespaced objects. */}}
{{- define "k9w.fullname" -}}
{{- if contains .Chart.Name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name .Chart.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{/* CronJob names are limited to 52 characters. */}}
{{- define "k9w.scannerName" -}}
{{- printf "%s-scanner" (include "k9w.fullname" . | trunc 44 | trimSuffix "-") -}}
{{- end -}}

{{- define "k9w.scannerLabels" -}}
app.kubernetes.io/name: k9w-security-scanner
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{/* Prefix of cluster-scoped objects: unique per namespace and release. */}}
{{- define "k9w.clusterName" -}}
{{- printf "%s-%s" .Release.Namespace (include "k9w.fullname" .) | trunc 50 | trimSuffix "-" -}}
{{- end -}}

{{/*
The ServiceAccount the pod runs as and the roles are bound to: serviceAccount.name
(an existing one) or the one the chart creates. Nil-safe for `--reuse-values`.
*/}}
{{- define "k9w.serviceAccountName" -}}
{{- $sa := .Values.serviceAccount | default dict -}}
{{- $name := $sa.name | default "" -}}
{{- if $name -}}
{{- if eq $name "default" -}}
{{- fail "serviceAccount.name: not \"default\": every pod of the namespace without an account of its own would get k9w's rights" -}}
{{- end -}}
{{- if eq $name (printf "%s-volstats" (include "k9w.fullname" .)) -}}
{{- fail "serviceAccount.name: that is the ServiceAccount of the volume statistics" -}}
{{- end -}}
{{- if and (.Values.security).enabled ((.Values.security).scanner).enabled (eq $name (include "k9w.scannerName" .)) -}}
{{- fail "serviceAccount.name: that is the ServiceAccount of the image scanner" -}}
{{- end -}}
{{- if $sa.annotations -}}
{{- fail "serviceAccount.annotations: the chart does not touch an existing account (serviceAccount.name); annotate it yourself" -}}
{{- end -}}
{{- $name -}}
{{- else -}}
{{- include "k9w.fullname" . -}}
{{- end -}}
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
Refuses a memory limit below the least k9w runs with (docs/deploy.md "Memory"): one
password hash alone takes 64 MiB. No limit is allowed. Takes the limit, a quantity.
*/}}
{{- define "k9w.checkMemory" -}}
{{- $q := . -}}
{{- if not (kindIs "invalid" $q) -}}
{{- $s := toString $q -}}
{{- $units := dict "" 1.0 "m" 0.001 "k" 1000.0 "M" 1000000.0 "G" 1000000000.0 "T" 1000000000000.0 "P" 1000000000000000.0 "E" 1000000000000000000.0 "Ki" 1024.0 "Mi" 1048576.0 "Gi" 1073741824.0 "Ti" 1099511627776.0 "Pi" 1125899906842624.0 "Ei" 1152921504606846976.0 -}}
{{- $unit := regexFind "(m|k|M|G|T|P|E|Ki|Mi|Gi|Ti|Pi|Ei)$" $s -}}
{{- $bytes := mulf (float64 (trimSuffix $unit $s)) (get $units $unit) -}}
{{- if lt (float64 $bytes) 134217728.0 -}}
{{- fail (printf "resources.limits.memory %q is below 128Mi, the least k9w runs with: it would be OOM-killed at a sign-in. Use 192Mi (the default) or more, or remove the limit (docs/deploy.md \"Memory\")" $s) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
Parsed external URL as a dict: scheme, host (no port), path (base path, "" at the
root). Fails with a clear message on bad input.
*/}}
{{/*
The address browsers use: externalURL, or https://<ingress.host><ingress.path>
(httpRoute.hostname / httpRoute.path for Gateway API). When both are set they must agree.
*/}}
{{- define "k9w.externalURL" -}}
{{- $ext := .Values.externalURL | default "" | trim -}}
{{- $ing := .Values.ingress.host | default "" | trim -}}
{{- $rt := .Values.httpRoute.hostname | default "" | trim -}}
{{- $built := "" -}}
{{- if $ing -}}
{{- $p := trimAll "/" (.Values.ingress.path | default "" | trim) -}}
{{- $built = printf "https://%s%s" $ing (ternary (printf "/%s" $p) "" (ne $p "")) -}}
{{- end -}}
{{- if $rt -}}
{{- $p := trimAll "/" (.Values.httpRoute.path | default "" | trim) -}}
{{- $r := printf "https://%s%s" $rt (ternary (printf "/%s" $p) "" (ne $p "")) -}}
{{- if and $built (ne $built $r) -}}
{{- fail (printf "ingress.host/path (%s) and httpRoute.hostname/path (%s) differ; set one of them" $built $r) -}}
{{- end -}}
{{- $built = $r -}}
{{- end -}}
{{- if and $ext $built (ne (trimSuffix "/" $ext) $built) -}}
{{- fail (printf "externalURL %q and the host/path of the Ingress or HTTPRoute (%s) differ; leave externalURL empty" $ext $built) -}}
{{- end -}}
{{- $built | default $ext -}}
{{- end -}}

{{- define "k9w.url" -}}
{{- $raw := include "k9w.externalURL" . -}}
{{- if not $raw -}}
{{- fail "externalURL is required: set ingress.host (and ingress.path for a sub path, e.g. host a.com, path /k9w), httpRoute.hostname, or externalURL (e.g. http://localhost:8080 for a port-forward trial)" -}}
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
{{- $port := "" -}}
{{- if regexMatch ":[0-9]+$" $hostport -}}
{{- $port = regexReplaceAll "^.*:" $hostport "" -}}
{{- end -}}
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
{{- dict "scheme" $u.scheme "host" $host "port" $port "path" $path "loopback" $loopback | toJson -}}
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
{{- if eq . "k9w:cluster-admin" -}}
{{- fail "auth.groups: k9w:cluster-admin is reserved: give the role cluster-admin in a cluster's access table instead" -}}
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
Resolved list of namespaces for per-namespace access-table impersonation
(rbac.accessNamespaces). Accepts a list of namespace names or the string
"all-existing" (alone or inside the list). When "all-existing" is present,
Helm lookup lists existing cluster namespaces at install/upgrade time,
excluding kube-system, kube-public, kube-node-lease and the release namespace.
Never emits a wildcard. Returns JSON {"list": [...], "usesAllExisting": bool}.
Nil-safe for `--reuse-values`.
*/}}
{{- define "k9w.accessNamespaces" -}}
{{- $raw := (.Values.rbac).accessNamespaces -}}
{{- $items := list -}}
{{- if kindIs "string" $raw -}}
  {{- if ne $raw "all-existing" -}}
    {{- fail (printf "rbac.accessNamespaces: string value must be \"all-existing\", got %q" $raw) -}}
  {{- end -}}
  {{- $items = list $raw -}}
{{- else if kindIs "slice" $raw -}}
  {{- $items = $raw -}}
{{- else if not (empty $raw) -}}
  {{- fail "rbac.accessNamespaces: must be a list of namespaces or \"all-existing\"" -}}
{{- end -}}
{{- $excluded := list "kube-system" "kube-public" "kube-node-lease" .Release.Namespace -}}
{{- $out := list -}}
{{- $usesAll := false -}}
{{- range $entry := $items -}}
  {{- if eq $entry "all-existing" -}}
    {{- $usesAll = true -}}
    {{- $res := lookup "v1" "Namespace" "" "" -}}
    {{- $found := list -}}
    {{- if and $res (hasKey $res "items") -}}
      {{- range $nsObj := ($res.items | default list) -}}
        {{- $name := (($nsObj.metadata).name) | default "" -}}
        {{- if and $name (not (has $name $excluded)) -}}
          {{- $found = append $found $name -}}
        {{- end -}}
      {{- end -}}
    {{- end -}}
    {{- range $name := ($found | sortAlpha) -}}
      {{- if not (has $name $out) -}}
        {{- $out = append $out $name -}}
      {{- end -}}
    {{- end -}}
  {{- else -}}
    {{- if not (has $entry $out) -}}
      {{- $out = append $out $entry -}}
    {{- end -}}
  {{- end -}}
{{- end -}}
{{- dict "list" $out "usesAllExisting" $usesAll | toJson -}}
{{- end -}}

{{/*
rbac.accessBindings must never bind in the release namespace (it holds k9w's own Secrets)
and refuses duplicate namespaces in rbac.accessNamespaces. Nil-safe for `--reuse-values`.
*/}}
{{- define "k9w.checkAccessBindings" -}}
{{- $raw := (.Values.rbac).accessNamespaces -}}
{{- $nss := list -}}
{{- if kindIs "string" $raw -}}
  {{- if ne $raw "all-existing" -}}
    {{- fail (printf "rbac.accessNamespaces: string value must be \"all-existing\", got %q" $raw) -}}
  {{- end -}}
  {{- $nss = list $raw -}}
{{- else if kindIs "slice" $raw -}}
  {{- $nss = $raw -}}
{{- end -}}
{{- range $nss -}}
{{- if eq . $.Release.Namespace -}}
{{- fail (printf "rbac.accessBindings: rbac.accessNamespaces must not include the release namespace %q because k9w's own Secrets live there" .) -}}
{{- end -}}
{{- end -}}
{{- if ne (len $nss) (len (uniq $nss)) -}}
{{- fail "rbac.accessNamespaces: duplicate namespace" -}}
{{- end -}}
{{- end -}}

{{/*
rbac.editorSecrets: whether editors may read Secrets (none, namespaces or all), checked.
"namespaces" binds the read in each rbac.namespaces entry; it cannot go with
rbac.editorClusterWide (use "all"). "all" binds it cluster-wide, which Kubernetes cannot
limit to some namespaces, so it needs the release namespace (k9w's own Secrets) to be hidden
by k9w itself: protect.releaseNamespace "namespace" (the whole namespace) or "objects"
(k9w's own objects). Both are the chart's own settings and are always one of the two, but
the check keeps "all" from ever being rendered without them. Nil-safe for `--reuse-values`.
*/}}
{{- define "k9w.editorSecrets" -}}
{{- $mode := ((.Values.rbac).editorSecrets) | default "none" | toString -}}
{{- if not (has $mode (list "none" "namespaces" "all")) -}}
{{- fail (printf "rbac.editorSecrets: %q is not none, namespaces or all" $mode) -}}
{{- end -}}
{{- if and (eq $mode "namespaces") .Values.rbac.editorClusterWide -}}
{{- fail "rbac.editorSecrets=namespaces cannot go with rbac.editorClusterWide: editors write everywhere, so a read limited to rbac.namespaces would not match; use rbac.editorSecrets=all" -}}
{{- end -}}
{{- if and (eq $mode "all") (not (has (include "k9w.protectMode" .) (list "namespace" "objects"))) -}}
{{- fail "rbac.editorSecrets=all needs k9w to hide its own Secrets: set protect.releaseNamespace to namespace or objects" -}}
{{- end -}}
{{- $mode -}}
{{- end -}}

{{/*
k9w's own Secrets: its state, wherever the pod runs. The chart creates them
empty and the Role lets k9w get and update these names only, so the two lists
are one. Fixed names: one release per namespace. k9w-settings holds live
runtime Admin overrides; k9w-conv-0 to k9w-conv-15 hold the assistant's
conversations, sealed (ADR 0014); k9w-history-0 to k9w-history-7 the object
change history, sealed; k9w-user-stats the statistics per user; k9w-events-0 to
k9w-events-7 what was refused and the questions behind it, sealed. k9w-alertmanager holds the hashed tokens of the alerts
receiver and the external alerts it was sent (alerts.receiver).
*/}}
{{- define "k9w.secretNames" -}}
k9w-users k9w-keys k9w-ai k9w-clusters k9w-logins k9w-activity k9w-stats k9w-user-stats k9w-ai-usage k9w-portforwards k9w-challenges k9w-prefs k9w-rightsizing k9w-alerts k9w-alertmanager k9w-settings k9w-security k9w-security-images{{ range $i := until 16 }} k9w-conv-{{ $i }}{{ end }}{{ range $i := until 8 }} k9w-history-{{ $i }}{{ end }}{{ range $i := until 8 }} k9w-events-{{ $i }}{{ end }}
{{- end -}}

{{/*
Several pods keep nothing on a volume: their state is in the Secrets, and no pod
has the whole audit log, which is their stdout and the webhook.
*/}}
{{- define "k9w.checkReplicas" -}}
{{- $persist := ((.Values.persistence | default dict).enabled) -}}
{{- $auditPersist := (((.Values.audit | default dict).persistence | default dict).enabled) -}}
{{- if gt (int .Values.replicaCount) 1 -}}
{{- if $auditPersist -}}
{{- fail "audit.persistence: an audit file is for one replica; with replicaCount above 1 the full audit log is the stdout of the pods and audit.webhook" -}}
{{- end -}}
{{- if $persist -}}
{{- fail "persistence: with replicaCount above 1 k9w keeps nothing on a volume (statistics are in the Secret k9w-stats, the full audit log is stdout and audit.webhook). To keep the statistics of a stats.json on an existing volume, upgrade once with replicaCount=1 first" -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
How k9w protects its own namespace from everyone but k9w:super-admin (protect.releaseNamespace):
"namespace" hides the whole namespace, "objects" shows it read-only and hides only k9w's own
objects (for a namespace shared with other software). "auto" (the default) is "namespace" in a
namespace made for k9w (named like the release, or "k9w") and "objects" anywhere else.
Nil-safe for `--reuse-values`.
*/}}
{{- define "k9w.protectMode" -}}
{{- $mode := (.Values.protect | default dict).releaseNamespace | default "auto" -}}
{{- if eq $mode "auto" -}}
{{- if or (eq .Release.Namespace .Release.Name) (eq .Release.Namespace "k9w") -}}namespace{{- else -}}objects{{- end -}}
{{- else -}}
{{- $mode -}}
{{- end -}}
{{- end -}}

{{/*
Namespaces only k9w:super-admin may reach through k9w: protectedNamespaces, and the release
namespace unless it is shared (protect mode "objects"; a namespace listed in protectedNamespaces
stays hidden whole in both modes).
*/}}
{{- define "k9w.protectedNamespaces" -}}
{{- if eq (include "k9w.protectMode" .) "objects" -}}
{{- .Values.protectedNamespaces | uniq | join "," -}}
{{- else -}}
{{- concat (list .Release.Namespace) .Values.protectedNamespaces | uniq | join "," -}}
{{- end -}}
{{- end -}}

{{/*
Names of k9w's own objects besides the ones that start with the chart's fullname or "k9w"
(protect mode "objects"): an existing ServiceAccount, existing claims, and the existing Secrets the pod
mounts (AI keys, Prometheus credentials, backup credentials, the audit webhook token, the Ingress TLS
Secret, and Telegram alert token Secrets).
*/}}
{{- define "k9w.ownObjectNames" -}}
{{- $names := list (include "k9w.serviceAccountName" .) -}}
{{- if ((.Values.persistence | default dict).existingClaim) -}}{{- $names = append $names .Values.persistence.existingClaim -}}{{- end -}}
{{- if ((.Values.audit).persistence).existingClaim -}}{{- $names = append $names .Values.audit.persistence.existingClaim -}}{{- end -}}
{{- if ((.Values.ai).existingSecret) -}}{{- $names = append $names .Values.ai.existingSecret -}}{{- end -}}
{{- /* The other Secrets k9w mounts from its namespace: with rbac.editorSecrets an editor may read Secrets, so they are hidden too. */ -}}
{{- $ob := ((.Values.backup | default dict).objectStorage) | default dict -}}
{{- if (($ob.credentials) | default dict).existingSecret -}}{{- $names = append $names $ob.credentials.existingSecret -}}{{- end -}}
{{- $hook := ((.Values.audit | default dict).webhook) | default dict -}}
{{- if (($hook.tokenSecret) | default dict).name -}}{{- $names = append $names $hook.tokenSecret.name -}}{{- end -}}
{{- if ((.Values.ingress | default dict).tls | default dict).secretName -}}{{- $names = append $names .Values.ingress.tls.secretName -}}{{- end -}}
{{- $tg := ((.Values.alerts | default dict).telegram) | default dict -}}
{{- if $tg.existingSecret -}}{{- $names = append $names $tg.existingSecret -}}{{- end -}}
{{- if $tg.existingSecrets -}}{{- $names = append $names $tg.existingSecrets -}}{{- end -}}
{{- if $tg.existingTokensSecret -}}{{- $names = append $names $tg.existingTokensSecret -}}{{- end -}}
{{- range $id := (keys ($tg.clusters | default dict) | sortAlpha) -}}
{{- $tc := index $tg.clusters $id | default dict -}}
{{- if $tc.existingSecret -}}{{- $names = append $names $tc.existingSecret -}}{{- end -}}
{{- end -}}
{{- $mmPlan := include "k9w.alertsMMPlan" . | fromJson -}}
{{- if $mmPlan.existingSecrets -}}{{- $names = append $names $mmPlan.existingSecrets -}}{{- end -}}
{{- range $id := (keys ($mmPlan.clusterSecrets | default dict) | sortAlpha) -}}
{{- $mc := index $mmPlan.clusterSecrets $id | default dict -}}
{{- if $mc.secretName -}}{{- $names = append $names $mc.secretName -}}{{- end -}}
{{- end -}}
{{- $ai := .Values.ai | default dict -}}
{{- $prom := (($ai.metrics | default dict).prometheus) | default dict -}}
{{- if (($prom.auth) | default dict).existingSecret -}}{{- $names = append $names $prom.auth.existingSecret -}}{{- end -}}
{{- range (((.Values.clusters | default dict).remote) | default list) -}}
{{- if and (kindIs "map" .) .existingSecret -}}{{- $names = append $names (toString .existingSecret) -}}{{- end -}}
{{- end -}}
{{- $metrics := .Values.metrics | default dict -}}
{{- if $metrics.existingSecrets -}}{{- $names = append $names $metrics.existingSecrets -}}{{- end -}}
{{- range $id := (keys ($metrics.clusters | default dict) | sortAlpha) -}}
{{- $mc := index $metrics.clusters $id | default dict -}}
{{- if (($mc.auth | default dict).existingSecret) -}}{{- $names = append $names $mc.auth.existingSecret -}}{{- end -}}
{{- end -}}
{{- range (.Values.imagePullSecrets | default list) -}}
{{- if and (kindIs "map" .) .name -}}{{- $names = append $names (toString .name) -}}{{- end -}}
{{- end -}}
{{- $scanner := ((.Values.security).scanner) | default dict -}}
{{- if and (.Values.security).enabled $scanner.enabled -}}
{{- $names = append $names (include "k9w.scannerName" .) -}}
{{- $names = concat $names ($scanner.registrySecrets | default list) -}}
{{- if ($scanner.cache).existingClaim -}}{{- $names = append $names $scanner.cache.existingClaim -}}{{- end -}}
{{- range $scanner.proxyEnv -}}
{{- if ((.valueFrom).secretKeyRef).name -}}{{- $names = append $names .valueFrom.secretKeyRef.name -}}{{- end -}}
{{- end -}}
{{- end -}}
{{- $names | uniq | join "," -}}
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
{{- if $role -}}
{{- include "k9w.checkAudience" (dict "audience" (($ob.webIdentity).audience | default "sts.amazonaws.com") "api" (($ob.webIdentity).apiAudiences | default list)) -}}
{{- end -}}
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

{{- /*
Fails for an audience of the web identity token that an API server accepts: the token goes
to the STS endpoint, and with such an audience it would work there as k9w's ServiceAccount.
Known are the default audiences of common distributions, and those the operator names in
webIdentity.apiAudiences; k9w itself also compares the token with its own at start.
Takes a dict: audience, api (a list).
*/ -}}
{{- define "k9w.checkAudience" -}}
{{- $a := .audience | toString | trim | lower -}}
{{- $declared := false -}}
{{- range .api }}{{ if eq (. | toString | trim | lower | trimSuffix "/") (trimSuffix "/" $a) }}{{ $declared = true }}{{ end }}{{ end -}}
{{- if or (not $a) $declared (has $a (list "api" "kubernetes" "k3s" "rke2")) (regexMatch "^(https?://)?kubernetes(\\.default(\\.svc(\\.[a-z0-9.-]+)?)?)?\\.?(:[0-9]+)?(/.*)?$" $a) (hasPrefix "https://container.googleapis.com/" $a) -}}
{{- fail (printf "backup.objectStorage.webIdentity.audience %q is an audience of the Kubernetes API server (or empty): whoever receives the token at the STS endpoint could use it against the cluster as k9w. Use the audience of the identity provider registered with your cloud (sts.amazonaws.com on AWS)" .audience) -}}
{{- end -}}
{{- end -}}

{{- /*
Fails unless the argument is an age recipient with a good checksum (bech32, BIP 173): the
schema's pattern cannot see a mistyped character, and k9w would only refuse it after the
rollout, while the old pods go on encrypting to the old key. Takes the recipient. Sprig has
no bit operators, so the XOR goes bit by bit.
*/ -}}
{{- define "k9w.checkRecipient" -}}
{{- $bad := "backup.objectStorage.recipients: %s is not a valid age recipient (%s): copy the whole age1... public key again" -}}
{{- $short := . | trunc 12 -}}
{{- if not (regexMatch "^age1[02-9ac-hj-np-z]{51}[qs][02-9ac-hj-np-z]{6}$" .) -}}
{{- fail (printf $bad $short "wrong form") -}}
{{- end -}}
{{- $values := dict -}}
{{- range $i, $c := splitList "" "qpzry9x8gf2tvdw0s3jn54khce6mua7l" -}}
{{- $_ := set $values $c $i -}}
{{- end -}}
{{- /* "age" expanded: the high bits of its letters, 0, their low bits. */ -}}
{{- $data := list 3 3 3 0 1 7 5 -}}
{{- range $c := splitList "" (trimPrefix "age1" .) -}}
{{- $data = append $data (get $values $c) -}}
{{- end -}}
{{- $generator := list 996825010 642813549 513874426 1027748829 705979059 -}}
{{- $chk := 1 -}}
{{- range $v := $data -}}
{{- $top := div $chk 33554432 -}}
{{- $chk = add (mul (mod $chk 33554432) 32) $v -}}
{{- range $g := $generator -}}
{{- if eq (mod $top 2) 1 -}}
{{- $a := $chk -}}
{{- $b := $g -}}
{{- $x := 0 -}}
{{- $bit := 1 -}}
{{- range until 30 -}}
{{- if ne (mod $a 2) (mod $b 2) -}}
{{- $x = add $x $bit -}}
{{- end -}}
{{- $a = div $a 2 -}}
{{- $b = div $b 2 -}}
{{- $bit = mul $bit 2 -}}
{{- end -}}
{{- $chk = $x -}}
{{- end -}}
{{- $top = div $top 2 -}}
{{- end -}}
{{- end -}}
{{- if ne (int $chk) 1 -}}
{{- fail (printf $bad $short "bad checksum, a typo?") -}}
{{- end -}}
{{- end -}}

{{/*
The AI API keys written in ai.config.providers[].apiKey, by provider id, as JSON. They go into
the <fullname>-ai-apikeys Secret, never into the ConfigMap. Empty when the assistant is off.
*/}}
{{- define "k9w.aiValueKeys" -}}
{{- $keys := dict }}
{{- if and .Values.ai.enabled .Values.ai.config (kindIs "slice" .Values.ai.config.providers) }}
{{- range .Values.ai.config.providers }}
{{- if and (kindIs "map" .) (hasKey . "apiKey") }}
{{- $id := toString .id }}
{{- if not $id }}{{ fail "ai.config.providers[].apiKey: the provider has no id" }}{{ end }}
{{- if not (toString .apiKey | trim) }}{{ fail (printf "ai.config.providers %s: apiKey is empty" $id) }}{{ end }}
{{- if or .apiKeyFile .apiKeyEnv }}{{ fail (printf "ai.config.providers %s: apiKey excludes apiKeyFile and apiKeyEnv; use one" $id) }}{{ end }}
{{- if hasKey $keys $id }}{{ fail (printf "ai.config.providers %s: duplicate provider id" $id) }}{{ end }}
{{- $_ := set $keys $id (toString .apiKey) }}
{{- end }}
{{- end }}
{{- end }}
{{- toJson $keys }}
{{- end }}

{{/*
Telegram alerts plan: supports the canonical `alerts.telegram.clusters` +
`alerts.telegram.existingSecrets` shape (with optional declarative `chatId`) as well as
legacy `token`, `tokens`, `existingSecret`/`tokenKey`, and `existingTokensSecret` keys for
upgrades. `clusters.<id>` token/existingSecret wins over legacy keys for the same cluster.
Nil-safe for `--reuse-values`.
JSON: valueTokens, clusterSecrets, existingSecrets, legacyPrimarySecret, legacyUsed, configClusters.
*/}}
{{- define "k9w.alertsTGPlan" -}}
{{- $tg := ((.Values.alerts | default dict).telegram) | default dict -}}
{{- $exSecs := ternary "" (toString $tg.existingSecrets | trim) (kindIs "invalid" $tg.existingSecrets) -}}
{{- $legacyExToks := ternary "" (toString $tg.existingTokensSecret | trim) (kindIs "invalid" $tg.existingTokensSecret) -}}
{{- if and $exSecs $legacyExToks -}}
{{- fail "alerts.telegram.existingSecrets and legacy alerts.telegram.existingTokensSecret exclude each other; use existingSecrets" -}}
{{- end -}}
{{- $effectiveExSecs := default $legacyExToks $exSecs -}}
{{- $valueTokens := dict -}}
{{- $clusterSecrets := dict -}}
{{- $configClusters := dict -}}
{{- $newKeys := dict -}}
{{- $rawClusters := $tg.clusters | default dict -}}
{{- range $id := (keys $rawClusters | sortAlpha) -}}
{{- $k := toString $id -}}
{{- if or (gt (len $k) 40) (not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" $k)) -}}
{{- fail (printf "alerts.telegram.clusters: %q is not a valid cluster id / Secret key (use lowercase letters, digits and '-', at most 40 characters)" $k) -}}
{{- end -}}
{{- $c := index $rawClusters $id -}}
{{- if not (kindIs "map" $c) -}}
{{- fail (printf "alerts.telegram.clusters.%s must be a map" $k) -}}
{{- end -}}
{{- $rawTok := ternary "" (toString $c.token) (kindIs "invalid" $c.token) -}}
{{- $tok := trim $rawTok -}}
{{- $exSec := ternary "" (toString $c.existingSecret | trim) (kindIs "invalid" $c.existingSecret) -}}
{{- $secKey := ternary "" (toString $c.secretKey | trim) (kindIs "invalid" $c.secretKey) -}}
{{- $hasChatId := and (hasKey $c "chatId") (not (kindIs "invalid" $c.chatId)) -}}
{{- $name := "" -}}
{{- if and (hasKey $c "name") (not (kindIs "invalid" $c.name)) -}}
{{- if not (kindIs "string" $c.name) -}}
{{- fail (printf "alerts.telegram.clusters.%s.name must be a string" $k) -}}
{{- end -}}
{{- if regexMatch "[\\x00-\\x1f\\x7f-\\x9f]" $c.name -}}
{{- fail (printf "alerts.telegram.clusters.%s.name must not contain control characters" $k) -}}
{{- end -}}
{{- $name = trim $c.name -}}
{{- if gt (len (splitList "" $name)) 64 -}}
{{- fail (printf "alerts.telegram.clusters.%s.name must be at most 64 characters" $k) -}}
{{- end -}}
{{- end -}}
{{- if and (ne $rawTok "") (not $tok) -}}
{{- fail (printf "alerts.telegram.clusters.%s.token is empty" $k) -}}
{{- end -}}
{{- if and $tok $exSec -}}
{{- fail (printf "alerts.telegram.clusters.%s: token and existingSecret exclude each other; use one" $k) -}}
{{- end -}}
{{- if and $secKey (not $exSec) -}}
{{- fail (printf "alerts.telegram.clusters.%s.secretKey requires existingSecret" $k) -}}
{{- end -}}
{{- $entry := dict -}}
{{- if $hasChatId -}}
{{- if not (or (kindIs "int" $c.chatId) (kindIs "int64" $c.chatId) (kindIs "float64" $c.chatId)) -}}
{{- fail (printf "alerts.telegram.clusters.%s.chatId must be a negative integer" $k) -}}
{{- end -}}
{{- $chatId := int64 $c.chatId -}}
{{- if or (ne (float64 $chatId) (float64 $c.chatId)) (ge $chatId (int64 0)) -}}
{{- fail (printf "alerts.telegram.clusters.%s.chatId must be a negative group chat ID (e.g. -1001234567890)" $k) -}}
{{- end -}}
{{- $_ := set $entry "chatId" $chatId -}}
{{- end -}}
{{- if and (not $tok) (not $exSec) (not $hasChatId) -}}
{{- fail (printf "alerts.telegram.clusters.%s: set token, existingSecret or chatId" $k) -}}
{{- end -}}
{{- if and (hasKey $c "receive") (not (kindIs "invalid" $c.receive)) -}}
{{- if not (kindIs "bool" $c.receive) -}}
{{- fail (printf "alerts.telegram.clusters.%s.receive must be true or false" $k) -}}
{{- end -}}
{{- if not $c.receive -}}
{{- if not $hasChatId -}}
{{- fail (printf "alerts.telegram.clusters.%s: receive: false (send-only) needs chatId" $k) -}}
{{- end -}}
{{- $_ := set $entry "receive" false -}}
{{- end -}}
{{- end -}}
{{- if and (hasKey $c "sendResolved") (not (kindIs "invalid" $c.sendResolved)) -}}
{{- if not (kindIs "bool" $c.sendResolved) -}}
{{- fail (printf "alerts.telegram.clusters.%s.sendResolved must be true or false" $k) -}}
{{- end -}}
{{- $_ := set $entry "sendResolved" $c.sendResolved -}}
{{- end -}}
{{- if $name -}}
{{- $_ := set $entry "name" $name -}}
{{- end -}}
{{- if not (empty $entry) -}}
{{- $_ := set $configClusters $k $entry -}}
{{- end -}}
{{- if or $tok $exSec -}}
{{- $_ := set $newKeys $k true -}}
{{- if $tok -}}
{{- $_ := set $valueTokens $k $tok -}}
{{- else -}}
{{- $_ := set $clusterSecrets $k (dict "secretName" $exSec "secretKey" (default "token" $secKey)) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- $legacyTokens := dict -}}
{{- range $id, $tok := ($tg.tokens | default dict) -}}
{{- $k := toString $id -}}
{{- if or (gt (len $k) 40) (not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" $k)) -}}
{{- fail (printf "alerts.telegram.tokens: %q is not a valid cluster id / Secret key (use lowercase letters, digits and '-', at most 40 characters)" $k) -}}
{{- end -}}
{{- $v := ternary "" (toString $tok | trim) (kindIs "invalid" $tok) -}}
{{- if not $v -}}
{{- fail (printf "alerts.telegram.tokens.%s is empty" $k) -}}
{{- end -}}
{{- $_ := set $legacyTokens $k $v -}}
{{- end -}}
{{- $rawPrimary := ternary "" (toString $tg.token) (kindIs "invalid" $tg.token) -}}
{{- if ne $rawPrimary "" -}}
{{- $v := trim $rawPrimary -}}
{{- if not $v -}}
{{- fail "alerts.telegram.token is empty" -}}
{{- end -}}
{{- if hasKey $legacyTokens "default" -}}
{{- fail "alerts.telegram.token and alerts.telegram.tokens.default both set the primary cluster's token; use one" -}}
{{- end -}}
{{- $_ := set $legacyTokens "default" $v -}}
{{- end -}}
{{- $legacyExPrimary := ternary "" (toString $tg.existingSecret | trim) (kindIs "invalid" $tg.existingSecret) -}}
{{- if and (not (hasKey $newKeys "default")) (hasKey $legacyTokens "default") $legacyExPrimary -}}
{{- fail "alerts.telegram.existingSecret and a values token for \"default\" (alerts.telegram.token or alerts.telegram.tokens.default) exclude each other; use one" -}}
{{- end -}}
{{- range $k, $v := $legacyTokens -}}
{{- if not (hasKey $newKeys $k) -}}
{{- $_ := set $valueTokens $k $v -}}
{{- end -}}
{{- end -}}
{{- if and (not (empty $valueTokens)) (ne $effectiveExSecs "") -}}
{{- fail "tokens in the values (alerts.telegram.clusters, alerts.telegram.token or alerts.telegram.tokens) and alerts.telegram.existingSecrets / existingTokensSecret exclude each other: both are mounted at /etc/k9w/alerts/tokens/; use one" -}}
{{- end -}}
{{- $mountLegacyPrimary := and (ne $legacyExPrimary "") (not (hasKey $newKeys "default")) -}}
{{- $legacyUsed := or (not (empty ($tg.tokens | default dict))) (ne $rawPrimary "") (ne $legacyExPrimary "") (ne $legacyExToks "") -}}
{{- toJson (dict "valueTokens" $valueTokens "clusterSecrets" $clusterSecrets "existingSecrets" $effectiveExSecs "legacyPrimarySecret" $mountLegacyPrimary "legacyUsed" $legacyUsed "configClusters" $configClusters) -}}
{{- end -}}

{{/*
Mattermost-compatible alerts plan: supports `alerts.mattermostCompatible` and its
deprecated alias `alerts.mattermost` (setting both fails). Separates inline bot tokens
(into Secret <fullname>-alerts-mm-tokens), per-cluster existingSecret mounts, top-level
existingSecrets, rate limits, and non-secret channel config (into ConfigMap
<fullname>-alerts-config; never holds tokens). channelId is optional (empty runs in
direct-message-only mode, or lets an admin link a channel via code). Nil-safe for `--reuse-values`.
JSON: valueTokens, clusterSecrets, existingSecrets, config, requestsPerMinute, burst,
postsPerMinute, editInterval, suspendDuration, tuned, legacyUsed.
*/}}
{{- define "k9w.alertsMMPlan" -}}
{{- $alerts := .Values.alerts | default dict -}}
{{- $new := $alerts.mattermostCompatible | default dict -}}
{{- $hasOld := and (hasKey $alerts "mattermost") (not (kindIs "invalid" $alerts.mattermost)) -}}
{{- $old := dict -}}
{{- if $hasOld -}}
{{- if not (kindIs "map" $alerts.mattermost) -}}
{{- fail "alerts.mattermost must be a map" -}}
{{- end -}}
{{- $old = $alerts.mattermost -}}
{{- end -}}
{{- $newEx := ternary "" (toString $new.existingSecrets | trim) (kindIs "invalid" $new.existingSecrets) -}}
{{- $newClusters := $new.clusters | default dict -}}
{{- $newRPM := ternary 60 (int $new.requestsPerMinute) (or (not (hasKey $new "requestsPerMinute")) (kindIs "invalid" $new.requestsPerMinute)) -}}
{{- $newBurst := ternary 10 (int $new.burst) (or (not (hasKey $new "burst")) (kindIs "invalid" $new.burst)) -}}
{{- $newPPM := ternary 20 (int $new.postsPerMinute) (or (not (hasKey $new "postsPerMinute")) (kindIs "invalid" $new.postsPerMinute)) -}}
{{- $newEdit := ternary "10s" (default "10s" (toString $new.editInterval | trim)) (or (not (hasKey $new "editInterval")) (kindIs "invalid" $new.editInterval)) -}}
{{- $newSusp := ternary "15m" (default "15m" (toString $new.suspendDuration | trim)) (or (not (hasKey $new "suspendDuration")) (kindIs "invalid" $new.suspendDuration)) -}}
{{- $newActive := or (ne $newEx "") (not (empty $newClusters)) (ne $newRPM 60) (ne $newBurst 10) (ne $newPPM 20) (ne $newEdit "10s") (ne $newSusp "15m") -}}
{{- $oldSet := not (empty $old) -}}
{{- if and $oldSet $newActive -}}
{{- fail "alerts.mattermost and alerts.mattermostCompatible cannot both be set; migrate to alerts.mattermostCompatible and remove alerts.mattermost" -}}
{{- end -}}
{{- $useOld := $oldSet -}}
{{- $mm := ternary $old $new $useOld -}}
{{- $keyPrefix := ternary "alerts.mattermost" "alerts.mattermostCompatible" $useOld -}}
{{- $httpsRE := "^https://([A-Za-z0-9-]+(\\.[A-Za-z0-9-]+)*\\.?|\\[[0-9A-Fa-f:.]+\\])(:[0-9]{1,5})?(/[^\\s?#]*)?$" -}}
{{- $wssRE := "^wss://([A-Za-z0-9-]+(\\.[A-Za-z0-9-]+)*\\.?|\\[[0-9A-Fa-f:.]+\\])(:[0-9]{1,5})?(/[^\\s?#]*)?$" -}}
{{- $exSecs := ternary "" (toString $mm.existingSecrets | trim) (kindIs "invalid" $mm.existingSecrets) -}}
{{- $valueTokens := dict -}}
{{- $clusterSecrets := dict -}}
{{- $configClusters := dict -}}
{{- $rawClusters := $mm.clusters | default dict -}}
{{- range $id := (keys $rawClusters | sortAlpha) -}}
{{- $k := toString $id -}}
{{- if or (gt (len $k) 40) (not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" $k)) -}}
{{- fail (printf "%s.clusters: %q is not a valid cluster id / Secret key (use lowercase letters, digits and '-', at most 40 characters)" $keyPrefix $k) -}}
{{- end -}}
{{- $c := index $rawClusters $id -}}
{{- if not (kindIs "map" $c) -}}
{{- fail (printf "%s.clusters.%s must be a map" $keyPrefix $k) -}}
{{- end -}}
{{- $api := ternary "" (toString $c.apiUrl | trim) (kindIs "invalid" $c.apiUrl) -}}
{{- $ws := ternary "" (toString $c.wsUrl | trim) (kindIs "invalid" $c.wsUrl) -}}
{{- $chan := ternary "" (toString $c.channelId | trim) (kindIs "invalid" $c.channelId) -}}
{{- $del := ternary "" (toString $c.delivery | trim) (kindIs "invalid" $c.delivery) -}}
{{- $name := "" -}}
{{- if and (hasKey $c "name") (not (kindIs "invalid" $c.name)) -}}
{{- if not (kindIs "string" $c.name) -}}
{{- fail (printf "%s.clusters.%s.name must be a string" $keyPrefix $k) -}}
{{- end -}}
{{- if regexMatch "[\\x00-\\x1f\\x7f-\\x9f]" $c.name -}}
{{- fail (printf "%s.clusters.%s.name must not contain control characters" $keyPrefix $k) -}}
{{- end -}}
{{- $name = trim $c.name -}}
{{- if gt (len (splitList "" $name)) 64 -}}
{{- fail (printf "%s.clusters.%s.name must be at most 64 characters" $keyPrefix $k) -}}
{{- end -}}
{{- end -}}
{{- $rawTok := ternary "" (toString $c.token) (kindIs "invalid" $c.token) -}}
{{- $tok := trim $rawTok -}}
{{- $exSec := ternary "" (toString $c.existingSecret | trim) (kindIs "invalid" $c.existingSecret) -}}
{{- $secKey := ternary "" (toString $c.secretKey | trim) (kindIs "invalid" $c.secretKey) -}}
{{- if and (ne $rawTok "") (not $tok) -}}
{{- fail (printf "%s.clusters.%s.token is empty" $keyPrefix $k) -}}
{{- end -}}
{{- if and $tok $exSec -}}
{{- fail (printf "%s.clusters.%s: token and existingSecret exclude each other; use one" $keyPrefix $k) -}}
{{- end -}}
{{- if and $secKey (not $exSec) -}}
{{- fail (printf "%s.clusters.%s.secretKey requires existingSecret" $keyPrefix $k) -}}
{{- end -}}
{{- $hasTarget := or (ne $api "") (ne $ws "") (ne $chan "") (ne $del "") -}}
{{- if and (not $hasTarget) (not $tok) (not $exSec) -}}
{{- fail (printf "%s.clusters.%s: set apiUrl, or token / existingSecret" $keyPrefix $k) -}}
{{- end -}}
{{- if $tok -}}
{{- $_ := set $valueTokens $k $tok -}}
{{- end -}}
{{- if $exSec -}}
{{- $_ := set $clusterSecrets $k (dict "secretName" $exSec "secretKey" (default "token" $secKey)) -}}
{{- end -}}
{{- $entry := dict -}}
{{- if and (hasKey $c "sendResolved") (not (kindIs "invalid" $c.sendResolved)) -}}
{{- if not (kindIs "bool" $c.sendResolved) -}}
{{- fail (printf "%s.clusters.%s.sendResolved must be true or false" $keyPrefix $k) -}}
{{- end -}}
{{- $_ := set $entry "sendResolved" $c.sendResolved -}}
{{- end -}}
{{- if $name -}}{{- $_ := set $entry "name" $name -}}{{- end -}}
{{- if $hasTarget -}}
{{- if not $api -}}
{{- fail (printf "%s.clusters.%s.apiUrl: valid https:// URL is required" $keyPrefix $k) -}}
{{- end -}}
{{- if not (regexMatch $httpsRE $api) -}}
{{- fail (printf "%s.clusters.%s.apiUrl: must be a valid https:// URL without credentials, query or fragment" $keyPrefix $k) -}}
{{- end -}}
{{- if and $ws (not (regexMatch $wssRE $ws)) -}}
{{- fail (printf "%s.clusters.%s.wsUrl: must be a valid wss:// URL without credentials, query or fragment" $keyPrefix $k) -}}
{{- end -}}
{{- if and $chan (not (regexMatch "^[a-z0-9]{26}$" $chan)) -}}
{{- fail (printf "%s.clusters.%s.channelId: must be 26 lowercase letters and digits" $keyPrefix $k) -}}
{{- end -}}
{{- if and $del (not (has $del (list "telegram" "mattermost" "both"))) -}}
{{- fail (printf "%s.clusters.%s.delivery: %q must be telegram, mattermost or both" $keyPrefix $k $del) -}}
{{- end -}}
{{- $_ := set $entry "apiUrl" $api -}}
{{- if $ws -}}{{- $_ := set $entry "wsUrl" $ws -}}{{- end -}}
{{- if $chan -}}{{- $_ := set $entry "channelId" $chan -}}{{- end -}}
{{- if $del -}}{{- $_ := set $entry "delivery" $del -}}{{- end -}}
{{- end -}}
{{- if not (empty $entry) -}}
{{- $_ := set $configClusters $k $entry -}}
{{- end -}}
{{- end -}}
{{- if and (not (empty $valueTokens)) (ne $exSecs "") -}}
{{- fail (printf "tokens in %s.clusters and %s.existingSecrets exclude each other: both are mounted at /etc/k9w/alerts/mm-tokens/; use one" $keyPrefix $keyPrefix) -}}
{{- end -}}
{{- $rpm := ternary 60 (int $mm.requestsPerMinute) (or (not (hasKey $mm "requestsPerMinute")) (kindIs "invalid" $mm.requestsPerMinute)) -}}
{{- $burst := ternary 10 (int $mm.burst) (or (not (hasKey $mm "burst")) (kindIs "invalid" $mm.burst)) -}}
{{- $ppm := ternary 20 (int $mm.postsPerMinute) (or (not (hasKey $mm "postsPerMinute")) (kindIs "invalid" $mm.postsPerMinute)) -}}
{{- $edit := ternary "10s" (default "10s" (toString $mm.editInterval | trim)) (or (not (hasKey $mm "editInterval")) (kindIs "invalid" $mm.editInterval)) -}}
{{- $susp := ternary "15m" (default "15m" (toString $mm.suspendDuration | trim)) (or (not (hasKey $mm "suspendDuration")) (kindIs "invalid" $mm.suspendDuration)) -}}
{{- $tuned := or (ne $rpm 60) (ne $burst 10) (ne $ppm 20) (ne $edit "10s") (ne $susp "15m") -}}
{{- $config := dict -}}
{{- if $configClusters -}}{{- $_ := set $config "clusters" $configClusters -}}{{- end -}}
{{- toJson (dict "valueTokens" $valueTokens "clusterSecrets" $clusterSecrets "existingSecrets" $exSecs "config" $config "requestsPerMinute" $rpm "burst" $burst "postsPerMinute" $ppm "editInterval" $edit "suspendDuration" $susp "tuned" $tuned "legacyUsed" $useOld) -}}
{{- end -}}

{{/*
Mattermost-compatible NetworkPolicy settings: supports `networkPolicy.mattermostCompatible`
and its deprecated alias `networkPolicy.mattermost` (setting both fails). Nil-safe for `--reuse-values`.
JSON: enabled, to, ports, legacyUsed.
*/}}
{{- define "k9w.netpolMM" -}}
{{- $np := .Values.networkPolicy | default dict -}}
{{- $new := $np.mattermostCompatible | default dict -}}
{{- $hasOld := and (hasKey $np "mattermost") (not (kindIs "invalid" $np.mattermost)) -}}
{{- $old := dict -}}
{{- if $hasOld -}}
{{- if not (kindIs "map" $np.mattermost) -}}
{{- fail "networkPolicy.mattermost must be a map" -}}
{{- end -}}
{{- $old = $np.mattermost -}}
{{- end -}}
{{- $newPorts := $new.ports | default list -}}
{{- $newPortsDefault := and (eq (len $newPorts) 1) (eq (int (first $newPorts)) 443) -}}
{{- $newPortsChanged := and (not (empty $newPorts)) (not $newPortsDefault) -}}
{{- $newActive := or (eq (toString $new.enabled) "true") (not (empty $new.to)) $newPortsChanged -}}
{{- $oldSet := not (empty $old) -}}
{{- if and $oldSet $newActive -}}
{{- fail "networkPolicy.mattermost and networkPolicy.mattermostCompatible cannot both be set; migrate to networkPolicy.mattermostCompatible and remove networkPolicy.mattermost" -}}
{{- end -}}
{{- $eff := ternary $old $new $oldSet -}}
{{- $ports := $eff.ports | default (list 443) -}}
{{- toJson (dict "enabled" (eq (toString $eff.enabled) "true") "to" ($eff.to | default list) "ports" $ports "legacyUsed" $oldSet) -}}
{{- end -}}

{{/*
Unified non-secret deployment alerts config rendered into ConfigMap <fullname>-alerts-config
(--alerts-config / K9W_ALERTS_CONFIG). Holds only Telegram group chatIds / optional names and
Mattermost-compatible URLs / optional channelId / delivery / names — never bot tokens.
*/}}
{{- define "k9w.alertsConfig" -}}
{{- $tgPlan := include "k9w.alertsTGPlan" . | fromJson -}}
{{- $mmPlan := include "k9w.alertsMMPlan" . | fromJson -}}
{{- $cfg := dict -}}
{{- $tgCfg := $tgPlan.configClusters | default dict -}}
{{- $mmCfg := ($mmPlan.config | default dict).clusters | default dict -}}
{{- if not (empty $tgCfg) -}}{{- $_ := set $cfg "telegram" (dict "clusters" $tgCfg) -}}{{- end -}}
{{- if not (empty $mmCfg) -}}{{- $_ := set $cfg "mattermost" (dict "clusters" $mmCfg) -}}{{- end -}}
{{- /* alerts.clusters.<id>.config: top-level sections of the Alertmanager configuration (YAML) of a cluster;
alerts.clusters.<id>.bindings: the k9w channels and templates of its receivers. Helm locks what it sets in the console. */ -}}
{{- $amCfg := dict -}}
{{- range $k, $v := ((.Values.alerts).clusters | default dict) -}}
{{- if or (gt (len $k) 40) (not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" $k)) -}}
{{- fail (printf "alerts.clusters: %q is not a valid cluster id (use lowercase letters, digits and '-', at most 40 characters)" $k) -}}
{{- end -}}
{{- if not (kindIs "map" $v) -}}
{{- fail (printf "alerts.clusters.%s must be a map" $k) -}}
{{- end -}}
{{- range $f, $_ := $v -}}
{{- if not (has $f (list "config" "bindings" "rules")) -}}{{- fail (printf "alerts.clusters.%s.%s is not a known key (config, bindings, rules)" $k $f) -}}{{- end -}}
{{- end -}}
{{- $one := dict -}}
{{- if not (kindIs "invalid" $v.bindings) -}}
{{- if not (kindIs "map" $v.bindings) -}}
{{- fail (printf "alerts.clusters.%s.bindings must be a map of receiver name to {channels, template}" $k) -}}
{{- end -}}
{{- $_ := set $one "bindings" $v.bindings -}}
{{- end -}}
{{- if not (kindIs "invalid" $v.config) -}}
{{- if not (kindIs "string" $v.config) -}}
{{- fail (printf "alerts.clusters.%s.config must be a string (the Alertmanager YAML; use a block scalar)" $k) -}}
{{- end -}}
{{- if gt (len $v.config) 65536 -}}
{{- fail (printf "alerts.clusters.%s.config is larger than 64 KiB" $k) -}}
{{- end -}}
{{- if ne (trim $v.config) "" -}}{{- $_ := set $one "config" $v.config -}}{{- end -}}
{{- end -}}
{{- if $v.rules -}}{{- $_ := set $one "rules" $v.rules -}}{{- end -}}
{{- if not (empty $one) -}}{{- $_ := set $amCfg $k $one -}}{{- end -}}
{{- end -}}
{{- if not (empty $amCfg) -}}{{- $_ := set $cfg "alertmanager" (dict "clusters" $amCfg) -}}{{- end -}}
{{- toJson $cfg -}}
{{- end -}}

{{/*
Declarative remote clusters (clusters.remote): separates non-secret topology/access config
for the <fullname>-clusters ConfigMap from inline credentials for the <fullname>-clusters-creds
Secret and existingSecret volume mounts under /etc/k9w/clusters/secrets/<id>/. Nil-safe for
`helm upgrade --reuse-values`.
*/}}
{{- define "k9w.clustersPlan" -}}
{{- $clusters := .Values.clusters | default dict -}}
{{- $items := $clusters.remote | default list -}}
{{- $config := list -}}
{{- $creds := dict -}}
{{- $secretMounts := list -}}
{{- $seenIds := dict -}}
{{- $seenNames := dict -}}
{{- range $idx, $raw := $items -}}
{{- if not (kindIs "map" $raw) -}}
{{- fail (printf "clusters.remote[%d]: must be an object" $idx) -}}
{{- end -}}
{{- $id := ternary "" (toString $raw.id | trim) (kindIs "invalid" $raw.id) -}}
{{- if not $id -}}
{{- fail (printf "clusters.remote[%d]: id is required" $idx) -}}
{{- end -}}
{{- if eq $id "default" -}}
{{- fail "clusters.remote[].id: \"default\" is reserved for the primary cluster" -}}
{{- end -}}
{{- if or (gt (len $id) 40) (not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" $id)) -}}
{{- fail (printf "clusters.remote[%d] (%s): id must be lowercase letters, digits and '-', start and end with a letter or digit, at most 40 characters" $idx $id) -}}
{{- end -}}
{{- if hasKey $seenIds $id -}}
{{- fail (printf "clusters.remote: duplicate cluster id %q" $id) -}}
{{- end -}}
{{- $_ := set $seenIds $id true -}}
{{- $dn := ternary "" (toString $raw.displayName | trim) (kindIs "invalid" $raw.displayName) -}}
{{- $dnKey := lower (default $id $dn) -}}
{{- if hasKey $seenNames $dnKey -}}
{{- fail (printf "clusters.remote (%s): displayName %q conflicts with cluster %q" $id (default $id $dn) (get $seenNames $dnKey)) -}}
{{- end -}}
{{- $_ := set $seenNames $dnKey $id -}}
{{- $existingSecret := ternary "" (toString $raw.existingSecret | trim) (kindIs "invalid" $raw.existingSecret) -}}
{{- $server := ternary "" (toString $raw.server | trim) (kindIs "invalid" $raw.server) -}}
{{- $ctx := ternary "" (toString $raw.context | trim) (kindIs "invalid" $raw.context) -}}
{{- $kc := ternary "" (toString $raw.kubeconfig) (kindIs "invalid" $raw.kubeconfig) -}}
{{- $tok := ternary "" (toString $raw.token) (kindIs "invalid" $raw.token) -}}
{{- $caData := ternary "" (toString $raw.caData) (kindIs "invalid" $raw.caData) -}}
{{- $cert := ternary "" (toString $raw.clientCert) (kindIs "invalid" $raw.clientCert) -}}
{{- $key := ternary "" (toString $raw.clientKey) (kindIs "invalid" $raw.clientKey) -}}
{{- $kcKey := ternary "" (toString $raw.kubeconfigKey | trim) (kindIs "invalid" $raw.kubeconfigKey) -}}
{{- $tokKey := ternary "" (toString $raw.tokenKey | trim) (kindIs "invalid" $raw.tokenKey) -}}
{{- $caKey := ternary "" (toString $raw.caKey | trim) (kindIs "invalid" $raw.caKey) -}}
{{- $certKey := ternary "" (toString $raw.clientCertKey | trim) (kindIs "invalid" $raw.clientCertKey) -}}
{{- $keyKey := ternary "" (toString $raw.clientKeyKey | trim) (kindIs "invalid" $raw.clientKeyKey) -}}
{{- $hasInlineSecret := or (ne (trim $kc) "") (ne (trim $tok) "") (ne (trim $cert) "") (ne (trim $key) "") -}}
{{- $hasKeyField := or (ne $kcKey "") (ne $tokKey "") (ne $caKey "") (ne $certKey "") (ne $keyKey "") -}}
{{- if and $existingSecret $hasInlineSecret -}}
{{- fail (printf "clusters.remote (%s): existingSecret and inline credentials (kubeconfig/token/clientCert/clientKey) exclude each other" $id) -}}
{{- end -}}
{{- if and (not $existingSecret) $hasKeyField -}}
{{- fail (printf "clusters.remote (%s): *Key fields require existingSecret" $id) -}}
{{- end -}}
{{- if and $caKey (ne (trim $caData) "") -}}
{{- fail (printf "clusters.remote (%s): caKey and caData exclude each other" $id) -}}
{{- end -}}
{{- $entry := dict "id" $id -}}
{{- if $dn -}}{{- $_ := set $entry "displayName" $dn -}}{{- end -}}
{{- $label := ternary "" (toString $raw.label | trim) (kindIs "invalid" $raw.label) -}}
{{- if $label -}}{{- $_ := set $entry "label" $label -}}{{- end -}}
{{- $color := ternary "" (toString $raw.color | trim) (kindIs "invalid" $raw.color) -}}
{{- if $color -}}{{- $_ := set $entry "color" $color -}}{{- end -}}
{{- if $raw.insecure -}}{{- $_ := set $entry "insecure" true -}}{{- end -}}
{{- if $raw.access -}}{{- $_ := set $entry "access" (deepCopy $raw.access) -}}{{- end -}}
{{- if $existingSecret -}}
{{- if $server -}}
{{- if $kcKey -}}{{- fail (printf "clusters.remote (%s): kubeconfigKey cannot be combined with server" $id) -}}{{- end -}}
{{- if $ctx -}}{{- fail (printf "clusters.remote (%s): context only goes with a kubeconfig" $id) -}}{{- end -}}
{{- if and $tokKey (or $certKey $keyKey) -}}
{{- fail (printf "clusters.remote (%s): give tokenKey or clientCertKey/clientKeyKey, not both" $id) -}}
{{- end -}}
{{- $_ := set $entry "server" $server -}}
{{- $mountItems := list -}}
{{- if $tokKey -}}
{{- $mountItems = append $mountItems (dict "key" $tokKey "path" "token") -}}
{{- $_ := set $entry "tokenFile" (printf "/etc/k9w/clusters/secrets/%s/token" $id) -}}
{{- else if and $certKey $keyKey -}}
{{- $mountItems = append $mountItems (dict "key" $certKey "path" "tls.crt") -}}
{{- $mountItems = append $mountItems (dict "key" $keyKey "path" "tls.key") -}}
{{- $_ := set $entry "clientCertFile" (printf "/etc/k9w/clusters/secrets/%s/tls.crt" $id) -}}
{{- $_ := set $entry "clientKeyFile" (printf "/etc/k9w/clusters/secrets/%s/tls.key" $id) -}}
{{- else -}}
{{- fail (printf "clusters.remote (%s): existingSecret with server requires tokenKey or both clientCertKey and clientKeyKey" $id) -}}
{{- end -}}
{{- if $caKey -}}
{{- $mountItems = append $mountItems (dict "key" $caKey "path" "ca.crt") -}}
{{- $_ := set $entry "caFile" (printf "/etc/k9w/clusters/secrets/%s/ca.crt" $id) -}}
{{- else if (trim $caData) -}}
{{- $_ := set $creds (printf "%s.ca.crt" $id) (trim $caData) -}}
{{- $_ := set $entry "caFile" (printf "/etc/k9w/clusters/creds/%s.ca.crt" $id) -}}
{{- end -}}
{{- $secretMounts = append $secretMounts (dict "id" $id "secretName" $existingSecret "items" $mountItems) -}}
{{- else -}}
{{- if or $tokKey $caKey $certKey $keyKey (ne (trim $caData) "") -}}
{{- fail (printf "clusters.remote (%s): existingSecret without server uses kubeconfig mode (forbids tokenKey/caKey/clientCertKey/clientKeyKey/caData)" $id) -}}
{{- end -}}
{{- $kKey := default "kubeconfig" $kcKey -}}
{{- $secretMounts = append $secretMounts (dict "id" $id "secretName" $existingSecret "items" (list (dict "key" $kKey "path" "kubeconfig"))) -}}
{{- $_ := set $entry "kubeconfigFile" (printf "/etc/k9w/clusters/secrets/%s/kubeconfig" $id) -}}
{{- if $ctx -}}{{- $_ := set $entry "context" $ctx -}}{{- end -}}
{{- end -}}
{{- else -}}
{{- if (trim $kc) -}}
{{- if or $server (ne (trim $tok) "") (ne (trim $caData) "") (ne (trim $cert) "") (ne (trim $key) "") -}}
{{- fail (printf "clusters.remote (%s): give either kubeconfig or server and credentials, not both" $id) -}}
{{- end -}}
{{- $_ := set $creds (printf "%s.kubeconfig" $id) (trim $kc) -}}
{{- $_ := set $entry "kubeconfigFile" (printf "/etc/k9w/clusters/creds/%s.kubeconfig" $id) -}}
{{- if $ctx -}}{{- $_ := set $entry "context" $ctx -}}{{- end -}}
{{- else -}}
{{- if not $server -}}
{{- fail (printf "clusters.remote (%s): requires kubeconfig, existingSecret, or server and credentials" $id) -}}
{{- end -}}
{{- if $ctx -}}{{- fail (printf "clusters.remote (%s): context only goes with a kubeconfig" $id) -}}{{- end -}}
{{- if and (ne (trim $tok) "") (or (ne (trim $cert) "") (ne (trim $key) "")) -}}
{{- fail (printf "clusters.remote (%s): give a token or clientCert and clientKey, not both" $id) -}}
{{- end -}}
{{- $_ := set $entry "server" $server -}}
{{- if (trim $tok) -}}
{{- $_ := set $creds (printf "%s.token" $id) (trim $tok) -}}
{{- $_ := set $entry "tokenFile" (printf "/etc/k9w/clusters/creds/%s.token" $id) -}}
{{- else if and (trim $cert) (trim $key) -}}
{{- $_ := set $creds (printf "%s.tls.crt" $id) (trim $cert) -}}
{{- $_ := set $creds (printf "%s.tls.key" $id) (trim $key) -}}
{{- $_ := set $entry "clientCertFile" (printf "/etc/k9w/clusters/creds/%s.tls.crt" $id) -}}
{{- $_ := set $entry "clientKeyFile" (printf "/etc/k9w/clusters/creds/%s.tls.key" $id) -}}
{{- else -}}
{{- fail (printf "clusters.remote (%s): server requires token or both clientCert and clientKey" $id) -}}
{{- end -}}
{{- if (trim $caData) -}}
{{- $_ := set $creds (printf "%s.ca.crt" $id) (trim $caData) -}}
{{- $_ := set $entry "caFile" (printf "/etc/k9w/clusters/creds/%s.ca.crt" $id) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- $config = append $config $entry -}}
{{- end -}}
{{- toJson (dict "enabled" (gt (len $config) 0) "config" $config "creds" $creds "secretMounts" $secretMounts) -}}
{{- end -}}

{{/*
The metrics bearer tokens or basic passwords written in the values, by cluster id, as JSON:
metrics.clusters.<id>.auth.secret and metrics.secrets.<id>. They go into <fullname>-metrics-secrets,
never into the ConfigMap. Nil-safe for `--reuse-values`.
*/}}
{{- define "k9w.metricsValueSecrets" -}}
{{- $metrics := .Values.metrics | default dict -}}
{{- $clusters := $metrics.clusters | default dict -}}
{{- $secrets := dict -}}
{{- range $id := (keys ($metrics.secrets | default dict) | sortAlpha) -}}
{{- $k := toString $id -}}
{{- $raw := index $metrics.secrets $id -}}
{{- if or (gt (len $k) 40) (not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" $k)) -}}
{{- fail (printf "metrics.secrets: %q is not a valid cluster id / Secret key (use lowercase letters, digits and '-', at most 40 characters)" $k) -}}
{{- end -}}
{{- $v := ternary "" (toString $raw | trim) (kindIs "invalid" $raw) -}}
{{- if not $v -}}
{{- fail (printf "metrics.secrets.%s is empty" $k) -}}
{{- end -}}
{{- if not (hasKey $clusters $k) -}}
{{- fail (printf "metrics.secrets.%s: no cluster %q in metrics.clusters" $k $k) -}}
{{- end -}}
{{- $mc := index $clusters $k | default dict -}}
{{- $authType := default "none" (($mc.auth | default dict).type) | toString | trim -}}
{{- if eq $authType "none" -}}
{{- fail (printf "metrics.secrets.%s: secret requires auth.type=bearer or basic" $k) -}}
{{- end -}}
{{- $_ := set $secrets $k $v -}}
{{- end -}}
{{- range $id := (keys $clusters | sortAlpha) -}}
{{- $k := toString $id -}}
{{- $mc := index $clusters $id | default dict -}}
{{- $auth := $mc.auth | default dict -}}
{{- $authType := default "none" $auth.type | toString | trim -}}
{{- if hasKey $auth "secret" -}}
{{- $v := ternary "" (toString $auth.secret | trim) (kindIs "invalid" $auth.secret) -}}
{{- if $v -}}
{{- if eq $authType "none" -}}
{{- fail (printf "metrics.clusters.%s.auth.secret: secret requires auth.type=bearer or basic" $k) -}}
{{- end -}}
{{- if hasKey $secrets $k -}}
{{- fail (printf "metrics.clusters.%s: secret is set twice (auth.secret and metrics.secrets.%s); use one" $k $k) -}}
{{- end -}}
{{- $_ := set $secrets $k $v -}}
{{- end -}}
{{- end -}}
{{- if and (hasKey $secrets $k) $auth.existingSecret -}}
{{- fail (printf "metrics.clusters.%s: auth.existingSecret and a values secret (auth.secret or metrics.secrets.%s) exclude each other; use one" $k $k) -}}
{{- end -}}
{{- end -}}
{{- if and (not (empty $secrets)) $metrics.existingSecrets -}}
{{- fail "secrets in the values (metrics.secrets or metrics.clusters[].auth.secret) and metrics.existingSecrets exclude each other: both mount at /etc/k9w/metrics/secrets/; use one" -}}
{{- end -}}
{{- toJson $secrets -}}
{{- end -}}

{{/*
Effective per-cluster metrics map: metrics.clusters, plus deprecated ai.metrics.prometheus
synthesized as "default" when metrics.clusters.default is not set and either auth.type is
"none" or auth.existingSecret is provided. Nil-safe for `--reuse-values`.
*/}}
{{- define "k9w.effectiveMetricsClusters" -}}
{{- $metrics := .Values.metrics | default dict -}}
{{- $clusters := deepCopy ($metrics.clusters | default dict) -}}
{{- $prom := (((.Values.ai | default dict).metrics | default dict).prometheus) | default dict -}}
{{- $promURL := default "" $prom.url | toString | trim -}}
{{- if and $promURL (not (hasKey $clusters "default")) -}}
{{- $pa := $prom.auth | default dict -}}
{{- $pat := default "none" $pa.type | toString | trim -}}
{{- if or (eq $pat "none") (not (empty $pa.existingSecret)) -}}
{{- $entry := dict "kind" "prometheus" "url" $promURL "auth" (dict "type" $pat) -}}
{{- if $pa.username -}}{{- $_ := set $entry.auth "username" $pa.username -}}{{- end -}}
{{- if $pa.existingSecret -}}{{- $_ := set $entry.auth "existingSecret" $pa.existingSecret -}}{{- end -}}
{{- if $pa.secretKey -}}{{- $_ := set $entry.auth "secretKey" $pa.secretKey -}}{{- end -}}
{{- if $prom.caConfigMap -}}{{- $_ := set $entry "caConfigMap" $prom.caConfigMap -}}{{- end -}}
{{- if $prom.insecureSkipTLSVerify -}}{{- $_ := set $entry "insecureSkipTLSVerify" true -}}{{- end -}}
{{- if $prom.timeout -}}{{- $_ := set $entry "timeout" $prom.timeout -}}{{- end -}}
{{- if $prom.allowRawPromQL -}}{{- $_ := set $entry "allowRawPromQL" true -}}{{- end -}}
{{- $_ := set $clusters "default" $entry -}}
{{- end -}}
{{- end -}}
{{- toJson $clusters -}}
{{- end -}}

{{/*
The port of an http(s) URL: the one written in it, or that of its scheme; "" for none.
*/}}
{{- define "k9w.urlPort" -}}
{{- $u := urlParse (toString . | trim) -}}
{{- $port := regexFind ":[0-9]+$" (default "" $u.host) | trimPrefix ":" -}}
{{- if $port -}}{{- $port -}}
{{- else if eq $u.scheme "https" -}}443
{{- else if eq $u.scheme "http" -}}80
{{- end -}}
{{- end -}}

{{/*
Ports the pod itself connects to for the metrics sources of the values (JSON list). A source of a
remote cluster targeting an in-cluster *.svc hostname without `direct` goes through that cluster's
API server (services/proxy), so it needs no direct egress port; external URLs and `direct: true`
sources are dialed directly by k9w.
*/}}
{{- define "k9w.metricsPorts" -}}
{{- $ports := list -}}
{{- range $id, $mc := (include "k9w.effectiveMetricsClusters" . | fromJson) -}}
{{- $mc = $mc | default dict -}}
{{- if $mc.url -}}
{{- $u := urlParse (toString $mc.url | trim) -}}
{{- $host := regexReplaceAll ":[0-9]+$" (default "" $u.host) "" | lower | trimSuffix "." -}}
{{- $isSvc := or (hasSuffix ".svc" $host) (contains ".svc." $host) -}}
{{- if or (eq (toString $id) "default") $mc.direct (not $isSvc) -}}
{{- with include "k9w.urlPort" $mc.url -}}{{- $ports = append $ports (int .) -}}{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- toJson ($ports | uniq) -}}
{{- end -}}

{{/*
Ports of the model providers of ai.config (JSON list): those with a baseURL; the others are on 443.
*/}}
{{- define "k9w.aiPorts" -}}
{{- $ports := list -}}
{{- $ai := .Values.ai | default dict -}}
{{- if $ai.enabled -}}
{{- range (($ai.config | default dict).providers | default list) -}}
{{- $p := "443" -}}
{{- if .baseURL -}}{{- $p = include "k9w.urlPort" .baseURL -}}{{- end -}}
{{- with $p -}}{{- $ports = append $ports (int .) -}}{{- end -}}
{{- end -}}
{{- end -}}
{{- toJson ($ports | uniq) -}}
{{- end -}}

{{/*
Normalises debug.images (list of {image, description} objects and/or plain image strings)
into a JSON array of {"image":...,"description":...} for K9W_DEBUG_IMAGES.
*/}}
{{- define "k9w.debugImages" -}}
{{- $out := list -}}
{{- $seen := dict -}}
{{- range $i, $item := . -}}
{{- $img := "" -}}
{{- $desc := "" -}}
{{- if kindIs "string" $item -}}
{{- $img = trim $item -}}
{{- else if kindIs "map" $item -}}
{{- $img = trim (toString (default "" $item.image)) -}}
{{- $desc = trim (toString (default "" $item.description)) -}}
{{- else -}}
{{- fail (printf "debug.images[%d]: must be an object {image, description} or an image string" $i) -}}
{{- end -}}
{{- if eq $img "" -}}
{{- fail (printf "debug.images[%d].image: image reference is required" $i) -}}
{{- end -}}
{{- if hasKey $seen $img -}}
{{- fail (printf "debug.images[%d]: duplicate image %q" $i $img) -}}
{{- end -}}
{{- $_ := set $seen $img true -}}
{{- $out = append $out (dict "image" $img "description" $desc) -}}
{{- end -}}
{{- if gt (len $out) 32 -}}
{{- fail "debug.images: at most 32 images are allowed" -}}
{{- end -}}
{{- toJson $out -}}
{{- end -}}

{{/*
Normalises debug.clusters (map keyed by cluster id -> {enabled, node: {enabled, namespace}})
into a compact JSON object for K9W_DEBUG_CLUSTERS. Empty when debug.clusters is empty.
*/}}
{{- define "k9w.debugClusters" -}}
{{- $raw := . | default dict -}}
{{- $out := dict -}}
{{- range $id := (keys $raw | sortAlpha) -}}
{{- $k := toString $id -}}
{{- if or (gt (len $k) 40) (not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" $k)) -}}
{{- fail (printf "debug.clusters: %q is not a valid cluster id (use lowercase letters, digits and '-', at most 40 characters)" $k) -}}
{{- end -}}
{{- $entry := index $raw $id -}}
{{- if kindIs "invalid" $entry -}}
{{- $entry = dict -}}
{{- else if not (kindIs "map" $entry) -}}
{{- fail (printf "debug.clusters.%s must be a map" $k) -}}
{{- end -}}
{{- $c := dict -}}
{{- if and (hasKey $entry "enabled") (not (kindIs "invalid" $entry.enabled)) -}}
{{- $_ := set $c "enabled" (eq (toString $entry.enabled) "true") -}}
{{- end -}}
{{- if and (hasKey $entry "node") (not (kindIs "invalid" $entry.node)) -}}
{{- if not (kindIs "map" $entry.node) -}}
{{- fail (printf "debug.clusters.%s.node must be a map" $k) -}}
{{- end -}}
{{- $n := dict -}}
{{- if and (hasKey $entry.node "enabled") (not (kindIs "invalid" $entry.node.enabled)) -}}
{{- $_ := set $n "enabled" (eq (toString $entry.node.enabled) "true") -}}
{{- end -}}
{{- if and (hasKey $entry.node "namespace") (not (kindIs "invalid" $entry.node.namespace)) -}}
{{- $ns := trim (toString $entry.node.namespace) -}}
{{- if ne $ns "" -}}
{{- if or (gt (len $ns) 63) (not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" $ns)) -}}
{{- fail (printf "debug.clusters.%s.node.namespace: %q is not a valid DNS-1123 namespace label" $k $ns) -}}
{{- end -}}
{{- $_ := set $n "namespace" $ns -}}
{{- end -}}
{{- end -}}
{{- if gt (len $n) 0 -}}
{{- $_ := set $c "node" $n -}}
{{- end -}}
{{- end -}}
{{- $_ := set $out $k $c -}}
{{- end -}}
{{- if gt (len $out) 0 -}}{{- toJson $out -}}{{- end -}}
{{- end -}}

{{/* Convert a schema-validated duration to nanoseconds for range and ordering checks. */}}
{{- define "k9w.durationNanos" -}}
{{- $units := dict "ns" 1 "us" 1000 "ms" 1000000 "s" 1000000000 "m" 60000000000 "h" 3600000000000 -}}
{{- $total := int64 0 -}}
{{- range regexFindAll "[0-9.]+[a-z]+" . -1 -}}
  {{- $unit := regexFind "[a-z]+" . -}}
  {{- $total = add $total (int64 (mulf (trimSuffix $unit .) (get $units $unit))) -}}
{{- end -}}
{{- $total -}}
{{- end -}}

{{/* OBI has a name of its own, so k9w's Service, PodDisruptionBudget and policies never select it. */}}
{{- define "k9w.obiSelectorLabels" -}}
app.kubernetes.io/name: {{ .Chart.Name }}-obi
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "k9w.obiLabels" -}}
{{ include "k9w.obiSelectorLabels" . }}
app.kubernetes.io/component: traffic-map
app.kubernetes.io/part-of: {{ .Chart.Name }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" }}
{{- end -}}

{{/* Workload labels only: no pod names, addresses or ports, to keep the number of series low. */}}
{{- define "k9w.obiConfig" -}}
metrics:
  features: [network]
network:
  source: socket_filter
prometheus_export:
  port: {{ .Values.trafficMap.obi.port }}
  path: /metrics
attributes:
  kubernetes:
    enable: "true"
  select:
    obi_network_flow_bytes:
      include:
        - direction
        - k8s.src.namespace
        - k8s.src.owner.name
        - k8s.src.owner.type
        - k8s.dst.namespace
        - k8s.dst.owner.name
        - k8s.dst.owner.type
{{- end -}}

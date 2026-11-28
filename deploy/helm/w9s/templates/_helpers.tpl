{{/* Name of namespaced objects. */}}
{{- define "w9s.fullname" -}}
{{- if contains .Chart.Name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name .Chart.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{/* Prefix of cluster-scoped objects: unique per namespace and release. */}}
{{- define "w9s.clusterName" -}}
{{- printf "%s-%s" .Release.Namespace (include "w9s.fullname" .) | trunc 50 | trimSuffix "-" -}}
{{- end -}}

{{- define "w9s.selectorLabels" -}}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "w9s.labels" -}}
{{ include "w9s.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" }}
{{- end -}}

{{- define "w9s.image" -}}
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
{{- define "w9s.url" -}}
{{- $raw := .Values.externalURL | default "" | trim -}}
{{- if not $raw -}}
{{- fail "externalURL is required: the URL browsers use to reach w9s, e.g. --set externalURL=https://w9s.example.com (a path such as https://admin.example.com/a/w9s serves w9s under that sub path)" -}}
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
{{- define "w9s.routePath" -}}
{{- $u := include "w9s.url" . | fromJson -}}
{{- $u.path | default "/" -}}
{{- end -}}

{{/* Second line of defence after the schema: no system:* groups. */}}
{{- define "w9s.checkGroups" -}}
{{- range .Values.auth.groups -}}
{{- if hasPrefix "system:" (lower .) -}}
{{- fail (printf "auth.groups: %q is reserved by Kubernetes" .) -}}
{{- end -}}
{{- end -}}
{{- end -}}

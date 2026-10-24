{{- define "auspex.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "auspex.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{- define "auspex.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "auspex.selectorLabels" . }}
app.kubernetes.io/version: {{ .Values.image.tag | default .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "auspex.selectorLabels" -}}
app.kubernetes.io/name: {{ include "auspex.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "auspex.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "auspex.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{/*
auspex.config renders the config file: the free-form config with the paths
and ports the chart mounts and exposes injected over it.
*/}}
{{- define "auspex.config" -}}
{{- $_ := required "config.cluster is required" .Values.config.cluster }}
{{- $_ = required "clickhouse.existingSecret is required" .Values.clickhouse.existingSecret }}
{{- $ca := .Values.clickhouse.ca }}
{{- if and $ca.existingSecret $ca.existingConfigMap }}
{{- fail "set only one of clickhouse.ca.existingSecret and clickhouse.ca.existingConfigMap" }}
{{- end }}
{{- $clickhouse := dict "username_file" "/etc/auspex/clickhouse/username" "password_file" "/etc/auspex/clickhouse/password" }}
{{- if or $ca.existingSecret $ca.existingConfigMap }}
{{- $_ = set $clickhouse "ca_file" "/etc/auspex/clickhouse-ca/ca.crt" }}
{{- end }}
{{- $injected := dict
  "clickhouse" $clickhouse
  "als" (dict "listen_address" (printf ":%d" (int .Values.service.grpcPort)))
  "admin" (dict "listen_address" (printf ":%d" (int .Values.service.adminPort))) }}
{{- toYaml (mergeOverwrite (deepCopy .Values.config) $injected) }}
{{- end }}

{{/*
auspex.memoryBytes converts a Kubernetes memory quantity to bytes.
*/}}
{{- define "auspex.memoryBytes" -}}
{{- $q := toString . }}
{{- $units := dict "Ki" 1024.0 "Mi" 1048576.0 "Gi" 1073741824.0 "Ti" 1099511627776.0 "k" 1000.0 "M" 1000000.0 "G" 1000000000.0 "T" 1000000000000.0 }}
{{- $number := regexFind "^[0-9.]+" $q }}
{{- if not $number }}
{{- fail (printf "cannot parse memory quantity %q" $q) }}
{{- end }}
{{- $unit := trimPrefix $number $q }}
{{- if and $unit (not (hasKey $units $unit)) }}
{{- fail (printf "unsupported unit in memory quantity %q" $q) }}
{{- end }}
{{- mulf (float64 $number) (get $units $unit | default 1.0) | floor | int64 }}
{{- end }}

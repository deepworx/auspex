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
{{- $als := dict "listen_address" (printf ":%d" (int .Values.service.grpcPort)) }}
{{- if include "auspex.alsTLSSecretName" . }}
{{- $_ = set $als "tls" (dict "cert_file" "/etc/auspex/als-tls/tls.crt" "key_file" "/etc/auspex/als-tls/tls.key") }}
{{- end }}
{{- $injected := dict
  "clickhouse" $clickhouse
  "als" $als
  "geoip" (include "auspex.geoipConfig" . | fromYaml)
  "admin" (dict "listen_address" (printf ":%d" (int .Values.service.adminPort))) }}
{{- toYaml (mergeOverwrite (deepCopy .Values.config) $injected) }}
{{- end }}

{{/*
auspex.alsTLSSecretName is the Secret holding the ALS server cert, empty when
ALS TLS is off.
*/}}
{{- define "auspex.alsTLSSecretName" -}}
{{- $tls := .Values.als.tls }}
{{- if eq $tls.mode "existingSecret" }}
{{- required "als.tls.secretName is required for als.tls.mode existingSecret" $tls.secretName }}
{{- else if eq $tls.mode "certManager" }}
{{- $_ := required "als.tls.certManager.issuerRef.name is required for als.tls.mode certManager" ($tls.certManager.issuerRef | default dict).name }}
{{- $tls.secretName | default (printf "%s-als-tls" (include "auspex.fullname" .)) }}
{{- else if ne $tls.mode "none" }}
{{- fail (printf "als.tls.mode must be none, existingSecret or certManager, not %q" $tls.mode) }}
{{- end }}
{{- end }}

{{/*
auspex.geoipVolume is the pod volume source holding the MMDB files, empty
when Geo/ASN is off.
*/}}
{{- define "auspex.geoipVolume" -}}
{{- $geoip := .Values.geoip }}
{{- if or (and $geoip.updater.enabled $geoip.volume) (and $geoip.s3.enabled (or $geoip.updater.enabled $geoip.volume)) }}
{{- fail "set only one of geoip.updater.enabled, geoip.volume and geoip.s3.enabled" }}
{{- end }}
{{- if $geoip.updater.enabled }}
{{- $_ := required "geoip.updater.existingSecret is required when geoip.updater.enabled" $geoip.updater.existingSecret }}
{{- if lt (int $geoip.updater.frequencyHours) 1 }}
{{- fail "geoip.updater.frequencyHours must be at least 1" }}
{{- end }}
{{- if lt (int $geoip.updater.retryMinutes) 1 }}
{{- fail "geoip.updater.retryMinutes must be at least 1" }}
{{- end }}
{{- toYaml (dict "emptyDir" dict) }}
{{- else if $geoip.volume }}
{{- toYaml $geoip.volume }}
{{- end }}
{{- end }}

{{/*
auspex.geoipConfig is the injected geoip config section.
*/}}
{{- define "auspex.geoipConfig" -}}
{{- $geoip := dict }}
{{- $s3 := .Values.geoip.s3 }}
{{- if $s3.enabled }}
{{- $_ := required "geoip.s3.existingSecret is required when geoip.s3.enabled" $s3.existingSecret }}
{{- if not (or $s3.cityKey $s3.asnKey) }}
{{- fail "set geoip.s3.cityKey or geoip.s3.asnKey when geoip.s3.enabled" }}
{{- end }}
{{- $_ = set $geoip "s3" (dict
  "endpoint" (required "geoip.s3.endpoint is required when geoip.s3.enabled" $s3.endpoint)
  "region" (required "geoip.s3.region is required when geoip.s3.enabled" $s3.region)
  "bucket" (required "geoip.s3.bucket is required when geoip.s3.enabled" $s3.bucket)
  "city_key" $s3.cityKey
  "asn_key" $s3.asnKey
  "access_key_id_file" "/etc/auspex/geoip-s3/access-key-id"
  "secret_access_key_file" "/etc/auspex/geoip-s3/secret-access-key"
  "poll_interval" $s3.pollInterval) }}
{{- else if include "auspex.geoipVolume" . }}
{{- with .Values.geoip.cityFile }}
{{- $_ := set $geoip "city_database" (printf "/var/lib/auspex/geoip/%s" .) }}
{{- end }}
{{- with .Values.geoip.asnFile }}
{{- $_ := set $geoip "asn_database" (printf "/var/lib/auspex/geoip/%s" .) }}
{{- end }}
{{- end }}
{{- toYaml $geoip }}
{{- end }}

{{/*
auspex.alertLabels renders the labels of one alert: the shared alertLabels
plus its severity. Takes (list prometheusRuleValues severity).
*/}}
{{- define "auspex.alertLabels" -}}
{{- $labels := deepCopy ((index . 0).alertLabels | default dict) }}
{{- $_ := set $labels "severity" (index . 1) }}
{{- toYaml $labels }}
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

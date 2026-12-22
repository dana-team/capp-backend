{{/*
Expand the name of the chart.
*/}}
{{- define "capp-mcp.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
*/}}
{{- define "capp-mcp.fullname" -}}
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

{{/*
Chart label.
*/}}
{{- define "capp-mcp.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Common labels applied to every resource.
*/}}
{{- define "capp-mcp.labels" -}}
helm.sh/chart: {{ include "capp-mcp.chart" . }}
{{ include "capp-mcp.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/*
Selector labels — used in Capp.spec.configurationSpec.template.metadata.labels.
*/}}
{{- define "capp-mcp.selectorLabels" -}}
app.kubernetes.io/name: {{ include "capp-mcp.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{/*
Container image reference.
*/}}
{{- define "capp-mcp.image" -}}
{{- $tag := .Values.image.tag | default .Chart.AppVersion -}}
{{- printf "%s:%s" .Values.image.repository $tag -}}
{{- end }}

{{/*
External base URL: publicURL, else https://<route.hostname> when the route is on.
*/}}
{{- define "capp-mcp.publicURL" -}}
{{- if .Values.publicURL -}}
{{- .Values.publicURL | trimSuffix "/" -}}
{{- else if and .Values.route.enabled .Values.route.hostname -}}
{{- printf "https://%s" .Values.route.hostname -}}
{{- end -}}
{{- end }}

{{/*
Name of the Secret holding the OAuth key.
*/}}
{{- define "capp-mcp.oauthSecretName" -}}
{{- .Values.oauth.existingSecret | default (printf "%s-oauth" (include "capp-mcp.fullname" .)) -}}
{{- end }}

{{/*
Expand the name of the chart.
*/}}
{{- define "iam-user-profile.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
*/}}
{{- define "iam-user-profile.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- printf "%s" $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}

{{/*
Common labels applied to every resource.
*/}}
{{- define "iam-user-profile.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "iam-user-profile.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/*
Selector labels — used by Deployment, Service, HPA, and PDB.
*/}}
{{- define "iam-user-profile.selectorLabels" -}}
app.kubernetes.io/name: {{ include "iam-user-profile.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{/*
Selector labels of the signature-erasure reconciler (CronJob) pods. Deliberately
NOT a superset of iam-user-profile.selectorLabels: matching them would put the
reconciler pods under the Deployment's PodDisruptionBudget (counting toward
minAvailable), its HPA's averaged CPU/memory (status.selector) and its
topology-spread skew.
*/}}
{{- define "iam-user-profile.reconcilerSelectorLabels" -}}
app.kubernetes.io/name: {{ include "iam-user-profile.name" . }}-reconciler
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: signature-erasure-reconciler
{{- end }}

{{/*
Image tag: prefer .Values.image.tag; fall back to chart appVersion.
*/}}
{{- define "iam-user-profile.imageTag" -}}
{{- .Values.image.tag | default .Chart.AppVersion }}
{{- end }}

{{/*
Observability service identity — the `service` label every metric carries.
It is the process's APP_NAME (gincommon Config.ServiceName), NOT the Helm
release/fullname: nameOverride/fullnameOverride rename the Kubernetes objects
but never the metrics, and gincommon only accepts Tier 3 names under this
service's own iam_user_profile_ prefix. Alert rules must filter on this value.
*/}}
{{- define "iam-user-profile.metricsService" -}}
{{- default "iam-user-profile" .Values.env.APP_NAME -}}
{{- end }}

{{/*
Production configuration guard. cmd/server's validateRequiredEnv panics at
startup on these in prod/staging; failing the render instead stops a release
that would only crash-loop and roll back. Included by deployment.yaml.
*/}}
{{- define "iam-user-profile.validateProdValues" -}}
{{- $env := .Values.env.APP_ENV | default "" -}}
{{- if or (eq $env "prod") (eq $env "staging") -}}
{{- range $key := list "GLUE_REGISTRY_NAME" "RAG_SERVICE_URL" -}}
{{- if not (index $.Values.env $key) -}}
{{- fail (printf "env.%s is required when env.APP_ENV=%s (cmd/server refuses to start without it) — set it in your environment's values file" $key $env) -}}
{{- end -}}
{{- end -}}
{{- /*
These start fine when empty, which is the problem: a blank queue URL leaves
that SQS consumer idle (one Info log), so TenantOffboarded GDPR scrubs or
DelegationEnded pointer clears never run, and nothing alerts because nothing
is ever received. A blank Pushgateway URL means the signature-erasure
CronJob's failures never reach Prometheus.
*/ -}}
{{- $silent := list "SQS_QUEUE_URL" "DELEGATION_EVENTS_QUEUE_URL" -}}
{{- if .Values.signatureErasure.enabled -}}
{{- $silent = append $silent "PROMETHEUS_PUSHGATEWAY_URL" -}}
{{- end -}}
{{- range $key := $silent -}}
{{- if not (index $.Values.env $key) -}}
{{- fail (printf "env.%s is required when env.APP_ENV=%s — left empty, the service starts but silently skips the work it drives (idle SQS consumer / CronJob metrics never pushed)" $key $env) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end }}

{{/*
ServiceAccount of the API server (Deployment) — IRSA role with
deploy/iam/policy.json.
*/}}
{{- define "iam-user-profile.serviceAccountName" -}}
{{- if .Values.serviceAccount.create -}}
{{- default (include "iam-user-profile.fullname" .) .Values.serviceAccount.name -}}
{{- else -}}
{{- default "default" .Values.serviceAccount.name -}}
{{- end -}}
{{- end }}

{{/*
ServiceAccount of the signature-erasure CronJob — its own IRSA role with
deploy/iam/reconciler-policy.json (version list/delete only). Never the
server's: the server must not be able to delete object versions, and the
reconciler needs nothing the server has.
*/}}
{{- define "iam-user-profile.reconcilerServiceAccountName" -}}
{{- if .Values.signatureErasure.serviceAccount.create -}}
{{- default (printf "%s-reconciler" (include "iam-user-profile.fullname" .)) .Values.signatureErasure.serviceAccount.name -}}
{{- else -}}
{{- required "signatureErasure.serviceAccount.name is required when signatureErasure.serviceAccount.create is false (the reconciler must not share the server's ServiceAccount)" .Values.signatureErasure.serviceAccount.name -}}
{{- end -}}
{{- end }}


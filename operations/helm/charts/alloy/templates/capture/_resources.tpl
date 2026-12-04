{{/*
The resources of a container of a capture session, from a block of values:
requests first, then limits, as they are written in the values.
*/}}
{{- define "alloy.capture.resources" -}}
{{- with .requests }}
requests:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- with .limits }}
limits:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- end -}}

{{/*
The name of the Secret with the access token of the gateway: the one in
capture.security.existingSecret, or the one the chart creates.
*/}}
{{- define "alloy.capture.authSecretName" -}}
{{- .Values.capture.security.existingSecret | default (printf "%s-capture-auth" (include "alloy.fullname" .)) -}}
{{- end -}}

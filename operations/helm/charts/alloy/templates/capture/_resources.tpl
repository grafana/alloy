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

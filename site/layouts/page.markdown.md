{{- $body := partialCached "clean-markdown-body.html" . .RelPermalink -}}
# {{ .Title }}
{{ with .Description }}
> {{ . }}
{{ end }}
{{ partial "t.html" "Canonical URL:" }} {{ .Permalink }}

{{ $body }}

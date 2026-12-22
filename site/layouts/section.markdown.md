{{- $body := partialCached "clean-markdown-body.html" . .RelPermalink -}}
{{- $pages := where .RegularPages "Params.llms" "ne" false -}}
{{- $sections := where .Sections "Params.llms" "ne" false -}}
# {{ .Title }}
{{ with .Description }}
> {{ . }}
{{ end }}
{{ partial "t.html" "Canonical URL:" }} {{ .Permalink }}
{{- /* A page whose layout renders data beside its content states the partial that writes that data as Markdown. */}}
{{ with .Params.markdown_partial }}
{{ partial . $ }}
{{ end }}
{{- if $body }}
{{ $body }}
{{ end }}
{{- if $pages }}

## {{ partial "t.html" "Pages" }}
{{- range $pages }}
{{- $url := partial "markdown-permalink.html" . }}
- [{{ .Title }}]({{ $url }}){{ with .Description }}: {{ . }}{{ end }}
{{- end }}
{{- end }}
{{- if $sections }}

## {{ partial "t.html" "Sections" }}
{{- range $sections }}
{{- $url := partial "markdown-permalink.html" . }}
- [{{ .Title }}]({{ $url }}){{ with .Description }}: {{ . }}{{ end }}
{{- end }}
{{- end }}

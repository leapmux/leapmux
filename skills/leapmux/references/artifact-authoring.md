# Publish an artifact

Use ordinary assistant Markdown for a Mermaid diagram, carousel, or simple table. Use the scoped CLI when the user needs a composed report, an exact file download, or an explicit revision of an existing artifact.

Check `LEAPMUX_ARTIFACTS=1` in the current agent's tool environment. Use the current launch's `LEAPMUX_CONTROL_CLI` executable if the shell does not resolve `leapmux`. Publication must run during the active turn. Read `leapmux artifact --help` and, for a report, `leapmux artifact report-schema`.

## Report

Create a UTF-8 file with version `1`, a title, and at least one block. Use the schema for block types and field names. The [Interactive Artifacts guide](https://leapmux.dev/docs/using/interactive-artifacts/index.md) describes the cross-field rules.

```json
{
  "version": 1,
  "title": "CI run",
  "blocks": [
    {"id": "tests", "title": "Tests", "metric": {"label": "Passed", "value": "42"}}
  ]
}
```

```sh
leapmux artifact publish --kind report --input ci-report.json --request-id ci-run-initial --json
```

## File or stream

```sh
leapmux artifact publish --kind csv --input timings.csv --request-id ci-timings-1 --json
leapmux artifact publish --kind binary --input - --file-name results.zip \
  --title 'CI raw results' --media-type application/zip --request-id ci-archive-1 --json < results.zip
```

Supply a title for an image or binary stream when it has no filename. Keep binary input as bytes. HTML previews are self-contained, so use inline scripts and styles and supported local raster data. Prepare an ordinary file download for HTML that depends on general browser APIs.

## Update a revision

Use `artifactId`, `revisionId`, and `messageId` from the prior receipt in your transcript. Leave `--kind` empty to inherit the base kind. Keep the same request ID when retrying the same publication. Use a different request ID for a changed body or metadata.

```sh
leapmux artifact revise "$ARTIFACT_ID" --base-revision "$REVISION_ID" \
  --source-message "$MESSAGE_ID" --input ci-report-v2.json --request-id ci-run-second --json
```

Wait for the receipt before telling the user the artifact is saved. If the CLI is unavailable, send any useful Markdown in the reply and describe the exact publication failure.

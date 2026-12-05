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

Supply a title for an image or binary stream when it has no filename. Keep binary input as bytes.

## HTML preview profile

Publish a self-contained UTF-8 HTML file with `--kind html`. Preview starts with static markup. The reader selects **Run preview** to start inline classic scripts and supported animation.

- Use headings, paragraphs, lists, tables, disclosure controls, buttons, and text, number, range, or checkbox inputs. Embed PNG or JPEG data directly. Use inline SVG shapes and text, with numeric geometry, paths, and simple fills and strokes.
- Style the document with inline declarations or a `<style>` element. Use simple type, class, and ID selectors, including child or descendant relationships. Use supported layout, spacing, text, and color properties, or animate supported values with keyframes and transitions.
- Find a virtual element with `document.getElementById` or `document.querySelector`. Set `textContent` on a text-only element such as a status paragraph. Use `value`, `checked`, `classList`, and supported attributes to update controls and styles. Listen for `click`, `input`, or `change` using `addEventListener`. Use `setTimeout` or `requestAnimationFrame` for scheduled work and `console.log` for preview messages.

Use ordinary report blocks or an original HTML download for work that needs remote resources, modules, navigation, or general browser APIs.

Save this example as `queue.html`. The range input updates the queue target after the reader selects **Run preview**.

```html
<!doctype html>
<label>Queue target <input id="target" type="range" min="1" max="9" value="2"></label>
<p id="status">Static queue</p>
<script>
  const status = document.getElementById('status');
  const target = document.getElementById('target');
  status.textContent = 'Queue ready';
  target.addEventListener('input', () => {
    status.textContent = 'Queue target ' + target.value;
  });
</script>
```

```sh
leapmux artifact publish --kind html --input queue.html --title 'Queue controls' --request-id queue-controls-1 --json
```

## Update a revision

Use `artifactId`, `revisionId`, and `messageId` from the prior receipt in your transcript. Leave `--kind` empty to inherit the base kind. Keep the same request ID when retrying the same publication. Use a different request ID for a changed body or metadata.

```sh
leapmux artifact revise "$ARTIFACT_ID" --base-revision "$REVISION_ID" \
  --source-message "$MESSAGE_ID" --input ci-report-v2.json --request-id ci-run-second --json
```

Wait for the receipt before telling the user the artifact is saved. If the CLI is unavailable, send any useful Markdown in the reply and describe the exact publication failure.

# Review JSON Schemas (`--output-schema`)

Save one of the schemas below under `$LEAPMUX_DIR/tmp/` and pass it with a prompt file:

```sh
leapmux agent open --child --no-focus --prefer-permissions smart --wait \
  --output-schema "$LEAPMUX_DIR/tmp/review-schema.json" \
  --file "$LEAPMUX_DIR/tmp/review-brief.md"
```

`--output-schema` requires a prompt via `[prompt]`, `-m`/`--message`, `--file`, or `--attach`.

From an external shell, replace `--child` with `--parent id:<coordinator>`. Record the exact reviewer tab ID.

## Code Diff Review Schema

```json
{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "verdict": { "type": "string", "enum": ["approve", "changes_requested"] },
    "summary": { "type": "string" },
    "checked_areas": { "type": "array", "items": { "type": "string" } },
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "properties": {
          "severity": { "type": "string", "enum": ["high", "medium", "low"] },
          "location": { "type": "string" },
          "issue": { "type": "string" },
          "recommendation": { "type": "string" }
        },
        "required": ["severity", "location", "issue"]
      }
    }
  },
  "required": ["verdict", "findings"]
}
```

## Architecture / Plan Review Schema

```json
{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "verdict": { "type": "string", "enum": ["ready", "revise", "rethink"] },
    "strongest_points": { "type": "array", "items": { "type": "string" } },
    "risks": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "properties": {
          "severity": { "type": "string", "enum": ["high", "medium", "low"] },
          "topic": { "type": "string" },
          "concern": { "type": "string" },
          "alternative": { "type": "string" }
        },
        "required": ["severity", "topic", "concern"]
      }
    },
    "missing_prerequisites": { "type": "array", "items": { "type": "string" } }
  },
  "required": ["verdict", "risks"]
}
```

## Security Audit Schema

```json
{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "risk_level": { "type": "string", "enum": ["none", "low", "medium", "high", "critical"] },
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "properties": {
          "severity": { "type": "string", "enum": ["critical", "high", "medium", "low"] },
          "category": { "type": "string" },
          "location": { "type": "string" },
          "exploit_scenario": { "type": "string" },
          "fix": { "type": "string" }
        },
        "required": ["severity", "category", "location", "exploit_scenario", "fix"]
      }
    }
  },
  "required": ["risk_level", "findings"]
}
```

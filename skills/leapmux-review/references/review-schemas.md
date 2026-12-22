# Review JSON Schemas (`--output-schema`)

Save one of these schemas as `$LEAPMUX_DIR/tmp/review-schema.json`, and change it when the user needs other fields. Then pass it with `--wait`:

```sh
leapmux agent open --child \
  --provider "$PROVIDER" --prefer-permissions smart \
  --file "$LEAPMUX_DIR/tmp/review-brief.md" \
  --wait --timeout 15m --json \
  --output-schema "$LEAPMUX_DIR/tmp/review-schema.json"
```

- `--output-schema` needs a message: a prompt argument, `--message`, `--file`, or `--attach`.
- When the reply does not match the schema, the CLI asks the agent to correct it, at most twice by default. `--schema-retries <n>` changes this number.
- From a shell outside LeapMux, use `--parent id:<coordinator>` in place of `--child`.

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

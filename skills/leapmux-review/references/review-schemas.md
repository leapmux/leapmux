# Review JSON Schemas (`--output-schema`)

Save one of these schemas as `$LEAPMUX_DIR/tmp/review-schema.json`, and change it when the user needs other fields. Then pass it with `--wait`:

```sh
leapmux agent open --child \
  --provider "$PROVIDER" \
  --file "$LEAPMUX_DIR/tmp/review-brief.md" \
  --wait --timeout 15m --json \
  --output-schema "$LEAPMUX_DIR/tmp/review-schema.json"
```

- `--output-schema` needs a message: a prompt argument, `--message`, `--file`, or `--attach`.
- When opening a reviewer from a role, pass `--worker self --role "$ROLE" --role-agent "$AGENT_NUMBER"` in place of `--provider "$PROVIDER"`.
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
    "checked_areas": { "type": "array", "description": "Each area that you checked and found no problem in", "items": { "type": "string" } },
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "properties": {
          "severity": { "type": "string", "enum": ["high", "medium", "low"] },
          "location": { "type": "string", "description": "The file and the line, such as src/auth.ts:42" },
          "issue": { "type": "string", "description": "What is wrong, and how it fails: the input or the state, and the wrong result" },
          "recommendation": { "type": "string", "description": "The correction" }
        },
        "required": ["severity", "location", "issue", "recommendation"]
      }
    }
  },
  "required": ["verdict", "checked_areas", "findings"]
}
```

## Architecture / Plan Review Schema

```json
{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "verdict": { "type": "string", "enum": ["ready", "revise", "rethink"] },
    "checked_areas": { "type": "array", "description": "Each area that you checked and found no problem in", "items": { "type": "string" } },
    "strongest_points": { "type": "array", "items": { "type": "string" } },
    "risks": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "properties": {
          "severity": { "type": "string", "enum": ["high", "medium", "low"] },
          "topic": { "type": "string", "description": "The part of the plan, or the file and the line" },
          "concern": { "type": "string", "description": "What is wrong, and how it fails" },
          "alternative": { "type": "string", "description": "The correction, or the better design" }
        },
        "required": ["severity", "topic", "concern", "alternative"]
      }
    },
    "missing_prerequisites": { "type": "array", "items": { "type": "string" } }
  },
  "required": ["verdict", "checked_areas", "risks"]
}
```

## Security Audit Schema

```json
{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "risk_level": { "type": "string", "enum": ["none", "low", "medium", "high", "critical"] },
    "checked_areas": { "type": "array", "description": "Each area that you checked and found no problem in", "items": { "type": "string" } },
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "properties": {
          "severity": { "type": "string", "enum": ["critical", "high", "medium", "low"] },
          "category": { "type": "string" },
          "location": { "type": "string", "description": "The file and the line, such as src/auth.ts:42" },
          "exploit_scenario": { "type": "string" },
          "fix": { "type": "string" }
        },
        "required": ["severity", "category", "location", "exploit_scenario", "fix"]
      }
    }
  },
  "required": ["risk_level", "checked_areas", "findings"]
}
```

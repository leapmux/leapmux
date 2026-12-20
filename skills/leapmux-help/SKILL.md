---
name: leapmux-help
description: Answer questions about installing, configuring, using, or troubleshooting LeapMux (Hub, Workers, E2EE, tunnels, agent providers, workspaces, integration verification, remote execution, file transfer, CLI, and settings) by consulting live LeapMux Markdown docs (`https://leapmux.dev/llms.txt`) and running minimal read-only diagnostics. Do not activate when the user asks you to drive LeapMux tabs, publish artifacts, or spawn agents (use `leapmux`, `leapmux-artifacts`, `leapmux-delegate`, `leapmux-review`, `leapmux-council`, or `leapmux-handoff`).
user-invocable: true
argument-hint: "<question, setup goal, or troubleshooting issue>"
---

# LeapMux Help & Troubleshooting

Help the user understand, configure, or troubleshoot LeapMux using authoritative live documentation and read-only diagnostics.

For artifact questions, use the [Interactive Artifacts guide](https://leapmux.dev/docs/using/interactive-artifacts/index.md), the [artifact command reference](https://leapmux.dev/docs/reference/commands/artifacts/index.md), and [artifact troubleshooting](https://leapmux.dev/docs/reference/troubleshooting/artifacts/index.md). In the affected agent, check whether `LEAPMUX_CONTROL_SOCK` is set and run `leapmux artifact --help`. Keep the checks read-only.

## 1. Ground Answers in Live Docs First

Never answer LeapMux feature, config, or CLI questions from stale memory:

1. Fetch `https://leapmux.dev/llms.txt` to discover the current documentation index and per-page Markdown endpoints (`/docs/.../index.md`).
2. Fetch the specific `/docs/.../index.md` page(s) matching the user's question.
3. **Offline fallback:** If `https://leapmux.dev/llms.txt` is unreachable (air-gapped host or no-network sandbox), fall back immediately to `leapmux guide`, `leapmux commands --compact --json`, and `leapmux <group> --help` bundled in the CLI binary.
4. Answer the user directly with concrete steps or commands — do not deflect by telling them to go read the docs.

## 2. Establish Topology Before Diagnosing

LeapMux separates three roles that may live on different machines:

- **Client:** Web browser, Desktop app, or `leapmux` CLI
- **Hub:** Local solo/dev Hub or remote Hub server (zero-knowledge relay)
- **Worker(s):** Machine(s) hosting workspaces, terminals, files, and coding-agent CLIs

Clarify which machine has the symptom before running commands so you never check the Client's shell `PATH` or logs when the issue is on a remote Worker.

## 3. Run Minimal Read-Only Diagnostics

When troubleshooting a live setup, start with read-only checks:

```sh
leapmux version
leapmux context show
leapmux whoami --json
leapmux doctor
leapmux worker list
leapmux agent providers
```

Compare CLI, Hub, and Worker versions when flags or RPCs fail unexpectedly. Then match the symptom:

| Symptom | First Read-Only Checks | What to Verify |
|---|---|---|
| CLI cannot connect / auth failure | `leapmux whoami --json`, `leapmux context show`, `leapmux doctor` | Inside a tab (`$LEAPMUX_CONTROL_SOCK`) vs. outside (`--hub`, `$LEAPMUX_HUB`, stored credentials) |
| Remote Worker offline or missing | `leapmux worker list`, `leapmux doctor` | Online status, Worker ID/name, version mismatch with Hub/CLI |
| Coding agent provider missing or unavailable | `leapmux agent providers` | Which providers the target Worker detected under its service `PATH` |
| Agent stuck or waiting unexpectedly | `leapmux agent list` (or `leapmux agent get <agent>`), `leapmux agent requests <agent>`, `leapmux agent messages <agent> --limit 5 --markdown` | Check for ready requests even while the agent is working or idle. |
| Skills missing or drifted on a Worker | `leapmux skill status`, `leapmux skill diff`, or `leapmux skill status --worker <worker>` | Target directory (`~/.agents/skills`, `~/.claude/skills`, etc.) and `modified`/`outdated` state |
| Artifact publication is unavailable | Check whether `LEAPMUX_CONTROL_SOCK` is set in the affected agent, then run `leapmux artifact --help`. | The agent uses the current launch's CLI and scoped socket during its active turn. Check the tool result for a permission refusal. |
| Invalid CSV or TSV, unavailable revision, or static HTML preview | Read the viewer's diagnostic and open [artifact troubleshooting](https://leapmux.dev/docs/reference/troubleshooting/artifacts/index.md). | Match the displayed error to the input format, the saved version and its source, or the preview profile. |
| Overlap coverage incomplete | `leapmux worktree list` and `leapmux worker list` | Check the selected repository, missing checkouts and whether the pinned base moved. A gap loses intermediate changes. |
| Verification stale, interrupted or unknown | `leapmux worktree status --worker id:<source-worker-id> <id> --json` | Compare snapshot ID, freshness, target outcomes and cleanup. Never relaunch as a diagnostic. |
| Remote command failed | `leapmux worker exec --help` and the existing status receipt | Check worker:exec, the argument delimiter and whether the child or transport returned the status. |
| Upload refused or disconnected | `leapmux file stat <remote-destination> --worker <worker>` | Check `file:write` and whether the exact Worker destination exists. |
| Download refused or disconnected | `leapmux file stat <remote-source> --worker <worker>` and local `ls -ld -- <destination>` or `Get-Item -LiteralPath <destination>` | Check `file:read` and the Worker source. Inspect the destination on the machine running the CLI when it is a path. |
| Version skew between CLI and Hub/Worker | `leapmux version` | Compare against Hub/Worker build version |

## 4. Strict Safety & Privacy Guardrails

- **Never mutate without explicit user consent.** Do not edit config files, change credentials (`leapmux auth`), alter settings, open tunnels, or restart a Hub or Worker unless the user explicitly asks you to.
- **Warn before restarting the local Worker.** Restarting the Worker hosting your current tab terminates the diagnosing agent session.
- **Redact secrets before displaying or sharing output.** Strip bearer tokens, session cookies, private keys, recovery codes, and internal hostnames before pasting logs or drafting a GitHub issue (`https://github.com/leapmux/leapmux/issues`).

Before you suggest that the user open an issue, help prepare a minimal redacted summary:

```markdown
- LeapMux CLI / Hub / Worker versions: `<output of leapmux version>`
- Topology: `<Solo Desktop | Self-hosted Hub + Remote Worker | CLI>`
- OS & shell (Client + Worker): `<os / arch>`
- Exact command or UI step: `<redacted command>`
- Observed behavior & exit code: `<redacted error>`
- Expected behavior: `<expected outcome>`
```

---
name: leapmux-help
description: Answer questions about installing, configuring, using, or troubleshooting LeapMux (Hub, Workers, E2EE, tunnels, agent providers, workspaces, integration verification, remote execution, file transfer, artifacts, CLI, and settings) by consulting live LeapMux Markdown docs (`https://leapmux.dev/llms.txt`) and running minimal read-only diagnostics. Do not activate when the user asks you to drive LeapMux tabs, retrieve or publish artifacts, or spawn agents (use `leapmux`, `leapmux-artifacts`, `leapmux-delegate`, `leapmux-review`, `leapmux-council`, or `leapmux-handoff`).
user-invocable: true
argument-hint: "<question, setup goal, or troubleshooting issue>"
---

# LeapMux Help & Troubleshooting

Answer the question of the user from the present documentation, or find out why something does not work. Look, and change nothing.

## 1. Read the documentation first

LeapMux changes quickly, so do not answer from memory.

1. Fetch `https://leapmux.dev/llms.txt`. It lists every page, with a Markdown address that ends in `/index.md`.
2. Fetch the pages that match the question. Start with these when something is wrong:

   | The problem is in | Page |
   |---|---|
   | LeapMux Desktop | `https://leapmux.dev/docs/troubleshooting/desktop-app/index.md` |
   | An agent or a terminal | `https://leapmux.dev/docs/troubleshooting/agents-and-terminals/index.md` |
   | Another machine or the network | `https://leapmux.dev/docs/troubleshooting/workers-and-network/index.md` |
   | Sign-in, accounts, or data | `https://leapmux.dev/docs/troubleshooting/auth-and-data/index.md` |
   | A service or a container | `https://leapmux.dev/docs/troubleshooting/services-and-containers/index.md` |
   | An artifact | `https://leapmux.dev/docs/troubleshooting/artifacts/index.md` |

3. Answer with the steps or the commands. Do not only send the user to a page.

Without a network connection, use the texts in the program: `leapmux guide`, `leapmux commands --compact --json`, and `leapmux <command> --help`.

## 2. Find the machine that has the problem

LeapMux has three parts, and each can run on its own machine:

- **Frontend:** the web browser, LeapMux Desktop, or the `leapmux` command. It shows the interface.
- **Hub:** the server that signs users in, stores the workspace layout and the account data, and relays encrypted traffic between the other two. It cannot read terminal output, files, chats, or the titles of workspaces and tabs. It sees the accounts, the layout of the workspaces, and which Workers are online. End-to-end encryption does not protect against a Hub that somebody took over.
- **Worker:** the program on each machine that runs the agents and the terminals and holds the files.

LeapMux Desktop in solo mode and `leapmux up` run all three on one computer.

Ask on which machine the problem appears. When an agent is missing on another machine, the `PATH` and the logs of this machine tell nothing.

## 3. Look, without a change

```sh
leapmux version
leapmux whoami --json
leapmux context show
leapmux doctor
leapmux worker list
leapmux agent providers
```

`leapmux doctor` checks the local services only on the machine where you run it. In LeapMux Desktop without a CLI, use the pages of step 1.

| Symptom | First Read-Only Checks | What to Verify |
|---|---|---|
| The CLI does not connect or sign in | `leapmux whoami --json`, `leapmux context show` | Is `$LEAPMUX_CONTROL_SOCK` set (inside a tab)? If not, which Hub does the CLI use? |
| Another machine is offline or missing | `leapmux worker list` | Its status, its name, and its version |
| An agent is not in the list | `leapmux doctor --provider <provider>` | The shell, `PATH`, executables, and the hint from the Worker |
| An agent is in the list, but it does not start or is signed out | `leapmux doctor --provider <provider> --worker <worker>` | The readiness, the sign-in, and the hint |
| An agent does not continue | `leapmux agent get <agent>`, `leapmux agent requests <agent>`, `leapmux agent queue list <agent>` | A request without an answer, or a paused queue |
| A tab shows the wrong status | `leapmux guide tab-status`, `leapmux tab status list <tab> --json` | Check which key is first. A nested skill can hide another entry. |
| A skill is missing or old | `leapmux skill status`, `leapmux skill diff` | The directory, and the state `modified` or `outdated` |
| A flag or a call is unknown | `leapmux version` | The versions of the CLI, the Hub, and the Worker differ. |
| An artifact or group is missing | `leapmux worker list`, `leapmux artifact list --all --json` | Check for offline Workers, warnings on standard error, hidden items, and another page in `data.nextCursor`. |
| An artifact search returns `ambiguous_target` | The Worker IDs in the error and `workerId` in the list | Confirm which Worker holds the intended copy. |
| An artifact does not publish | `leapmux artifact --help` | Publication requires an agent tab during a turn or a workspace terminal tab. New file versions must be published on the Worker that holds the artifact. |
| An artifact shows an error | The message in the viewer | Its input, its version, or the supported HTML |
| An overlap check is not complete | `leapmux worktree list` | A checkout is missing, or the base branch moved. |
| A verification run is stale or unknown | `leapmux worktree status --worker id:<worker> <run> --json` | The snapshot, the result of each Worker, and the cleanup. Do not start the run again. |
| A remote command failed | `leapmux worker exec --help`, and the status file of the command | Who returned the exit code: the program or LeapMux |
| An upload failed | `leapmux file stat <remote-destination> --worker <worker>` | The permission `file:write`, and a destination that exists already |
| A download failed | `leapmux file stat <remote-source> --worker <worker>`, and the local destination | The permission `file:read`, and a local file that exists already |

`leapmux doctor --provider <provider>` starts the program of the agent and stops it again; the gateway of Hermes can stay running, so ask the user before you check Hermes.

### Check a missing artifact

1. Check `leapmux artifact list --help` and `leapmux version`. The default search covers all online Workers. If the help shows the tab's Worker as the default, the CLI lacks that search.
2. When you know the source Worker, run `leapmux artifact list --worker <worker> --flat --all --json` to include files inside groups. For a known group, inspect `leapmux artifact group get <group> --worker <worker> --json`. See **leapmux-artifacts** for pagination and exact versions.
3. A tab cannot read a version from an archived workspace. A Worker can also refuse calls from other Workers when `accept_worker_calls` is off. Check which condition applies before suggesting a fix. Do not change the setting or unarchive a workspace during diagnosis.

## 4. Protect the user

- **Change nothing without the consent of the user.** This includes config files, sign-ins, settings, tunnels, and a restart of a Hub, a Worker, or an agent.
- **Warn before a restart of your own Worker.** It ends your session, and the turns of all agents on that machine.
- **Remove secrets from everything that you show or share:** tokens, cookies, private keys, recovery codes, and internal host names.

## 5. Prepare a report

When you find a defect, offer the user a text for `https://github.com/leapmux/leapmux/issues`. Do not send it yourself. The output of `leapmux doctor --provider <provider>` is redacted except for Worker names, so ask the user to inspect it and replace those names before sharing it.

```markdown
- LeapMux versions (CLI, Hub, Worker): `<output of leapmux version>`
- Setup: `<LeapMux Desktop in solo mode | leapmux up | own Hub with Workers>`
- Operating system of each machine: `<name, version, CPU>`
- Command or steps in the app: `<without secrets>`
- Observed behavior: `<the exact message and the exit code>`
- For a problem with an agent: `<output of leapmux doctor --provider <provider> --worker <worker>>`
- Expected behavior: `<what should happen>`
```

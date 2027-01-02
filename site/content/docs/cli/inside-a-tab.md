---
title: "Commands Inside a Tab"
description: "What a tab in LeapMux gives to an agent or a script: the leapmux command, a sign-in, and a folder for scratch files. See what a tab cannot do."
type: docs
weight: 5
---

An agent or a script that runs in a tab in LeapMux can use the `leapmux` command without any setup. This page explains what a tab gives to a command, what it refuses, and how a script tells you about its work.

## What a tab gives to a command

- **The command:** `leapmux` and `lmx` are on the `PATH`, in the version that matches the machine. Only the `.AppImage` of LeapMux Desktop does not contain them.
- **A sign-in:** The Worker holds one credential of your account for all its tabs. It reaches all of your workspaces and machines, and not only this tab. It ends when the last agent or terminal on the Worker closes.
- **Defaults:** `self` is the tab itself. A new agent or terminal opens beside it, on the same machine and in the same folder.
- **A folder for scratch files:** [`LEAPMUX_DIR`](#keep-scratch-files-in-leapmux_dir) holds its path.

To see which tab a command acts as, run:

```sh
leapmux whoami
```

LeapMux passes this information in environment variables, such as `LEAPMUX_CONTROL_TAB_ID`. The [CLI Reference](/docs/reference/cli-reference/#variables-in-a-tab) lists them. Do not set them yourself.

A [Quake terminal](/docs/workspace/terminals/#quake-terminal) belongs to a folder and not to a tab. There, `self` means the terminal or the machine. A command for a tab or an agent needs a target.

## What a tab cannot do

The credential of the tabs allows less than your own sign-in:

- **Administration:** `leapmux admin` does not run in a tab.
- **Workspaces:** A tab cannot create, rename, archive, or delete an ordinary workspace. Creating, editing, or deleting an [Automation](/docs/automations/) creates, renames, or deletes its own workspace through the Worker.
- **Your account:** `leapmux settings`, `leapmux auth`, `leapmux worker rename`, `leapmux worker deregister`, `leapmux worker key`, and `leapmux worker email-instructions` do not use the credential of the tabs. They work where LeapMux runs in solo mode. On another machine, they need `leapmux auth login` there. After that, the agents on the machine can use this sign-in too.
- **Another Hub:** `leapmux browser` and each command that publishes an artifact refuse `--hub`, because they act for this tab. These are `leapmux artifact publish`, `leapmux artifact revise`, `leapmux artifact group publish`, `leapmux artifact group revise` with files or a manifest, and `leapmux artifact group create`. Other commands with `--hub` use your own sign-in.
- **SSH machines:** Only `leapmux ssh list` and `leapmux ssh get` work. A command with `--ssh` can use the machines that are connected already.
- **Its own permissions:** An agent cannot answer its own questions and approval prompts. It can change its own model and effort, but not its permissions. It cannot send itself a slash command, except `/clear` and `/compact`. A terminal, an agent, or an Automation that it opened or changed cannot do any of this for it either. An agent can do all of this for another agent that did not open it.
- **The rules of the shared memory:** An agent can read the [shared memory](/docs/workspace/shared-memory/) and change entries, roles, instructions, memory settings, and launch defaults. High-impact entry changes and every change to roles, instructions, memory settings, or launch defaults apply right away and post a review card in [Tabs That Need You](/docs/workspace/attention/), even while the shared memory is off. An agent cannot dismiss or snooze a review card, answer remote-change or file-match questions, link repositories, or import notes.
- **Itself:** A tab closes or restarts itself only with `--allow-self`.

[Trust Model](/docs/security/trust-model/) explains what this credential can reach.

## Keep scratch files in LEAPMUX_DIR

{{< tip-of-the-day >}}
Tell your agents to write scratch files to `"$LEAPMUX_DIR/tmp"`. Git ignores this folder, and each worktree has its own.
{{< /tip-of-the-day >}}

In each agent and terminal, the variable `LEAPMUX_DIR` holds the path of the folder `.leapmux` at the top of the repository. Outside a repository, the folder is in the working folder. Each worktree has its own.

Write a file to its folder `tmp`, and pass the path to a command:

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/brief.md" <<'TEXT'
Read the code in src/auth, and list each risk that you find.
TEXT
leapmux agent open --provider claude --file "$LEAPMUX_DIR/tmp/brief.md"
```

- **Write `${LEAPMUX_DIR:?}` with `:?`:** The command then stops when the variable is empty. Without this check, `"$LEAPMUX_DIR/tmp"` becomes `/tmp`, which all programs on the machine share.
- **Give another agent the full path, not the variable:** An agent in another worktree has another `LEAPMUX_DIR`. The argument of `--file` is safe, because your own shell reads the file.
- **Outside LeapMux:** Set the variable yourself in the folder of the repository:

  ```sh
  export LEAPMUX_DIR="$(git rev-parse --show-toplevel)/.leapmux"
  ```

LeapMux uses these folders itself:

| Folder | Holds | Git ignores it |
| --- | --- | --- |
| `plans` | A copy of each plan of an agent | Yes |
| `uploads` | Attachments that LeapMux saves for an agent | Yes |
| `ledgers` | Notes that agents keep during a long task | Yes |
| `tmp` | Scratch files | Yes |
| `conf` | Team settings committed to Git, such as `roles.yaml` for [repository roles](/docs/workspace/shared-memory/#share-roles-in-a-repository) | No |

LeapMux adds the first four to `.git/info/exclude`, a list of ignored files that only your copy of the repository has. Your `.gitignore` does not change.

## Open child tabs

A child tab shows below its parent in the sidebar and closes with it. An agent that starts helpers uses this, so that you see which tabs belong together:

```sh
leapmux agent open --provider codex --child --no-focus --message "Review the last commit"
```

- Without `--child`, a new tab has no parent. This is also true for a tab that an agent opens.
- `--parent <tab>` selects another parent. It also works in a shell outside LeapMux. Only an agent or a terminal can be a parent.
- A tab that you open with `--child` or `--parent` starts with `--attention delegated`, which keeps its alerts out of the user's notifications while the parent supervises it. Pass `--attention normal` to notify the user directly, or `--attention muted` to silence every notification from the tab.
- `leapmux tab set-parent <tab> <parent>` moves an open tab below another one, and `leapmux tab set-parent <tab> --top-level` takes it out again and switches a delegated tab back to `normal`. Both tabs must be in the same workspace.
- `leapmux tab set-attention <tab> <normal|delegated|muted>` changes the notification mode of an open tab.

A child can use another folder, another worktree, or another machine.

## Tell the user what happens

{{< tip-of-the-day >}}
Show the progress of a long script on its tab with `leapmux tab status set self "Running tests" --progress 40`.
{{< /tip-of-the-day >}}

Give each script its own `--key`. The tab shows the most recent entry. Setting the same key again replaces the whole entry. When you clear that key, the tab shows the most recent remaining entry, if any.

In this example, the script reports progress, shows a failure, and clears its own entry.

```sh
leapmux tab status set self "Running tests" --key tests --progress 40
leapmux tab status set self "Tests failed" --key tests --tone error
leapmux tab status clear self --key tests
```

The tones are `neutral`, `success`, `warning`, and `error`. Omitting `--progress` removes the percentage from the entry. An entry stays until you replace or clear it, the tab closes, or its Worker stops.

To [show milestones in your own skills](/docs/cli/agent-skills/#show-milestones-in-your-own-skills), give your agent the built-in guide with `leapmux guide tab-status`.

{{< tip-of-the-day >}}
End a long command with `; leapmux notify "Build done"` in a terminal tab. LeapMux tells you when it is complete.
{{< /tip-of-the-day >}}

Send a notification to each open LeapMux window. When the window is hidden, you also get a desktop notification, if you turned on **Desktop notifications**:

```sh
npm test; leapmux notify "Tests are done" --body "Exit code $?"
```

When LeapMux knows which agent or terminal tab sent the notification, click the button on the notification to open that tab. Use `--tab <tab>` or `--workspace <workspace>` to open a different destination instead.

Bring a tab to the front in each open window with `leapmux tab reveal <tab>`.

To give the user a report or a file, publish an [artifact](/docs/workspace/artifacts/).

## If something goes wrong

- **The shell does not find `leapmux`:** The machine runs the `.AppImage`, or your shell profile replaced the `PATH`. In the second case, run `"$LEAPMUX_CONTROL_CLI"`, which holds the full path of the command.
- **Another `leapmux` runs first:** This is no problem. When your profile puts another version first on the `PATH`, that program passes the command on to the version of the tab. Set `LEAPMUX_NO_CONTROL_HANDOFF=1` to stop this.
- **"no Hub selected":** The command needs [your own sign-in](#what-a-tab-cannot-do).
- **"not allowed for delegation tokens":** The credential of the tabs does not permit this command. Run it in a shell outside LeapMux, or in the app.

## Related

- [Wait for Agents, Terminals, and Events](/docs/cli/waits-and-events/): let a script or an agent wait for other agents.
- [Let an Agent Use the Browser](/docs/cli/agent-browser/): open and check a page from a tab.
- [Open a Tab](/docs/workspace/open-a-tab/#open-a-child-tab): parent and child tabs in the app.

# Command details

Use this reference for the rarer commands and target forms, for the causes of an exit code, and for a command that LeapMux refuses. `leapmux <command> --help` prints the flags of each command.

`leapmux skill list` lists the other LeapMux skills, for parallel work, reviews, handoffs, Automations, and artifacts. `leapmux skill show <name>` prints one.

## Your own tab and work in progress

The CLI refuses these commands, and the message gives the flag that overrides the refusal:

- **Your own tab:** `tab close`, `agent close`, `terminal close`, `tile close`, `tile remove-grid`, `window close`, `workspace delete`, `terminal restart --replace`, and `agent restart` do not act on the tab that runs them, because this ends your own process. `--allow-self` overrides this.
- **Work in progress:** A close needs `--allow-busy` when an agent works, when a program runs in a terminal, or when the Worker cannot check the tab. An `agent restart` needs it when the agent works.
- **Uncommitted changes and unpushed commits:** `tile close`, `tile remove-grid`, `window close`, and `workspace delete` also need `--allow-busy` when they close the last tab of a checkout that has them. These commands keep the files and the branch. `tab close`, `agent close`, and `terminal close` take `--worktree` for this decision, and only `--worktree keep` when they close several tabs.

## Pinned tabs

A pin protects a tab from a close. `tab close`, `agent close`, `terminal close`, `browser close`, `tile close`, `tile remove-grid`, and `window close` fail with `conflict` (exit code `1`) when they would close a pinned tab, also when it is only a child tab of the tab that you close. No flag overrides this. `workspace delete` is the exception: it closes every tab of the workspace, pinned or not.

The message gives the command `leapmux tab unpin`. Run it only when the user asks for it, because LeapMux does not record who pinned the tab. Otherwise, leave the pinned tab open, close the other tabs without it, and tell the user. `tile close` and `tile remove-grid` with `--with-tabs move` keep the pinned tabs.

## Commits that a deletion would lose

`leapmux git branch delete`, `leapmux worktree remove`, and a close with `--worktree discard` count the commits that no other local branch, no tag, and no remote-tracking ref holds. When they find one, or when Git cannot count them, they refuse and delete nothing.

- **What counts as safe:** a merge into any other local branch, a tag, or a push. The other branch does not have to be `main`.
- **What does not count:** a squash merge, a cherry-pick, and an applied patch, because each one makes a new commit. Compare the changes yourself. Then keep the branch with `worktree remove --keep-branch`, or ask the user.
- **A branch on the remote:** it counts only when your repository has its remote-tracking ref. Run `git fetch` first when somebody else pushed the commits.
- **A worktree with a detached HEAD:** the same rule holds for its commits. `--keep-branch` does not help, because there is no branch. Create one with `git branch <name> <commit>` first.
- **Which commits:** the refusal gives only their number. `git log --oneline <branch> --not --exclude=<branch> --branches --tags --remotes` lists them. For a detached HEAD, run `git log --oneline HEAD --not --branches --tags --remotes` in its worktree.
- **The override:** `--force` deletes the commits. Tell the user which ones are lost, and wait for the answer, before you pass it.

Each of these commands prints the commit ID that the deleted branch had, also with `--force`, but not with `-q`. `worktree remove` also prints the commit ID of a detached HEAD. Write this ID in your reply to the user. `git branch <name> <commit>` restores the commits, but no uncommitted changes. Do this soon, because Git removes a commit that no ref holds after some time.

A close that keeps the worktree deletes no commit, so this rule does not stop it.

## Target forms

- **IDs:** many commands accept the first 8 characters that a table prints. For artifacts, groups, and versions, use the full IDs from the JSON reply.
- **Titles and names:** a bare title or a bare Worker name matches in any letter case.
- **SSH hosts:** `ssh:<target>` selects the Worker of an SSH host.
- **Your own tile:** `self` also works for a `<tile>`.
- **Several matches:** the command fails with `ambiguous_target` and lists them. Use the ID, or add `--workspace <workspace>` for a tab. For an artifact or group on several Workers, pass `--worker <worker>`.
- **Browser tabs:** without `--tab`, a `browser` command uses your newest browser tab.
- **Parent tabs:** only an agent tab or a terminal tab can be a parent.

Outside a tab, `leapmux context use` saves the default Hub, Worker, workspace, and provider. A command that needs a single Worker or workspace can use the only online Worker or the only active workspace. Artifact and group searches ignore saved Worker defaults. A local Hub counts only when no sign-in is saved. With several saved sign-ins and no default, the command fails: pass `--hub`.

**Command names.** Write full names. A prefix such as `ag s` can become ambiguous in a later release. Stable aliases (`lmx`, `ag`, `term`, `br`, `ws`, `wt`, `wk`, `win`, `ev`, `notif`, `ctx`, `tun`, `pref`/`prefs`, `q`, `req`, `msg`, `skills`, `fwd`, `nc`, `grep`, `find`, `overview`, `ps`, `ls`, `rm`, `mv`, `cat`, `new`) do not change.

**Which `leapmux` runs.** In a tab, it is the CLI of the Worker that runs you, so it matches the version of the Worker. When a shell profile puts another `leapmux` first on `PATH`, that one hands each control command to `$LEAPMUX_CONTROL_CLI`, the CLI of the Worker.

## Commands that your tab cannot run

Your tab gives each command its own credentials. They do not cover everything:

- **Account and Workers:** `settings`, `auth`, `worker key`, `worker email-instructions`, `worker rename`, `worker deregister`, and `artifact close-view` do not use these credentials. They need `leapmux auth login` from the user, or LeapMux in solo mode on the same machine.
- **SSH hosts:** in a tab, only `ssh list` and `ssh get` work.
- **Workspaces:** a tab cannot create, rename, pin, archive, or delete an ordinary workspace. Creating, editing, or deleting an Automation manages its own workspace through the Worker. A tab also cannot run `workspace move-checkout` or `workspace scratch delete`.
- **Administration:** `admin` commands never run in a tab.

Do not unset `$LEAPMUX_CONTROL_SOCK` to run one of them. Ask the user to run it in a shell outside LeapMux.

## Output formats

- **Text** is the default: a table for a list, `key: value` lines for one object, and one line for each event of a stream. `--fields col1,col2`, `--no-header`, and `--wide` change a table.
- **`--json`** prints one line. A failure prints its `error` object on stdout, and also a text message on stderr.
- **`-q`** prints one ID per line. It does not combine with `--json` or `--format`.
- **`--format ndjson`** prints each object without the envelope, and `--format tsv` prints columns without padding.

## Exit code details

`1` covers every conflict that has no code of its own, such as a stale version or a merge conflict. `2` is also the code of a close without a `--worktree` that it needs, and of a `--worktree discard` without a `--force` that it needs. `3` needs the user: say which command needs a sign-in or a permission. After Ctrl-C, `events` exits `0`, not `130`. `8` comes only from `leapmux daemon <mode> status`.

These are the causes of `5`:

- **A guard** protects your own tab (`self_target_refused`) or work in progress (`tab_busy_refused`).
- **The agent waits for an answer** (`agent_waiting`). Run `leapmux agent requests <agent>`.
- **The browser tab takes no command now** (`browser_refused`), for example because the user controls it.
- **The Computer tab takes no command now** (`computer_refused`), for example because a user has control or must hand it back.
- **A deletion would lose work:** `git branch delete` or `worktree remove` needs `--force`.
- **A file exists already:** the destination of `file put` or `file get`, or the status file of `worker exec`.
- **`worktree preview` or `worktree verify` needs a decision:** a checkout has uncommitted changes, or changed after the preview, or a transfer needs `--allow-transfer`.
- **`worktree forget`** found a run that can still be active.
- **`worktree overlap --fail-on conflict`** could not test each merge.

These are the causes of `6`. Look at the agent or the terminal before you wait again:

- **The time of `--timeout` ended** before the condition held.
- **The agent waits for an answer** and did not reply yet, after `agent send`, `agent open`, or `agent fork` with `--wait`. Run `leapmux agent requests <agent>`, and answer.
- **The condition became impossible:** the turn failed or was interrupted, the agent or the terminal closed, the shell ended before it printed the text, or somebody removed the message from the queue.
- **No reply matched the schema** of `--output-schema`, also after the corrections.

These are the causes of `7`:

- **The Hub or the Worker is not available now.** Try again.
- **The Worker cannot run its browser now,** for example because it still downloads it. The message gives the reason.
- **A close could not check a tab** on its Worker. `--allow-busy` closes it without the check.
- **`worktree overlap`, `worktree verify`, or `worktree cancel`** reached only a part of the checkouts or of the Workers. Trying again does not always help: look at the coverage in the result.

## More commands

### Look around

```sh
leapmux tree --attention                   # tabs that need attention (includes delegated and muted tabs)
leapmux tab set-attention "$A" normal      # normal, delegated (child tabs only), or muted
leapmux doctor                             # checks when something does not work
leapmux doctor --provider codex            # checks whether Codex can start on your Workers
leapmux agent providers codex --options    # lists the models and options of Codex
```

### Read what an agent does

```sh
leapmux agent open --provider claude "Run the tests" --wait --timeout 15m   # opens an agent and prints its reply
leapmux agent messages "$A" --follow --markdown
leapmux agent search "race condition" --since 24h
leapmux agent queue list "$A"
leapmux agent todos "$A"
leapmux agent tasks "$A"
leapmux agent usage "$A"
```

`agent send`, `agent clear`, `agent compact`, and `agent request-status` print `delivery`: `delivered`, or why the message waits (`waits_for_turn`, `waits_for_time`, `waits_for_resume`, `waits_for_queue`, `waits_for_start`, or `waits_for_user`: the run of an Automation ended, and only the user can continue it). The text output also gives the command that brings the message to the agent earlier. A message that waits is no error of `agent send`, unless you pass `--steer` and the running turn cannot take it.

### Fork an agent, change it, or recover it

```sh
leapmux agent fork "$A" --worktree alt-fix --base main           # copies the conversation
leapmux agent fork "$A" --fresh --worktree alt-fix --base main   # copies only the settings
leapmux agent set "$A" --permissions smart
leapmux agent recoveries
leapmux agent recover "$A"
```

- **A copy of the conversation** needs an idle agent, so you cannot copy your own. Antigravity CLI, Command Code, DeepSeek Harness, Hermes, Qoder CLI, and ZCode copy a conversation only into the same directory: omit `--worktree` and `--dir`, or pass `--fresh`.
- **`agent recoveries`** lists the agents that stopped because their sign-in expired. Run `agent recover` after the user signed in and approved it.

### Use terminals

```sh
T=$(leapmux terminal open --child -q)
leapmux terminal read "$T" --lines 40
leapmux terminal ps "$T"
```

`leapmux terminal restart "$T"` starts a new shell in the same tab, and `--replace` stops a running shell first. Add `--shell /bin/bash` when the shell of the terminal cannot start. For the terminal that the user shows and hides with a shortcut, use `leapmux terminal quake run 'git status'`.

### Use Git

```sh
leapmux git status
leapmux git diff --base main
leapmux git log -n 10
leapmux git commit -a -m "Fix the timeout"
leapmux worktree create feat/cli
leapmux worktree list
```

`leapmux git review` is the branch review of the user, and the app shows the same marks and comments. You can read it, but you cannot change it:

```sh
leapmux git review status --base main
leapmux git review diff
leapmux git review comment list
```

- `status` lists each file that differs from the base branch, and whether the user viewed it.
- `diff` shows what changed in a file after the user viewed it.
- `comment list` shows the comments that the user did not send yet. Do not act on them before the user sends them.
- `mark`, `unmark`, `comment create`, `comment delete`, and `send` belong to the user. The Worker refuses them from an agent.

A new worktree is at `<parent>/<repository>-worktrees/<branch>`, beside the main checkout. `leapmux worktree remove` refuses a worktree with an open tab and a locked worktree, also with `--force`. Close the tab first, or run `git worktree unlock`.

### Search and forward on another Worker

```sh
leapmux file search "NewLeaf" /srv/app/src --glob "**/*.go" --worker name:build
leapmux tunnel forward 5432:127.0.0.1:5432 --worker name:build
```

A tunnel ends when the command ends or the tab closes. Inside a tab, it listens on the machine of your Worker, on a loopback address. The user sees it in the **Workers** section and can stop it there.

### Follow events

`leapmux events` prints each event of agents, terminals, tabs, workspaces, and Automations (`automation.*`) until Ctrl-C. A checkpoint file saves the position, so that the next run continues there (live-only kinds such as `automation.*` do not support `--checkpoint`). `--snapshot` prints the events since that position and exits.

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
leapmux events --kind agent --checkpoint "$LEAPMUX_DIR/tmp/agent-events.json" --timeout 5m --json
leapmux events --kind agent --checkpoint "$LEAPMUX_DIR/tmp/agent-events.json" --snapshot --json
```

Events do not state the present. For that, run `leapmux agent list --workspace self --json`.

### Tell the user something

For milestones in your own skills and temporary updates during coordinated work, follow [Tab status](tab-status.md) (`leapmux guide tab-status`). Send a notification only when the user needs a separate alert.

```sh
leapmux notify "Tests passed" --body "All checks pass"
```

### After a lost connection

- **The status command of a launch** has the form `leapmux agent launch-status id:<attempt> --worker id:<worker>`. The status `unknown` means that the request can still arrive. Repeat the launch only with the retry command that the message prints, in the same tab.
- **A command with only `--ssh`, without a Hub,** starts a temporary Hub and closes it at its end. No later command can check its launch.

### A tab whose Worker is gone

When a Worker was deregistered, its tabs stay in the layout. From a shell on the computer of a solo instance, `leapmux tab close id:<tab> --layout-only` removes such a tab. On a shared Hub, the user removes it in the app. A Worker that is only offline needs the ordinary close.

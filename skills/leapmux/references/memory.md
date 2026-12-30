# Use the shared memory

Use this reference when you save a fact for other agents, or when the user asks about the shared memory. The user turns it on, and the agents of every vendor then read the same entries.

While the shared memory is off, you can read and change no entry. Roles still work: read them with `leapmux role list`, and give one to an agent that you open with `leapmux agent open --role <role>`. You can also change roles, instructions, memory settings, or launch defaults while the shared memory is off; every such change applies right away and posts a review card in **Tabs That Need You** where the user can inspect or restore earlier versions.

An entry belongs to one level. A more specific level counts more when two entries contradict each other: first the workspace, then the role, the repository, and the user.

## What to do with a fact

| Do | When |
| --- | --- |
| Create | The code and Git do not show the fact, and it is one of these: a correction or a confirmed choice of the user, a decision, a goal, a limit, a date, a place outside the repository, the reason of a problem that cost time, or something that the user asks you to remember. |
| Edit | An entry says almost the same, or a detail changed. Prefer this to a second entry. Look for the old value in the other entries also. |
| Move | The entry has the wrong level. |
| Delete | The fact has no use any more, or `AGENTS.md` holds it on the default branch. |
| Report it with `memory set-file` | `AGENTS.md` holds the fact on another branch. |
| Nothing | A plan, a progress report, an exception for one time, a secret, or a fact that the code or `git log` shows. |

Look for an entry that says almost the same before you create one:

```sh
leapmux memory list --search "test database"
leapmux memory get 8f2k
```

## Write an entry that others find

- **The text** has the fact, its reason, and when it applies. For a mistake, say what happened and why. For a page or a system outside, say where it is. For a secret, say at most where it is kept.
- **The title** has the fact itself. Other agents often see only the title. "Payment tests need port 5433" is good, and "Note about tests" is not.
- **The date:** give a day as `2027-01-15`, and not as "next week".
- **A rule** needs the word of the user. Save no more than the user said.
- **The level:** select it when you create the entry. `--level repository` is for later work in this repository, and `--level workspace` is for the present task only. `--level user` is for every repository of the user, such as the language of the answers. `--level role` is for the role that you have. Changes on `user`, `role`, or confirmed entries apply right away and post a review card for the user. A correction about the content of this repository belongs to the repository, also when the user says "never" or "always".
- **An entry with more than 600 bytes** reaches other agents only with its first sentence and the command that reads the rest. So put the fact into the first sentence.

## Look before you act

- Before a test, a commit, a push, a publication, or a deletion, find the entries whose titles fit. Do the same after the same error twice.
- When you see only a part of such an entry, read it with `leapmux memory get <id>`. Search with `leapmux memory list --search "<word>"` when the list was too long.
- An entry was true on its date. Check a file, a command, or a version before you rely on it. When the entry is wrong, correct it.
- `from <branch>` means that this branch is not merged yet. Its code can differ from yours, and everything else in the entry holds for you also. Do not correct such an entry because of your own branch.
- When only your branch makes an entry wrong, leave it, and save a new entry. LeapMux knows your branch, so do not write it into the text.

## Change an entry

```sh
leapmux memory create "The test database needs port 5433, because 5432 belongs to the main one." --title "The test database needs port 5433" --level repository
leapmux memory edit 8f2k --replace "port 5432" --with "port 5433"
leapmux memory move 8f2k --to repository
leapmux memory delete 8f2k
```

- `--replace` changes the text, and it needs a passage that occurs there exactly once. Change the title with `--title`, also in the same command. For a new text of the whole entry, state the version that you read: `leapmux memory edit 8f2k@3 "<text>"`.
- A conflict means that somebody changed the entry after you read it. The command prints the present entry and saves nothing. Only a command with more than 100 entries saves them in parts, and it prints the saved ones before the failure. Read the present entry, and decide again.
- `leapmux memory undo 8f2k` takes back the last change. LeapMux keeps a deleted entry for 30 days: `leapmux memory restore 8f2k`.

Run each command alone, without a pipe, a redirection, or a second command, and pass the text directly rather than with `--file` or `-`. Use no backtick, no `$`, and no `\` in the text. LeapMux then answers the approval prompt of your program for you. On a Windows machine, the user answers each prompt.

## Changes that post a review card

Changes to roles (`leapmux role create`, `edit`, `delete`, `restore`), instructions (`leapmux memory instructions edit <level> "<text>"`), memory settings (`leapmux memory enable`, `leapmux memory disable`), launch defaults (`leapmux agent defaults --context <ctx> ...`), and high-impact entries (`user`, `role`, confirmed entries, or moves into `user` or `role`) apply right away and post a review card in **Tabs That Need You**. Earlier versions stay recoverable for 30 days.

- Inspect active review notices with `leapmux memory notices` and `leapmux memory notices <notice>`.
- Restore a target to an earlier version with `leapmux memory revert <notice>` or restore a role (and its deleted entries) with `leapmux role restore <role>`.
- Only the user can dismiss (`leapmux memory dismiss <notice>`) or snooze a review notice, approve or deny remote-change and file-match questions, link repositories, or import entries. Those commands refuse an agent.

## Write entries into AGENTS.md

The user can give you the task to write entries of a repository into its `AGENTS.md`. The task lists the entries and the steps. Report the passage of each entry that you wrote:

```sh
leapmux memory set-file 8f2k --path AGENTS.md --passage "- The test database needs port 5433, because 5432 belongs to the main one." --branch docs/agents --task <task>
```

- Give the whole sentence or list item, exactly as it stands in the file. A passage below 40 characters is too short, unless the whole entry is shorter.
- Copy `--task` from the task. Leave it out when you have no task of the user.
- LeapMux looks for the passage on the default branch. When it is there, LeapMux deletes the entry, or it asks the user about a confirmed one that belongs to no task of the user.
- An edit of the entry removes the report. Report the passage again after it.

To start this task for another agent, use `leapmux memory incorporate`. It opens an agent in a new worktree, or it sends the task to a running agent with `--agent`.

## Keep the memory short

Run `leapmux memory tidy` to create the scheduled memory-tidying Automation with its default weekly schedule (`mon 09:00`), or use **Tidy Up Regularly…** in the memory dialog. Pass `--dry-run` to print the YAML file and the current change counts without creating the Automation. Once the Automation exists, run `leapmux automation run <automation>` to start a run on demand. Inside a tidying run, LeapMux also allows `leapmux memory tidy-next` and `leapmux memory check <id> --search "<word>"` without an approval prompt.

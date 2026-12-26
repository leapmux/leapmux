# Use the shared memory

Use this reference when you save a fact for other agents, or when the user asks about the shared memory. The user turns it on, and the agents of every vendor then read the same entries.

While the shared memory is off, you can read and change no entry. The roles work also then: read them with `leapmux role list`, and give one to an agent that you open with `leapmux agent open --role <role>`.

An entry belongs to one level. A more specific level counts more when two entries contradict each other: first the workspace, then the role, the repository, and the user.

## What to do with a fact

| Do | When |
| --- | --- |
| Edit | An entry says almost the same, or a detail changed. Prefer this to a second entry. |
| Create | The fact cost time to find, other agents need it, and the code does not show it. |
| Move | The task ends, and the fact stays useful in the repository. |
| Delete | The fact is wrong now, or `AGENTS.md` holds it on the default branch. |
| Report it with `memory set-file` | `AGENTS.md` holds the fact on another branch. |
| Nothing | A plan, a progress report, a secret, or a fact that `git log` shows. |

Look for an entry that says almost the same before you create one:

```sh
leapmux memory list --search "test database"
leapmux memory get 8f2k
```

## Change an entry

```sh
leapmux memory create "The test database needs port 5433." --title "Port of the test database"
leapmux memory edit 8f2k --replace "port 5432" --with "port 5433"
leapmux memory move 8f2k --to repository
leapmux memory delete 8f2k
```

- An agent creates an entry in its workspace. At the end of the task, move an entry that stays useful to the repository.
- `--replace` needs a passage that occurs exactly once in the entry. For a new text of the whole entry, state the version that you read: `leapmux memory edit 8f2k@3 "<text>"`.
- A conflict means that somebody changed the entry after you read it. The command prints the present entry and saves nothing. Only a command with more than 100 entries saves them in parts, and it prints the saved ones before the failure. Read the present entry, and decide again.
- `leapmux memory undo 8f2k` takes back the last change. LeapMux keeps a deleted entry for 30 days: `leapmux memory restore 8f2k`.

Run each command alone, without a pipe, a redirection, or a second command. LeapMux then answers the approval prompt of your program for you. On a Windows machine, the user answers each prompt.

## When the user decides

Some changes wait for the user, such as a change of a confirmed entry. The command says so and exits `0`. Continue with your work. You get the decision with a later input, and `leapmux memory requests <change>` shows it. The user can also allow a change only for one workspace: a new entry then holds it (`saved_entry_id`), and the old entry stays as it was.

Add `--ask "<reason>"` when you want the decision of the user yourself:

- The fact contradicts `AGENTS.md` or a decision of the user.
- It makes agents less careful.
- You do not know whether the user meant a rule or one exception.

Only the user approves a change, writes the instructions, links repositories, imports entries, and switches the memory on or off. These commands refuse an agent.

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

# Writing the LeapMux documentation

This guide holds the rules for the text of the documentation: the pages under
`site/content/`, the text in `site/data/`, `site/static/agent-guide.md`, and the
skills under `skills/`. `leapmux guide` prints the `leapmux` skill and has no
text of its own. Read this guide before you add or change a page.
[README.md](README.md) explains how the site builds, and
[CONTRIBUTING.md](../CONTRIBUTING.md#documentation) states what to update with a
change and which checks to run.

## Who reads the docs

Write for a reader who knows software development and does not know LeapMux.
Many readers use English as a second language, or read a machine translation.
Most readers arrive from a search, in the middle of a task, on one page.

The sections of the manual follow the reader, not the components of the
product:

| Section | The reader | The question |
| --- | --- | --- |
| `getting-started/` | Installed nothing yet | "What is it, and how do I see it work?" |
| `guides/` | Has one task from start to end | "How do I do X?" |
| `agents/`, `workspace/` | Works in the app each day | "What does this do, and how do I use it?" |
| `machines/` | Has a second machine, a phone, or a laptop that sleeps | "Where does my work run, and what keeps running?" |
| `preferences/` | Wants to change a setting or an account | "Where is the switch?" |
| `cli/` | Writes a script, or drives LeapMux from an agent | "Which command, and what does it return?" |
| `self-hosting/`, `security/` | Runs a Hub for other people, or reviews one | "How do I run it safely?" |
| `troubleshooting/` | Sees something wrong | "What do I check first?" |
| `reference/` | Looks up one exact fact | "What is the value?" |

A person who uses only LeapMux Desktop on one computer never needs a page from
`self-hosting/` or `security/`. When such a reader needs a fact from there,
move the fact.

## One page, one job

- **State the job in the first sentence.** The reader decides from that
  sentence whether to stay.
- **Put the main path first.** Options come after it. Rare states, lost
  connections, and recovery come last, under the heading "If something goes
  wrong", or in `troubleshooting/`.
- **Start each section with what the section is about.** Never put a special
  case, a limit, or a new feature in front of that sentence. When you add a
  fact to a page, find the place where a reader looks for it.
- **Keep a page short.** Aim for 1,200 words, and for 1,000 words in a guide
  (without code). Split a page before it reaches 1,800 words, because it has two
  jobs by then. A page that a reader searches for one entry can be longer: the
  pages of `reference/`, the configuration reference, the preferences, and the
  keyboard shortcuts. Such a page has `llms_full: false` in its front matter.
- **Put prerequisites before the first step**, as a list.
- **Let the reader see success.** After a step that can fail, say what the
  reader sees when it worked.
- **Explain a value that the reader can question.** When a command sets a
  variable, or when two steps show a different address, folder, or port, say
  why, and say whether the reader can leave it out.

A guide gives the way through the app first and the commands second. Each code
block runs after the blocks before it, without a file or a variable that the
page did not create. State each value that the reader must replace above the
block, and write it as `<your-value>` or as an obvious example, such as
`https://hub.example.com`. Never use a build target of the LeapMux repository
in an example.

## One fact, one owner

Each fact has one page that owns it. Every other page states at most one
sentence and links to the owner. Two full copies always drift apart. The one
exception is a tutorial, such as the Quick Start or `guides/host-a-hub.md`: it
shows each command that its reader types, and it links to the owner for the rest.

| Fact | Owner |
| --- | --- |
| Which way to run LeapMux | `getting-started/choose-a-setup.md` |
| What stops and what survives | `machines/keep-agents-running.md` |
| Operating system permissions for files, Computer Use, and services | `getting-started/operating-system-permissions.md` |
| Permission presets and prompts | `agents/permissions.md` |
| The permission mode of a new agent, for each agent | `site/data/agent_notes.yaml` |
| The Hermes gateway | `agents/hermes-gateway.md` |
| The folder in which a new tab starts | `workspace/tabs.md` |
| The list of tabs that need the user, the snooze, and the turn-end sound | `workspace/attention.md` |
| Where LeapMux keeps the memory and the titles, what a new machine needs, and what the removal of a machine loses | `workspace/shared-memory.md` |
| The levels, the modes, the roles, and the import of the shared memory | `workspace/shared-memory.md` |
| What the archive and the deletion of a workspace keep | `workspace/archive-and-delete.md` |
| Git modes, commit and push from the app | `workspace/worktrees-and-branches.md` |
| Side chats: how to ask, who answers, and how long a Worker keeps them | `agents/side-chats.md` |
| Worktree deletion, the dialog that closes the last tab | `workspace/close-and-delete-worktrees.md` |
| Computer tabs, control of a desktop, Private Entry, and recordings | `workspace/computer.md` |
| The companion and the policy of Computer Use | `workspace/computer-setup.md` |
| Artifact groups, the gallery, and how to publish a folder | `workspace/artifact-groups.md` |
| Global Search, docked search, in-pane Find, query syntax, and multilingual search | `workspace/search.md` |
| Creating Automations, checks and conditions, runs, cleanup, and agent edits | `automations/create-an-automation.md`, `automations/checks.md`, `automations/runs.md` |
| Default shortcuts and send keys | `preferences/keyboard-shortcuts.md` |
| Tunnels | `machines/tunnels.md` |
| Registration of a Worker by its user, and what to do when it fails | `machines/outbound-worker.md` |
| Registration from a script, files of a Worker, and the commands of the administrator | `self-hosting/managing-workers.md` |
| Options for an SSH machine, and host keys | `machines/ssh-options.md` |
| Network access of a solo instance | `machines/phone-and-other-devices.md` |
| Keys, flags, and variables of the Hub and the Worker | `self-hosting/configuration-reference.md` |
| Exit codes, Hub resolution order, CLI variables, file locations | `reference/cli-reference.md` |
| Arguments and flags of a command | The generated pages under `reference/commands/` |
| What the Hub can see, and what encryption does not cover | `security/trust-model.md` |
| Elevation, tokens, lifetimes | `security/authentication.md` |
| How to end access, a stolen device | `security/end-access.md` |
| Data at rest, key rotation | `security/encryption-and-data.md` |
| Update and removal on one computer | `getting-started/installation.md` |
| Upgrade, backup, restore, and removal of a server | `self-hosting/upgrade-backup-remove.md` |
| A changed Worker key, and key pins | `machines/workers.md` |
| Setup of the `leapmux` command and the skills (developer tools) | `cli/developer-tools.md` |
| What an agent must know to use the `leapmux` command | `skills/leapmux/`: `SKILL.md` for the rules that each use needs, and `references/` for the rest |
| How an agent writes, tests, and troubleshoots an Automation | `skills/leapmux-automations/`: `SKILL.md` for the workflow and rules, and `references/checks.md` for tested check commands and complete YAML files |
| A difference of one agent | The feature matrix data (`frontend/tests/e2e/feature-matrix/checklist.json`), or `site/data/agent_notes.yaml` for a fact that belongs to no feature |

Write a value that the build can supply with its shortcode, never by hand:
`agent-provider-count`, `duration`, `install-command`, `container-image`,
`config-file`, `compare-checked`, `agent-commands`, and `agent-start-modes`.

## Sentences

- **Short sentences, one meaning each.** Keep most sentences under 25 words.
  [One reading](#one-reading) shows how a short sentence gets a second meaning.
- **Say who acts.** "The Worker saves the file", not "The file is saved".
- **Give an instruction as a command**, one instruction for each sentence.
- **Use a list when you have a list.** Three or more clauses or long phrases
  become bullets.
- **A table cell holds a value or one short sentence.** Move a paragraph out of
  the table.
- **No idiom, no metaphor, no slang.** Write what happens.
- **Do not compress.** A row of short sentences without a subject or a reason is
  harder to read than one clear sentence. Name the thing again, and say why.
- **Warn before the step**, with the consequence: "This deletes uncommitted
  work."
- **Leave out what the reader expects.** A failed command that changes nothing
  needs no sentence.
- **Describe the product as it is.** Never write what changed, or what an
  earlier version did.
- **Do not hide a limit.** State what LeapMux does not do, in one sentence, where
  the reader looks for it.

### One reading

A translator must choose when a sentence has two readings, and eight languages
can choose differently. Each of these sentences had two:

| Do not write | Write | Why |
| --- | --- | --- |
| "Write your own name in the first line." | "Write the name of your Hub in the first line." | The page used "your own name" for the name of a person before. |
| "The Hub refuses the key." | "The Hub refuses the registration." | The sentence before is about other keys. |
| "It locks all keys at once." | "It locks all keys immediately." | "At once" also means "together". |
| "You removed this right afterwards." | "You removed this permission afterwards." | "Right" also belongs to "afterwards". |
| "Who can control a LeapMux without a password" | "Who can control LeapMux without entering a password" | The person or LeapMux can be without a password. |
| The column header "What it does" for a component | "Role" | The other tables use this header for the effect of a control or a command. |

So name the thing again when "it", "this", or "the key" can point at two things,
and use one phrase for one thing on a page.

A routine confirmation message that disappears needs no documentation. Document
such a message only when it holds an action that the reader loses with it, such
as **Undo**.

## Words

One thing has one name. `scripts/site-prose.test.mjs` rejects most of the words
of the last column. Run it with `bun test scripts/site-prose.test.mjs`.

| Write | For | Not |
| --- | --- | --- |
| Hub, Worker, Frontend | The three components, with a capital letter. The landing page, the docs home, the Introduction, and the Quick Start avoid them | |
| LeapMux Desktop | The desktop app | the bare word "Desktop" for the app |
| solo mode, distributed mode | How LeapMux runs. Bold **Solo** and **Distributed** only for the cards of the start screen | "Solo Desktop", "Desktop Solo", "Solo Daemon" |
| start screen | The first screen of LeapMux Desktop | "launcher" for this screen |
| launcher | The form that opens an agent, a terminal, a browser tab, or a Computer tab | |
| composer | The message box below a chat. Define it where a new reader meets it first | "prompt box", "chat box" |
| workspace, tab, tile, floating window | The parts of the window | "canvas", "tab kind" |
| working folder | The folder in which an agent works, also when the vendor of the agent calls it a workspace | "workspace" for a folder, "project folder" |
| checkout | A directory with a working copy of a repository: the main checkout or a linked worktree | |
| turn | The work of an agent from your message to its last reply | |
| shared memory, entry, instructions | The memory of the agents in LeapMux, one fact in it, and the rules that only the user writes | "memory" alone where it can mean RAM, "note" for an entry |
| role | A job that the user defines for agents | "persona", "profile" |
| config file | The YAML file of a Hub or a Worker | "configuration file" |
| approval prompt, question | What an agent asks you above the composer | "control banner", "control request" |
| tab in LeapMux | Where an agent or a script runs with its own credentials | "managed tab", "spawned tab" |
| Automation, branch prefix, condition, event, run | Recurring tasks on a Worker, their branch names, **Only if** commands, triggers, and executions | "hook", "bot" for an Automation |

The check also rejects three words everywhere. "Playbook" is an idiom.
"Zero-knowledge" is a wrong claim about the Hub. "Sidecar" is an internal word
for the process that LeapMux Desktop starts.

- **Copy a UI label from the app**, with its capital letters and its ellipsis:
  **Create New Worktree**, **Restart Agent…**. Write it in bold. The same test
  compares each bold label with the strings of `frontend/src`.
  [CONTRIBUTING.md](../CONTRIBUTING.md#capitalization-and-ellipses) holds the
  rule that the app follows.
- **Write a menu path** as **Preferences → Desktop → Tray icon**.
- **Write a shortcut** in the order of the app, first macOS and then the others:
  `⇧⌘E` / `Ctrl+Shift+E`.
- **Write a placeholder** as `<worker>`, in the form that `--help` prints.

## Front matter

Each page has a `title`, a `description` of at most 160 characters, `type:
docs`, and a `weight` for its place in the sidebar. The title is what a reader
looks for: a task ("Restart, Resume, and Fork") or a thing ("Terminals").

A heading states its content in the words of the reader. In `troubleshooting/`,
a heading is the symptom that the reader sees.

## Translations

Write English only. The skill `translate-site` updates the other languages later,
and `task test-site` shows what they still need.

Do not let the cost of translation stop a refactor or rewrite that improves the
documentation for the reader. Restructure pages, add tables or examples, and add
cross-references wherever they improve clarity or learning — `translate-site`
updates every language afterwards. Avoid only churn that does not help the
reader:

- **Do not reword a clear sentence only for style.** Every edit to a page
  requires updates across every language.
- **Keep a heading when only its wording could be better.** Its anchor changes
  with it, in every language and in the links of the app.

`site/translations/glossary.yaml` lists the product terms, such as workspace and
tile. Some languages have their own word for a term, and others keep the English
one. Add a new product term there, together with its meaning, and let the skill
propose the form of each language.

## Tips

A `tip-of-the-day` shortcode puts one sentence into the app and links it to the
section that holds it. Write a tip that helps somebody who already uses LeapMux.
Keep it directly below the heading that it belongs to.

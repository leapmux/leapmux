---
title: "Trust Model"
description: "What a LeapMux Hub can and cannot see, why encryption does not protect you from a compromised Hub, and what an agent, a tab, and an SSH machine can reach."
type: docs
weight: 1
---

This page states what the Hub can see, what the encryption does not protect you from, and what an agent can reach. The Hub is the server between your app and your machines. The LeapMux home page calls it the relay server.

The short version:

- **A Hub that only passes messages on cannot read your work.** The app and the Worker, which is the program that runs your agents, encrypt chats, terminals, and files end to end.
- **Encryption does not protect you from a compromised Hub.** The Hub decides who you are. A Hub that an attacker controls can act as you on your machines.
- **An agent can do everything that the account of its Worker can do.** A worktree separates files. It is not a sandbox.

So use a Hub that you run yourself, or one whose operator you trust with your machines.

```mermaid
flowchart LR
    Frontend["Frontend (browser or LeapMux Desktop)"]
    Hub["Hub (accounts, layouts, relay)"]
    Worker["Worker (agents, terminals, files)"]

    Frontend <-->|"HTTPS"| Hub
    Hub <-->|"HTTPS and WebSocket"| Worker
    Frontend -.->|"End-to-end encrypted channel, relayed by the Hub"| Worker
```

The dotted line is the encrypted channel. It runs through the Hub, but the Hub cannot read it. The Hub can read the rest of the traffic on the solid lines, such as your sign-in and the layout of your workspaces.

## What the Hub can and cannot see

In this table, "the Hub" means everybody who can read its RAM, its logs, or its database together with its key file.

| The Hub **can** see | The Hub **cannot** see |
| --- | --- |
| Your username, display name, and email address, and the hash of your password | Your chats with agents: prompts, replies, tool calls, and their results |
| Your sign-ins: the time, the IP address, and the browser or the app | What you type into a terminal, and its output |
| Your passkeys (public part), linked sign-in providers, connected apps, and their permissions | The content of files and diffs |
| The ID, the version number, the time, and a size class of each change of a workspace title or of the shared memory, and which machine made it | The titles of workspaces and tabs, and the names, paths, and branches of your repositories |
| Whether such a change belongs to a title or to the shared memory | The entries, the instructions, and the roles of the [shared memory](/docs/workspace/shared-memory/) |
| Your layout: the type, the place, and the Worker of each tab, and the size of tiles and windows | The pages in your browser tabs |
| Which view a file tab or an artifact tab shows, such as a diff | Your artifacts and their titles |
| Your Workers: ID, public keys, IP address, online state, and time of the last connection | The name, the host name, and the operating system of a Worker |
| The order of locations, changes to that order, and the Worker and ID of each location | The checkout or folder behind the ID. For each workspace, the Worker gives the app a separate location ID over the encrypted channel. |
| That a workspace has a pinned folder, and on which Worker | The path of that folder |
| Your account preferences, and which of your clients is active | Your token usage and costs |
| When a client asks the Hub to close a setup reminder on your other devices | Which files on a Worker need repair |
| Webhook ingress metadata (target Worker, event ID, timestamp, and ciphertext size) and which Worker holds a messaging listener lease | Sealed Mailbox webhook payloads, Web Push notification text, and Messaging channel tokens, targets, and allowlists |
| The time and the size of each encrypted message | The content of any encrypted message |
| Nothing about your search queries or local index files | Your search queries, search results, and local Worker search indexes |

### How LeapMux protects workspace titles

Each of your machines keeps the titles of all your workspaces, and the complete [shared memory](/docs/workspace/shared-memory/). The Hub keeps neither. It only passes changes on: the machine that makes a change seals it for your other machines, and only they can open it. The Hub deletes the sealed change when each machine has it, or after {{< duration account-store-retention >}}. The Hub keeps a change longer when none of the machines that are registered now has it, because a machine that comes back can still need it.

The seal protects the titles and the memory from a Hub that only reads its own RAM, its database, and its traffic. It has these limits:

- **A Hub that acts against you can act as you,** so it can read, change, and delete all of it. Some ways leave no trace: a false time, a false list of deleted workspaces, an old text that comes back, and an incomplete copy.
- **It can give your machines a false key** for a machine that they never saw before, and then read what they send to it. It can also register a machine of its own in your name, which then gets everything. The app cannot tell you that a key is false. To check a new machine, compare its line `Key SHA-256` of `leapmux daemon worker status` with the output of `leapmux daemon worker cross-worker-pins list` on another machine.
- **A machine that you removed** keeps the copy that it has. It gets no later change.
- **Every machine holds everything.** LeapMux stores a chat only on the machine of its agent, and a [side chat](/docs/agents/side-chats/#find-a-side-chat-again) with the text that you selected only on the machine of the agent that answered its first question. However, it stores the titles and the memory on all of your machines. The option that [refuses your other Workers](/docs/self-hosting/managing-workers/#refuse-your-other-workers) does not change this.

### Local search indexes on a Worker

Each Worker maintains two local, disposable SQLite index files in its data directory with file mode `0600`: `search.db` (chats and artifacts) and `search-code.db` (workspace code). Shared memory, draft review comments, and Automations are searched directly on each Worker without writing their contents to `search.db`. The Hub never receives plaintext search queries, results, or index contents; every search RPC travels over the end-to-end encrypted channel between the app or CLI and each Worker.

- **Physical erasure:** When you delete or purge a chat or artifact, or when you run **Clear Search Data…**, the Worker deletes the indexed rows, clears the vocabulary tables, optimizes the FTS5 index, and checkpoints the WAL so deleted bytes do not linger in `search.db` or `search.db-wal`.
- **Owner reset:** If a Worker is re-registered to a different account, the Worker detects the owner change, removes both local index files, and rebuilds them for the new owner.

## What the encryption does not protect you from

The Worker cannot check who opens a channel. The Hub signs you in and tells the Worker who you are. Encryption therefore gives no protection from these:

- **A compromised or malicious Hub.** It can open its own channel to your Worker in your name, and then read files and run commands. It can also send changed code to your web browser.
- **An administrator of the Hub.** An administrator can reset your password and sign in as you, or issue a token for your account.
- **Your sign-in provider.** Whoever controls your account at GitHub, Google, or another linked provider can sign in as you.
- **A stolen session or credential.** Somebody who copies the session cookie of your browser, or the credential file of the `leapmux` command, can act as you until you [end that access](/docs/security/end-access/).
- **Somebody with access to the Worker machine.** The Worker keeps your conversations and terminal output in a [file without encryption](/docs/security/encryption-and-data/#on-a-worker). This file also holds the titles of all your workspaces and the shared memory.

LeapMux Desktop and the `leapmux` command remove one of these risks. They run the code that you installed, so a Hub cannot send them changed code. The other risks stay.

### What the key of a Worker proves

Each Worker has its own key. Your app remembers the key at the first connection. If the key is different later, LeapMux does not connect and asks you to check it. [Your Machines (Workers)](/docs/machines/workers/) shows the steps.

The key has limits:

- **At the first connection,** LeapMux has no earlier key to compare with. It accepts the key that the Hub announces, so a compromised Hub can give it a wrong key. To check, compare the SHA-256 value under **Preferences → Advanced → Trusted Worker keys** with the line `Key SHA-256` of `leapmux daemon worker status` on the machine. [Your Machines (Workers)](/docs/machines/workers/#when-the-key-of-a-machine-changed) has the command for each kind of machine.
- **In a web browser,** the code that compares the keys comes from the Hub.
- **A compromised Hub** can still act as you on the real Worker, without another key.

## What an agent can reach

[Operating system permissions](/docs/getting-started/operating-system-permissions/) apply to the programs that run your agents. On macOS, a shell or agent can inherit Full Disk Access from the program that starts it.

An agent is a program on the Worker machine. It runs with the operating system account of the Worker:

- It can read and change every file of that account, also outside the folders that you selected. [Permissions](/docs/agents/permissions/) controls when it asks you first.
- It can read the credentials of that account: SSH keys, Git tokens, the key file of the Worker, and the saved sign-in of the `leapmux` command.
- It can read the database of the Worker. This database also has the titles of all your workspaces and the whole shared memory, with the entries that your agents on other machines saved.
- It can become `root` when that account can use `sudo` without a password, or when that account is in the group `docker`.
- In [solo mode](#solo-mode), it can also connect to the local socket of LeapMux without a sign-in, and is then an administrator.

Only the operating system can prevent this. Run the Worker with an account of its own, or in a container or a virtual machine.

The first account of a cloud server can often use `sudo` without a password. To check an account, run these commands in its shell:

```bash
sudo -k
sudo -n true
```

The first command makes `sudo` forget a password that you typed before. If the second one prints an error, this account cannot use `sudo` without a password. If it prints nothing, it can. Then use another account for the Worker.

In an agent or a terminal tab, the `leapmux` command needs no sign-in. The Worker holds one credential for all its tabs, a delegation token, and uses it for these commands. This token acts for the owner of the Worker:

- **It reaches** all workspaces of the owner, and the agents, terminals, files, and browser tabs on **every** Worker of the owner. A tab can also [read artifacts on another Worker](/docs/workspace/artifacts/#read-from-another-worker), hide them, restore them, and change the title or summary of a group.
- **It cannot** administer the Hub, change the password or the profile of the account, register or deregister a Worker, set up developer tools, or create, rename, archive, or delete your ordinary workspaces. Through the Worker, an agent **can** create, rename, and delete the workspace of an [Automation](/docs/automations/).
- **It does not let an agent decide about its own permissions.** An agent cannot answer its own prompts, change its permissions, or send itself a slash command that its provider runs. A terminal, an agent, or an Automation that it opened or changed cannot do this for it either, on any Worker. But an agent can decide for every agent except the ones that opened it, directly or through another agent: it can answer the prompts and change the permissions of an agent that it opened, and also of an agent that you opened yourself.
- **It lets an agent change roles, instructions, memory settings, and launch defaults immediately, with post-change review and restore.** Those commands are not auto-approved by LeapMux, so an agent in **Smart** mode still asks for shell permission first; an agent with **Bypass permissions** applies them right away. Every change posts a review card in [Tabs That Need You](/docs/workspace/attention/) (even while the shared memory is off) with cumulative diffs, earlier versions recoverable for {{< duration account-store-retention >}}, and one-click **Restore** (including restoring entries deleted with a role). An agent cannot dismiss or snooze a review card.
- **It lets an agent create or change Automations immediately.** An agent can create, edit, pause, or delete any Automation on your Workers — including Automations that you created — and can give an Automation a check command or **Bypass permissions**. A check command runs with your operating system account and without an approval prompt, also when an agent created it; a check that calls `gh` uses your normal `gh` sign-in on that machine. Such a change takes effect before you review it. [Tabs That Need You](/docs/workspace/attention/) shows every **New Automation**, **Changed Automation**, and **Deleted Automation** with its earlier versions so you can see what an agent did and restore an earlier version.
- **A memory-tidying Automation** has the right to run `leapmux memory check` and `leapmux memory tidy-next` and to inspect entries across all repositories on that Worker. An agent can create such an Automation too. A message from another agent can reach a working tidying run, which holds those rights.
- **It lets an agent open another agent with wider permissions than its own,** such as **Bypass permissions**. The approval prompt of the `leapmux` command is your only chance to refuse this, so do not choose a permission that runs every `leapmux` command without a prompt. You do not need such a permission for the shared memory: while it is on, LeapMux itself allows a plain `leapmux memory` command, such as `leapmux memory list`. You still see a prompt for a command with a pipe, a variable, the flag `--file`, or a second command. For an agent on a Windows machine, you see each prompt.
- **It ends** when the last agent or terminal on the Worker closes, or {{< duration access-token >}} after the Worker last renewed it. After you deregister this Worker, the token reaches no other Worker, and nobody can renew it.

These limits prevent accidents. They do not stop a hostile program, because such a program can use a sign-in that you saved on the machine, or type into a terminal that you opened. Therefore, do not run `leapmux auth login` with `admin:` permissions under an operating system account that also runs agents.

To keep the agents of your other Workers away from one machine, [turn off their access](/docs/self-hosting/managing-workers/#refuse-your-other-workers) on that machine.

If two projects must not reach each other, give each one its own LeapMux account, and its own Worker under its own operating system account. Two Workers of one account are not enough, because each of them holds the titles and the shared memory of both projects.

## Solo mode

In solo mode, the Hub and one Worker run on your computer, and one account with the name `solo` owns everything.

- **Programs of your operating system account need no sign-in.** They connect through a local socket, and LeapMux checks that the other side runs as the same account. Each of these programs is a full administrator of LeapMux.
- **Nobody can reach LeapMux Desktop over the network** until you add an address under **Preferences → Administration → Network Access**. `leapmux up` listens on `127.0.0.1:4327`, which only programs on the same computer can reach.
- **A web browser always needs the password.** This is also true on the same computer.

{{< callout type="warning" >}}
Until the `solo` account has a password, everybody who can reach the port can choose it and own your LeapMux. Set the password before you add an address that other computers can reach.

A web page that you open cannot use this: until the account has a password, LeapMux answers only at `localhost`, at an IP address, and at the addresses that you configured.
{{< /callout >}}

If another person set the password first, replace it on the computer that runs LeapMux. This signs out every browser. In LeapMux Desktop, open **Preferences → Account** and click **Change Password**. With `leapmux up`, use [`leapmux recover reset-password solo`](/docs/self-hosting/recover/#reset-a-password).

In the modes `hub` and `dev`, the local socket gives no such access. Everybody signs in there.

## Machines over SSH

When you [add a machine over SSH](/docs/machines/ssh-hosts/), a Worker that you own runs the `ssh` program and starts LeapMux on the other machine. That Worker is the gateway. The Hub never runs `ssh`, and it never receives your list of SSH machines, your keys, or your SSH configuration.

LeapMux checks two identities, and one does not replace the other:

- **The SSH host key** proves that the gateway talks to the correct machine. OpenSSH checks it against `known_hosts`. LeapMux shows you a new key first, and it refuses a changed key. The SSH configuration of the gateway account can turn this check off. See [Host keys](/docs/machines/ssh-options/#host-keys).
- **The key of the Worker** proves that your app talks to the correct Worker through the Hub.

A gateway adds one risk. A compromised Hub can act as you, so it can also ask your gateway to connect to other machines with the SSH keys of its account. LeapMux itself accepts no SSH option that runs a command, and it does not forward your SSH agent unless you turn that on. But OpenSSH still reads the `~/.ssh/config` of the account, and that file can run commands, for example with `ProxyCommand`.

On a Worker that connects to no other machine, turn the gateway off with `--ssh-enabled=false`. See [Control SSH connections](/docs/self-hosting/managing-workers/#control-ssh-connections).

## Content that you did not write

- **Git repositories.** Git can run programs that the file `.git/config` of a repository chooses. When LeapMux reads a repository, it turns off the file system monitor and the external diff programs. It does not turn off filters, and agents and terminals run Git without this protection. So do not open a repository folder that you received as an archive from somebody that you do not trust. A normal `git clone` does not copy this file.
- **HTML artifacts.** LeapMux shows an HTML artifact without its scripts. When you click **Run Preview**, the script runs in isolation, without the network, your files, or LeapMux. [Artifacts](/docs/workspace/artifacts/) describes the preview.
- **The shared memory.** An agent that follows the text of a stranger, such as an issue or a web page, can save this text as an entry, and other agents then read it. High-impact changes (such as **You**, **Role**, and **Confirmed** entries) post a review card in [Tabs That Need You](/docs/workspace/attention/). The levels of the memory do not protect an entry from your other agents: an agent that can run commands can also read and change the entries of another repository. Each entry shows which agent wrote it, and you can undo or restore each change for {{< duration account-store-retention >}}. See [Review what agents change](/docs/workspace/shared-memory/#review-what-agents-change).
- **Repository roles (`.leapmux/conf/roles.yaml`).**
  - A role in `.leapmux/conf/roles.yaml` can start an agent with **Bypass permissions**, even when someone else wrote the file. LeapMux does not ask for extra confirmation.
  - The launcher shows the permissions before you start, and `leapmux role get` prints them. `leapmux agent open --role <role>` prints its note only after the agent starts; starts from `leapmux workspace apply`, a fork, or an Automation print no note.
  - An agent can write `.leapmux/conf/roles.yaml` and then start another agent with a role from it. The approval prompt for that command shows the name of the role, not its permissions.
- **Automations.** The output of a check command and the text of **Run Now with Text…** reach the agent marked as data. That mark does not protect the agent against an instruction planted in untrusted text, so a check must not print text from strangers. See [Checks and Conditions](/docs/automations/checks/).
- **Web pages and persistent profiles.** A browser tab runs on the Worker machine and reaches the network of that machine. When you sign in there, an agent can read what you send, also [the password](/docs/workspace/browser/#sign-in-for-an-agent). An agent cannot observe or control a browser tab that uses a persistent profile until you hand it over; after you hand the tab back, the agent can access that profile's pages and cookies until you reclaim control or close the tab.
- **External notification integrations.** When you subscribe a device to **Web Push**, each subscribed Worker sends RFC 8291 encrypted push payloads directly to your browser vendor's push endpoint; the Hub does not see the notification text. When you enable a **Messaging channel** for Slack, Discord, or Telegram, each online Worker sends its own configured alert titles, summaries, and non-secret approval prompts and questions directly to that external platform over HTTPS REST, while the single active listener Worker receives inbound replies from allowlisted user IDs on that platform and routes them to the prompt's owning Worker. Requests that ask for a secret never include approval buttons and send a link only.

## Related

- [Sign-in and Elevation](/docs/security/authentication/) has the lifetime of each credential and the checklist for administrators.
- [Encryption and Data](/docs/security/encryption-and-data/) lists where each secret is stored.
- [Cryptography](/docs/security/cryptography/) specifies the handshake and its limits.

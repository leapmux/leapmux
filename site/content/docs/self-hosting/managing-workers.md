---
title: "Manage Workers"
description: "Register a LeapMux Worker from a script, protect its files, move or remove it, control its SSH connections, and list every Worker as an administrator."
type: docs
weight: 7
---

This page is for the person who runs a Hub, or who prepares machines with a script. It explains how to register a machine from a script, which files a Worker keeps, how to move or remove a Worker, and what an administrator can see.

A Worker is the LeapMux program on a machine. It runs the agents and terminals there. Two other pages help the user of a machine: [Add a Machine without SSH Access](/docs/machines/outbound-worker/) shows how to register it in the app, and [Your Machines (Workers)](/docs/machines/workers/) explains the **Workers** list.

Three facts help you to plan:

- **The Worker connects to the Hub.** Nothing connects to the Worker, so the machine needs no open port. It works behind a firewall and in a private network.
- **A Worker belongs to one account.** This is the account that approved its code, or that created its registration key. No other user can use the Worker, not even an administrator. In a team, each person registers their own Workers.
- **Agents run as the OS account of the Worker.** They can read and change everything that this account can. Use a separate account that is not `root` and that cannot use `sudo` without a password. [Trust Model](/docs/security/trust-model/#what-an-agent-can-reach) shows how to check this.

LeapMux Desktop and `leapmux up` bring their own Worker, which needs no registration.

## Register from a script

A person approves a new machine in the browser. A script uses a registration key instead. The `leapmux` command must be [installed](/docs/getting-started/installation/) on the machine, here `build-box`. Run these commands on your own computer. Sign in there first, with the account that will use the Worker:

```bash
leapmux worker key create --json | jq -r .data.key \
  | ssh build-box leapmux daemon worker register --hub https://hub.example.com \
      --name build-box --registration-key-stdin
ssh -t build-box leapmux daemon worker start --startup=boot --yes
```

- **The first command** asks you to prove your identity in the browser if you did not do it recently. Before a script runs without you, run `leapmux worker key create` once, and prove your identity. The proof is valid for {{< duration elevation-window >}}, so a script that runs later needs a new one. See [elevation](/docs/security/authentication/#why-leapmux-asks-for-your-password-again).
- **The key** works once, and it is valid for {{< duration registration-key-ttl >}}. `--registration-key-stdin` reads it from standard input, so it appears neither in the process list nor in the history of the shell. No flag takes the key itself.
- **The last command** installs the service and starts it. `--yes` confirms the installation of the service. On macOS and Linux, `sudo` can still ask for a password, and `ssh -t` lets you type it.
- **If `ssh` does not find `leapmux`** on the machine, write the full path of the program.

Then check the connection with `leapmux worker ping name:build-box`. If the first command prints an error, see [When registration fails](/docs/machines/outbound-worker/#when-registration-fails).

## Addresses for `--hub`

| Form | Example | Use it for |
| --- | --- | --- |
| `https://` or `http://` | `https://hub.example.com` | A Hub on another machine |
| `unix:<path>` | `unix:/run/leapmux/hub.sock` | A Hub on the same Mac or Linux machine |
| `npipe:<name>` | `npipe:leapmux-hub` | A Hub on the same Windows machine |

Only `register` takes this flag. To use another address later, [register the Worker again](#move-a-worker-to-another-hub).

## Files of a Worker

The Worker keeps these files in its data directory, `~/.local/share/leapmux/worker` by default:

| File | Contents | Protect it | Back it up |
| --- | --- | --- | --- |
| `credentials.json` | The address of the Hub, the token of the Worker, and its private keys | Yes. A copy can act as this Worker. | Yes |
| `worker.db` | The conversations, the terminal output, the titles of all workspaces, and the shared memory, without encryption | Yes. They can contain source code and passwords. | To keep the history. When you have only one machine, this file is also the only copy of the titles and the memory. |
| `scratch/` | Retained scratch folders and their markers | Yes. The folders can contain personal files. | With `worker.db` and both markers |
| `lifecycle/` | Locks | Do not change it | No |

Back up and restore the entire `scratch/` directory together with `worker.db`. Keep the name the Worker generates for each scratch folder. The Worker uses that name to find the folder in the database. It checks the shared file `scratch-base-id` and a separate token stored in each folder's `.leapmux/scratch-token` file.

For example, a standalone Worker with `--data-dir /srv/leapmux/worker` stores these files for one scratch folder. In the last path, the generated folder name starts with `Ab12`.

```text
/srv/leapmux/worker/worker.db
/srv/leapmux/worker/scratch/scratch-base-id
/srv/leapmux/worker/scratch/Ab12Cd34Ef56Gh78Ij90Kl12Mn34Op56Qr78St90Uv12Wx34/.leapmux/scratch-token
```

If you initialize Git later, the token stays in the scratch folder. Git can show `.leapmux/scratch-token` as an untracked file. Check your staged files before you commit.

The state directory, `~/.local/state/leapmux/worker` by default, holds the logs, the saved flags of the service, and the keys of other Workers that this Worker trusts. During an unfinished registration, it also holds `pending-registration.json`, which contains private keys.

If you use another data directory, the state directory is `~/.local/state/leapmux/instances/<hash>`. `leapmux daemon worker status` prints the path of the log, so you can find it.

[Upgrade, Back Up, and Remove](/docs/self-hosting/upgrade-backup-remove/) shows how to make a backup.

## Move a Worker to another Hub

Use the same steps to change the address of the Hub, or to give a Worker new keys. The Worker becomes a new Worker, and its old tabs do not move to it. Its agents and shells end.

Run these commands on the machine. The third one prints an address. [Approve the code](/docs/machines/outbound-worker/#approve-the-code) there before you start the Worker:

```bash
leapmux daemon worker stop
leapmux daemon worker deregister
leapmux daemon worker register --hub https://new-hub.example.com
leapmux daemon worker start
```

To take your shared memory to another Hub, [save it to a file](/docs/workspace/shared-memory/#keep-a-backup) first, and import it there.

`deregister` must reach the old Hub. If the old Hub does not exist any more, or if it does not know the Worker, delete `credentials.json` in the data directory in place of the second command. If the old Hub still shows the Worker, remove it there too.

## Remove a Worker

When you deregister a Worker, the Hub ends everything that runs on it and closes its access immediately. You cannot undo this. The file `worker.db` stays on the machine, with its copy of the workspace titles and the [shared memory](/docs/workspace/shared-memory/). The machine gets no later change of them.

- **In the app:** Open the menu of the Worker in the **Workers** section, and choose **Deregister…**.
- **On the command line,** for one of your Workers: Run `leapmux worker deregister <worker>`.
- **On the machine:** Run `leapmux daemon worker stop`, and then `leapmux daemon worker deregister`.
- **As an administrator,** for the Worker of any user: Run `leapmux admin worker deregister <worker>`.

A Worker that is online deletes its registration and ends. A Worker that is offline does the same at its next connection, if it connects within seven days. After that, the Hub does not know it any more, and the Worker [keeps trying to connect](/docs/troubleshooting/workers-and-network/#http-401-or-http-403) until you stop it.

To remove the background service too, run `leapmux daemon worker disable` on the machine.

{{< callout type="warning" >}}
When you remove the only machine of an account, the account loses its workspace titles and its shared memory. LeapMux therefore asks you to accept this. On the command line, add `--remove-only-copy`.
{{< /callout >}}

You can bring them back as long as `worker.db` exists: register the same machine again with the same account, and it brings its copy with it. The app and the commands also say when the machine has changes that it did not send yet.

Two kinds of Workers are different:

- **A machine that LeapMux connects to over SSH** has [**Remove SSH Host…**](/docs/machines/ssh-hosts/#disconnect-stop-or-remove) in place of **Deregister…**.
- **The Worker of LeapMux Desktop or `leapmux up`** has no **Deregister…** while it is online. LeapMux registers it itself.

## Control SSH connections

A Worker can connect to other machines [over SSH](/docs/machines/ssh-hosts/). It then uses the SSH keys and the SSH config of its own OS account. The Hub never runs `ssh`, and it stores no SSH keys and no list of these machines.

To forbid this on a Worker, start it with `--ssh-enabled=false`, or put `ssh_enabled: false` into its config file.

| Worker | Connects other machines | Can you change it? |
| --- | --- | --- |
| A Worker that you registered | Yes | Yes, with `ssh_enabled` |
| The Worker of `solo` or `dev`, and of LeapMux Desktop | Yes | No |
| A Worker that LeapMux started over SSH | No | No |

Set the variables `LEAPMUX_SSH_CONFIG` and `LEAPMUX_SSH_KNOWN_HOSTS` to use other SSH files. In a network without internet, `LEAPMUX_SSH_WORKER_BINARY` gives the program that LeapMux copies to the other machine. [CLI Reference](/docs/reference/cli-reference/) lists these variables. For a background service, put them into its [environment file](/docs/self-hosting/services/).

## Refuse your other Workers

The agents and terminals on one of your Workers can use every other Worker of your account. They can read files there, open terminals, and start agents. If one machine must stay out of their reach, turn this off on that machine:

```bash
leapmux daemon worker start --accept-worker-calls=false
```

You can also put `accept_worker_calls: false` into the config file of the Worker, or into `solo.yaml` for [the Worker of `solo`](/docs/self-hosting/configuration-reference/#the-worker-of-solo-and-dev).

For the Worker that LeapMux Desktop [runs on your computer for a remote Hub](/docs/preferences/settings/#run-agents-on-this-computer-while-you-use-a-remote-hub), turn off **Preferences → Desktop → Let agents on your other machines use this computer**. LeapMux applies this change without a restart, so the agents on your computer keep running. When you turn it off, LeapMux immediately ends the tunnels and connections that your other Workers have open.

With the option off, the Worker refuses every command and every tunnel from an agent or a terminal on another Worker. It also refuses a browser tab on another Worker that [uses the network of this one](/docs/workspace/browser/#use-the-network-of-another-machine), even when you opened the tab yourself. The option does not prevent the following:

- **Your own use:** You can still use this Worker in the app, and with the `leapmux` command outside LeapMux.
- **A program that uses your own sign-in:** This Worker cannot tell such a program from you. So do not run `leapmux auth login` on a machine whose agents must stay away from this Worker.
- **The end of a tab:** The Hub closes tabs, so an agent or a terminal on another Worker can still close a tab of this Worker. The agent or the shell in that tab then ends.
- **The titles and the shared memory:** The machine still gets them, because every machine of the account holds them. An agent on another machine can therefore save an entry that the agents on this machine read and follow.
- **The other direction:** The agents on this Worker can still use your other Workers. To prevent that too, turn the option off there.

A Worker that LeapMux started over SSH does not have this option.

## How a Worker keeps its connection

The Hub sends a ping to each Worker every 10 seconds. It closes the connection after two pings without an answer. The Worker closes it when no ping arrives for 30 seconds.

The Worker then connects again by itself, for as long as it runs. It waits 1 second before the first attempt and doubles the time after each failure, up to 3 minutes. Each wait can be up to 20% shorter or longer, so that many Workers do not connect at the same moment. During this time, its agents continue to work.

## See the Workers of all users

An administrator can see and remove every Worker. Run these commands in a shell outside LeapMux, after [a sign-in with administrator permissions](/docs/self-hosting/admin-cli/):

| Command | What it does |
| --- | --- |
| `leapmux admin worker list` | Lists the Workers. Add `--user alice` for one user, or `--status all` to include removed ones. |
| `leapmux admin worker get <worker>` | Shows one Worker, also a removed one. |
| `leapmux admin worker deregister <worker>` | Removes a Worker. |
| `leapmux admin worker reg-key list` | Lists the valid registration keys. Add `--include-expired` for the others. |
| `leapmux admin worker reg-key revoke <reg-key>` | Makes a key invalid. |
| `leapmux admin worker reg-key purge-expired` | Deletes expired and revoked keys. |

In the list, the status `active` means that the Worker is registered. The column `ONLINE` shows whether it is connected now, and `LAST SEEN` shows the time of its last connection.

An administrator cannot create a key for another user. Each user creates their own keys.

## Related

- [Your Machines (Workers)](/docs/machines/workers/): the states of a machine, stop and restart, and a changed key.
- [Fix Machine and Network Problems](/docs/troubleshooting/workers-and-network/): why a machine is offline.
- [Browser Support on a Worker](/docs/self-hosting/worker-browser/): prepare a machine for browser tabs.
- [Upgrade, Back Up, and Remove](/docs/self-hosting/upgrade-backup-remove/): save the files of a Worker, and install a new version.

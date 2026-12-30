---
title: "Add a Machine over SSH"
description: "Run agents and terminals on a Linux or Mac machine that you can reach with ssh. LeapMux copies itself there, so you install nothing on it first."
type: docs
weight: 3
---

Connect a machine that you can reach with `ssh`, and run agents and terminals on it. You do not install LeapMux there first, because LeapMux copies itself to the machine.

LeapMux uses the `ssh` command, the `~/.ssh/config` file, and the SSH keys of your own computer. Agents, terminals, files, and Git worktrees then work on the machine as they do on your own computer. The agents keep running there while your computer sleeps.

{{< video-clip src="remote-workers-ssh" alt="Animated walkthrough showing an existing outbound Worker in the sidebar, opening Connect SSH Host, picking a Linux machine from the SSH config, verifying its SHA-256 fingerprint, watching LeapMux upload and start a Worker there, and opening a terminal on it that runs uname and git status" caption="Pick a machine from your SSH config, check its key, and open a terminal on it." >}}

## Before you start

- LeapMux runs on your computer, as LeapMux Desktop in solo mode or with `leapmux up`. For another setup, see [Choose the machine that runs ssh](#choose-the-machine-that-runs-ssh).
- `ssh <machine>` works in a terminal of your computer. A jump host in your `~/.ssh/config` works too.
- The machine runs Linux (`amd64` or `arm64`) or macOS on Apple Silicon. For Windows, or a machine that you cannot reach with `ssh`, see [Add a Machine without SSH Access](/docs/machines/outbound-worker/).
- Your coding agent, for example `claude` or `codex`, is installed on the machine, and you signed in to it there.

## Connect the machine

{{< tip-of-the-day >}}
Click Test Connection in Connect SSH Host to see the operating system and the coding agents of a machine before you connect it.
{{< /tip-of-the-day >}}

{{% steps %}}

### Open the form

{{< tip-of-the-day >}}
Click the `>_` icon in the Workers section to run agents on a remote machine over SSH. You install nothing on that machine first.
{{< /tip-of-the-day >}}

In the **Workers** section of the left sidebar, click `>_` (**Connect SSH Host**).

### Choose the machine

Click a name under **From ~/.ssh/config**. If the machine is not in the list, type it in **SSH host**, for example `gpu-box`, `alice@10.0.0.42`, or `alice@10.0.0.42:2222`.

### Test the connection

Click **Test Connection**. LeapMux shows the operating system of the machine and the coding agents that it found.

{{< screenshot src="ssh-host-dialog" alt="The Connect SSH Host dialog with two machines from the SSH config, the selected machine ml-train, and a green test result with linux amd64 and the detected agents agy, claude, and codex" caption="The test shows the operating system and the agents that LeapMux found." >}}

### Check the key of the machine

If your computer never connected to this machine, **Verify SSH Host Key** opens. Compare the fingerprint with the one from your server administrator or your cloud console. If they are equal, click **Trust & Test**. If they differ, click **Cancel**, because another server can answer in place of yours. LeapMux adds a trusted key to the `known_hosts` file of your computer.

### Connect

Click **Save & Connect**. LeapMux can ask you to [prove your identity](/docs/security/authentication/#why-leapmux-asks-for-your-password-again) first. It then copies its program to the machine and starts it. The machine appears in **Workers** with a green dot and an **SSH** badge.

### Open an agent there

Start a new agent or terminal. In the launcher, click the button that shows the name of a machine, and choose the new machine in the **Worker** menu. Then choose a folder on that machine.

{{% /steps %}}

**Save** stores the machine without connecting it. It then appears in **Workers**, where a click connects it.

## Passwords, passphrases, and security keys

When SSH needs a password, a passphrase, a one-time code, or a touch of a security key, LeapMux Desktop asks you. This needs OpenSSH 8.5 or later on your computer. You choose how long LeapMux keeps a password or a passphrase:

- **Use once:** LeapMux forgets it immediately.
- **Until LeapMux quits** for a passphrase, or **This session** for a password: LeapMux keeps it in memory. By default, LeapMux forgets it after 12 hours, or after 4 hours without use.
- **The password store of your operating system**, for example the macOS Keychain: LeapMux keeps it until you delete it. To delete a password, choose **Forget Saved Password** in the menu of the machine. This does not delete a saved passphrase. To delete one, open the password store, and remove the entry of `LeapMux SSH Credentials` whose account starts with `key-v1`.

LeapMux never offers to save a one-time code or a PIN. To change the two times, or to turn the questions off, open [**Preferences → Desktop → Interactive SSH authentication**](/docs/preferences/settings/#choose-how-long-leapmux-keeps-an-ssh-key-unlocked).

With `leapmux up`, and with the `leapmux` command, LeapMux never asks. You then need a key that works without a question, for example through `ssh-agent`. This command must succeed on the computer that runs `ssh`:

```bash
ssh -o BatchMode=yes <machine> true
```

LeapMux also uses the SSH agent of your system or your password manager. [Trust Model](/docs/security/trust-model/) explains how LeapMux protects these secrets.

## Reconnect

After sleep or a network failure, LeapMux connects again by itself. It waits longer after each failure, but never much more than a minute. To try immediately, click **Retry Now** or **Reconnect** below the name of the machine.

- **Sign-in required:** An automatic attempt never asks for a password. Click **Sign In**.
- **The machine restarted:** LeapMux connects again and starts its program there. The agents start again and keep their conversations, but [a turn that the restart cut off does not continue](/docs/machines/keep-agents-running/#what-comes-back-after-a-stop). If the machine still has a green dot but does not answer, choose **Reconnect SSH** in its menu.
- **LeapMux restarted on your computer:** Click **Reconnect**. To connect the machine after each start of LeapMux, turn on **Auto-connect when LeapMux starts** in its [advanced options](/docs/machines/ssh-options/#advanced-options).

## Disconnect, stop, or remove

{{< tip-of-the-day >}}
Disconnect SSH keeps the agents on the remote machine running. Remove SSH Host… stops them, unless you clear Deregister linked LeapMux Worker.
{{< /tip-of-the-day >}}

Choose the action in the menu of the machine:

| Action | Agents and terminals there | The machine in LeapMux |
| --- | --- | --- |
| **Disconnect SSH** | Keep running | Stays, but is offline. With the [**Direct** transport](/docs/machines/ssh-options/#transport), it stays online. |
| **Restart Worker…** | Stop, and the agents start again | Stays |
| **Stop Worker…** | Stop | Stays. LeapMux connects again only when you choose it. |
| **Remove SSH Host…** | Stop | Goes away |

{{< callout type="warning" >}}
**Remove SSH Host…** ends the agents and terminals on a connected machine. To keep them, clear **Deregister linked LeapMux Worker** in the dialog. If the machine is not connected, its agents keep running where you cannot see them. Select **Stop remote Worker daemon** to end them.

When this is your only machine, its removal also loses [your workspace titles and the shared memory](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles).
{{< /callout >}}

## Update LeapMux on the machine

LeapMux shows **Update available** when it can install a newer version on the machine. The update ends the agents and shells on the machine, and the agents start again afterwards.

1. Click **Update** below the name of the machine.
2. Keep **Refresh remote LeapMux binary before restarting** selected.
3. Compare the versions, and click **Update & Restart**. When work is running, the button reads **Stop Work, Update and Restart**.

If the button reads **Downgrade & Restart**, you would install an older version than the machine has now. For some development builds, LeapMux cannot tell which version is older. The dialog then warns you.

## Choose the machine that runs `ssh`

{{< tip-of-the-day >}}
Using the web app without a machine that can run ssh? Run `leapmux ssh bridge <host>` on your computer to connect one SSH machine.
{{< /tip-of-the-day >}}

A web browser cannot run `ssh`, and the Hub never runs it. A Worker runs it for you. LeapMux calls this Worker the SSH gateway. The gateway needs the SSH keys, and it must be online while you use the remote machine.

| How you use LeapMux | What runs `ssh` |
| --- | --- |
| LeapMux Desktop in solo mode, or `leapmux up` | Your computer. You do nothing. |
| LeapMux Desktop, connected to a Hub on another machine | Your computer, after you click **Run Local Worker on This Device** in **Connect SSH Host** |
| A web browser, connected to a Hub on another machine | [Another Worker](/docs/machines/outbound-worker/) that has your SSH keys |

If several Workers can run `ssh`, choose one in **Connect via Worker**. The **Workers** list then shows `via <gateway>` below each SSH machine.

If you have no other Worker, use the `leapmux` command on your computer. The machine stays connected until you press `Ctrl+C`:

```bash
leapmux auth login --hub https://hub.example.com
leapmux ssh bridge <host>
```

## From the command line

{{< tip-of-the-day >}}
In a terminal outside LeapMux, run `leapmux ssh config list` to see the machines of your SSH config, and `leapmux ssh connect <host>` to add one.
{{< /tip-of-the-day >}}

These commands do the same work. Run them in a terminal outside LeapMux. In a tab in LeapMux, only `leapmux ssh list` and `leapmux ssh get` work.

```bash
leapmux ssh config list
leapmux ssh test gpu-box
leapmux ssh connect gpu-box --auto-connect
leapmux ssh list
leapmux ssh disconnect gpu-box
```

To run one command on the machine, add `--ssh <host>` to it. See [Run Commands on Another Machine](/docs/cli/remote-commands/).

## If something goes wrong

### SSH host key changed

The machine shows another key than before. Somebody rebuilt the server, or another server answers in its place. LeapMux refuses the connection, and no button skips this check.

1. Compare the fingerprint under **Presented** with the one from your server administrator or your cloud console.
2. If they are equal, run the `ssh-keygen -R` command from the dialog on the computer that runs `ssh`.
3. Connect again, and check the new key.

### The button to trust the key is disabled

The button reads **Trust & Test** or **Trust & Connect**. It is disabled when the key of the jump host is unknown, because LeapMux can only add the key of the last machine. Run `ssh <jump-host>` once in a terminal of the computer that runs `ssh`, and accept the key there.

### The machine cannot run the program

Some machines block programs in the home directory with the mount option `noexec`. Choose another folder in **Remote dir** of the [advanced options](/docs/machines/ssh-options/#advanced-options). You can also install `leapmux` on the machine yourself, and choose **Existing** as the [binary source](/docs/machines/ssh-options/#binary-source) before the first connection.

### Reset SSH Worker registration?

LeapMux reached the machine, but the Hub does not know it any more. This happens, for example, after a restore of the Hub from an old backup.

A reset ends the agents and shells on the machine, deletes its old registration, and registers it again. First check that the dialog shows the correct machine and that you use the correct Hub. Then click **Reset Registration**, and confirm. If you are not sure, click **Cancel**.

For more errors, see [Fix Machine and Network Problems](/docs/troubleshooting/workers-and-network/).

## Related

- [SSH Options and Host Keys](/docs/machines/ssh-options/): another port, key, or folder, and the way that the machine reaches LeapMux.
- [Your Machines (Workers)](/docs/machines/workers/): what the dots and the menu of a machine mean.
- [Reach a Service on Another Machine](/docs/machines/tunnels/): open a database or a dev server of this machine.
- [Commands for SSH](/docs/reference/commands/workers-and-events/#leapmux-ssh): every flag of `leapmux ssh`.

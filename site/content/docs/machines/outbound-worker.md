---
title: "Add a Machine without SSH Access"
description: "Run agents on a machine behind a firewall, on Windows, or on an always-on server: register the machine with your Hub, and start LeapMux there."
type: docs
weight: 5
---

Add a machine that you cannot reach with `ssh`, for example a workstation at the office or a Windows computer. You install LeapMux on the machine, and the machine connects to your Hub by itself. You open no port on it.

Use this way also for a server that must stay reachable when your own computer is off. If you can reach the machine with `ssh`, [adding it over SSH](/docs/machines/ssh-hosts/) is less work.

```mermaid
flowchart LR
  You["Your computer or phone"]
  Hub["Your Hub"]
  Machine["The new machine"]

  You -->|"HTTPS"| Hub
  Machine -->|"HTTPS"| Hub
```

Both sides connect to the Hub, and the Hub passes the encrypted traffic between them. The machine belongs to the LeapMux account that adds it. No other user can use it, not even an administrator, so each person adds their own machines.

## Before you start

- **A Hub that the machine can reach.** This is one of the two:
  - **A Hub on a server,** where you have an account. You can use the new machine also while your own computer is off. [Host a Hub](/docs/guides/host-a-hub/) shows how to set one up.
  - **LeapMux on your own computer,** in solo mode. First [add a network address](/docs/machines/phone-and-other-devices/) that the new machine can open. You can use the new machine only while LeapMux runs on your computer.
- **The `leapmux` command** on the new machine. See [Installation](/docs/getting-started/installation/). The install script tells you to run `leapmux up`. Do not run it there, because it starts a second LeapMux.
- **Your coding agent** on the new machine, for example `claude` or `codex`. You signed in to it there.
- **An account of the operating system that is not `root`,** and that cannot use `sudo` without a password. An agent can do everything that this account can do. [What an agent can reach](/docs/security/trust-model/#what-an-agent-can-reach) shows how to check the account.

Check on the new machine that the Hub answers. Write the address of your own Hub. On Windows, write `curl.exe` in place of `curl`:

```bash
curl -sI https://hub.example.com/
```

## Add the machine

{{% steps %}}

### Get the commands

In LeapMux, click **+** in the **Workers** section of the left sidebar. **Register Worker** opens. Type a **Worker name**, for example `gpu-box`. For Windows, choose **PowerShell**.

{{< screenshot src="register-worker-dialog" alt="The Register Worker dialog with a field for the Worker name, a choice between POSIX and PowerShell, a command to register the machine, a field for the code that this command prints, and a command to start the Worker" caption="The dialog shows the three steps for the new machine." >}}

The first command contains no secret, so you can send it to the machine in any way.

### Run the command on the machine

Copy the first command, and run it on the new machine. For PowerShell, the command is longer. For the other shells, it looks like this:

```bash
leapmux daemon worker register --hub 'https://hub.example.com' --name 'gpu-box'
```

In solo mode, check the address after `--hub`. If it contains `127.0.0.1` or `localhost`, replace it with the network address of your computer, for example `http://192.168.1.20:4327`.

The command prints an address and a code of six characters, and waits. If it cannot reach the Hub, it tries again for up to five minutes.

### Approve the code

Type the code into the dialog, or open the address in a browser where you are signed in. LeapMux shows the IP address of the machine and the time of the request. Compare them with your machine, and click **Approve**. LeapMux can ask you to [prove your identity](/docs/security/authentication/#why-leapmux-asks-for-your-password-again) first.

{{< callout type="warning" >}}
Approve only a command that you ran yourself. Never approve a code that another person sent to you. The machine becomes your Worker, and it can reach your workspaces and your other machines.
{{< /callout >}}

The command then prints `Approved by` with your username, and `Worker registered.` If it shows another username, that person owns the Worker now. Run `leapmux daemon worker deregister` on the machine, and do not start it.

The code is valid for {{< duration registration-code-ttl >}}. When the Hub can send email and your address is verified, it also writes to you about each new Worker.

### Start LeapMux on the machine

Run the second command on the machine:

```bash
leapmux daemon worker start
```

The command asks two questions:

1. **When LeapMux starts:** Press `Enter` to accept the suggested answer. On a personal computer, LeapMux then starts when you log in. On a Linux server without a desktop, it starts with the machine, and runs while nobody is logged in. If you want this on another machine, type `2`.
2. **Whether to install the service:** Type `y`. `Enter` alone changes nothing.

On Windows, the command then asks for the password of your account. On macOS and Linux, `sudo` can ask for your password if LeapMux will start with the machine.

{{< callout type="warning" >}}
Do not put `sudo` in front of the command. LeapMux and all its agents would then run as `root`.
{{< /callout >}}

### Check that it is online

The dialog in LeapMux now says "gpu-box is online". Click **Close**. The machine has a green dot in **Workers**.

### Open an agent there

Start a new agent. In the launcher, click the button that shows the name of a machine, and choose the new machine in the **Worker** menu. Then choose a folder on that machine, type a message, and click **Send**.

{{% /steps %}}

The machine connects again by itself after a network failure or a restart.

A new machine gets [your workspace titles and the shared memory](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles) from another one of your machines. Keep one of them online until **Preferences → Memory** shows the new machine as **Up to date**.

## From the command line

You do not need the dialog. Run the two commands of the steps above on the new machine, and open the address that the first one prints.

Then check the connection from your own computer, and start an agent. Replace the folder with a repository on the new machine. If you have more than one workspace, add `--workspace <title>`. In solo mode, leave out the first command:

```bash
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:gpu-box
leapmux agent open --worker name:gpu-box --provider claude --dir /home/dev/my-project \
  --worktree fix-login --message "Find out why the login test fails, and fix it."
```

To prepare many machines without an approval for each one, see [Register from a script](/docs/self-hosting/managing-workers/#register-from-a-script).

## If something goes wrong

### When registration fails

If the first command stopped before it printed a result, for example after `Ctrl+C` or a network failure, run it again. If the Hub already registered the machine, LeapMux finishes that registration. Otherwise it shows a new code.

| The message says | Cause | What to do |
| --- | --- | --- |
| "no machine waits with this code" (in the dialog) | The code has a typing error, or it expired. | Check the code, or run the command again. |
| "A machine at an unknown address asked" (in the dialog) | The Hub is behind a reverse proxy, and it cannot read the address of the machine. | Check that the request came at the time of your command, and approve only a command that you ran yourself. The administrator can correct [the headers of the proxy](/docs/self-hosting/configuration/#how-the-hub-reads-the-headers). |
| "This LeapMux Hub has no owner yet" | The Hub has no administrator yet, or no password in solo mode. Until it has one, it answers only at the addresses that the message lists. | Do one of the things that the message lists, and run the command again. |
| "nobody approved the registration before its code expired" | The code is valid for {{< duration registration-code-ttl >}}. | Run the command again, and approve the new code. |
| "registration key invalid or already consumed" | A registration key, which only a script uses, works once and for {{< duration registration-key-ttl >}}. | Create a new key, and run the command with it. |
| "a pending registration for Hub … exists" | An earlier attempt with another Hub did not finish. | To forget it, delete the file that the message shows, and run the command again. To finish it, run the command with the address of the other Hub. |
| "this worker is already registered" | The machine has a registration. | Start LeapMux on it, or [register it again](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub). |
| "this account already has … workers registered" | You reached the limit of your Hub. | [Remove an old machine](/docs/machines/workers/#remove-a-machine), or ask the administrator to raise [the limit](/docs/self-hosting/configuration/#limits-for-each-user). |

### When the machine does not start or stays offline

- **The start command refuses login startup on Linux:** Login startup needs an active desktop session. Run the command again, and choose `2`.
- **The start command says "the Worker is unregistered":** You registered the machine with another account, or with `sudo`. See [The Worker is unregistered](/docs/troubleshooting/workers-and-network/#the-worker-is-unregistered).
- **The machine stays offline:** Run `leapmux daemon worker status` on it, and follow [the checks for an offline machine](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline).

## Related

- [Your Machines (Workers)](/docs/machines/workers/): the state of each machine, and how to stop, restart, or remove it.
- [Manage Workers](/docs/self-hosting/managing-workers/): the files on the machine, and how to move it to another Hub.
- [Run as a Service](/docs/self-hosting/services/): startup, status, and logs on the machine.
- [Reach a Service on Another Machine](/docs/machines/tunnels/): open a database or a dev server of this machine.

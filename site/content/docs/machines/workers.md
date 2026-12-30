---
title: "Your Machines (Workers)"
description: "Read the Workers list: see which machine is online, reconnect, stop, restart, or update it, and check a machine whose key changed."
type: docs
weight: 2
---

This page explains the **Workers** section of the left sidebar. It shows the machines that run your agents, and you control each machine from there.

A Worker is the part of LeapMux that runs on a machine and starts the agents, terminals, and browser tabs there. In solo mode, LeapMux starts one on your own computer by itself. Each machine that you add gets its own row.

## Read the list

{{< screenshot src="workers-sidebar-ssh" alt="The Workers section with four machines: ml-train with a blue CPU icon and an SSH badge, gpu-devbox with an orange Linux icon, Local with a teal macOS icon (each with a green dot), and staging-box with an amber dot, the text Unknown host key, and the Verify Key button" caption="Each row is one machine. Its colored icon identifies it across the app, and the dot shows its state." >}}

- **Green dot:** The machine is online.
- **Red dot:** The machine is offline. Its tabs show their last content, and you cannot use them.
- **Amber dot:** The machine needs your attention. The line below the name says why.
- **SSH badge:** LeapMux connects to this machine [over SSH](/docs/machines/ssh-hosts/).

Each machine gets an icon for its operating system (Linux, macOS, or Windows) and a color from the active theme palette when it registers or starts for the first time. When you have more than one machine, LeapMux shows the machine's colored icon on checkouts, folders, and tabs so you can tell which machine owns each one. The row of a workspace with only one location shows the icon before its title. Tabs inside a checkout or folder omit the repeated machine icon unless a child tab runs on a different machine.

Click a row to see the [tunnels](/docs/machines/tunnels/) to that machine. Open its `⋯` menu, or right-click the row, for its version, its operating system, and all actions — including **Check Agents…** (which opens **Preferences → Agents** with that machine expanded) and **Automation Runs…** (which sets how many finished [Automation runs](/docs/automations/runs/#cleanup-of-old-runs) stay on that machine). Double-click the name to change it.

### Change a machine's icon and color

{{< screenshot src="worker-appearance-dialog" alt="The Customize Worker dialog for gpu-devbox showing a live preview with a sample checkout row, thirteen theme color swatches with orange selected, a Random button, icon category tabs, a search box, and a grid of icons" caption="Pick a theme color and an icon for a machine." >}}

1. Click the machine's icon in **Workers**, or open its `⋯` menu and choose **Change Icon & Color…**.
2. Pick a color from the theme palette, or click **Random** for another color.
3. Choose an icon, then click **Save**. **OS & Devices** includes Linux distributions such as Ubuntu, Debian, and Fedora. **Server & Cloud** includes platforms such as Docker and Kubernetes. The search box searches all categories, including the full Lucide collection.

The choice is stored on the machine and adapts automatically when you switch themes. You can also pass `--icon` and `--icon-color` to `leapmux daemon worker register`. For example, use `--icon os:ubuntu`, `--icon platform:docker`, or `--icon lucide:rocket`.

When you start an agent, a terminal, or a browser tab, the **Worker** menu of the launcher selects the machine.

## Add a machine

| Your situation | What to do |
| --- | --- |
| You can reach the machine with `ssh` | Click `>_` in the section header. See [Add a Machine over SSH](/docs/machines/ssh-hosts/). |
| You cannot reach it with `ssh`, it runs Windows, or it must stay reachable when your computer is off | Click **+** in the section header. See [Add a Machine without SSH Access](/docs/machines/outbound-worker/). |
| It is this computer, and LeapMux Desktop is connected to a Hub on another machine | Turn on **Preferences → Desktop → Run local Worker on this device** |

The local Worker of the last row runs while LeapMux Desktop is open and you are signed in. Its agents stop when you sign out, choose **Switch Mode…**, or quit the app.

## When a machine is offline

A Worker connects again by itself. It waits longer after each failure, but never more than about four minutes. Do not restart the Worker to make this faster, because a restart ends its agents and shells.

The line below the name tells you what is wrong:

| Text | Meaning | Button |
| --- | --- | --- |
| **Worker offline** | The machine has no connection to the Hub | **Refresh Status** reads the state again |
| **Connection interrupted** | The machine is online, but this window lost its connection to it | **Retry Connection** connects now |
| **Reconnecting…** | The local Worker of this computer waits for its next attempt | **Reconnect** connects now |
| **Local Worker failed** | The local Worker of this computer did not start | **Retry Local Worker** starts it again |
| **SSH disconnected** or **Sign-in required** | LeapMux lost the SSH connection | See [Reconnect](/docs/machines/ssh-hosts/#reconnect) |
| **Unknown host key** | The computer that runs `ssh` does not know the key of this SSH machine | **Verify Key** shows the key, so that you can [compare it](/docs/machines/ssh-hosts/#check-the-key-of-the-machine) |
| **Host key changed** | The SSH machine shows another key than before | **Verify Key** shows the new key and [the steps](/docs/machines/ssh-hosts/#ssh-host-key-changed) |

If the line says that a gateway is offline, start the machine that the line specifies. That machine makes the [SSH connection](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh) to this one.

If a machine stays offline, check that it is on, awake, and connected to the network. Then run `leapmux daemon worker status` on it. For more causes, see [Fix Machine and Network Problems](/docs/troubleshooting/workers-and-network/).

## Stop or restart a machine

A stop and a restart both end every agent, shell, browser tab, and tunnel on that machine, in all workspaces. The machine stays registered, and LeapMux keeps the conversations and the last screen of each terminal. If this machine connects other machines over SSH, these connections end too, but the agents there keep running.

1. Open the menu of the machine, and choose **Restart Worker…** or **Stop Worker…**.
2. Open **View Affected Tabs**, and check that nothing important runs.
3. Click **Restart Worker** or **Stop Worker**. When work is running, the restart button reads **Stop Work and Restart**. If you wait longer than 60 seconds, click **Check Again** first, because the list can be out of date.

After a restart, the agents start again by themselves and keep their conversations. A turn that the restart cut off does not continue. See [What comes back after a stop](/docs/machines/keep-agents-running/#what-comes-back-after-a-stop).

After a stop, the way to start again depends on how the Worker runs:

| How the Worker runs | How to start it again |
| --- | --- |
| Background service | Run `leapmux daemon worker start` on the machine. It also starts at the next login or boot. |
| Over SSH | Choose **Connect SSH** or **Reconnect SSH** in the menu of the machine |
| Local Worker of LeapMux Desktop | Turn on **Run local Worker on this device** again |
| In a terminal with `leapmux daemon worker run` | Run the command again |

LeapMux disables an action that does not work for a machine:

- **Your own computer in solo mode:** The Worker is a part of LeapMux itself. Quit and open LeapMux Desktop, or run `leapmux daemon solo restart`.
- **Local Worker of LeapMux Desktop:** You can stop it on that computer only. Restart the app to restart it.
- **Container:** You can restart the Worker, but only your container tool can stop it.
- **A machine that is offline, or a Worker that runs with administrator rights:** Use the commands on the machine itself.

If the dialog says **Restart unconfirmed** or **Stop unconfirmed**, LeapMux lost the connection before it saw the result. Check the machine before you try again.

**Restart Hermes Gateway…** in the same menu controls a different service. See [Restart the Hermes Gateway](/docs/agents/hermes-gateway/).

## When a machine has another version

A machine should run the same version of LeapMux as the Hub. With another version, some tabs cannot open again. The line below the name shows one of these texts:

- **Update available:** LeapMux can update this SSH machine for you. Click **Update**. See [Update LeapMux on the machine](/docs/machines/ssh-hosts/#update-leapmux-on-the-machine).
- **Newer than Hub** or **Build mismatch:** Click **Details** to compare the versions and to copy the command.

For a background service, install the version of the Hub on the machine, and restart the Worker there. This ends its agents and shells. [Upgrade, Back Up, and Remove](/docs/self-hosting/upgrade-backup-remove/) has the steps, also for a container.

## When the key of a machine changed

Each Worker has a key that proves its identity. LeapMux remembers the key at the first connection. If the key is different later, LeapMux sends nothing to the machine and opens **Worker public key changed**.

This is rare. A Worker keeps its key, and a machine that you register again counts as a new machine without this warning. A different key can mean that another program pretends to be your machine. Check the key before you accept it.

{{< screenshot src="worker-key-mismatch" alt="The dialog Worker public key changed with the expected and the announced SHA-256 value and full public key, and the buttons Reject and Accept" caption="Compare the Announced value with the value on the machine itself." >}}

1. Copy the **SHA-256** value under **Announced**, and click **Reject**.
2. Open a shell on the machine without LeapMux, for example with `ssh`.
3. Show the state of the Worker:

   ```bash
   leapmux daemon worker status
   ```

4. Compare the line `Key SHA-256` with the value that you copied.
5. If the values are equal, open the menu of the machine in **Workers**, and choose **Verify Worker Key…**. In the dialog, click **Accept**, and click it again to confirm.
6. If the values differ, do not accept the key. Tell the person who runs the Hub.

The command in step 3 is different for these machines:

- **A computer with LeapMux Desktop in solo mode, or with `leapmux up`:** `leapmux daemon solo status`
- **A Worker in a container:** `docker exec <container> leapmux daemon worker status`
- **A machine that LeapMux connects to over SSH:** The value is `key_sha256` in the last line of this output:

  ```bash
  grep 'worker initialized' ~/.local/state/leapmux/ssh-worker/hubs/*/worker.log
  ```

### When a command refuses the key

The `leapmux` command remembers the keys separately from the app. When it refuses a key, it prints the new value after `presented`. Compare that value in the same way. If it is correct, remove the old key on the computer where the command failed:

```bash
leapmux worker pins list
leapmux worker pins remove <worker>
```

If the command used `--hub`, pass the same `--hub` here. The next connection saves the new key.

A Worker also remembers the keys of your other Workers. It needs them to send changes of your workspace titles and of the shared memory, and for a tunnel that starts in a tab. While a key differs from the saved one, this other machine gets no change, and **Preferences → Memory** says so. After you checked the new key, remove the saved one on the machine that refuses it:

```bash
leapmux daemon worker cross-worker-pins list
leapmux daemon worker cross-worker-pins remove <worker-id>
```

To see the SHA-256 value of each key that this app or browser trusts, open **Preferences → Advanced → Trusted Worker keys**.

## Remove a machine

**Deregister…** in the menu ends everything that runs on the machine and removes the machine from LeapMux. For an SSH machine, the menu has [**Remove SSH Host…**](/docs/machines/ssh-hosts/#disconnect-stop-or-remove) instead. To use the machine again, add it again. [Manage Workers](/docs/self-hosting/managing-workers/#remove-a-worker) explains what stays on its disk.

When this is your only machine, you also lose [your workspace titles and the shared memory](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles). The dialog then asks you to accept this.

## Related

- [What Stops and What Keeps Running](/docs/machines/keep-agents-running/): what each action does to your agents.
- [Reach a Service on Another Machine](/docs/machines/tunnels/): the tunnels in this list.
- [Trust Model](/docs/security/trust-model/): why LeapMux remembers keys, and what a Hub can see.

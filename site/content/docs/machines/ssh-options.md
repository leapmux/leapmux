---
title: "SSH Options and Host Keys"
description: "Set the user, port, key, folder, transport, and program source of an SSH machine in LeapMux, and see which SSH host keys LeapMux accepts."
type: docs
weight: 4
---

This page explains the options of a machine that LeapMux [connects to over SSH](/docs/machines/ssh-hosts/), and the rules for its host key. Most machines need no option, because LeapMux reads your `~/.ssh/config`.

One Worker runs `ssh` for you. This page calls it the gateway. In solo mode, the gateway is your own computer. For other setups, see [Choose the machine that runs ssh](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh).

## Advanced options

{{< tip-of-the-day >}}
Turn on Auto-connect when LeapMux starts in the Advanced Options of an SSH machine, so that LeapMux connects it after each start.
{{< /tip-of-the-day >}}

In the **Connect SSH host** form, click **Advanced Options**. To open the form of a saved machine, choose **Edit SSH Host…** in its menu in the **Workers** section. An empty field uses the value from your `~/.ssh/config`.

| Option | What it does | Default |
| --- | --- | --- |
| **User**, **Port**, **ProxyJump** | Replace the values of your SSH config | |
| **Identity file** | The private key to use. It must be in `~/.ssh`. | |
| **Remote dir** | Where LeapMux keeps its program and data on the machine | `~/.local/share/leapmux/ssh-worker` |
| **Binary source** | [How LeapMux gets its program to the machine](#binary-source) | **Auto** |
| **Transport** | [How the machine reaches the Hub](#transport) | **Auto** |
| **Auto-connect when LeapMux starts** | Connects the machine after each start of LeapMux | Off |
| **Forward local SSH agent** | Lets programs on the machine use your SSH keys. Use it only for a machine that you trust. | Off |
| **Require non-interactive SSH only** | Never asks for a password or a passphrase | Off |

## Transport

The transport is the way between the machine and the Hub, the part of LeapMux that passes messages on. **Auto** always uses **SSH bridge**.

| | **SSH bridge** | **Direct** |
| --- | --- | --- |
| Way of the traffic | Through the SSH connection | From the machine to the Hub |
| What the machine must reach | Nothing | The HTTP or HTTPS address of the Hub |
| When the gateway is off | You cannot reach the machine | You can still reach the machine |
| After **Disconnect SSH** | The machine is offline | The machine stays online |

Choose **Direct** when you use a Hub on a server, the machine can open the address of that Hub, and you want to reach the machine while the gateway is off.

### Direct in solo mode

In solo mode, keep **Auto**. The Hub runs on your own computer there, so you cannot reach the machine while this computer is off. **Direct** does not change this.

If you still want to use **Direct**, first give your computer an address that the machine can open:

1. [Add a network address](/docs/machines/phone-and-other-devices/) that the machine can reach. Choose one address, not **All interfaces**.
2. If you use `leapmux up`, or if you added several addresses, open **Preferences → Administration → General**. Set **Public base URL** to the address for the machine, for example `http://192.168.1.20:4327`.

Without these steps, the machine receives no address, or one with `127.0.0.1` or `localhost`. Such an address works only on your own computer, so the machine never comes online.

## Binary source

LeapMux needs its own program on the machine. **Auto** uses the first source that works:

1. A copy of the same version that LeapMux put on the machine before
2. A `leapmux` command of the same version that is installed on the machine
3. The program of the gateway, if both machines have the same system
4. A download of the release, by the machine itself or by the gateway

The other choices limit where the program comes from:

| Choice | What LeapMux uses |
| --- | --- |
| **Upload** | The copy from before. If there is none, the gateway sends the program, so the machine needs no internet access. |
| **Download** | The copy from before. If there is none, the machine downloads the release itself. |
| **Existing** | Only the `leapmux` command that is installed on the machine. It must have the same version as LeapMux on the gateway. |

After [an update](/docs/machines/ssh-hosts/#update-leapmux-on-the-machine), LeapMux keeps the updated program for this machine, also when you change **Binary source**. To replace it, run `leapmux ssh update <host>` in a terminal outside LeapMux.

## Host keys

A host key proves that a server is the machine that you expect. The setting `StrictHostKeyChecking` in the SSH config of the gateway decides what LeapMux does with a new key and with a changed key:

| Setting | New key | Changed key |
| --- | --- | --- |
| `ask` or `yes`, also when nothing is set | LeapMux asks you | Refused |
| `accept-new` | Accepted | Refused |
| `no` or `off` | Accepted | Accepted, but SSH then refuses passwords and agent forwarding |

When LeapMux asks you about a new key, [compare the fingerprint](/docs/machines/ssh-hosts/#check-the-key-of-the-machine) before you accept it. When LeapMux refuses a changed key, follow the steps in [SSH host key changed](/docs/machines/ssh-hosts/#ssh-host-key-changed).

## Related

- [Add a Machine over SSH](/docs/machines/ssh-hosts/): connect, disconnect, and update a machine.
- [Fix Machine and Network Problems](/docs/troubleshooting/workers-and-network/#a-machine-does-not-connect-over-ssh): the error messages of an SSH connection.
- [Trust Model](/docs/security/trust-model/#machines-over-ssh): what a compromised Hub can do through a gateway.
- [Commands for SSH](/docs/reference/commands/workers-and-events/#leapmux-ssh): the flags for these options.

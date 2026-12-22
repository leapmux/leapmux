---
title: "Reach a Service on Another Machine"
description: "Open a database, a dev server, or SSH of another machine on a port of your own computer, with LeapMux Desktop or the leapmux tunnel command."
type: docs
weight: 7
---

A tunnel makes a port of another machine available on your own computer. Use it to connect a database client, a script, or `ssh` to a service that only the other machine can reach. The traffic goes through LeapMux with end-to-end encryption, so you open no port on the other machine.

To look at a web page on another machine, you need no tunnel. Open a [browser tab](/docs/workspace/browser/) on that machine, and type the port into the address field, for example `5173`.

## Choose a way

| You want to | Use |
| --- | --- |
| Click instead of typing a command | [**Add Tunnel…** in LeapMux Desktop](#in-leapmux-desktop) |
| Open a port from a shell or a script on your computer | [`leapmux tunnel forward`](#from-a-shell) |
| Use `ssh` with a machine behind a firewall | [`leapmux tunnel connect`](#use-ssh-through-leapmux) |
| Give an agent a port of another machine | [The same commands in a tab](#from-a-tab-in-leapmux) |

In a web browser, the menu has no **Add Tunnel…**, because a web page cannot open a port on your computer. Use the command there.

## In LeapMux Desktop

{{< tip-of-the-day >}}
Right-click a machine under Workers in LeapMux Desktop and choose Add Tunnel… to reach its database on a port of your computer.
{{< /tip-of-the-day >}}

1. In the **Workers** section of the left sidebar, right-click the machine, and choose **Add Tunnel…**.
2. Keep **Port forwarding** selected.
3. Type the port of the service into **Target port**, for example `5432`.
4. Leave `127.0.0.1` in **Target address** if the service runs on that machine. For a service on another computer in its network, type the address of that computer.
5. Click **Create**. The tunnel appears below the machine, for example `127.0.0.1:5432 → 127.0.0.1:5432`.
6. Connect your program to `127.0.0.1:5432` on your own computer.

If your computer already uses this port, type a free one into **Bind port**. **Bind address** accepts only your own computer, because a tunnel has no password. To open the port for your network, use the [command](#from-a-shell).

To end the tunnel, right-click it, and choose **Delete…**. **Delete All Desktop Tunnels…** in the menu of the machine ends all of them. They also end when you sign out or quit LeapMux Desktop.

The list can hold a tunnel that you did not add. **Open in System Browser** in a [browser tab](/docs/workspace/browser/) adds one to show a `localhost` page of another machine. It stays until you delete it.

### Reach a whole network with SOCKS5

Choose **SOCKS5** to reach many addresses in the network of the machine with one tunnel. LeapMux opens a SOCKS5 proxy on `127.0.0.1:1080`. Set this proxy in your program, for example:

```bash
curl --proxy socks5h://127.0.0.1:1080 http://intranet.example.com/
```

## From a shell

You need the `leapmux` command on your computer, and you must be signed in. See [Use the Command Line](/docs/cli/cli-guide/). Replace `db-box` with the name of your machine:

```bash
leapmux tunnel forward 5432:127.0.0.1:5432 --worker name:db-box
```

The three parts are the port on your computer, the address that the machine connects to, and its port. The tunnel stays open until you press `Ctrl+C`. With `0` as the first port, LeapMux chooses a free port and prints it.

For a machine from your SSH config, use `--ssh <host>` in place of `--worker`.

The port is open for programs on your computer only. To open it for your whole network, put an address in front, for example `0.0.0.0:8080:127.0.0.1:3000`. The tunnel has no password, so everybody in the network can then use the service.

### Use SSH through LeapMux

{{< tip-of-the-day >}}
Reach SSH on a machine behind a firewall with `ssh -o ProxyCommand="leapmux tunnel connect %h:%p --worker name:<machine>" <user>@127.0.0.1`.
{{< /tip-of-the-day >}}

`leapmux tunnel connect` connects a program directly to a port, without a port on your computer. This command signs you in to the SSH server of `build-box`, although you cannot reach that machine yourself:

```bash
ssh -o ProxyCommand="leapmux tunnel connect %h:%p --worker name:build-box" alice@127.0.0.1
```

`127.0.0.1` is the machine itself here, because `build-box` opens the connection.

## From a tab in LeapMux

An agent or a script in a tab can run the same commands. The port then opens on the machine that runs the tab, not on your computer. To get a port on your own computer, run the command in a shell outside LeapMux.

- Only programs on that machine can use the port. LeapMux refuses an address such as `0.0.0.0`.
- Without `--worker`, the tunnel goes to the machine of the tab.
- The tunnel ends when the command ends or the tab closes.

The **Workers** section shows the tunnel below the machine that it reaches. To end it there, right-click it, and choose **Stop…**.

## If something goes wrong

- **LeapMux cannot open the port:** Another program on your computer uses it. Choose another **Bind port**, or another first number in the command.
- **The tunnel opens, but your program gets no answer:** The service does not run, or it uses another address. Check it in a terminal on that machine.
- **"Stopped. Worker key changed.":** Click **Verify Worker Key**, and [check the key of the machine](/docs/machines/workers/#when-the-key-of-a-machine-changed) before you accept it.

## Related

- [Add a Machine over SSH](/docs/machines/ssh-hosts/): connect the other machine first.
- [Commands for tunnels](/docs/reference/commands/workers-and-events/#leapmux-tunnel): every flag.
- [Cryptography](/docs/security/cryptography/): how a tunnel checks the key of the other machine.

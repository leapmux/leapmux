---
title: "Run Modes"
description: "Compare the four modes of the leapmux command, hub, worker, solo, and dev: which parts each one runs, who must sign in, and which features each one has."
type: docs
weight: 2
---

The `leapmux` command has four modes. The mode decides which parts of LeapMux run on a machine, and who must sign in. This page compares the modes for the person who runs a server.

If you only want to know how to run LeapMux for yourself, read [Choose a Setup](/docs/getting-started/choose-a-setup/) instead.

## The four modes

| Mode | What runs | Use it for |
| --- | --- | --- |
| `hub` | The server that people sign in to, without agents | A team, or your own machines behind firewalls |
| `worker` | The program that runs agents and terminals, connected to a Hub | Each machine that holds your code |
| `solo` | A Hub and a Worker in one program, for one person | Your own computer |
| `dev` | A Hub and a Worker in one program, with accounts | A test, or one container for everything |

Start a mode with `leapmux daemon <mode> start`, for example:

```bash
leapmux daemon hub start
```

`leapmux up` and `leapmux down` are short forms of `leapmux daemon solo start` and `leapmux daemon solo stop`. LeapMux then runs as [a background service](/docs/self-hosting/services/). [In a container](/docs/self-hosting/containers/), the variable `LEAPMUX_MODE` selects the mode.

{{< callout type="warning" >}}
A new Hub in the mode `hub` or `dev` belongs to the first person who opens it. By default, both modes also listen on every network of the machine. [Create the administrator](/docs/self-hosting/recover/#create-the-first-administrator) before you start the Hub.
{{< /callout >}}

## Network and sign-in

| | `hub` | `worker` | `solo` | `dev` |
| --- | --- | --- | --- | --- |
| Listens on | `:4327`, every network | Nothing | `127.0.0.1:4327`, this computer only | `:4327`, every network |
| Sign-in in a web browser | An account | | The password of the account `solo`, which you set at the first visit | An account |
| Sign-in on the same computer through the local socket | An account | | None | An account |
| Add an address without a restart | No | | Yes, in **Network Access** | No |

Only the OS account that runs LeapMux can use the local socket of `solo`. LeapMux Desktop in solo mode uses this socket, and by default it opens no network port. To reach a `solo` instance from another device, see [Use a Phone or Another Computer](/docs/machines/phone-and-other-devices/).

## Features of each mode

| | `hub` | `solo` | `dev` |
| --- | --- | --- | --- |
| Its own Worker, without registration | No | Yes | Yes |
| [More Workers](/docs/machines/outbound-worker/) can connect | Yes | Yes | Yes |
| Several accounts | Yes | No | Yes |
| New people can sign up by themselves | Off by default | No | On by default |
| [Passkeys](/docs/security/authentication/) and [sign-in providers](/docs/self-hosting/sign-in-providers/) | Yes | No | Yes |
| Email, account recovery, and bot protection | Yes | No | Yes |
| [Access for apps](/docs/self-hosting/app-authorization/) | Yes | Yes | Yes |
| [PostgreSQL, MySQL, and other databases](/docs/self-hosting/configuration/) | Yes | Yes | Yes |

For several people, use `hub`, and run the Workers on other machines. In the mode `dev`, the agents run as the same OS account as the Hub, so they can read its database and its keys.

## Files of each mode

Each mode has its own config file and its own data directory:

```text
~/.config/leapmux/<mode>/<mode>.yaml
~/.local/share/leapmux/<mode>/
```

- The config file is optional. [Configuration](/docs/self-hosting/configuration/) explains it.
- In `solo` and `dev`, the data directory holds the directories `hub/` and `worker/`. Keep them together when you copy or move the data.
- A data directory belongs to one mode. You cannot start `hub` with the data of `solo`, and no command converts the data.

[CLI Reference](/docs/reference/cli-reference/) lists every path, also for Windows.

## Related

- [Host a Hub on Your Server](/docs/guides/host-a-hub/): set up `hub` and two Workers from start to end.
- [Run as a Service](/docs/self-hosting/services/): startup, status, logs, and settings of a mode.
- [Configuration Reference](/docs/self-hosting/configuration-reference/): every option of each mode.
- [`leapmux daemon`](/docs/reference/commands/daemon/): every command and flag of each mode.

---
title: "Choose a Setup"
description: "Decide how to run LeapMux: the desktop app or leapmux up on one computer, more machines over SSH, a Hub for machines behind a firewall, or a Hub for a team."
type: docs
weight: 5
---

This page helps you decide how to run LeapMux. If you are not sure, start with LeapMux Desktop on one computer. You can add more machines later.

| Your situation | Setup | What you install | Sign-in |
| --- | --- | --- | --- |
| You work at one computer | [LeapMux Desktop](#one-computer) with **Solo** | The desktop app | None |
| Agents must run without an open app, or you prefer a web browser | [`leapmux up`](#one-computer) | The `leapmux` command | One password |
| Your code is on machines that you reach over SSH | One of the two above, plus [SSH](#more-machines) | On the other machines, only your coding agents | None, or one password |
| Your code is on another machine that has no open SSH port, or that runs Windows | [A Hub, and a Worker on each machine](#more-machines) | The `leapmux` command on a server and on each machine | An account |
| Several people use LeapMux | [A Hub for the team](#a-team) | The `leapmux` command on a server and on each machine | An account for each person |

The Hub is the server that signs you in and passes messages on. A Worker is the program that runs agents on one machine. [How LeapMux Works](/docs/getting-started/how-it-works/) explains both. Solo mode runs a Hub and a Worker together, so you do not set them up.

## One computer

LeapMux Desktop and `leapmux up` both use solo mode. They show the same interface, and they differ in how they run:

| | LeapMux Desktop | `leapmux up` |
| --- | --- | --- |
| Where you see it | In a window of its own | In a web browser |
| When you close the window | LeapMux quits, unless you turn on the tray icon (on macOS, the menu bar icon) | LeapMux continues |
| When you log out of the computer | LeapMux stops | LeapMux stops, or continues with `--startup=boot` |
| Network | Opens no network port | Listens on `127.0.0.1:4327`, for this computer only |
| Password | None | You set it at the first visit |

Choose LeapMux Desktop for the computer that you work at. Choose `leapmux up` for a computer where agents must run when nobody is logged in, such as a home server. [What Stops and What Keeps Running](/docs/machines/keep-agents-running/) compares them in detail.

Both keep their data in the same folder, so they hold the same workspaces, and only one of them can run at a time. Quit LeapMux Desktop before you run `leapmux up`. To use the desktop window with `leapmux up`, select **Distributed** on the start screen, and enter `http://127.0.0.1:4327`.

`leapmux up` installs a service that starts again each time you log in, or with the computer. If you want to use LeapMux Desktop alone again, [remove this service](/docs/machines/keep-agents-running/#keep-agents-running-with-leapmux-up) first.

To install either one, see [Install LeapMux](/docs/getting-started/installation/).

## More machines

{{< tip-of-the-day >}}
You can add a Linux machine or a Mac with Apple silicon over SSH. LeapMux installs itself there, and it needs no open port besides SSH.
{{< /tip-of-the-day >}}

An agent runs on the machine that holds its code. Install your coding agents on that machine, and sign in to them there. LeapMux does not copy them from your computer.

You can add a machine in two ways:

| | [Over SSH](/docs/machines/ssh-hosts/) | [With an outbound connection](/docs/machines/outbound-worker/) |
| --- | --- | --- |
| What you need | Your computer reaches the machine over SSH | The machine reaches your Hub. A solo setup works too, after you [add a network address](/docs/machines/phone-and-other-devices/). |
| How LeapMux gets there | LeapMux installs itself | You install the `leapmux` command |
| Does it need a Hub on a server? | No | Only to use the machine while your own computer is off |
| Systems | Linux (x64, ARM64), macOS on Apple silicon | Linux, macOS on Apple silicon, Windows |
| Open ports on the machine | SSH | None |
| When your computer sleeps | Agents continue, and you reach them again when it wakes | Agents continue. With a Hub on a server, you reach them from any other device. |

Choose SSH when you already connect to the machine with `ssh`. It works with LeapMux Desktop and with `leapmux up`.

Choose the outbound connection when the machine is behind a firewall or a home router, when it runs Windows, or when you must reach it while your own computer is off. The machine connects to one of these Hubs:

- **A Hub on a server:** You can use the machine at any time and from every device. [Host a Hub on Your Server](/docs/guides/host-a-hub/) sets one up from start to end.
- **LeapMux on your own computer, in solo mode:** This works when the machine can open a network address of your computer, for example in the same home network or VPN. [Add that address](/docs/machines/phone-and-other-devices/) first. You can use the machine only while LeapMux runs on your computer.

When LeapMux Desktop is connected to a Hub, it can also run agents on your own computer. Turn on **Run local Worker on this device** in **Preferences → Desktop**.

## A phone or a second computer

{{< tip-of-the-day >}}
To open a solo setup on your phone, set a password, and add an address in Preferences → Administration → Network Access.
{{< /tip-of-the-day >}}

Every device that opens the same Hub shows the same workspaces.

- **With a solo setup:** Set a password, and let LeapMux listen on a network address. [Use a Phone or Another Computer](/docs/machines/phone-and-other-devices/) has the steps and the security rules.
- **With a Hub on a server:** Open its address in the browser of the device, and sign in.

## A team

Run one Hub on a server. Each person gets an account, and adds the machines that they use. LeapMux keeps the accounts apart: nobody sees the workspaces, agents, or terminals of another person, and there is no way to share them.

1. Start with [Host a Hub on Your Server](/docs/guides/host-a-hub/).
2. Before other people use it, go through the [Production Checklist](/docs/self-hosting/production-checklist/).

A Hub starts empty. The workspaces of your solo setup do not move to it.

For tests, or for one container that holds everything, the mode `dev` runs a Hub and a Worker together with accounts and sign-in. See [Run Modes](/docs/self-hosting/run-modes/).

## Next steps

- [Install LeapMux](/docs/getting-started/installation/): get the desktop app or the `leapmux` command.
- [Add a Machine over SSH](/docs/machines/ssh-hosts/): run agents on a machine that you reach with `ssh`.
- [Host a Hub on Your Server](/docs/guides/host-a-hub/): run a Hub for yourself or for a team.

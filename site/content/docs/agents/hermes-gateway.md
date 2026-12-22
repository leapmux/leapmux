---
title: "Restart the Hermes Gateway"
description: "Restart the background service that runs your Hermes tabs in LeapMux: what a restart stops, the steps in the app, and what each result means."
type: docs
weight: 8
---

This page shows how to restart the Hermes gateway from LeapMux, for example to load a changed configuration or a new version of Hermes. LeapMux never restarts the gateway by itself.

Hermes runs its sessions in one background service, the Hermes gateway. The gateway serves your Hermes tabs, and also your Hermes chats, bots, and jobs outside LeapMux. You therefore restart the whole gateway and not one tab. When you close a Hermes tab, LeapMux stops the work of that session, and the gateway continues.

{{< callout type="warning" >}}
A restart affects every Hermes profile that the gateway serves, also outside LeapMux. It can stop chats, bots, and jobs, and their programs can need to connect again. On Linux, it can also stop commands that still run from Hermes gateways that already ended.
{{< /callout >}}

## Before you begin

LeapMux can restart the gateway when all of these are true:

- You own the machine in LeapMux, and the machine is online.
- No work runs in the gateway.
- The gateway runs as a service of your user account: `hermes-gateway.service` in systemd on Linux, or `ai.hermes.gateway` in launchd on macOS.

LeapMux does not restart a gateway on Windows.

## Restart the gateway

1. Right-click a Hermes tab, or open the menu of the machine in the **Workers** section of the sidebar. Choose **Restart Hermes Gateway…**.
2. Choose the machines. A Worker is the program that runs your agents on a machine. **This Worker**, which is already selected, restarts the gateway of this machine only. **All Workers** also includes your other machines that have a connected Hermes tab.
3. Read the number of profiles and the warnings. Open **View Affected Gateways** to see each profile, and to leave out a gateway of another machine.
4. Click **Restart Gateway** within 60 seconds. After that time, click **Check Again** first.

**Ready** means that a new gateway serves the same profiles. Check your other Hermes programs, and connect them again when they need it. LeapMux does not change the configuration of the service.

## If something goes wrong

The dialog can refuse the restart before it starts:

- **"Gateway is busy."** Work runs in the gateway. Wait until it ends, and click **Check Again**.
- **"A verified Hermes user service is required."** The gateway does not run as a service of your user account, or Hermes does not use the folder `~/.hermes`. Restart the gateway with the `hermes gateway` command in a terminal instead.
- **"Could not match this tab to the verified service."** The tab has no connection to this gateway. Start again from the menu of the machine in the **Workers** section.
- **"Could not verify activity."** LeapMux got no usable answer about the gateway. Check that the machine is online and that the gateway runs. Then click **Check Again**.

After the restart, each gateway shows one of these results:

| Result | What to do |
| --- | --- |
| **Ready** | The restart worked. |
| **Busy** | Work started in the gateway after the check, so LeapMux did not restart it. Try again later. |
| **Skipped** | The gateway changed after the check, or the check was too old. Start the restart again. |
| **Refused** | LeapMux did not restart this gateway. The text below the result gives the reason. |
| **Unconfirmed** | LeapMux does not know the result, because the connection ended or no new gateway answered in time. Check the machine first, because the restart can still happen. |
| **Not attempted** | LeapMux stopped after an unconfirmed result, or the check was too old. Start the restart again for this gateway. |

## Related

- [Hermes in LeapMux](/agents/hermes/): the setup, the permissions, and the limits of this agent.
- [Restart, Resume, and Fork](/docs/agents/restart-and-fork/): restart an agent that has a program of its own.
- [Your Machines (Workers)](/docs/machines/workers/): restart LeapMux itself on a machine.

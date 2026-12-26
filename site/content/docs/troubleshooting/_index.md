---
title: "Troubleshooting"
description: "Find what you see on the screen, run a check that changes nothing, and go to the page with the fix. Also: where the logs are, and how to report a problem."
type: docs
weight: 10
sidebar:
  open: false
---

Find what you see in one of the tables, and do the check beside it. Then click the symptom to open its fix. No check changes your setup.

## The most frequent problems

You need no `leapmux` command for these checks.

| What you see | Check first |
| --- | --- |
| [The launcher shows "No agents available", or your agent is missing](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) | Open a terminal tab in LeapMux and start your agent there, for example with `claude`. |
| [Your agents stopped when you closed the window](/docs/troubleshooting/desktop-app/#my-agents-stopped-when-i-closed-the-window) | Is **Menu bar icon** (macOS) or **Tray icon** on in **Preferences → Desktop**? |
| [An agent does nothing after you send a message](/docs/troubleshooting/agents-and-terminals/#my-message-waits-and-the-agent-does-nothing) | Look above the composer, the message box of the chat. Does the agent ask you something, or is the queue paused? |
| [A machine has a red dot in the **Workers** section](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline) | Is the machine on, awake, and connected to the network? |
| [LeapMux Desktop does not connect](/docs/troubleshooting/desktop-app/) | Read the message below the **Connect** button. |

## Find the right page

```mermaid
flowchart TD
  Open{"Does LeapMux open?"}
  Open -- "No, the desktop app does not" --> Desktop["LeapMux Desktop"]
  Open -- "No, the web page does not" --> Services["Services and Containers"]
  Open -- "I cannot sign in" --> Auth["Sign-in and Data"]
  Open -- Yes --> Machine{"Is the machine connected?"}
  Machine -- No --> Network["Machines and Network"]
  Machine -- Yes --> What{"What does not work?"}
  What -- "An agent or a terminal" --> Agents["Agents and Terminals"]
  What -- "An artifact or its preview" --> Artifacts["Artifacts"]

  click Desktop "/docs/troubleshooting/desktop-app/"
  click Services "/docs/troubleshooting/services-and-containers/"
  click Auth "/docs/troubleshooting/auth-and-data/"
  click Network "/docs/troubleshooting/workers-and-network/"
  click Agents "/docs/troubleshooting/agents-and-terminals/"
  click Artifacts "/docs/troubleshooting/artifacts/"
```

A green dot in the **Workers** section of the left sidebar means that the machine is connected.

## Know which machine to check

LeapMux has three parts, and they can run on three different computers. A check helps only on the right one.

| Part | Role | Where it runs |
| --- | --- | --- |
| The app | Shows your tabs | The computer or the phone in front of you |
| The Worker | Runs your agents and terminals | The machine that holds your code |
| The Hub | Connects the app with the Workers, and holds your account | A server |

With LeapMux Desktop in solo mode, or with `leapmux up`, all three run on one computer.

If you have the [`leapmux` command](/docs/cli/cli-guide/), start with `leapmux doctor` on the computer in front of you. It checks the Hub, your sign-in, the keys of your machines, and each connected machine. A terminal tab in LeapMux already has the command, except in the `.AppImage` version of LeapMux Desktop.

`leapmux doctor` can print "no local daemon running". This is normal when you use LeapMux Desktop, or when your Hub runs on another computer.

## LeapMux Desktop

Do these checks on the computer that runs the app. [Fix LeapMux Desktop Problems](/docs/troubleshooting/desktop-app/) has all the fixes.

| What you see | Check first |
| --- | --- |
| [The app does not open](/docs/troubleshooting/desktop-app/#leapmux-desktop-does-not-open) | On macOS and Linux, start the app from a terminal, and read its output. |
| [You cannot click **Connect**, and the app asks for Full Disk Access](/docs/troubleshooting/desktop-app/#the-start-screen-asks-for-full-disk-access-macos) | Open System Settings → Privacy & Security → Full Disk Access. Is LeapMux Desktop on? |
| ["the data directory is in use by another instance"](/docs/troubleshooting/desktop-app/#the-start-screen-says-the-data-directory-is-in-use-by-another-instance) | `leapmux daemon solo status` |
| ["cannot reach Hub"](/docs/troubleshooting/desktop-app/#the-start-screen-says-cannot-reach-hub) | Open the same address in a web browser. |
| [The app opens with the wrong Hub](/docs/troubleshooting/desktop-app/#the-app-opens-in-the-wrong-mode-or-with-the-wrong-hub) | On the sign-in page, read the address after "Hub:". |
| [No tray icon on Linux](/docs/troubleshooting/desktop-app/#the-tray-icon-does-not-appear-on-linux) | Read the message below **Tray icon** in **Preferences → Desktop**. |
| [Your own terminal does not find `leapmux`](/docs/troubleshooting/desktop-app/#a-terminal-says-that-leapmux-is-not-found) | On macOS, look at the column **Terminal** in **Preferences → Developer Tools**. Is the switch of this computer on? |

## Agents and terminals

[Fix Agent and Terminal Problems](/docs/troubleshooting/agents-and-terminals/) has all the fixes.

| What you see | Check first | Where |
| --- | --- | --- |
| [An agent is missing from the launcher](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) | `leapmux agent providers --worker name:<worker>` | Any signed-in computer |
| [An agent does not start](/docs/troubleshooting/agents-and-terminals/#the-agent-fails-to-start) | Start the same agent in a terminal tab, and read its error. | The machine of the agent |
| [The first message to ZCode fails](/docs/troubleshooting/agents-and-terminals/#the-first-message-to-zcode-fails) | Open the ZCode desktop app. Are you signed in there? | The machine of the agent |
| [A command or an API key works in your terminal, but not in an agent](/docs/troubleshooting/agents-and-terminals/#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent) | Run the command in a new terminal tab of LeapMux. | The machine of the agent |
| [A tab is gone](/docs/workspace/tabs/#a-tab-is-gone) | Open the arrow menu of the tab bar. Can you click **Reopen Closed Tab**? | The app |
| [A terminal takes no input and shows "Press Enter to restart"](/docs/troubleshooting/agents-and-terminals/#a-terminal-takes-no-input-and-shows-press-enter-to-restart) | The shell ended. Read the lines above the message. | The app |
| [Your shell is missing in the launcher](/docs/troubleshooting/agents-and-terminals/#my-shell-does-not-appear-in-the-launcher) | `leapmux terminal shells --worker name:<worker>` | Any signed-in computer |
| [`leapmux` says "no Hub selected"](/docs/troubleshooting/agents-and-terminals/#leapmux-says-no-hub-selected) | `leapmux whoami` | The tab or terminal with the error |
| ["This Worker cannot run a browser"](/docs/self-hosting/worker-browser/) | Read the reason below this message in the tab. | The app |

## Machines and network

[Fix Machine and Network Problems](/docs/troubleshooting/workers-and-network/) has all the fixes.

When a machine is offline, run these checks in this order. Replace `https://hub.example.com` with the address of your Hub.

1. On any signed-in computer, `leapmux worker list` shows which machines the Hub sees.
2. On the machine, `leapmux daemon worker status` shows whether the Worker runs and whether it is registered.
3. On the machine, `leapmux daemon worker logs -n 100` shows why it cannot connect.
4. On the machine, `curl -sI https://hub.example.com/` shows whether the Hub answers at all.

When you added the machine over SSH, run `leapmux ssh list` on a signed-in computer instead of the second and the third check. Then see [A machine does not connect over SSH](/docs/troubleshooting/workers-and-network/#a-machine-does-not-connect-over-ssh).

| What you see | Check first | Where |
| --- | --- | --- |
| [The Hub refuses a registration key](/docs/machines/outbound-worker/#when-registration-fails) | `leapmux admin worker reg-key list` | The computer of an administrator |
| ["Worker public key changed"](/docs/troubleshooting/workers-and-network/#leapmux-says-worker-public-key-changed) | `leapmux worker pins list` | The computer that shows the message |
| ["SSH host key changed"](/docs/machines/ssh-hosts/#ssh-host-key-changed) | `ssh-keygen -l -F <host>` prints the old key. | The computer that opens the SSH connection |
| ["Connection interrupted" at a machine](/docs/troubleshooting/workers-and-network/#a-machine-is-online-but-says-connection-interrupted) | Did this computer sleep, or change its network? | The app |
| [HTTP 401 or 403 in the log of a machine](/docs/troubleshooting/workers-and-network/#http-401-or-http-403) | `leapmux daemon worker status` | The machine |
| [The page loads, but terminals stay empty](/docs/troubleshooting/workers-and-network/#the-page-loads-but-terminals-do-not-connect) | `leapmux daemon hub logs -n 100` | The server |
| [You must sign in again and again behind a proxy](/docs/troubleshooting/workers-and-network/#i-must-sign-in-again-and-again-behind-a-proxy) | `leapmux admin settings get public_url` | The computer of an administrator |
| [All sessions show the address of your proxy](/docs/troubleshooting/workers-and-network/#all-sessions-show-the-address-of-the-proxy) | Look at the trusted proxies in **Preferences → Administration → Network Access**. | The app, as an administrator |

## Sign-in and data

[Fix Sign-in and Data Problems](/docs/troubleshooting/auth-and-data/) has all the fixes.

| What you see | Check first | Where |
| --- | --- | --- |
| [The Hub refuses your password](/docs/troubleshooting/auth-and-data/#the-hub-refuses-my-password) | `leapmux admin user get <user>` | The computer of an administrator |
| [LeapMux asks you to create the first administrator](/docs/troubleshooting/auth-and-data/#leapmux-asks-me-to-create-the-first-administrator) | Is the Hub new? If it is not, the Hub started with an empty data directory. | The server |
| [The sign-in page has no **Sign Up** link](/docs/troubleshooting/auth-and-data/#i-cannot-create-an-account) | `leapmux admin settings get signup_enabled` | The computer of an administrator |
| [You cannot use a passkey](/docs/troubleshooting/auth-and-data/#the-passkey-option-is-missing-or-disabled) | Does the address of the Hub use HTTPS, and does it have a name instead of an IP address? | The app |
| [Your browser does not offer your passkey](/docs/troubleshooting/auth-and-data/#my-browser-does-not-offer-my-passkey) | Is the passkey on this device, or on another one? | The browser |
| [A sign-in provider fails, or its button is missing](/docs/troubleshooting/auth-and-data/#a-sign-in-with-github-google-or-another-provider-fails) | `leapmux admin idp list` | The computer of an administrator |
| [A command or an app reports `permission_denied`](/docs/troubleshooting/auth-and-data/#an-app-or-a-command-has-no-permission) | `leapmux auth status` | The computer that runs the command |
| [An app reports `invalid_grant`](/docs/troubleshooting/auth-and-data/#an-app-lost-its-access-invalid_grant) | `leapmux auth credentials` | Any signed-in computer |
| [Your workspaces are gone after a restart](/docs/troubleshooting/auth-and-data/#my-workspaces-and-accounts-are-gone-after-a-restart) | `leapmux daemon hub status`, or `docker inspect <container>` for the volumes | The server |
| [The Hub does not start after you restored a backup](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore) | `leapmux daemon hub logs -n 100` | The server |
| [Local browser or app storage is corrupted](/docs/troubleshooting/auth-and-data/#local-browser-or-app-storage-is-corrupted) | Open **Menu → Troubleshooting…** and reset local storage. | The app |

## Services and containers

Run these checks on the computer where the service or the container runs. `<mode>` is `solo`, `hub`, `worker`, or `dev`. [Fix Service and Container Problems](/docs/troubleshooting/services-and-containers/) has all the fixes.

| What you see | Check first |
| --- | --- |
| ["Startup wait expired"](/docs/troubleshooting/services-and-containers/#startup-wait-expired) | `leapmux daemon <mode> status` |
| ["Shutdown could not be confirmed."](/docs/troubleshooting/services-and-containers/#shutdown-could-not-be-confirmed) | `leapmux daemon <mode> status` |
| [LeapMux does not run after a reboot or a crash](/docs/troubleshooting/services-and-containers/#leapmux-does-not-run-after-a-reboot-or-a-crash) | `leapmux daemon <mode> status` |
| [The service does not start after you changed your Windows password](/docs/troubleshooting/services-and-containers/#windows-refuses-the-password) | `leapmux daemon <mode> status` |
| ["the data directory … belongs to …"](/docs/troubleshooting/services-and-containers/#the-data-directory--belongs-to-) | `leapmux daemon <mode> status --data-dir <path>` |
| [Port 4327 is in use](/docs/troubleshooting/services-and-containers/#address-already-in-use) | `sudo lsof -nP -iTCP:4327` on macOS and Linux, or `netstat -ano` on Windows |
| [Another computer or a phone cannot open LeapMux](/docs/troubleshooting/services-and-containers/#another-computer-cannot-open-leapmux) | `leapmux daemon <mode> status` shows the address. An address with `127.0.0.1` works only on the same computer. |
| [A container stops immediately, or cannot write its data](/docs/troubleshooting/services-and-containers/#a-container-stops-immediately) | `docker logs <container>` |

## Artifacts

[Fix Artifact Problems](/docs/troubleshooting/artifacts/) has all the fixes.

| What you see | Check first | Where |
| --- | --- | --- |
| [An agent cannot publish an artifact](/docs/troubleshooting/artifacts/#an-agent-or-a-terminal-cannot-publish-an-artifact) | `leapmux whoami` | A terminal tab on the same machine |
| [A CSV or TSV table shows an error](/docs/troubleshooting/artifacts/#a-table-shows-an-error-instead-of-rows) | Read the record number in the message. | The app |
| ["Cannot open the artifact link"](/docs/troubleshooting/artifacts/#a-revision-link-does-not-open) | Are you signed in with the account that made the link? | The app |
| [An HTML preview stays static](/docs/troubleshooting/artifacts/#an-html-preview-stays-static-or-does-not-run) | Read the message above the preview. | The app |

## Ask an agent to find the cause

An agent in LeapMux can run these checks for you. Open an agent on the machine with the problem, and send this prompt. Describe the problem in the last line.

{{< copy-prompt label="Ask your coding agent to diagnose LeapMux" >}}
Read https://leapmux.dev/docs/troubleshooting/index.md and find out why LeapMux does not work as expected. Run only commands that read, and change nothing. Tell me the cause, the evidence, and the fix. The problem is:
{{< /copy-prompt >}}

## Find the logs

| What runs | How to read its log |
| --- | --- |
| LeapMux Desktop | Open the **Menu** button (☰), choose **About LeapMux Desktop…**, and click **Open Log Folder**. [When the app does not open](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is), open the folder yourself. |
| `leapmux up` | `leapmux daemon solo logs` |
| A Worker | `leapmux daemon worker logs` |
| A Hub | `leapmux daemon hub logs` |
| A container | `docker logs <container>` |

Run the command on the computer where that part runs. Add `-n 500` for more lines, or `-f` to see new lines as they arrive. The files of `leapmux up`, a Worker, and a Hub are in `~/.local/state/leapmux/<mode>/logs/`, and on Windows in `%LOCALAPPDATA%\leapmux\state\<mode>\logs`.

When the log of a background service does not explain the problem, let LeapMux write more details. The log of a Worker then also contains the text of your chats and the content of files, so do not publish it. In these steps, `<mode>` is `solo`, `hub`, or `worker`:

1. Let the agents and terminals on that computer finish, because the restart in step 3 stops them. The restart of a Hub stops no agent.
2. Add the line `log_level: debug` to the [config file](/docs/self-hosting/configuration/#set-a-startup-option) `~/.config/leapmux/<mode>/<mode>.yaml`. If the file does not exist, create it.
3. Run `leapmux daemon <mode> restart`.
4. Repeat what you did, and read the log again.
5. Remove the line, and restart again. Otherwise, LeapMux continues to write debug logs.

## Report a problem

[Open an issue on GitHub](https://github.com/leapmux/leapmux/issues) with this information:

1. What you did, what you expected, and what happened instead. Copy the exact message.
2. The version. Run `leapmux version`, or open the **Menu** button (☰) and choose **About LeapMux Desktop…**, or **About…** in a web browser.
3. Your operating system, and how you run LeapMux: LeapMux Desktop, `leapmux up`, a container, or your own Hub.
4. The part of the log from the time of the problem.

Remove passwords, tokens, and private paths first, because everybody can read an issue.

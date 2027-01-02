---
title: "App Authorization"
description: "Register a program that asks people for access to your LeapMux Hub, choose what it may ask for, vouch for it, and retire it when you no longer trust it."
type: docs
weight: 10
---

This page shows an administrator how to register an app for everybody on the Hub, how to limit it, and how to end it. An app is a program that uses the account of a person after that person allows it. The `leapmux` command and LeapMux Desktop work this way too.

- To allow or disconnect an app for your own account, see [Account and Connected Apps](/docs/preferences/account/#connected-apps).
- To write an app, see [Build an App on LeapMux](/docs/guides/build-an-app/).
- To let people sign in with GitHub or a company account, see [Sign-in Providers](/docs/self-hosting/sign-in-providers/).

## Who can register an app

| Registration | Who can create it | Who can see and allow the app |
| --- | --- | --- |
| Private | Everybody, in **Preferences → Apps** | Only the person who registered it |
| Hub-wide | Administrators, in **Preferences → Administration → Hub-Wide Apps** | Everybody on the Hub |

To another person, a private app does not exist. The Hub does not list it, and a link to it shows the same message as an unknown app.

## Register an app for everybody

1. Open **Preferences → Administration → Hub-Wide Apps**, and click **Register a Hub-Wide App**.
2. Enter the name that people see when the app asks for access.
3. Enter the redirect addresses, one on each line. The Hub sends people back only to these addresses. [OAuth API](/docs/reference/oauth-api/#redirect-addresses) has the rules.
4. Choose the type. **Public** is for a program that people install. **Confidential** is for a server that can keep a secret.
5. Choose the permissions that the app may ask for. When a permission includes another one, the form also selects and locks the other one. To remove the other one, first clear the permission that includes it.
6. Click **Register**. For a confidential app, copy the secret now, and click **Done**. The Hub cannot show the secret again.

The app appears in the list with its client ID. Give this ID to the developer. To change the app later, click **Edit** beside it.

The same with a command:

```bash
leapmux admin app register "Release board" \
  --redirect-uri https://board.example.com/callback \
  --scope "workspace:read worker:read" \
  --type confidential
```

{{< screenshot src="preferences-apps" alt="The Apps category of Preferences: an empty list of connected apps, and three built-in apps under App registrations. Each app shows its badges, its client ID, its permissions, and buttons." caption="Each registration shows its permissions and whether an administrator vouches for it." >}}

## Permissions

A permission belongs to the registration and to the consent of each person. The registration is the upper limit. The person sees the permissions that the app asks for, and allows all of them or none.

- **A permission never adds a right.** An app can do only what the person who allows it can do.
- **A smaller limit works immediately.** When you remove a permission from a registration, every existing credential loses it with the next request. When you add it again, the credentials that had it get it back.
- **Permissions that start with `admin:` need an administrator** on both sides: one who registers the app, and one who allows it.
- **An app cannot do some actions with any permission.** [What an app can never do](/docs/security/authentication/#what-an-app-can-never-do) lists them.

This table shows the text that a person reads when the app asks for access. Most of these permissions act on a Worker, through the encrypted channel. [Build an App on LeapMux](/docs/guides/build-an-app/#what-works-over-https) shows which ones an app can use with a normal HTTPS request.

| Permission | Text on the consent page | Includes |
| --- | --- | --- |
| `account:read` | Read your profile: your username, your email address and whether you are an administrator. | |
| `account:write` | Change your profile and your account settings, including your password. | `account:read` |
| `workspace:read` | Read your workspaces, your tabs and your layout. | `worker:read` |
| `workspace:write` | Create, rename, move and close your workspaces and tabs. Closing a tab stops its agent or terminal. | `workspace:read` |
| `worker:read` | List your workers with their system information and their SSH machines, and connect to one. | |
| `worker:admin` | Rename and deregister your workers, and manage the keys that let a machine join. | `worker:read` |
| `worker:setup` | Inspect and update command-line tools, shell startup files and agent skills on your workers. | `worker:read` |
| `worker:exec` | Run arbitrary commands on your machines without opening a terminal. | `worker:read` |
| `agent:read` | Read your coding-agent sessions, including every message in them. | `worker:read` |
| `agent:write` | Send prompts to your coding agents and answer their permission requests. | `agent:read` |
| `memory:read` | Read the shared memory of your agents, including its instructions and roles. | `worker:read` |
| `memory:write` | Change the shared memory of your agents, including the instructions that every agent follows on all your machines. | `memory:read` |
| `automation:read` | Read your Automations, their events and their runs. | `worker:read` |
| `automation:write` | Create and change Automations. They start agents and run commands on your machines later, also when this app is not connected. | `automation:read`, `worker:exec` |
| `automation:fire` | Start your automations through their Doorbell endpoints. | |
| `automation:deposit` | Send sealed events to your automations. | |
| `artifact:read` | Read your saved artifacts and their revision history. | `worker:read` |
| `artifact:write` | Publish, revise, link, hide, or restore your saved artifacts, and open or close artifact viewer tabs. | `artifact:read` |
| `terminal:read` | Read the output of your terminal sessions. | `worker:read` |
| `terminal:write` | Open and control your terminal sessions, including running arbitrary commands. | `terminal:read`, `worker:exec` |
| `file:read` | Browse and read files on your machines. | `worker:read` |
| `file:write` | Create and replace files on your machines. | `file:read` |
| `git:read` | Read the git state of your repositories: status, branches, diffs and history. | `worker:read` |
| `git:write` | Commit, push, and create or delete branches in your repositories. | `git:read` |
| `tunnel:open` | Open network connections from inside your private network to any address it can reach. | `worker:read` |
| `browser:read` | See the pages in your browser tabs, including their text, screenshots, console messages and network requests. | `worker:read` |
| `browser:write` | Take control of your browser tabs, open pages, click, type, upload files and run scripts in them. | `browser:read` |
| `computer:read` | See your desktop screens, window and accessibility metadata, recordings, and Computer Use audit logs on opted-in Workers. | `worker:read` |
| `computer:write` | Click and type, start programs, and control applications on opted-in Workers. | `computer:read` |
| `computer:admin` | Change Computer Use policy settings, such as mode restrictions and the stop shortcut, within your local opt-in limit. | `computer:write` |
| `admin:read` | Read this hub's administration: every account, setting, worker and credential. | |
| `admin:users` | Administer every account on this hub, including resetting passwords. | `admin:read` |
| `admin:settings` | Change this hub's settings, including its security policy and its sign-in providers. | `admin:read` |
| `admin:workers` | Administer every worker on this hub. | `admin:read` |
| `admin:apps` | Register, edit, vouch, retire and delete the hub's app registrations. | `admin:read` |

`worker:exec`, `terminal:write`, `agent:write`, `automation:write`, `file:write`, `browser:write`, `computer:write`, `computer:admin`, and `worker:setup` let an app act on a machine with the rights of the Worker account. `file:write` is one of them, because an app can write a file that your shell runs. `automation:write` can also start agents and run commands after the app disconnects. `computer:read`, `computer:write`, and `computer:admin` are never included in the default permission set and require explicit local opt-in on the Worker machine. For an app that only runs commands, choose `worker:exec`, because it gives no access to terminals. `memory:write` runs nothing itself, but your agents follow the instructions that such an app writes.

Two actions in a [browser tab](/docs/cli/agent-browser/) need a second permission: `file:read` to upload a file of the Worker, and `tunnel:open` to use the network of another Worker.

## Vouch for an app

{{< screenshot src="oauth-consent" alt="The page Authorize an unverified app? for an app with the name Deploy Bot. It shows a red warning, the account, the address to which the app returns, and a list of permissions with check marks. The buttons are Deny and Allow." caption="What a person sees when nobody vouched for the app." >}}

Each new registration is unverified. The consent page then shows a warning, and it does not show the icon of the app. When you know who runs the app and what it does, click **Vouch** beside it, or run:

```bash
leapmux admin app verify <client-id>
```

The warning goes away, and the list of apps shows who vouched. To take it back, click **Withdraw Vouch**, or run `leapmux admin app unverify <client-id>`.

## Let an app ask for elevation

A sensitive action needs [elevation](/docs/security/authentication/#why-leapmux-asks-for-your-password-again): a person proves the identity again in a browser. By default, a new app cannot ask for this. If a trusted app needs it, click **Allow Step-Up**, or run:

```bash
leapmux admin app allow-elevation <client-id>
```

{{< callout type="warning" >}}
After a person confirms, the app can use all of its permissions for sensitive actions for {{< duration elevation-window >}}. Each use extends the time, up to {{< duration elevation-cap >}} in total. Together with `account:write`, this includes a change of the password.
{{< /callout >}}

**Refuse Step-Up**, or `leapmux admin app deny-elevation <client-id>`, takes it back. This also ends a running elevation with the next request of the app.

## End an app

- **Retire** ends the registration and every credential that it has, for every person on the Hub. Use this when you no longer trust an app. It needs no elevation, so you can do it immediately.

  ```bash
  leapmux admin app revoke <client-id>
  ```

- **Delete** removes a registration completely. This works only as a command, and only for an app that never got a credential:

  ```bash
  leapmux admin app delete <client-id>
  ```

You cannot retire, delete, or edit the three built-in apps: the `leapmux` command, LeapMux Desktop, and the app that holds the tokens from `leapmux admin api-token issue`. You can only change whether they may ask for elevation.

## Let apps register themselves

Some programs register themselves with the Hub (RFC 7591). This is off, because everybody who reaches the Hub could then create an app with a name that looks trustworthy. If you need it, turn it on:

```bash
leapmux admin settings set open_app_registration true
```

An app that registers itself is visible to everybody. It starts unverified, it cannot ask for an `admin:` permission, and it cannot ask for elevation until an administrator allows it.

## Solo mode

In solo mode, an app also gets only the permissions that you allow. But a program that runs under your operating system account on the same computer needs no permission. It has [full access](/docs/security/trust-model/#solo-mode).

## Related

- [OAuth API](/docs/reference/oauth-api/) specifies the requests and answers.
- [Sign-in and Elevation](/docs/security/authentication/) explains lifetimes, and [End Access](/docs/security/end-access/) shows how to end access.
- [`leapmux admin app`](/docs/reference/commands/admin/#leapmux-admin-app-register) lists every flag.

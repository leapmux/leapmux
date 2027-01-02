---
title: "Build an App on LeapMux"
description: "Register an app, get a token with a person's permission, and make your first call to a LeapMux Hub with curl. Then see what works over HTTPS and what does not."
type: docs
weight: 8
---

This guide takes you from nothing to one working call: an app that lists the workspaces of a person. It uses only `curl` and `openssl`, so you see each request.

You do not need an app for a script of your own. Use the [`leapmux` command](/docs/cli/cli-guide/) there. You need an app when other people allow your program to use their LeapMux account.

LeapMux has no stable release yet. A new version can change the calls on this page.

## Before you start

- A Hub that you can open in a browser. This can be your own computer: run `leapmux up`, and use `http://localhost:4327` as the address. LeapMux Desktop in solo mode has no such address by default.
- An account on that Hub.
- A shell with `curl` and `openssl`.

## 1. Register the app

1. In LeapMux, open **Preferences → Apps**, and click **Register an App**.
2. Enter a name, such as `My first app`.
3. In the field for redirect addresses, enter `http://127.0.0.1/callback`. Leave out the port: for `127.0.0.1` and `localhost`, LeapMux accepts every port, so your app can use a free one each time it starts. For every other host, the address must match exactly, with its port.
4. Keep the type **Public**, and select the permissions `workspace:read` and `worker:read`.
5. Click **Register**, and confirm your identity if LeapMux asks for it.

The app appears in the list. Below its name, you see the client ID, a long string of letters and digits. Copy it.

## 2. Ask for permission

Replace the first two values, and run this in your shell:

```bash
HUB=https://hub.example.com
CLIENT_ID=<your-client-id>

REDIRECT=http://127.0.0.1:8976/callback
VERIFIER=$(openssl rand -hex 32)
CHALLENGE=$(printf '%s' "$VERIFIER" | openssl dgst -sha256 -binary | openssl base64 -A | tr '+/' '-_' | tr -d '=')
STATE=$(openssl rand -hex 16)

echo "$HUB/oauth/authorize?response_type=code&client_id=$CLIENT_ID&redirect_uri=$REDIRECT&state=$STATE&code_challenge=$CHALLENGE&code_challenge_method=S256"
```

1. Open the printed address in your browser. LeapMux can first ask you to sign in or to confirm your identity. Then it shows the name of your app and marks the two permissions.
2. Click **Allow**.
3. The browser now shows an error, because nothing listens on port 8976. This is correct. A real app listens there. Look at the address field:

   ```text
   http://127.0.0.1:8976/callback?code=2gNL67mf...&state=9f1c...
   ```

4. Copy the text between `code=` and `&state`. You have {{< duration authorization-code-ttl >}} for the next step.

A real app also checks that `state` is equal to the value that it sent.

## 3. Get a token

```bash
CODE=<the-code-that-you-copied>

curl -sS "$HUB/oauth/token" \
  -d grant_type=authorization_code \
  -d client_id="$CLIENT_ID" \
  -d code="$CODE" \
  -d code_verifier="$VERIFIER" \
  -d redirect_uri="$REDIRECT"
```

The answer is JSON. Copy the value of `access_token`. It starts with `lmx_a` and works for {{< duration access-token >}}. `refresh_token` gets you a new one, as [Refresh a token](/docs/reference/oauth-api/#refresh-a-token) describes.

## 4. Make a call

```bash
TOKEN=<your-access-token>

curl -sS "$HUB/leapmux.v1.WorkspaceService/ListWorkspaces" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{}'
```

You see your workspaces that are not archived:

```json
{"workspaces":[{"id":"6Je27Zdn...","createdBy":"UB6oYRKf...","archiveState":"WORKSPACE_ARCHIVE_STATE_ACTIVE","createdAt":"2026-12-22T09:03:14.744Z"}]}
```

The answer has no titles, because [only the Workers keep them](/docs/security/trust-model/#how-leapmux-protects-workspace-titles). A Worker returns them through the encrypted channel, with the method `ListWorkspaceInfo`. The command `leapmux workspace list` does this for you when one of your Workers is online.

Every call has this form ([Connect protocol](https://connectrpc.com/docs/protocol/)):

- **Method:** always `POST`.
- **Path:** `/leapmux.v1.<Service>/<Method>`. The files in [`proto/leapmux/v1`](https://github.com/leapmux/leapmux/tree/main/proto/leapmux/v1) list every service, method, and field.
- **Body:** a JSON object with the fields of the request. Send `{}` when you need none. An empty body is an error.
- **Answer:** a JSON object with names such as `createdAt`. An empty field is missing, so an account without workspaces gives `{}`. A 64-bit number is a string.

You can also generate a typed client from these files with a Connect library for your language.

## What works over HTTPS

The Hub answers only the calls that it can handle itself. Agents, terminals, and files are on a Worker, and a program reaches them only through the end-to-end encrypted channel.

| Permission | Over HTTPS | Through the encrypted channel |
| --- | --- | --- |
| `account:read`, `account:write` | The profile and the preferences of the account | Nothing |
| `workspace:read`, `workspace:write` | Workspaces, the layout, and which tabs exist | The titles of workspaces, notifications, and the status text of a tab |
| `worker:read` | The list of Workers, and which are online | The name and the system of a Worker, and the channel itself |
| `worker:admin` | Registration keys, and the removal of a Worker | A new name, a restart, and machines over SSH |
| `memory:read`, `memory:write` | Nothing | The [shared memory](/docs/workspace/shared-memory/) and the roles |
| `automation:read`, `automation:write` | Nothing | [Automations](/docs/automations/), their events, and their runs |
| `agent:*`, `artifact:*`, `browser:*`, `file:*`, `terminal:*` | Close a tab of this type, together with `workspace:write` and `worker:read` | Everything else |
| `computer:*` | Nothing | Everything |
| `git:*`, `tunnel:open`, `worker:exec`, `worker:setup` | Nothing | Everything |
| `admin:*` | Everything, except [six actions](/docs/security/authentication/#elevation-on-the-command-line) such as creating an account. The user must be an administrator, and most calls need [step-up](/docs/reference/oauth-api/#step-up). | |

LeapMux has no client library for the encrypted channel. For these calls, let your app start the [`leapmux` command](/docs/cli/cli-guide/) with the token of the person. Run this example in a shell outside LeapMux. The first line gives the app a folder for its own settings and its own sign-in:

```bash
export LEAPMUX_CONTROL_CONFIG_DIR="$PWD/leapmux-app"
printf '%s' "$TOKEN" | leapmux auth login --hub "$HUB" --with-token
leapmux worker list
```

You see the Workers of the person. Their names come through the encrypted channel, and `worker:read` allows this. A command such as `leapmux agent list` needs `agent:read` too. The sign-in ends with the access token, so repeat it after each refresh.

[`leapmux rpc`](/docs/reference/commands/auth-and-session/) calls one method of a Worker directly.

## If something goes wrong

| Answer | Reason |
| --- | --- |
| `401` with `unauthenticated` | The token is wrong, or it ended. Refresh it. |
| `403` with `this app was not granted the ... permission` | The user did not allow this permission, or it is not in the registration. Start again at step 2 with the correct permissions. |
| `403` with `this app's authorization does not cover ...` | [No app can do this.](/docs/security/authentication/#what-an-app-can-never-do) |
| `200` with an HTML page | The Hub does not have this method. Check the spelling. For a method of a Worker, use the encrypted channel. |
| `invalid_grant` in step 3 | The code is older than {{< duration authorization-code-ttl >}}, was already used, or belongs to another `VERIFIER`. Start again at step 2. |

## Next steps

- [OAuth API](/docs/reference/oauth-api/) has every request, and the flow for a computer without a browser.
- [App Authorization](/docs/self-hosting/app-authorization/) explains each permission, and how an administrator makes your app available to everybody.
- [Wait for Agents, Terminals, and Events](/docs/cli/waits-and-events/) shows how to wait for an agent with the `leapmux` command.

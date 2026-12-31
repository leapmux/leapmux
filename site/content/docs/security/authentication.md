---
title: "Sign-in and Elevation"
description: "Who can sign in to a LeapMux Hub, why it asks for your password again, which credentials can act as you, and how long each of them lasts."
type: docs
weight: 2
---

This page answers three questions: who can sign in, why LeapMux sometimes asks for your password again, and what can act as you, and for how long.

Did somebody steal a device? Go to [End Access](/docs/security/end-access/).

## Who can sign in

| How LeapMux runs | Who has access |
| --- | --- |
| Solo mode | One account with the name `solo`. Programs of your operating system account need no sign-in. A web browser needs the password. See [Solo mode](/docs/security/trust-model/#solo-mode). |
| A Hub for several people | Everybody who has an account. |

On a new Hub, the first visitor creates the first account, and this account is the administrator. So [create the administrator](/docs/self-hosting/recover/#create-the-first-administrator) before other people can reach the Hub. After that, sign-up is closed. An administrator [creates each account](/docs/self-hosting/admin-cli/#create-an-account), or opens sign-up for everybody.

A person signs in with one of these:

- **A password:** 8 to 128 printable ASCII characters.
- **A passkey:** This works in a web browser, at the address in `public_url`. That address needs a domain name and HTTPS. A Hub without `public_url` accepts passkeys only at `http://localhost`. Passkeys do not work in LeapMux Desktop or in solo mode.
- **A sign-in provider,** such as GitHub or your company account. An administrator [adds the provider](/docs/self-hosting/sign-in-providers/).

When the Hub can send email, a new user must confirm the email address before the account works. Administrators are exempt.

A sign-in ends when nobody uses it for 7 days. The setting `session_duration_seconds` changes this time.

## Why LeapMux asks for your password again

LeapMux asks you to prove your identity again before a sensitive action, although you are signed in. This is **elevation**. It limits what somebody can do with your open browser or a copy of your session cookie. Without a proof, that person cannot change your password or administer the Hub, but can still use your agents, terminals, and files.

One proof is valid for **{{< duration elevation-window >}}**. Each sensitive action extends the time, but never beyond {{< duration elevation-cap >}} after the proof. A sign-in with a password or a passkey counts as a proof for {{< duration fresh-authentication-window >}}.

{{< screenshot src="preferences-admin" alt="The Network Access page under Administration in Preferences. A notice at the top says that the session is verified until a given time, and it has an End Now button." caption="Click End Now when you leave a shared computer." >}}

### What needs elevation

- Changing or setting a password, changing the email address, and unlinking a sign-in provider
- Adding, renaming, and removing a passkey
- Allowing an app to use your account
- Registering a Worker: approving its code, creating a registration key, connecting an SSH machine for the first time, or turning on **Run local Worker on this device**
- Registering an app, editing it, vouching for it, and changing whether it can ask for elevation
- The administration of the Hub, also reading it

Some actions only take access away. They need no elevation, because you must be able to do them fast: **Revoke**, **Disconnect**, and **Retire** for an app, **Sign Out** for a session, **Deny** for the code of a new Worker, and **Deregister…** for a Worker.

### How you prove your identity

| Your account has | You prove your identity with |
| --- | --- |
| A password | The password |
| A passkey | The passkey |
| Only a linked sign-in provider | A new sign-in at that provider |
| None of these | You cannot. Within {{< duration fresh-authentication-window >}} after a sign-in, you can add a first password or passkey if your email address is verified. |

In distributed mode, LeapMux Desktop opens your web browser for this.

A sign-in provider is a weak proof. It shows only that your browser is still signed in there. GitHub, for example, cannot be told to ask for the password again. Add a password or a passkey to get a real second check.

### Elevation on the command line

A command never asks for your password in the terminal. When it needs elevation, it opens your browser, or it prints an address and a short code that you enter in any browser. After you confirm there, the command continues.

- **A credential cannot confirm itself.** Only a signed-in browser can confirm. Somebody who steals the credential file can therefore not start a new elevation, but can use one that is still valid.
- **A script has nobody who confirms.** A command that needs elevation fails at once when it runs without a terminal. Plan jobs so that they need no elevation.
- **A tab in LeapMux never gets elevation.** The credential of an agent or a terminal cannot be elevated.

Six administrator commands accept only a browser session or a sign-in with `leapmux auth login`, because they create or take over accounts:

- `admin user create`, `reset-password`, `grant-admin`, and `revoke-admin`
- `admin user update` with `--email` or `--email-verified`
- `admin api-token issue`, because a token for an account acts as its owner

The Hub refuses service tokens and other apps there, even with elevation.

## What can act as you, and for how long

| Credential | Who holds it | What it reaches | How long it lasts |
| --- | --- | --- | --- |
| Session | Your browser, or LeapMux Desktop. [**Sessions**](/docs/preferences/account/#sign-out-another-device) shows each one. | Everything in your account | 7 days without use |
| App credential | The `leapmux` command after a sign-in, or a [connected app](/docs/preferences/account/#connected-apps) | The [permissions](/docs/self-hosting/app-authorization/) that you allowed | {{< duration refresh-token digits >}} without use, and at most {{< duration absolute-cap digits >}} |
| Service token | A script. An administrator [issues it](/docs/self-hosting/admin-cli/#issue-a-token-for-a-script) | The permissions that the administrator chose | The time in `--ttl`, at most {{< duration absolute-cap digits >}}. A new password for the account ends it earlier. |
| Delegation token | A Worker, for the `leapmux` command in its agent and terminal tabs | [All Workers and workspaces of the owner](/docs/security/trust-model/#what-an-agent-can-reach), without administration | {{< duration access-token digits >}}. The Worker renews it while one of these tabs is open. |
| Worker credential | A Worker, in `credentials.json` | The connection of that Worker, and new delegation tokens for its owner | Until you deregister the Worker |

An app credential has two secrets. The access token works for {{< duration access-token >}}. The refresh token gets a new one. If somebody uses an old refresh token more than 60 seconds after its replacement, the Hub sees a theft and ends the credential.

Some secrets live only for a short time:

- **The authorization code** of an app works for {{< duration authorization-code-ttl >}}.
- **A device code** works for {{< duration device-code-ttl >}}.
- **The code of a new Worker** works for {{< duration registration-code-ttl >}}. It gives no access before you approve it.
- **The registration key** of a Worker works for {{< duration registration-key-ttl >}}.

### What an app can never do

An app gets a part of your own rights. It never gets a right that you do not have. No permission for your account lets an app do these actions:

- Add or remove a passkey
- Change your email address
- Unlink a sign-in provider
- End the access of another app
- See your sessions, or end one. The `leapmux` command is the exception: after `leapmux auth login`, it can do both.

An app with an `admin:` permission acts for an administrator, so it can do more on the Hub. For example, it can retire other apps, delete accounts, or remove a sign-in provider.

Your password is not on this list. An app with the permission `account:write` can change it if its registration allows elevation and you confirm in the browser. When you end the access of the app, the new password stays. Give `account:write` and elevation together only to an app that you trust with your whole account.

The permissions `memory:write` and `automation:write` need the same care. An app with `memory:write` can write the [instructions](/docs/workspace/shared-memory/) that your agents follow on every machine, and an app with `automation:write` can schedule [Automations](/docs/automations/) that run commands and start agents even after the app disconnects.

Automation webhook ingress endpoints accept only OAuth bearer tokens with `automation:fire` (for Doorbell endpoints) or `automation:deposit` (for Sealed Mailbox endpoints) and always refuse browser session cookies. Managing Web Push subscriptions and Messaging channels on a Worker requires a direct owner session with `worker:admin`; agents inside tabs cannot create, modify, or delete notification channels.

When the Hub can send email and your address is verified, it writes to you each time an app gets a credential for your account, and each time a Worker registers. A Worker keeps its access when you change your password, so [deregister](/docs/machines/workers/#remove-a-machine) one that you do not know.

## Protection against guessing

- **Rate limits:** The Hub limits wrong passwords, captchas that reCAPTCHA v3 or Turnstile refuses, failed proofs of identity, changes of the email address, wrong codes of new Workers, and requests without a sign-in. Some limits count by IP address. For IPv6, a limit counts each /64 network as one address. Behind a reverse proxy, set `trusted_proxy_ranges`. Otherwise, the Hub sees one address for all users, and the wrong passwords of one person can lock out everybody.
- **Usernames and email addresses:** A refused sign-in takes the same time, whether or not the username exists. When the Hub can send email, a sign-up with an address that already has an account gives the same answer as a new one, and the Hub writes to the owner of the address. A sign-up still says when a username is taken.
- **Passkeys:** A sign-in with a passkey asks for no username, so a stranger cannot use it to find out which accounts have a passkey. The Hub refuses an unknown passkey, a removed passkey, and the passkey of a deleted account with the same message. Its log has the reason.
- **Captcha:** A captcha protects sign-in, sign-up, and account recovery. The built-in one needs HTTPS, so set `public_url` to the HTTPS address. Without it, the Hub accepts a sign-in without a captcha and writes a warning to its log.

The [Configuration Reference](/docs/self-hosting/configuration-reference/#rate-limits) has the values and the exact rules.

## Checklist for administrators

1. Serve the Hub over HTTPS, and set `public_url`, `secure_cookies`, and `trusted_proxy_ranges`. See [Reverse Proxy](/docs/self-hosting/reverse-proxy/).
2. Create the administrator before other people can reach the Hub.
3. Back up the database and `encryption.key` together, and store the copy encrypted. See [Upgrade, Back Up, and Remove](/docs/self-hosting/upgrade-backup-remove/).
4. Do not save a sign-in with `admin:` permissions under an operating system account that also runs agents.
5. Treat a registration key and the file `credentials.json` of a Worker as passwords.
6. Run each Worker with an account that is not `root` and that cannot use `sudo` without a password. See [What an agent can reach](/docs/security/trust-model/#what-an-agent-can-reach).
7. Show your users how to [check a changed Worker key](/docs/machines/workers/).
8. When a person leaves, run `leapmux admin user delete <user>`. It ends every credential of the user, deregisters every Worker, and deletes the workspaces.

## Related

- [End Access](/docs/security/end-access/) shows how to end each kind of access, and what to do after a theft.
- [Account and Connected Apps](/docs/preferences/account/) shows each step in the app: passkeys, recovery, and app permissions.
- [Trust Model](/docs/security/trust-model/) states what the Hub can see, and what encryption does not protect.
- [Administer a Running Hub](/docs/self-hosting/admin-cli/) has the commands for accounts and tokens.

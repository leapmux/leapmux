---
title: "Fix Sign-in and Data Problems"
description: "Fix a refused password, a passkey that fails, a failed sign-in with a provider, an app that lost its access, lost workspaces, and a Hub that does not start."
type: docs
weight: 4
---

This page helps when you cannot sign in, when an app loses its access, or when data is missing. Some fixes need the administrator of the Hub. The administrator runs `leapmux admin` commands on any computer, as [Administer a Running Hub](/docs/self-hosting/admin-cli/) shows.

## The Hub refuses my password

The message is `invalid credentials`. The Hub does not say whether the username or the password is wrong.

1. Check the username. It has only lowercase letters, digits, and hyphens. If you always signed in with a passkey or a provider, your account can have no password. Sign in the same way as before.
2. If the page shows **Can't sign in?**, click it to [recover your account](/docs/preferences/account/#recover-your-account) by email.
3. Otherwise, ask the administrator for a new password. The administrator runs `leapmux admin user reset-password <user>`. This signs you out everywhere and deletes your passkeys.

If the message is `too many attempts`, wait for the time that it shows.

If no administrator can sign in, use [`leapmux recover reset-password`](/docs/self-hosting/recover/#reset-a-password) on the Hub host. You do not need to stop the Hub.

## After I sign in, the sign-in page appears again

The setting `secure_cookies` is on, but you opened the Hub with `http://`. The browser refuses the cookie. Open the Hub with `https://`. If it has no HTTPS, set up a [reverse proxy](/docs/self-hosting/reverse-proxy/).

## LeapMux asks me to create the first administrator

The page "Welcome to LeapMux" means that the Hub has no account.

- **The Hub is new:** Fill in the form. This account is the administrator, so do it before other people can reach the Hub.
- **The Hub had accounts before:** It started with an empty data directory. Do not create an account. See [My workspaces and accounts are gone after a restart](#my-workspaces-and-accounts-are-gone-after-a-restart).

## I cannot create an account

The sign-in page has no **Sign Up** link, or the page says "Sign-up disabled". Sign-up is off by default. The administrator does one of these:

- Create an account for you: `leapmux admin user create <username>`.
- Open sign-up for everybody: `leapmux admin settings set signup_enabled true`.

## LeapMux shows only "Verify Your Email"

The Hub sends email, so you must confirm your address before you can use LeapMux.

1. Look for the email, also in the spam folder. The code works for 30 minutes and for 5 tries.
2. Enter the code, or click the link in the email.
3. If the email does not arrive, click **Resend Code** after one minute. If it still does not arrive, tell the administrator. The email settings of the Hub can be wrong.

The administrator can also confirm the address: `leapmux admin user update <user> --email-verified true`.

## The passkey option is missing or disabled

| What you see | Reason | Fix |
| --- | --- | --- |
| **Passkey** is disabled and mentions a secure page | The address starts with `http://`. | Open the Hub with `https://`, or at `http://localhost`. |
| **Passkey** is missing, or the message is `origin is not allowed for passkey ceremonies` | You opened the Hub at another address than the one in `public_url`. | Open the Hub at that address. If the setting is wrong, the administrator corrects it: `leapmux admin settings set public_url https://hub.example.com`. |
| **Passkey** is missing, and the address is an IP address | Passkeys need a host name, and `127.0.0.1` is an IP address too. | Give the Hub a host name. On your own computer, use `http://localhost:<port>`. |
| **Passkey** is missing in LeapMux Desktop | The desktop app cannot use passkeys. | Click **Sign In with Your Browser**. |
| **Passkey** is missing in solo mode | Solo mode has only a password. | Use the password. |

## My browser does not offer my passkey

You click **Sign In with Passkey**, but your browser shows no passkey for the Hub, or not the one of your account.

- **The passkey is on another device.** In the window of your browser, choose another device, such as your phone or your security key.
- **The passkey was made on this device or security key.** It can be a passkey that the browser finds only after you enter a username, and LeapMux does not ask for one. [Create it again](#create-a-passkey-again).

If you have no other way to sign in, use **Can't sign in?** on the sign-in page, or ask the administrator to reset your password. Both delete your passkeys.

### Create a passkey again

1. Sign in another way, for example with your password.
2. Open **Preferences → Account**. Under **Passkeys**, click **Remove** beside the old passkey. If it is your only passkey and you have no password, LeapMux asks for a new password here.
3. Click **Add Passkey**, and follow the steps of your browser.

If you skip step 2, LeapMux says "This device or security key already has a passkey for your account".

When LeapMux says "This device or security key cannot create the passkey", the device cannot store a passkey, or it does not ask for a PIN, a fingerprint, or your face. Set a PIN for the security key, or use another device.

## My passkey does not work any more

If the message is `the Hub did not accept this passkey`, try again first. The Hub gives you five minutes to choose the passkey. When the message returns, your account does not have this passkey any more. Delete it in the passkey manager of your browser or your device, so that the browser does not offer it again.

A recovery of the account and a password reset by an administrator delete every passkey. Sign in with the new password, and [add the passkey again](/docs/preferences/account/#add-a-passkey).

If you lost the device with your only passkey, use **Can't sign in?** on the sign-in page, or ask the administrator to reset your password.

## A sign-in with GitHub, Google, or another provider fails

| What you see | Fix |
| --- | --- |
| The button of the provider is missing | The administrator checks `leapmux admin idp list`. The provider can be disabled, or nobody added it. |
| `sign-up is disabled; no existing account linked to this identity` | You have no account that belongs to this identity. The administrator [creates or links one](/docs/self-hosting/sign-in-providers/#if-something-goes-wrong). |
| `invalid or expired signup token` on **Complete Sign Up** | You have five minutes to choose a username. Start again from the sign-in page. |
| `a different browser started this sign-in` | Finish the sign-in in the browser in which you started it. |
| An error page of the provider about the redirect address | The administrator corrects [the callback address](/docs/self-hosting/sign-in-providers/#the-provider-shows-an-error-about-the-redirect-address). |

A restart of the Hub ends every sign-in that is not complete. Start again from the sign-in page.

## LeapMux asks again and again to verify my identity

LeapMux asks before a sensitive action, and one answer is valid for {{< duration elevation-window >}}. If it does not accept any answer, your account has nothing to verify with.

- **"This account has nothing to verify with yet":** Sign out, and sign in again. Within {{< duration fresh-authentication-window >}}, open **Preferences → Account**, and set a password. Your email address must be verified, or your account must have a linked provider.
- **"Your passkey is the only thing this account can verify with":** The page that you opened cannot use passkeys. Follow the table in [The passkey option is missing or disabled](#the-passkey-option-is-missing-or-disabled). A linked provider does not help while you have a passkey.

## `leapmux auth login` opens a page that does not load

The browser on this computer must reach the address that you gave with `--hub`. Open that address in the browser. If it does not load there either, check the address and your VPN.

If the computer has no browser, sign in with a code. You enter the code in a browser on another device:

```bash
leapmux auth login --hub https://hub.example.com --device-code
```

If the printed address of the code page is wrong, for example `http://localhost:4327/oauth/device`, the Hub does not know its public address. The administrator corrects it, and this also helps other apps that cannot find the Hub:

```bash
leapmux admin settings set public_url https://hub.example.com
```

## An app or a command has no permission

The message is `this app was not granted the ... permission`, or `permission_denied`.

**For the `leapmux` command,** sign in again and list every permission that you need. The new sign-in replaces the old one, so also list the ones that you had. `leapmux auth status` shows them.

```bash
leapmux auth login --hub <url> --scope "<permissions>"
```

**For another app,** look at its permissions in **Preferences → Apps → Connected apps**. Then start the sign-in of the app again, and allow the missing permission.

- A permission that starts with `admin:` does nothing for an account that is not an administrator.
- `the application owner disabled identity verification for this credential` means that this app may not do sensitive actions. The owner of the app can [allow it](/docs/self-hosting/app-authorization/#let-an-app-ask-for-elevation). For a Hub-wide app, this is an administrator.
- `this credential cannot verify your identity` means that an app, a token for a script, or a tab may not do this action. Do it in your browser, or in a terminal outside LeapMux after `leapmux auth login`.
- A command in a tab in LeapMux [has fewer permissions](/docs/cli/inside-a-tab/) than the same command in your own terminal.

## An app lost its access (`invalid_grant`)

Allow the app again. The text after `invalid_grant` tells you the reason:

| Text | Reason |
| --- | --- |
| `token revoked` | Somebody disconnected the app, an administrator retired it, the password of the account changed, or the app did not renew its access for {{< duration refresh-token >}}. |
| `refresh reuse detected; token revoked` | Two programs used the same credential, for example a copied credential file. If you did not copy it, somebody else did. Give each computer its own sign-in. |
| `this credential reached its maximum lifetime` | The access is {{< duration absolute-cap >}} old. |
| `code expired or already consumed` | The sign-in took longer than {{< duration authorization-code-ttl >}}, or a program used the code twice. |

## An app cannot register itself (`403`)

`/oauth/register` answers `403` because the Hub does not let programs register themselves. [Register the app yourself](/docs/preferences/account/#register-your-own-app), or ask the administrator to [allow it](/docs/self-hosting/app-authorization/#let-apps-register-themselves).

## My workspaces and accounts are gone after a restart

The Hub started with another data directory, or a container lost its data. The old data often still exists.

1. Stop the Hub, and do not create accounts in the empty Hub.
2. Find the data directory that the Hub uses now. `leapmux daemon hub status` prints commands that contain it after `--data-dir`. For a container, `docker inspect <container>` shows the volumes.
3. Start the Hub with the old directory again: the same `--data-dir`, the same config file, or the same volume.

A container keeps its data only on a volume. [Run in a Container](/docs/self-hosting/containers/) shows which paths need one. Conversations and terminals are on the Worker, so a Worker in a container needs a volume too.

## The Hub does not start after a restore

The log of the Hub shows the reason:

- `encryption key file ... is missing, but the database already contains encrypted data`: The file `encryption.key` is not in its place.
- `verify keyring: ...`: The file `encryption.key` does not belong to this database.
- `another Hub is already running`: The backup is less than 30 seconds old. Wait, and start the Hub again.

For the first two messages, restore the correct key file. The Hub did not change the encrypted data.

1. Take `encryption.key` from the same backup as the database.
2. Put it into the data directory of the Hub, or at the path in `encryption_key_path`. For solo mode, this is the directory `hub/` inside the data directory.
3. Start the Hub.

**If no copy of the key exists,** nobody can read the encrypted data in this database, and the Hub does not start with it. Move the old database away, and start the Hub with an empty one. Create the accounts again. For each Worker, stop it, delete `credentials.json` in its data directory, and [register it again](/docs/machines/outbound-worker/). The old workspaces and tabs do not come back, and neither does the shared memory of the old accounts. A user who has [an exported file of the memory](/docs/workspace/shared-memory/#keep-a-backup) can import it.

## Local browser or app storage is corrupted

When local IndexedDB storage is corrupted, preferences on this device, drafts, or cached content can stop loading. Your Hub workspaces, running agents, and terminals stay intact.

This deletes local-only data for every account in this browser or LeapMux Desktop, including unsent message drafts, draft tabs, closed-tab history, this-device preference overrides, sidebar layout, and cross-Worker usage links. The title of a new workspace also goes when no Worker has it yet. LeapMux reads the other titles from your Workers again.

1. Open the **Menu** button (☰) and choose **Troubleshooting…** (on macOS in LeapMux Desktop, you can also open **LeapMux Desktop → Troubleshooting…**).
2. Leave **Also delete trusted Worker keys** unchecked unless trusted Worker key storage itself is damaged. Checking it erases trusted Worker keys so LeapMux trusts each Worker again on first contact.
3. Click **Reset Local Storage**, and click again to confirm.

LeapMux deletes its local IndexedDB databases and reloads the window. If another tab or window blocks the deletion, close the other LeapMux tabs and try again.

## Related

- [Account and Connected Apps](/docs/preferences/account/) shows the normal way for each of these tasks.
- [Recover Access](/docs/self-hosting/recover/) works without a sign-in.
- [Encryption and Data](/docs/security/encryption-and-data/) explains `encryption.key`.
- [Troubleshooting](/docs/troubleshooting/) has the other symptoms, and shows how to report a problem.

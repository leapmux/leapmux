---
title: "End Access"
description: "What to do when a device with LeapMux is stolen, and how to end the access of an app, a browser, a Worker, a user, or every credential of the Hub."
type: docs
weight: 3
---

This page shows what to do when a device is stolen, and how to end any other access to your account or to a Hub.

## A device was stolen

{{< tip-of-the-day >}}
Did you lose a device? Remove its passkey, deregister its machine under Workers, and then change your password, in this order.
{{< /tip-of-the-day >}}

Do these steps on another device, in this order. If the device used LeapMux only in solo mode, its Hub was on the device too, and only step 5 helps.

1. **Remove the passkey of the device.** Open **Preferences → Account**. Under **Passkeys**, click **Remove** beside the passkey. Do this first, because a passkey still works after a change of the password. If it is your only passkey and you have no password, LeapMux asks for a new password here.
2. **Deregister the Worker of the device,** if it ran one. In the **Workers** section of the sidebar, open the menu of the machine and choose **Deregister…**. Without this step, somebody with the files of the device can still get credentials that act for you. If you have another Worker, the app creates a [new title key](/docs/self-hosting/managing-workers/#remove-a-worker) after this step, so the device cannot read the workspace titles that you write from then on. Without another Worker, the old title key stays in use until you add one. After the app creates the new key, download your Recovery Key again, as [Save your Recovery Key](/docs/preferences/account/#save-your-recovery-key) shows.
3. **Change your password.** Under **Password**, enter a new one, and click **Change Password**. This ends every other session, every app credential, and every service token, also those that the thief created in the meantime.
4. **Check your account.** Make sure that the email address, the passkeys, and the linked accounts are yours, that **Sessions** shows only the session with the mark **This session**, and that you know every machine under **Workers**.
5. **End the access that LeapMux does not control.** The device also held the sign-in of your coding agents, SSH keys, and Git tokens. Revoke each of them at its provider, and remove the SSH key of the device from your other machines.

**If you cannot sign in,** or if LeapMux accepts no proof of your identity, [recover your account](/docs/preferences/account/) with the link **Can't sign in?** on the sign-in page. The link exists only when the Hub can send email. A recovery does steps 1 and 3 together. Do step 2 after it.

**An administrator** can also do steps 1 to 3 for you:

```bash
leapmux admin worker list --user alice
leapmux admin worker deregister <worker>
leapmux admin user reset-password alice
```

`reset-password` asks for a new password, deletes every passkey, and ends every session, app credential, service token, and delegation token of the user. `admin worker deregister` cannot replace the [title key](/docs/self-hosting/managing-workers/#remove-a-worker) of the user. If the user has another Worker, the app replaces the key when the user opens the app the next time.

The disk of a stolen Worker holds conversations and terminal output without encryption. Use the disk encryption of the operating system on every Worker.

## End one kind of access

| What you want to end | In the app | With a command |
| --- | --- | --- |
| One app on one computer, or one service token | **Preferences → Apps → Revoke** | For the `leapmux` command: `leapmux auth logout` on that computer |
| One app everywhere | **Preferences → Apps → Disconnect** | |
| One of your browsers, or LeapMux Desktop on one computer | **Preferences → Account → Sessions → Sign Out** | `leapmux auth revoke-session <session>` |
| All your other browsers and desktop apps | **Preferences → Account → Sessions → Sign Out All Others** | |
| All your browsers and apps, except the one that you use now | **Preferences → Account → Change Password** | `leapmux auth change-password` |
| One Worker | **Deregister…** in the menu of the machine | `leapmux worker deregister <worker>` |
| One browser of another user | | `leapmux admin session revoke <session>` |
| All browsers and apps of a user | | `leapmux admin session revoke-user <user>` |
| All browsers, apps, and passkeys of a user | | `leapmux admin user reset-password <user>` |
| Every credential on the Hub | | [Rotate the pepper](/docs/security/encryption-and-data/#end-every-credential-at-once) |

The end is immediate. The Hub also closes every open connection of that credential, so an app cannot continue to read through a channel that it opened before. A change that `leapmux recover` makes reaches a running Hub within a few seconds.

- **A new password** does not remove your passkeys. It also does not end a Worker, which has a credential of its own.
- **The removal of a passkey** does not end a sign-in that this passkey already made. End it under **Sessions**.
- **The end of a session** does not remove the password or the passkey that made it. Somebody who has one of them can sign in again, so it is not enough after a theft.

## Related

- [Sign-in and Elevation](/docs/security/authentication/) explains each credential, and how long it lasts by itself.
- [Account and Connected Apps](/docs/preferences/account/) shows the passkeys, the password, and the apps in the app.
- [Administer a Running Hub](/docs/self-hosting/admin-cli/) has the commands for users and tokens.

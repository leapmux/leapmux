---
title: "Account and Connected Apps"
description: "Sign in to LeapMux, add a passkey, change your password or email, recover a lost account, and control which apps can use your account."
type: docs
weight: 3
---

This page shows how to sign in, how to protect and recover your account, and how to control the apps that can use it.

An account is private. Nobody else can open your workspaces, agents, or terminals, and you cannot share them with another account.

## Which account you use

| How you run LeapMux | Your account | Sign-in |
| --- | --- | --- |
| LeapMux Desktop in solo mode | `solo`, which exists from the start | You do not sign in. |
| A browser with `leapmux up` | `solo`, which exists from the start | You choose the password on the first visit. |
| A Hub that somebody runs for a team | Your own account | You use a password, a passkey, or a provider such as GitHub. |

A Hub is the server that connects your browsers with your machines.

In solo mode, **Preferences → Account** shows only **Password**, **Recovery Key**, and **Sessions**. The sections about email, passkeys, and the recovery of an account on this page apply to a Hub for a team. If you forget the password of the `solo` account, see [Recover Access](/docs/self-hosting/recover/).

## Sign in

{{< screenshot src="login-page" alt="The sign-in page with the choice between Password and Passkey, the Username field, the Password field, and the sign-in button" caption="The sign-in page of a Hub." >}}

1. Open the address of your Hub.
2. Choose **Password** or **Passkey**. When your Hub offers a provider, such as GitHub or Google, you can use its button at the top instead.
3. With a password, enter your username and your password, and click **Sign In**. With a passkey, click **Sign In with Passkey**, and choose the passkey in your browser. You need no username for this, because a passkey belongs to one account.

In LeapMux Desktop, click **Sign In with Your Browser**. Your web browser opens for the sign-in, and then you return to the app.

You stay signed in as long as you use LeapMux at least once in 7 days. The administrator of the Hub can change this time. You can also [sign out another device](#sign-out-another-device).

To sign out, open the **Menu** button (☰) and choose **Log Out…**. LeapMux asks whether to [delete your data from this browser](/docs/security/encryption-and-data/#delete-the-data-when-you-log-out) too, which is useful on a shared computer. An unsent message exists only in this browser, so the deletion loses it.

### Create an account

The link **Sign Up** appears on the sign-in page only when the administrator allows it. Otherwise, ask the administrator for an account.

- **Username:** 1 to 32 characters. Use `a` to `z`, `0` to `9`, and single hyphens between them. The names `solo` and `admin` are reserved.
- **Password:** 8 to 128 characters. Spaces are allowed, so a sentence works well. Letters outside ASCII, such as `é`, are not allowed.

When the Hub can send email, it sends you a code of 6 characters. Enter the code, or click the link in the email. Until then, you cannot use LeapMux. The code works for 30 minutes and allows 5 wrong tries. To get a new one, click **Resend Code** after one minute.

## Add a passkey

{{< tip-of-the-day >}}
Add a passkey on a second device too, such as your phone. You can then still sign in when you lose the first one.
{{< /tip-of-the-day >}}

A passkey lets you sign in with your fingerprint, your face, or a security key instead of a password.

1. Open **Preferences → Account** in your web browser.
2. Under **Passkeys**, click **Add Passkey**.
3. Give the passkey a name, such as `Work laptop`, and click **Continue**.
4. Follow the steps of your browser. The new passkey then appears in the list.

When you sign in, your browser shows the username beside each passkey. If it does not offer your passkey, see [My browser does not offer my passkey](/docs/troubleshooting/auth-and-data/#my-browser-does-not-offer-my-passkey).

Passkeys work only in a web browser, and only when the address of the Hub has a name and uses HTTPS. An address such as `https://192.168.1.20` cannot use passkeys. `http://localhost` can. In LeapMux Desktop, click **Open in Browser** to continue in your browser.

**Disable Passkey Sign-In** removes all your passkeys. When you remove your last passkey and have no password, LeapMux asks you to set a password first.

## Change your password, email, or name

{{< tip-of-the-day >}}
Changing your password signs out all your other browsers and ends the access of every connected app.
{{< /tip-of-the-day >}}

{{< screenshot src="preferences-account" alt="The Account category of Preferences. A notice at the top says that the session is verified and has an End Now button. Below it are the Profile and Email sections." caption="Preferences → Account on a Hub with sign-in." >}}

Open **Preferences → Account**.

- **Profile:** change your username or your display name, and click **Save Profile**.
- **Email:** enter the new address and click **Change Email**. When the Hub can send email, your old address stays until you confirm the new one. The address of an administrator changes at once, so [confirm it](#confirm-your-email-address) afterwards.
- **Password:** enter the new password and click **Change Password**. If your account has no password yet, the button is **Set Password**. This browser stays signed in. All your other browsers and desktop apps are signed out, and every connected app must ask for access again.
- **Linked accounts:** see the providers that you sign in with, and click **Unlink** to remove one. You cannot remove your only way to sign in, so set a password first. You cannot add a provider here.

LeapMux asks you to confirm your identity before a sensitive change. It does not ask again for {{< duration elevation-window >}}. Click **End Now** at the top of the page to end this time early, for example on a shared computer. [Sign-in and Elevation](/docs/security/authentication/) has the exact rules.

### Confirm your email address

You can recover your account only through a confirmed address. **Preferences → Account** shows `verified` or `unverified` beside your address. When it shows `unverified` and the Hub can send email, confirm the address:

1. In LeapMux Desktop, click **Open in Browser** below the address. In a web browser, continue with step 2.
2. Click **Resend Code**. The Hub sends a code to the address.
3. If you see **Enter the Code**, click it. Then enter the code, and click **Verify**.

## Save your Recovery Key

{{< tip-of-the-day >}}
Open Preferences → Account and click Download Recovery Key. The file opens the titles of your workspaces when no other device and no Worker can.
{{< /tip-of-the-day >}}

Your devices encrypt the titles of your workspaces, and the Hub stores only the encrypted titles. When you sign in on a new device, that device gets the title key, which opens the titles, from one of your Workers. The Recovery Key is a copy of the title key for the case that no Worker is available.

1. Open **Preferences → Account**.
2. Under **Recovery Key**, click **Download Recovery Key**. Your browser saves the file `leapmux-recovery-key.txt`.
3. Keep the file in a safe place, for example in a password manager. LeapMux cannot restore it.

The Recovery Key opens only the titles. It is not a password, so nobody can sign in with it, and it does not [recover your account](#recover-your-account). But whoever has the file and the data of the Hub can read your titles.

**Download Recovery Key** is off until your account has a workspace. It is also off on a device that does not have the current title key.

When you remove a Worker and another Worker remains, one of your devices creates a [new title key](/docs/self-hosting/managing-workers/#remove-a-worker), so that the removed Worker cannot read new titles. The browser with which you downloaded the Recovery Key then shows a notice above the buttons. Download the Recovery Key again, and delete the old file.

### A device cannot read the titles

When a device does not have the title key, the sidebar shows **Locked workspace** in place of a title, and a notice above the list. You can still open these workspaces and use their tabs. You cannot create or rename a workspace on this device.

- **Start one of your Workers.** The device gets the title key from it, and the titles appear.
- **No Worker can start:** Click **Import Recovery Key…** in the notice. Copy the whole line of your file into the box, and click **Import**.
- **You lost the Recovery Key also:** Click **Start Over…**. LeapMux creates a new title key, and you can create and rename workspaces again.

{{< callout type="warning" >}}
After **Start Over**, you cannot read the titles of your existing workspaces, unless a Worker that still has the old title key connects again. The workspaces and their tabs stay, and you can rename them.
{{< /callout >}}

The notice can also say that your device has an older key. Another device then created a new title key, for example after you removed a Worker, or you imported an old Recovery Key. Start a Worker, or import your current Recovery Key.

On the command line, `leapmux workspace recovery-key export --output <file>` writes the Recovery Key to a file, and `leapmux workspace recovery-key import <file>` reads it. `leapmux workspace recovery-key start-over --yes` does the same as **Start Over…**.

## Sign out another device

{{< tip-of-the-day >}}
Did you forget to sign out on another computer? Open Preferences → Account → Sessions and click Sign Out there.
{{< /tip-of-the-day >}}

Open **Preferences → Account**. **Sessions** shows each browser and each LeapMux Desktop that is signed in to your account. For each one you see when it was used last, when it signed in, when it ends if you do not use it again, and the address from which it signed in. The mark **This session** shows the one that you use now.

- **Sign Out** ends one session.
- **Sign Out All Others** ends every session except your own. Your connected apps keep their access.

After you confirm, the session ends immediately. LeapMux does not ask for your password here. Agents on your other machines keep running. On the command line, `leapmux auth sessions` shows the list, and `leapmux auth revoke-session <session>` ends one session.

Somebody who has your password, or a passkey on that device, can sign in again. If a device was stolen, follow the steps in [End Access](/docs/security/end-access/).

In solo mode, the list shows the browsers and phones that signed in over the network. LeapMux Desktop on the same computer is not in the list, because it needs no sign-in.

## Recover your account

{{< tip-of-the-day >}}
Confirm your email address in Preferences → Account now. Without a confirmed address, you cannot recover your account by yourself.
{{< /tip-of-the-day >}}

You can recover your account after you lose your password, your passkey, or your provider. The Hub must be able to send email, and your account needs an address with the mark `verified` in **Preferences → Account**. If the mark is `unverified`, [confirm the address](#confirm-your-email-address) now.

{{< callout type="warning" >}}
A recovery removes all your passkeys, signs out all your browsers, and ends the access of every connected app. If you choose a new passkey instead of a new password, it also removes your old password. Linked providers stay.
{{< /callout >}}

1. On the sign-in page, click **Can't sign in?**.
2. Enter your email address or your username, and click **Send Recovery Link**.
3. Open the link in the email within one hour. The link works once.
4. Set a new password, or add a new passkey.

The page shows the same message when no account matches, so check the spelling if no email arrives. When the link **Can't sign in?** does not exist, or your address has no confirmation, ask the administrator to reset your password.

## Connected apps

A connected app is a program that can use your account without your password, such as the `leapmux` command after `leapmux auth login`. An app gets only the permissions that you allow, also in solo mode. LeapMux Desktop is not a connected app, because it signs in as a browser does.

### Decide whether to allow an app

{{< screenshot src="oauth-consent" alt="The page Authorize an unverified app? for an app with the name Deploy Bot. It shows a red warning, the account, the address to which the app returns, and a list of permissions with check marks. The buttons are Deny and Allow." caption="The marked permissions are the ones that the app asks for." >}}

When a program asks for access, your Hub shows this page in the browser. Check three things before you click **Allow**. When the program gives you a code to type, the page has the title "Authorize an app", and the button is **Authorize**.

1. **Did you start this yourself?** If not, click **Deny**. The title "Authorize an unverified app?" means that no administrator has checked the app.
2. **Is the account yours?** Also check that you know the address to which the app returns.
3. **Does the app need these permissions?** The ones in this table give an app control over your machines.

| Permission | What the app can do |
| --- | --- |
| `terminal:write` | Open terminals and run any command. It includes `terminal:read` and `worker:exec`. |
| `worker:exec` | Run any program without a terminal. |
| `agent:write` | Send prompts to your agents, and answer their approval prompts. An agent can then run commands for the app. |
| `file:write` | Create and replace files. It includes `file:read`. |
| `browser:write` | Act in your browser tabs, and take control of them. |
| `tunnel:open` | Reach any service in the network of your machine. |

An app with `account:write` can change your profile and your account settings. It can also change your password, but only when you confirm this in the browser. See [What an app can never do](/docs/security/authentication/#what-an-app-can-never-do).

The permissions that start with `admin:` control the whole Hub. Only an administrator can allow them.

When your email address is confirmed, the Hub sends you an email each time an app gets access.

### End the access of an app

{{< tip-of-the-day >}}
Do you not use an app any more? Open Preferences → Apps and click Disconnect. Its access ends immediately on every machine.
{{< /tip-of-the-day >}}

Open **Preferences → Apps**. **Connected apps** shows each app, and below it the machines where the app runs. For each machine you see a name, the permissions, the last use, and the date when you added it. The `leapmux` command uses the operating system as the name, unless you ran `leapmux auth login` with `--device-name`. When two machines have the same name, the dates tell them apart.

- **Revoke** ends the access from one machine. The app keeps working on your other machines.
- **Disconnect** ends the access of the app from every machine.

A dialog asks if you are sure, and then the access ends immediately. LeapMux does not ask for your password here. `leapmux auth credentials` shows the same list in a terminal.

If you lost a device, this is not enough, because its browser [stays signed in](#sign-out-another-device). [End Access](/docs/security/end-access/) has the steps for a stolen device.

### Register your own app

You register an app when you write a program that asks people for access to their LeapMux account. A script of your own needs no registration: use the `leapmux` command.

{{< screenshot src="preferences-apps" alt="The Apps category of Preferences with an empty list of connected apps, and three built-in apps with their permissions under App registrations" caption="Preferences → Apps, as an administrator sees it." >}}

1. Open **Preferences → Apps**.
2. Under **App registrations**, click **Register an App**.
3. Enter a name, the exact addresses to which the app may return, and the permissions that it may ask for. When one permission includes another one, the form selects both.
4. Choose the type of the app. **Public** is for a program that people install. **Confidential** is for a server that can keep a secret.
5. Click **Register**. For a confidential app, copy the secret now. The Hub cannot show it again.

Only you can see and use the app. An administrator can register an app for everybody on the Hub.

You can edit the permissions later. LeapMux takes away a removed permission immediately, and it asks each user again before it gives a new one. **Retire** ends the app and all access that it has.

[Build an App on LeapMux](/docs/guides/build-an-app/) continues with the first call to the Hub.

## Related

- [Use the Command Line](/docs/cli/cli-guide/) shows how to sign in from a terminal.
- [Sign-in and Elevation](/docs/security/authentication/) explains how long a sign-in lasts.
- [App Authorization](/docs/self-hosting/app-authorization/) explains the rules for apps to administrators.

---
title: "Settings & Preferences"
description: "Configure LeapMux in the Preferences dialog: account, apps, themes, fonts, notifications, chat, terminal, desktop app behavior, files, shortcuts, and device overrides."
type: docs
weight: 15
---

All personal and device preferences live in the searchable **Preferences** dialog. Open it from the avatar menu (**Preferences...**), the macOS desktop menu bar, or by pressing `⌘,` / `Ctrl+,`. Press `Esc` or click outside the modal to close it.

## Navigating and scope tiers

{{< tip-of-the-day >}}
Press `/` inside Preferences ([[cmd:app.openPreferences]]) to search settings, and use scope chips to override per device.
{{< /tip-of-the-day >}}

{{< screenshot src="preferences-dialog" alt="LeapMux Preferences dialog showing category navigation, search box, Appearance theme and diff controls, and Account default scope chips" caption="The Preferences dialog organizes every user and device setting with live search and Account vs. This device scope chips." >}}

Press `/` anywhere in the dialog to focus **Search settings** and filter every category at once (`Esc` clears the search before closing the dialog).

Settings resolve in two tiers:

```text
This device override (if set)  →  Account default  →  Built-in default
```

- **Account** — stored on the Hub and synced to every browser and desktop app where you sign in. Different settings edited on two devices merge independently without overwriting each other.
- **This device** — overrides a dual-tier setting in the current browser or desktop install only. Click the row's scope chip to switch between **Use account default** and **Override on this device**. Overridden rows display **Overridden on this device** with a **Reset** action that returns immediately to the synced account default. Account updates synced from another device leave an active local override intact until you reset it. Clearing browser site data removes local overrides while keeping your account defaults intact.

{{< callout type="info" >}}
**Hub administrators** also see an **ADMINISTRATION** section below the user categories (**General**, **Sign-up & Access**, **Network access**, **Email (SMTP)**, **Hub-wide Apps**, **Bot Protection**, **Rate Limits**, **Limits & Timeouts**, and **Advanced**). For all instance-level Hub settings, see [Configuration Guide](/docs/admin/configuration/) and [Configuration Reference](/docs/admin/configuration-reference/).
{{< /callout >}}

## Account and Apps

- **Account** — manages your username and display name (**Profile**), **Email**, **Password**, **Passkeys**, and **Linked accounts** (OAuth/OIDC). Solo mode hides every row except **Password**. Email, password, passkeys, and unlinking providers require a verified session.
- **Apps** — displays **Connected apps** (authorized CLIs and integrations, with one-click **Revoke** or **Disconnect**) and **App registrations** (private OAuth apps you register for your own scripts and tools).

{{< screenshot src="preferences-apps" alt="LeapMux Preferences Apps panel showing Connected apps and App registrations with verified badges, permission scope chips, and management actions" caption="Manage Connected apps and private App registrations under Preferences → Apps." >}}

See [Accounts & Connected Apps](/docs/using/accounts-and-apps/) for the full walkthrough of both categories.

## Appearance

{{< tip-of-the-day >}}
Customize your UI, terminal, and syntax themes independently in Preferences → Appearance.
{{< /tip-of-the-day >}}

Every row in **Appearance** is dual-tier (account default with optional per-device override):

- **Theme** — picks a color palette (LeapMux's default or ten adapted community palettes, some with multiple variants) and light/dark mode (**System**, **Light**, or **Dark**). Built-in default: **Default** at **System**. Pre-login screens always use the default palette following your OS mode until you sign in.
- **Terminal theme** — defaults to **Default (Dimidium)** in **Dark** mode. Pick **Match UI** to follow your app theme automatically, or pick any other palette and mode (all sixteen ANSI colors, background, foreground, cursor, and selection stay coordinated).
- **Syntax theme** — controls code highlighting in chat, diffs, and the file viewer. Defaults to **Match UI** and can be detached independently.
- **Diff view** — sets the default layout for new diffs (**Unified** or **Side by side**; default **Unified**). Individual diffs still keep their own toggle.
- **Custom UI fonts / Custom monospace fonts** — enable an ordered priority list (up to 32 fonts per family; drag handles reorder, double-click edits). Monospace appends LeapMux's bundled **Hack NF** stack (`"Hack NF", Hack, "SF Mono", Consolas, monospace`) as a fallback so Nerd Font icons render by default.

## Notifications

{{< tip-of-the-day >}}
Enable Desktop notifications per device in Preferences → Notifications to see `leapmux notify` and terminal bells.
{{< /tip-of-the-day >}}

- **Turn-end sound** (dual-tier) — plays **Ding dong** (default) or **None** when an agent finishes a non-trivial turn (at most once per minute, on your active client only; see [Workspaces](/docs/using/workspaces/#live-sync-across-devices)).
- **Turn-end volume** (dual-tier) — 0–100% slider (default 100%), hidden when the sound is **None** on both tiers.
- **Desktop notifications** (device-only, default off) — requests browser notification permission to show terminal alerts (OSC 9 / 777 / 99) and `leapmux notify` messages while the window is hidden.

## Chat & Composer

{{< tip-of-the-day >}}
Prefer plain `Enter` to send messages, or want agent thoughts collapsed? Customize both in Preferences → Chat & Composer.
{{< /tip-of-the-day >}}

These settings control chat display and composer behavior. Quick toggles in the tab bar and composer menus update your synced account default unless the setting is overridden on this device.

| Setting | Scope | Default | Also controlled from | What it does |
| --- | --- | --- | --- | --- |
| **Expand agent thoughts** | Dual-tier | On | Tab bar **+** → **Advanced** | Starts agent thinking blocks expanded. |
| **Show hidden messages** | Dual-tier | Off | Tab bar **+** → **Advanced** | Reveals hidden developer/bookkeeping chat rows. |
| **Enter key behavior** | This device | `⌘Enter` / `Ctrl+Enter` sends | Composer **[+]** menu | Switches between `⌘Enter` / `Ctrl+Enter` sends and plain `Enter` sends. |
| **Send and steer** | Dual-tier | On | Composer **[+]** menu | Makes the primary send key also steer a running turn (add Option / Alt for the other action). |
| **Composer status bar** | Dual-tier | On | Composer **[+]** menu | Shows or hides the branch, model, effort, and mode chips below the composer. |

## Developer tools

{{< tip-of-the-day >}}
Click any machine row in Preferences → Developer tools to inspect CLI paths, shell includes, and local skill diffs.
{{< /tip-of-the-day >}}

Open **Developer tools** in Preferences or choose **Developer tools…** from a Worker’s context menu. Desktop includes this computer. Both Desktop and the browser list your Workers.

Turn on **Terminal** for CLI commands and shell completions. Turn on **Coding agents** for bundled Agent Skills. A dot beside **Developer tools** indicates a known issue with an enabled capability. The menu checks existing connections only. Open the panel or select **Refresh** to check the fleet.

Select an issue count to open the relevant section. **Fix** repairs one capability. **Fix All** includes all available repairs across machines. Confirm replacements once. Open **Changes** for the affected files and backup paths.

Turning Terminal off removes the current installation’s startup lines and scripts. If a Nushell or Elvish import remains or LeapMux cannot check it, LeapMux keeps an inactive file so the shell can start. Review imports from older installations yourself. If an editor restores an obsolete import, remove that line or enable Terminal again for the current installation.

If a change fails, LeapMux tries to restore the affected files. If restoration fails, follow the instructions beside the machine. Use **Copy Backup Path** and **Copy Path** to locate the original and the destination.

[Set up developer tools](/docs/using/cli-guide/#set-up-developer-tools) · [Command reference](/docs/reference/commands/devtools/)

## Terminal

{{< tip-of-the-day >}}
Adjust terminal font size and background opacity across tiled tabs, floating windows, and the Quake terminal under Preferences → Terminal.
{{< /tip-of-the-day >}}

| Setting | Scope | Default | What it does |
| --- | --- | --- | --- |
| **Terminal font size** | Dual-tier | 14 px | Changes text size in terminal tabs and the Quake terminal. |
| **Terminal background opacity** | Dual-tier | 0.9 | Background opacity across terminal tabs, floating windows, and the Quake terminal (text stays fully opaque). |
| **Quake terminal position** | Dual-tier | Top | Edge the Quake terminal slides from: **Top**, **Bottom**, **Left**, or **Right**. |
| **Quake terminal size** | Dual-tier | 65% | Share of the center canvas covered by the Quake terminal. |
| **Quake terminal animation** | Dual-tier | 200 ms | Slide duration (disabled automatically when OS reduced motion is active). |
| **Terminal renderer** | This device | Auto | Picks Auto, WebGL, or Canvas rendering (Auto avoids WebGL on Linux desktop). |

## Desktop

On the owning Desktop device, **Stop Worker…** turns off **Run local Worker on this device** for this Hub account after one review. It locks SSH credentials and disconnects bridges. Re-enable it in **Preferences → Desktop** to reuse the registration. Restart Desktop to replace the process that hosts this Worker. The Preferences switch, mode switch and quit prompts remain separate.

{{< tip-of-the-day >}}
Using LeapMux Desktop with a remote Hub? Enable Run local Worker on this device in Preferences → Desktop to run local agents too.
{{< /tip-of-the-day >}}

Shown in **LeapMux Desktop** only (hidden in web browsers). Five rows are dual-tier, one device-local row configures interactive SSH authentication, and Distributed mode adds one device-local row for running a local Worker on your workstation:

- **Run local Worker on this device** *(Distributed mode only, device-local, default **Off**)* — runs an embedded local Worker inside LeapMux Desktop for your signed-in account (stored in a per-Hub, per-user isolated data directory) with SSH gateway support always enabled. Use it to run local coding agents, terminals, and [SSH host](/docs/using/ssh-hosts/) connections from your workstation against a remote Hub. You can also turn it on inline from **Connect SSH host** (when no SSH-capable Worker is online), **Register worker** (via **Use this computer instead? → Run Local Worker** whenever it is disabled), or the **Agent** or **Terminal** launcher (when no Worker is online). Turning it off, signing out, switching modes, or quitting stops the local Worker (with two-click confirmation if agents or terminals are active) and disconnects its bridged SSH hosts. On macOS, Desktop prompts for Full Disk Access if needed to browse protected folders.
- **Interactive SSH authentication** *(device-local, stored in `desktop.json`, default **On**)* — allows LeapMux Desktop's local Worker to prompt for SSH key passphrases, server passwords, PAM `keyboard-interactive` challenges, and FIDO2 security-key touches or PINs on **OpenSSH 8.5 or newer**. Turn it off globally to force `BatchMode=yes` on every SSH host (or restrict individual hosts under **Connect SSH host → Advanced Options**). Includes:
  - **Idle timeout** (`15 min`, `1 hour`, `4 hours` default, or `Until quit`) — expires an unlocked key after inactivity; the idle timer pauses while any active SSH bridge or parked Test session uses that key.
  - **Maximum key lifetime** (`4 hours`, `8 hours`, `12 hours` default, or `Until quit`) — wall-clock limit for unlocked session credentials, enforced across OS sleep.
  - **Lock on sleep or screen lock** (default **Off**) — wipes unlocked in-memory keys and session passwords when the computer sleeps or locks.
  - **Lock Now** and live unlocked counts — immediately clears the in-memory session vault without deleting entries saved in your OS keyring.
  - **Diagnostics** and **Refresh** — shows the detected OpenSSH version (with a warning below OpenSSH 8.5), upstream SSH agent status, and OS keyring availability.
- **Tray icon** (Linux/Windows) / **Menu bar icon** (macOS) — default **Off**. Keeps LeapMux accessible when no window is open. On Linux, requires `libayatana-appindicator3`; if unavailable, closing and minimizing keep standard window behavior.
- **When you close the window** — **Hide to the tray / menu bar** (default) or **Quit LeapMux** (shown when the tray icon is enabled).
- **When you minimize the window** — **Keep in the taskbar / Dock** (default) or **Hide to the tray / menu bar** (shown when the tray icon is enabled).
- **Start at login** — default **Off**. Registers LeapMux with your OS login items.
- **Window at login** — **Show the window** (default) or **Hide the window** (shown when **Start at login** is enabled; applies only to login launches).

{{< callout type="info" >}}
LeapMux Desktop caches tray and login-launch choices locally per OS user so it can apply window state before signing in to your Hub; your account preference remains the source of truth once signed in.
{{< /callout >}}

## Files & Applications

{{< tip-of-the-day >}}
In Desktop solo mode, press [[cmd:app.openInExternalApp]] to open the active tab’s folder in your preferred editor.
{{< /tip-of-the-day >}}

Settings for external editors, downloads, and the directory picker:

| Setting | Scope | Control | Default | What it does |
| --- | --- | --- | --- | --- |
| **Preferred application** (desktop only) | This device | Validated text input (also set from **Open In …**) | Blank (first detected editor) | Accepts a supported editor or file-manager ID (for example, `vscode`) used by `⇧⌘E` / `Ctrl+Shift+E`; leave blank to fall back to the first detected editor. |
| **Reveal after download** (desktop only) | This device | Toggle (also in save dialog) | On | Highlights saved files in Finder, Explorer, or your Linux file manager. |
| **Hidden files in directory picker** | Dual-tier | Toggle (also in directory picker) | On | Lists dotfiles inside the **Working Directory** picker. |

## Usage

Configure the Usage dashboard (`⌘U` / `Ctrl+U`), ambient sidebar quota strip, and per-Worker usage collection:

| Setting | Scope | Control | Default | What it does |
| --- | --- | --- | --- | --- |
| **Sidebar usage strip** | This device | Toggle | On | Shows or hides the ambient quota headroom strip at the bottom of the left sidebar and the collapsed rail pill button. |
| **Quota pace mode** | This device | Choice | Workday (Mon–Fri) | Selects whether quota pace ticks calculate expected burn over Monday–Friday workdays or continuously (24/7). |
| **Redact account identifiers** | This device | Toggle | Off | Masks account emails, organization names, and workspace paths across Usage views and CSV/JSON exports. |

- **Worker history retention & local CLI scanning** — pick a target Worker (or click **Apply to All Online Workers**) to configure how many days of usage history its SQLite store retains (`0` keeps history indefinitely) and toggle read-only incremental scanning of local CLI transcripts per provider.
- **Model pricing overrides** — add, edit, or remove custom USD-per-1M-token rates or catalog aliases for unpriced models. Changes sync across all online Workers and report any offline Workers that were skipped.

## Keyboard Shortcuts and Advanced

{{< screenshot src="preferences-keyboard-shortcuts" alt="LeapMux Preferences Keyboard Shortcuts table showing commands, bindings, and Default or Custom source badges" caption="Remap workspace keybindings under Preferences → Keyboard Shortcuts." >}}

- **Keyboard Shortcuts** — account-synced keybinding editor supporting single shortcuts and two-step chords with conflict detection (up to 200 custom bindings). See [Keyboard Shortcuts](/docs/using/keyboard-shortcuts/).
- **Advanced:**
  - **Debug logging** (dual-tier, default off) — enables verbose client diagnostics in the browser console.
  - **Trusted worker keys** lists this account’s Worker pins. All pins for this account expire together after a year without access to its pin store. Compare the full changed key and its SHA-256 digest with the Worker console before accepting.
  - **Reset all browser overrides** — clears every **This device** override at once (restoring account or built-in defaults) without removing trusted Worker keys.

## Related chapters

- [Accounts & Connected Apps](/docs/using/accounts-and-apps/) — profile, passkeys, recovery, and app authorization.
- [Keyboard Shortcuts](/docs/using/keyboard-shortcuts/) — complete shortcut catalog.
- [Configuration Guide](/docs/admin/configuration/) — Hub administrator settings.
- [Configuration Reference](/docs/admin/configuration-reference/) — flags, environment variables, and Hub setting keys.

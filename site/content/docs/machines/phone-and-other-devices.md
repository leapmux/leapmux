---
title: "Use a Phone or Another Computer"
description: "Open the LeapMux that runs on your computer from a phone, a tablet, or a second computer, over your home network or a private VPN."
type: docs
weight: 6
---

Open the LeapMux that runs on your computer from a phone, a tablet, or a second computer. You see the same workspaces, and you can answer an agent from there.

These steps are for LeapMux on your own computer: LeapMux Desktop in solo mode, or `leapmux up`. If you already use a Hub on a server, open the address of that Hub in the browser of the other device, and sign in.

If `leapmux up` runs on a server, you can open it from your own computer without an additional address. Run `ssh -L 4327:127.0.0.1:4327 <user>@<server>` on your own computer, and open `http://127.0.0.1:4327` there.

{{< video-clip src="phone-agent" alt="Animated walkthrough of LeapMux in a phone browser: an agent asks which jitter strategy to use, the user answers with two taps, and the agent edits the code, builds the module, and ends its answer with a diagram of the backoff" caption="Answer the question of an agent on a phone, and follow its work." >}}

## Before you start

- LeapMux keeps running on your computer, and the computer is awake. See [What Stops and What Keeps Running](/docs/machines/keep-agents-running/).
- Both devices are in the same network. This is your home network, or a private VPN such as Tailscale or WireGuard. With a VPN, the other device can be anywhere.

{{< callout type="warning" >}}
Everybody who signs in to this address can run commands on your computer. The address uses plain HTTP, which does not encrypt your password when you sign in. Do this only in a network that you trust. In every other network, use a private VPN or [HTTPS](#use-https).
{{< /callout >}}

## Make LeapMux reachable

{{< tip-of-the-day >}}
Open LeapMux on your phone: add an address in Preferences → Administration → Network Access, and sign in as `solo`.
{{< /tip-of-the-day >}}

Do these steps on the computer that runs LeapMux.

1. Open **Preferences → Administration → Network Access**. In a web browser, first click **Unlock Administration…** if you see it, and type your password.
2. Under **Additional addresses**, click **+ Add Address**.
3. In the new row, open the menu **All interfaces**, and choose one address of your computer:
   - For your home network, choose the address of your Wi-Fi or Ethernet, for example `192.168.1.20`.
   - For a VPN, choose the address of the VPN, for example `100.101.102.103` for Tailscale. Only the devices in the VPN can then reach LeapMux.
4. Keep the port `4327`.
5. If the panel shows **Sign-in password for the “solo” account**, type a new password twice.
6. Click **Apply**. The address then appears under **TCP listeners**.

**All interfaces** makes LeapMux reachable from every network that the computer joins. Do not choose it on a laptop that you take to other places.

Every web browser asks for this password, also a browser on the computer itself. Only the window of LeapMux Desktop does not ask.

## Open LeapMux on the other device

1. Open the browser of the phone, and type the full address, for example `http://192.168.1.20:4327`. Type `http://` too, because many browsers try HTTPS first.
2. Sign in with the username `solo` and your password.

You see your workspaces. A new tab, a message, or a changed layout appears on both devices immediately.

On a second computer, use the same address in a web browser. You can also use LeapMux Desktop: on the start screen, choose **Distributed**, type the address into **Hub URL**, and click **Connect**. Then sign in with your browser.

## What is different on a phone

LeapMux uses the phone layout when the window is narrower than 768 pixels. Most tablets show the normal layout.

- **One tile at a time:** Splits, grids, and floating windows stay on the computer. Tap the name of the current tab at the top to choose another tab of the same tile.
- **Sidebars:** Swipe right to open the workspaces, where you find the tabs of the other tiles. Swipe left to open the files. The buttons at the top do the same.
- **Menus:** Press and hold a tab or a row to open its menu.
- **Terminal keys:** When the on-screen keyboard is open in a terminal, a bar above it gives you `Esc`, `Tab`, `^C`, one-shot `Ctrl` and `Alt`, arrow keys, and common shell symbols (`|`, `/`, `-`, `~`). Tapping the terminal keeps the keyboard open; tap **Hide Keyboard** at the right edge of the bar to close it.
- **Notifications:** LeapMux sends no push notifications. Open the page to see which agents wait for you.

## Use HTTPS

A private VPN already encrypts the connection, so you need no HTTPS inside it.

For an address with HTTPS, put a web server in front of LeapMux. See [Reverse Proxy](/docs/self-hosting/reverse-proxy/). If you want to reach LeapMux from everywhere, or to share it with other people, [host a Hub](/docs/guides/host-a-hub/) on a server.

## Stop the access

Open **Preferences → Administration → Network Access** again. Click **×** beside the address, and click **Apply**.

## If something goes wrong

- **The phone cannot open the page:** Check that the computer is awake, that both devices are in the same network, and that the address starts with `http://`. A firewall on the computer must allow incoming connections to port `4327`.
- **The address shows "bind failed":** The computer does not have this address any more. Your router can give it a new address at any time. Remove the row, and add the current address. A fixed address in the settings of your router prevents this.
- **The page says "Set a Password to Continue":** The `solo` account has no password yet. Set it immediately, because the first person who opens the page can set it.
- **Copying does not work:** Some browsers allow no access to the clipboard on a page without HTTPS.

## Related

- [What Stops and What Keeps Running](/docs/machines/keep-agents-running/): keep the agents running while you are away.
- [Permissions and Approvals](/docs/agents/permissions/): answer the questions of an agent.
- [Trust Model](/docs/security/trust-model/): who can control LeapMux without entering a password.

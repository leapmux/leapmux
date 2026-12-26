---
title: "Fix Machine and Network Problems"
description: "Fix a machine that shows offline, a Worker that cannot register, an SSH connection that fails, and a Hub that does not work behind a reverse proxy."
type: docs
weight: 3
---

Use this page when LeapMux does not reach one of your machines, or when a Hub does not work behind a reverse proxy. Each section starts with what you see.

Many checks work on one computer only, so each check says where to do it. A Worker is the LeapMux program on the machine that runs your agents. A Hub is the server that connects you with your Workers.

## A machine shows offline

The machine has a red dot in the **Workers** section, or the launcher does not offer it. Its Worker has no connection to the Hub.

The Worker tries again by itself, at least every four minutes. Do not restart it now, because its agents can still work, and a restart ends them. Do these checks in order:

1. **On your computer:** Click **Refresh Status** below the name of the machine. If you have the command line, run `leapmux worker list`. If the dot turns green, or the column `ONLINE` says `true`, the machine is fine.
2. **At the machine:** Check that it is on, awake, and connected to the network.
3. **On the machine:** Run `leapmux daemon worker status`, and read these lines:
   - `Registration: Unregistered`: See [The Worker is unregistered](#the-worker-is-unregistered).
   - `Worker: Stopped` or `Worker: Failed`: Run `leapmux daemon worker start`.
   - `Hub:` shows a wrong address: [Register the Worker again](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub) with the correct one.
   - `Connection: Disconnected`: Read `Last error`, and continue with the next check.
4. **On the machine:** Open the address of the Hub, for example with `curl -sI https://hub.example.com/`. If you get no answer, a firewall, a proxy, or the DNS of the machine blocks the way, or the Hub does not run. The machine needs outgoing connections to the port of the Hub, and no incoming ones.
5. **On the machine:** Run `leapmux daemon worker logs -n 100`, and find the last message in this table.

| The log says | Cause | What to do |
| --- | --- | --- |
| `connection refused`, `no such host`, or a timeout | The machine does not reach the Hub. | Do check 4. If the Hub listens on `127.0.0.1` only, other machines need its [proxy address](/docs/self-hosting/reverse-proxy/). |
| `no such host` or a timeout, on Linux, and the address of the Hub ends in `.local` | On Linux, the `leapmux` command looks for names in `/etc/hosts` and in DNS only. A `.local` name usually comes from mDNS, the name lookup of the local network. The command does not use mDNS. | Add the IP address and the name of the Hub to `/etc/hosts` on the machine, for example `192.168.1.20 nas.local`. |
| `x509: certificate …` | The machine does not trust the certificate of the Hub. | Use a public certificate, or add your own authority to the system of the machine. |
| `HTTP 401` or `HTTP 403` | The Hub does not know the Worker, or a proxy refuses it. | See [HTTP 401 or HTTP 403](#http-401-or-http-403). |
| `HTTP 426 Upgrade Required` | The proxy does not forward WebSocket connections. | Forward them below `/ws/`. See [Reverse Proxy](/docs/self-hosting/reverse-proxy/#what-the-proxy-must-do). |
| `disconnected from hub, reconnecting...` after the same time again and again | The proxy closes quiet connections too early. | Set its timeout to one minute or more. |
| `the hub refused this worker's public keys` | The Hub has other keys for this Worker. | See [The Hub refused the keys](#the-hub-refused-the-keys-of-a-worker). |
| `the hub reports that this worker was deleted` | Somebody removed the Worker. | [Register it again](/docs/machines/outbound-worker/). |

If the log shows no new attempt for more than four minutes, restart the Worker with `leapmux daemon worker restart`. This stops its agents and shells. The agents then start again by themselves.

The checks on the machine are different for two kinds of machines:

- **A machine that LeapMux connects to over SSH:** Go to [A machine does not connect over SSH](#a-machine-does-not-connect-over-ssh).
- **A Worker in a container:** Run `docker logs <container>` in place of `leapmux daemon worker logs`.

### HTTP 401 or HTTP 403

The Worker keeps its registration and tries again. First find out who refuses it.

- **A proxy refuses it:** This is the usual reason for 403. The proxy asks for a sign-in on `/ws/worker`. Turn this off for `/ws/`, because the Worker sends its own token to the Hub.
- **The Hub does not know the token:** After five refusals with 401, the log says so. This has one of these causes:
  - The Worker belongs to another Hub.
  - Somebody removed it more than seven days ago.
  - The database of the Hub was restored from an older backup.
  - An administrator changed the token pepper or replaced `encryption.key`. This affects every Worker of the Hub.

If the Hub does not know the token any more, register the Worker again:

1. **In the app:** If the **Workers** list still shows the machine, choose **Deregister…** in its menu.
2. **On the machine:** Run `leapmux daemon worker stop`.
3. **On the machine:** Delete `credentials.json` in the data directory, `~/.local/share/leapmux/worker` by default.
4. [Register the machine](/docs/machines/outbound-worker/) again.

Do not delete `worker.db`. It holds your workspace titles and the shared memory. When LeapMux asks you in step 1 to accept the removal of the only copy, accept it: the machine brings its copy back after you register it again.

### The Worker is unregistered

`start` or `run` says "the Worker is unregistered". The machine has no registration in the data directory that the command uses.

- If you never registered the machine, [register it](/docs/machines/outbound-worker/).
- If you used `--data-dir` or `--config` with `register`, pass the same flag now.
- If you ran `register` as another account, for example with `sudo`, use that account, or register again as the correct one.

### The Hub refused the keys of a Worker

The Hub saves the keys of a Worker at the registration. If the keys in its file `credentials.json` change later, the Hub refuses the Worker, and the Worker stops.

- **A Worker that you registered:** [Register it again](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub) with the same Hub.
- **The Worker of LeapMux Desktop, `solo`, or `dev`:** Restart LeapMux. It registers a new Worker by itself.

## A machine is online, but says "Connection interrupted"

The Hub sees the machine, but your window lost its own connection to it. This happens after sleep or a change of the network. Click **Retry Connection** below the name of the machine. If this does not help, reload the page. The agents continue to work during this time.

## LeapMux says "Worker public key changed"

The machine shows another key than before. LeapMux sends nothing to it until you decide. Choose **Reject** first. Then run `leapmux daemon worker status` on the machine, and [compare the keys](/docs/machines/workers/#when-the-key-of-a-machine-changed).

## I cannot register a Worker

Read the message of `leapmux daemon worker register`. [When registration fails](/docs/machines/outbound-worker/#when-registration-fails) explains the messages.

## A machine does not connect over SSH

LeapMux runs the `ssh` command on one of your computers. This is your own computer, or the Worker that the list shows after `via`. Do this check there:

```bash
ssh -o BatchMode=yes <machine> true
```

If the command prints an error, the problem is in your SSH setup, not in LeapMux. LeapMux Desktop can ask for a password, so an error about a password does not matter there. If the command prints nothing, find the text that LeapMux shows below the name of the machine:

- **"Sign-in required":** LeapMux needs your password or passphrase, and it never asks for it during an automatic attempt. Click **Sign In**.
- **"Permission denied":** The machine refused your key, or LeapMux could not ask for a password. Only LeapMux Desktop asks. With `leapmux up` or another Worker, use a key without a passphrase, or load the key into `ssh-agent`.
- **"SSH host key changed":** See [SSH host key changed](/docs/machines/ssh-hosts/#ssh-host-key-changed).
- **"OpenSSH client ('ssh') was not found on PATH":** Install OpenSSH on the computer that runs `ssh`, and restart LeapMux there.
- **"unsupported remote platform" or "unsupported remote OS":** Over SSH, LeapMux supports Linux (`amd64`, `arm64`) and macOS on Apple Silicon. For Windows, [install LeapMux on the machine](/docs/machines/outbound-worker/).
- **"is mounted noexec" or "is not writable":** Choose another folder in **Remote dir** of the [advanced options](/docs/machines/ssh-options/#advanced-options).
- **"direct transport mode requires a valid http(s) Hub URL":** LeapMux has no address that the machine can open. Set **Transport** to **Auto**, or [add an address](/docs/machines/ssh-options/#direct-in-solo-mode).
- **"identity_file … must reside inside …":** Move the private key into `~/.ssh`, or set `IdentityFile` in your SSH config.

### LeapMux Desktop does not ask for a password

Open **Preferences → Desktop → Interactive SSH authentication**. The part **Diagnostics** shows what LeapMux found.

- **The questions are turned off:** Turn on **Enable interactive SSH prompts**. Also check that **Require non-interactive SSH only** is off in the options of the machine.
- **OpenSSH is older than 8.5:** Update OpenSSH, and click **Refresh**.
- **"SSH agent: Not detected":** An app that you start from the desktop does not always see `SSH_AUTH_SOCK`. Set `IdentityAgent` in `~/.ssh/config`, or export `SSH_AUTH_SOCK` in the profile of your login shell. Then click **Refresh**. This also applies to the agents of 1Password, Secretive, and Bitwarden.
- **No choice to save a password on Linux:** LeapMux needs the program `secret-tool` and a running password store, such as GNOME Keyring.

### LeapMux asks again for a saved password

LeapMux uses a saved password only for the same server key and the same question. When the server refuses the password once, LeapMux does not send it again. Click **Sign In**, and type the password again. To delete the old one, choose **Forget Saved Password** in the menu of the machine.

### The web app says that it cannot run SSH

A browser cannot run `ssh`. [Choose the machine that runs ssh](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh) shows three ways to add one.

### My remote agents stopped after I removed a machine

**Remove SSH Host…** also ends the agents, unless you clear **Deregister linked LeapMux Worker**. To close only the connection, choose **Disconnect SSH**.

## The page loads, but terminals do not connect

The app opens at the address of your proxy, but terminals stay empty, and changes of other windows do not appear. The proxy does not pass the WebSocket connections correctly.

On the server, look into the log of the Hub with `leapmux daemon hub logs`:

- **`websocket upgrade failed` with `is not authorized for Host`:** The proxy changes the `Host` header, or it removes the port. Pass the header without a change. For nginx on another port than 443, use `$http_host` in place of `$host`.
- **No message:** The proxy does not forward the connection. Compare your file with the [tested files](/docs/self-hosting/reverse-proxy/).

## I must sign in again and again behind a proxy

1. Look at the address in your browser. If **Secure cookies** is on, or if **Public base URL** has the same host with `https://`, sign-in works only at an address with `https://`. At `http://`, the browser refuses the cookie.
2. Do [the step for the three Hub settings](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies). Follow the order of that step. Everybody must sign in once more after it.
3. If the sign-in ends only after some days without use, raise the [session duration](/docs/self-hosting/configuration-reference/#hub-settings).

## All sessions show the address of the proxy

The list of sessions shows one address for everybody, or a wrong password of one user blocks the others. The Hub does not trust your proxy yet.

1. Add the address of the proxy in **Preferences → Administration → Network Access → Trusted reverse proxies**. For a Hub in a container, this is [the gateway of the Docker network](/docs/self-hosting/reverse-proxy/#other-setups). If **Secure cookies** is off and **Public base URL** has no `https://`, everybody who uses LeapMux through this proxy must sign in again after this change.
2. If nothing changes, check which header the proxy writes. The Hub reads `X-Forwarded-For`, unless you select `Forwarded` in **Header of the trusted proxies** on the same page. If the proxy writes only the other header, the Hub does not know the address of any user.

## Related

- [Your Machines (Workers)](/docs/machines/workers/): what each status and button means.
- [Fix Service and Container Problems](/docs/troubleshooting/services-and-containers/): a Hub or a Worker that does not start.
- [Fix Sign-in and Data Problems](/docs/troubleshooting/auth-and-data/): accounts, passkeys, and the database.

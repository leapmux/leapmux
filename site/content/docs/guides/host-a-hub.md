---
title: "Host a Hub on Your Server"
description: "Turn an empty Linux server into a LeapMux Hub with HTTPS, create your administrator account safely, and connect two machines that run your coding agents."
type: docs
weight: 7
---

This guide turns an empty Linux server into a Hub with HTTPS, and then connects two machines to it. The Hub is the server that signs you in and passes messages on. A Worker is the program that runs your agents on one of the machines.

You need a Hub when several people use LeapMux, or when you want to reach your machines from every device. For one computer, or for machines that you reach over SSH, [you need no Hub](/docs/getting-started/choose-a-setup/).

## Before you begin

- **A server** with Debian 12, Ubuntu 24.04, or a later version. Older versions have no package for the web server of this guide. The server has a public IP address and an account that can use `sudo`.
- **A name for the Hub,** such as `hub.example.com`. Its DNS entry points at the server. Use your own name in every step.
- **Open ports 80 and 443** in the firewall. Port 4327 stays closed.
- **One or two machines for your agents,** with Linux or macOS. Your coding agent is installed there, and you signed in to it.

## Set up the server

{{% steps %}}

### Create an account for the Hub

The Hub runs as an account of its own, not as `root`.

```bash
sudo adduser leapmux
sudo usermod -aG sudo leapmux
sudo -iu leapmux
```

The first command asks for a new password. Remember it, because `sudo` asks for it later. Press `Enter` for the other questions. The last command makes you `leapmux`. Stay in this shell until a later step tells you to leave it.

### Install LeapMux and Caddy

Caddy is a web server. It adds HTTPS in a later step.

```bash
sudo apt update && sudo apt install -y curl caddy
curl -fsSL https://leapmux.dev/install.sh \
  | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
leapmux --version
```

`LEAPMUX_INSTALL_DIR` puts the program into `/usr/local/bin`, where every account finds it at once. Without it, the script uses `~/.local/bin`, and a new account finds a program there only after the next login.

Do not run `leapmux up`, although the script tells you to. That command starts LeapMux for one computer only, and it takes the port of your Hub.

### Keep the Hub private for now

With this file, only programs on the server can reach the Hub. Without it, the Hub listens on every network.

```bash
mkdir -p ~/.config/leapmux/hub
cat > ~/.config/leapmux/hub/hub.yaml <<'EOF'
listen:
  - "127.0.0.1:4327"
EOF
```

### Create the administrator

{{< callout type="warning" >}}
The first person who opens a new Hub becomes its administrator. Create your account before you make the Hub reachable.
{{< /callout >}}

```bash
leapmux recover create-admin alice
```

Use your own name for `alice`, and type a password with at least 8 characters. The command prints `Created administrator "alice"`, with the path of the database. It needs no `--config`, because your config file changes only the listen address, and this command does not use that address.

### Start the Hub

```bash
leapmux daemon hub start --startup=boot
```

LeapMux shows the service that it will install. Type `y`. If `sudo` then asks for a password, type the one of the account `leapmux`. The command prints `Hub started.` From now on, the Hub also starts with the server.

### Add HTTPS

Write the name of your Hub in the first line of the file.

```bash
sudo tee /etc/caddy/Caddyfile <<'EOF'
hub.example.com {
	respond /metrics 404
	reverse_proxy 127.0.0.1:4327 {
		header_up -Forwarded
	}
}
EOF
sudo systemctl reload caddy
```

Caddy gets the certificate by itself. Wait a moment, and open `https://hub.example.com`. You see the sign-in page.

### Remove the `sudo` right of the Hub account

The internet can now reach the Hub, and its account does not need `sudo` any more. Leave the shell of `leapmux` with `exit`. Then run these commands with the account that you used first:

```bash
sudo usermod -rG sudo leapmux
sudo reboot
```

The restart ends every program that still has the old right. Wait a minute, and open `https://hub.example.com` again. When the page opens, the Hub started by itself.

The Hub account cannot restart the service any more. When another page tells you to run `leapmux daemon hub restart`, run `sudo reboot` with your first account instead.

### Tell the Hub its address

Sign in as the administrator. Click the **Menu** button at the top left, and choose **Preferences…**. Then change three settings below **Administration**, in this order:

1. In **General**, set **Public base URL** to `https://hub.example.com`.
2. In **General**, turn on **Secure cookies**. LeapMux signs you out. Sign in again, and open **Preferences…** again.
3. In **Network Access**, find **Trusted reverse proxies**. Click **Add → IP Address or Range**, and type `127.0.0.1`. Add `::1` in the same way, and click **Apply**.

If you do not see these pages, click **Unlock Administration…**, and type your password.

{{% /steps %}}

## Connect your machines

Do these steps on each machine.

{{% steps %}}

### Check the account

Log in with the account that holds your code and the sign-in of your agent. An agent can do everything that this account can do, so never use `root`. The installation and the start need `sudo`, but `sudo` must ask for a password. Check this:

```bash
sudo -k
sudo -n true
```

The first command makes `sudo` forget a password that you typed before. The second one tries to use `sudo` without a password. An error message is the correct result.

If you see no message, `sudo` needs no password, and every agent on the machine can become `root`. This is usual for the first account of a cloud server, such as `ubuntu`. Do not use this account. On Debian and Ubuntu, create another one with `sudo adduser <name>` and `sudo usermod -aG sudo <name>`, and change to it with `sudo -iu <name>`. Install your agent there if it is missing, sign in to it, and clone your repository.

### Install LeapMux on the machine

```bash
curl -fsSL https://leapmux.dev/install.sh \
  | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
```

This is the same command as on the server. If the account already uses `~/.local/bin`, the short form `curl -fsSL https://leapmux.dev/install.sh | sh` works too.

Do not run `leapmux up` here either.

### Register the machine

In LeapMux, click **+** in the **Workers** section of the left sidebar. Type a **Worker name**, such as `build-1`. Copy the first command from the dialog, and run it on the machine. It looks like this:

```bash
leapmux daemon worker register --hub 'https://hub.example.com' \
  --registration-key '<key>' --name 'build-1'
```

The command prints `Worker registered.` For an error, see [When registration fails](/docs/machines/outbound-worker/#when-registration-fails).

### Start the Worker

Run the second command of the dialog on the machine:

```bash
leapmux daemon worker start
```

The command asks when LeapMux starts. Type `2`, so that the Worker also runs while nobody is logged in. Then type `y`, and your password if `sudo` asks for it. The dialog now says that the machine is online. Close it, and open it again for the next machine, because each key works once.

{{% /steps %}}

## Check the result

On your own computer, [install the `leapmux` command](/docs/getting-started/installation/), and run:

```bash
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:build-1
```

The first command opens your browser to confirm the sign-in. The second one sends an encrypted message through the Hub to the machine and back, and prints `latency_ms`. Now you can [start an agent](/docs/agents/start-an-agent/) on it.

## If something goes wrong

- **The browser shows no page, or a certificate error:** Check that the DNS entry points at the server, and that the ports 80 and 443 are open. `sudo journalctl -u caddy -n 50` shows why Caddy got no certificate.
- **The page says "Create the first administrator account":** The Hub has no administrator. Create the account immediately, before somebody else does.
- **The Hub does not start:** On the server, change to its account with `sudo -iu leapmux`. Run `leapmux daemon hub status`, and look for the message in [Fix Service and Container Problems](/docs/troubleshooting/services-and-containers/).
- **A Worker does not start, or a machine stays offline:** Run `leapmux daemon worker status` on the machine, and see [Fix Machine and Network Problems](/docs/troubleshooting/workers-and-network/).

## Next steps

- [Production Checklist](/docs/self-hosting/production-checklist/): what to add before other people use the Hub.
- [Upgrade, Back Up, and Remove](/docs/self-hosting/upgrade-backup-remove/): make your first backup.
- [Administer a Running Hub](/docs/self-hosting/admin-cli/): create accounts for your team.

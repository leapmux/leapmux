---
title: "Reverse Proxy"
description: "Give your LeapMux Hub an HTTPS address with Caddy, nginx, Traefik, HAProxy, or Apache: tested config files, the Hub settings, and the checks."
type: docs
weight: 6
---

The Hub does not serve HTTPS itself. Put a reverse proxy in front of it, and people and Workers connect to `https://hub.example.com`. This page has a tested config file for five proxies.

If you have no proxy yet, use Caddy. It gets and renews the certificate by itself.

## Before you start

- **The Hub runs, and it has an administrator.** The first person who opens a new Hub becomes its administrator. Create your account before you make the Hub reachable, for example with [`leapmux recover create-admin`](/docs/self-hosting/recover/).
- **Until the Hub has an administrator,** it answers only at an IP address, at `localhost`, at a host name of its `listen` option, and at its public address. At every other host name it answers with the status `421`.
- **The Hub has its own host name,** such as `hub.example.com`, and the DNS entry points at your server. A path such as `https://example.com/leapmux` does not work.
- **The ports 80 and 443 are open** in the firewall of the server.

For LeapMux in solo mode, the same steps apply. [Set a password](/docs/machines/phone-and-other-devices/) first. Without a password, the first visitor can set it.

## Set up HTTPS

{{% steps %}}

### Bind the Hub to loopback

Nobody should reach the Hub without the proxy. Put this into the [config file](/docs/self-hosting/configuration/) of the Hub, and restart it:

```yaml
listen:
  - "127.0.0.1:4327"
```

In solo mode, this is the default.

### Configure the proxy

Copy the file for your proxy. The title of each block is the path of the file on Debian and Ubuntu. Replace `hub.example.com` with your host name.

{{< tabs >}}
{{< tab name="Caddy" >}}
Caddy 2 or later. You need no certificate.

{{< config-file file="Caddyfile" lang="caddyfile" >}}

Load the new file:

```bash
sudo systemctl reload caddy
```
{{< /tab >}}

{{< tab name="nginx" >}}
Get a certificate first, for example with [Certbot](https://certbot.eff.org/). The file uses the paths of Certbot.

The file needs nginx 1.25.1 or later. Debian 12 and Ubuntu 24.04 have an older version. For such a version, delete the line `http2 on;`, and write `listen 443 ssl http2;` in place of `listen 443 ssl;`.

{{< config-file file="nginx.conf" lang="nginx" >}}

Check and load the new file:

```bash
sudo nginx -t && sudo systemctl reload nginx
```
{{< /tab >}}

{{< tab name="Traefik" >}}
Traefik 3 or later. The first file opens the ports:

{{< config-file file="traefik.yml" lang="yaml" >}}

The second file sends the requests to the Hub. Change the paths of the certificate at its end:

{{< config-file file="traefik-dynamic.yml" lang="yaml" >}}

Restart Traefik.

Traefik can also get the certificate itself. Define a certificate resolver in `traefik.yml`, set `tls.certResolver` on the router, and remove `tls.certificates`.
{{< /tab >}}

{{< tab name="HAProxy" >}}
HAProxy 2.4 or later. Get a certificate first. The PEM file must hold the certificate chain and then the private key.

{{< config-file file="haproxy.cfg" lang="haproxy" >}}

Check and load the new file:

```bash
sudo haproxy -c -f /etc/haproxy/haproxy.cfg && sudo systemctl reload haproxy
```
{{< /tab >}}

{{< tab name="Apache" >}}
Apache httpd 2.4.47 or later. Get a certificate first, for example with [Certbot](https://certbot.eff.org/). The file uses the paths of Certbot.

{{< config-file file="apache.conf" lang="apache" >}}

Turn on the modules and the site on Debian and Ubuntu:

```bash
sudo a2enmod ssl http2 proxy proxy_http headers
sudo a2ensite leapmux
sudo apache2ctl configtest && sudo systemctl restart apache2
```
{{< /tab >}}
{{< /tabs >}}

### Set the public URL, secure cookies, and trusted proxies

Open `https://hub.example.com`, and sign in as the administrator. Click the **Menu** button at the top left, and choose **Preferences…**. Then change three settings below **Administration**, in this order:

1. In **General**, set **Public base URL** to `https://hub.example.com`. The Hub uses it in emails and in the command to register a Worker. It also uses secure cookies at this address from now on. This signs out everybody, you too. Sign in again, and open the preferences again.
2. In **General**, turn on **Secure cookies**. The Hub then uses them at every other address too.
3. In **Network Access**, find **Trusted reverse proxies**. Click **Add → IP Address or Range**, and type `127.0.0.1`. Add `::1` in the same way, and click **Apply**. The Hub now knows the real address of each user. If the Hub runs in a container, or if the proxy is on another machine, use the address from [Other setups](#other-setups).

Do not start with the trusted proxies. That step would sign out everybody who uses LeapMux through the proxy, you too, before the other two settings are saved.

If you do not see these pages, click **Unlock Administration…**, and verify your identity.

{{< screenshot src="preferences-admin" alt="The Network Access page of the administration preferences, with the section Trusted reverse proxies, a warning about provider ranges, examples of addresses, and the buttons Add, Cancel, and Apply" caption="Add the address of your proxy under Trusted reverse proxies." >}}

You can do the same with the `leapmux` command. It needs [a sign-in with administrator permissions](/docs/self-hosting/admin-cli/):

```bash
leapmux admin settings set public_url "https://hub.example.com"
leapmux admin settings set secure_cookies true
leapmux admin settings set trusted_proxy_ranges '["127.0.0.1", "::1"]'
```

The files on this page write `X-Forwarded-For`, which the Hub reads by default. If your proxy writes `Forwarded`, select that header before you add the trusted proxies. See [How the Hub reads the headers](/docs/self-hosting/configuration/#how-the-hub-reads-the-headers).

### Verify HTTPS and HTTP/2

Run this on another computer. It prints `2 200`: the web app answers over HTTP/2.

```bash
curl -s -o /dev/null -w '%{http_version} %{http_code}\n' https://hub.example.com/
```

### Register and start a Worker through the proxy

[Register a Worker](/docs/machines/outbound-worker/) with `--hub https://hub.example.com`, and start it. It appears in the **Workers** section with a green dot. Open a terminal on it: when you see a prompt, the WebSocket connections work too.

{{% /steps %}}

## What the proxy must do

If you use another proxy, or if you change a file, keep these rules:

- **Forward WebSocket connections** below `/ws/`. The live updates, the terminals, and the Workers use them, and they stay open for hours.
- **Wait at least one minute** before you close a quiet connection. The Hub sends a ping every 10 seconds, so a healthy connection is never quiet for that long.
- **Keep the `Host` header.** The Hub refuses a WebSocket when its `Host` differs from the address in the browser.
- **Remove `Forwarded` and `X-Forwarded-*` headers from the client,** and set them again from the real connection. A client could otherwise send a false address.
- **Allow requests of up to 16 MiB.** The default of nginx is 1 MiB, so the file turns that limit off. The Hub has its own limit.
- **Use HTTP/1.1 to the Hub.** Browsers can use HTTP/2 to the proxy.

## Other setups

- **Another port than 443:** Add the port to `public_url`, for example `https://hub.example.com:8443`. For nginx, also replace `$host` with `$http_host` in the line `proxy_set_header Host`, because `$host` has no port.
- **The proxy is on another machine:** Let the Hub listen on a private address, and write this address into the proxy file. Add the address of the proxy to the trusted proxies. The connection between them is not encrypted, so use a private network.
- **The Hub runs in a container:** Leave its `listen` option alone, and publish the port with `-p 127.0.0.1:4327:4327`. The Hub sees the gateway of the Docker network as the proxy. Trust that address, for example `172.17.0.1`. The command `docker network inspect bridge` prints it as `Gateway`. With Compose, inspect the network `<project>_default` instead.
- **Cloudflare or CloudFront is in front of your proxy:** Read [Trusted reverse proxies](/docs/self-hosting/configuration/#trusted-reverse-proxies) before you trust the addresses of a provider.

## If something goes wrong

- **The page loads, but terminals and live updates do not work:** See [The page loads, but terminals do not connect](/docs/troubleshooting/workers-and-network/#the-page-loads-but-terminals-do-not-connect).
- **A Worker connects and then disconnects again and again:** See [A machine shows offline](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline).
- **You must sign in again and again:** See [I must sign in again and again behind a proxy](/docs/troubleshooting/workers-and-network/#i-must-sign-in-again-and-again-behind-a-proxy).

## Related

- [Host a Hub on Your Server](/docs/guides/host-a-hub/): the whole way from an empty server to two Workers.
- [Production Checklist](/docs/self-hosting/production-checklist/): what a Hub for a team needs besides HTTPS.
- [Health endpoints](/docs/self-hosting/configuration-reference/#health-endpoints): the paths for a load balancer or an uptime check.

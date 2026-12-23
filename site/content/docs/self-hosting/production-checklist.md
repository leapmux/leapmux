---
title: "Production Checklist"
description: "Check a LeapMux Hub before your team uses it: account, database, administrator, HTTPS, sign-in, Workers, backups, and monitoring."
type: docs
weight: 1
---

Go through this list before other people use your Hub. Each item says what must be true, and links to the page that explains it.

If you have no Hub yet, start with [Host a Hub on Your Server](/docs/guides/host-a-hub/). That guide completes the items that are marked "in the guide". The order of the first three sections matters, because a new Hub without an administrator belongs to the first person who opens it.

```mermaid
flowchart LR
    People["Browsers, LeapMux Desktop,<br/>and the leapmux command"]
    Workers["Workers"]
    subgraph Server["The server of the Hub"]
        Proxy["Reverse proxy<br/>ports 80 and 443"]
        Hub["Hub<br/>127.0.0.1:4327"]
        Data[("Database and<br/>encryption.key")]
        Proxy --> Hub
        Hub --> Data
    end
    People -->|"HTTPS"| Proxy
    Workers -->|"HTTPS"| Proxy
```

Everybody connects to the proxy, also the Workers. A Worker needs no open port, and nobody reaches the Hub without the proxy.

## Prepare the server

- [ ] **Account:** The Hub runs as an account of its own, never as `root`. It needs `sudo` only to install, start, or restart the service, and you removed this permission afterwards. (In the guide)
- [ ] **Database:** SQLite is enough for one server. Choose PostgreSQL if you want managed backups. LeapMux has no command that moves the data later. See [Choose a database](/docs/self-hosting/configuration/#choose-a-database).
- [ ] **Address:** `listen` in the config file is `127.0.0.1:4327`, so that only the proxy reaches the Hub. (In the guide)
- [ ] **Secrets on the disk:** If the config file holds a database password, its mode is `0600`. LeapMux itself protects `encryption.key`.

## Before the Hub is reachable

- [ ] **Administrator:** The first administrator exists. Create it with [`leapmux recover create-admin`](/docs/self-hosting/recover/). If the config file selects another database or data directory, add `--config <file>`. (In the guide)
- [ ] **Startup:** The service uses `--startup=boot`. Restart the server once, and check with `leapmux daemon hub status` that the Hub came back. See [Run as a Service](/docs/self-hosting/services/). (In the guide)

## HTTPS

- [ ] **Proxy:** The Hub has its own host name with HTTPS, and the proxy blocks `/metrics`. See [Reverse Proxy](/docs/self-hosting/reverse-proxy/). (In the guide)
- [ ] **Settings of the Hub:** You set **Public base URL**, **Secure cookies**, and **Trusted reverse proxies**, [in this order](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies). Without the last one, the Hub sees the address of the proxy for every user, so the wrong passwords of one person can lock out everybody. (In the guide)

## People

- [ ] **Accounts:** You decided how people get an account. Sign-up is off by default. [Create accounts yourself](/docs/self-hosting/admin-cli/), use [a sign-in provider](/docs/self-hosting/sign-in-providers/), or turn on **Open sign-up** in **Preferences → Administration → Sign-Up & Access**.
- [ ] **Second administrator:** `leapmux admin user grant-admin <user>` gives a second person access, in case the first one is not available.
- [ ] **Email:** If people must be able to recover a lost password themselves, the Hub is set up to send email. Set **SMTP relay** in **Preferences → Administration → Email (SMTP)**.
- [ ] **Security:** You read the [checklist for administrators](/docs/security/authentication/) and [what the Hub can see](/docs/security/trust-model/).
- [ ] **Workers:** Each person [registers their own Workers](/docs/machines/outbound-worker/), because a Worker serves one account only. On a server, each Worker uses `--startup=boot`.
- [ ] **Rights of the agents:** No Worker runs as `root`. The account of each Worker cannot use `sudo` without a password, because otherwise every agent on that machine [can become `root`](/docs/security/trust-model/#what-an-agent-can-reach). (In the guide)

## Operation

- [ ] **Backup:** A job copies the database and `encryption.key` together, and stores the copy encrypted and on another machine. You restored one copy as a test. The conversations of the agents are not on the Hub, so back up the Workers too. See [Upgrade, Back Up, and Remove](/docs/self-hosting/upgrade-backup-remove/).
- [ ] **Uptime:** A monitor requests [`https://hub.example.com/readyz`](/docs/self-hosting/configuration-reference/#health-endpoints) and alerts you when the answer is not `200`. You need this, because [LeapMux does not start a service again after a crash](/docs/self-hosting/services/#after-a-crash).
- [ ] **Metrics:** Prometheus reads `http://127.0.0.1:4327/metrics` on the server. Watch these first:
  - `leapmux_active_workers`: the number of connected Workers
  - `leapmux_connections_refused_total`: connections that the Hub refused, for example because a user reached the limit
  - `leapmux_sendq_pool_overcommits_total`: a steady increase means that [the memory for slow connections](/docs/self-hosting/configuration-reference/#memory-for-slow-connections) is too small
- [ ] **Logs:** The Hub keeps the logs of the current start and the ten before it, and [at most 12 MiB for each start](/docs/self-hosting/services/#check-status-and-logs). Collect them on another system if you need more.

## Test the result

Run these commands on your own computer, with the name of your Hub:

```bash
curl -s https://hub.example.com/readyz
curl -s -o /dev/null -w '%{http_code}\n' https://hub.example.com/metrics
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:<worker>
```

The first command prints `ok`. The second one prints `404` or `403`. The last one prints the time that a message needs to the Worker and back.

## Related

- [Fix Service and Container Problems](/docs/troubleshooting/services-and-containers/): the Hub does not start or cannot be reached.
- [Run in a Container](/docs/self-hosting/containers/): the same Hub with Docker or Compose.
- [Configuration Reference](/docs/self-hosting/configuration-reference/): every key, health endpoint, and metric.

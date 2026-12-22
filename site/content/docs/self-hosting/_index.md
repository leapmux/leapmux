---
title: "Self-Hosting"
description: "Run a LeapMux Hub for a team or for your own machines: set it up, make it reachable over HTTPS, manage accounts and Workers, back it up, and upgrade it."
type: docs
weight: 8
sidebar:
  open: false
---

This section is for the person who runs a Hub, the server that a team or your own machines connect to. If you use LeapMux on one computer, with LeapMux Desktop or `leapmux up`, you do not need it.

Start with [Host a Hub on Your Server](/docs/guides/host-a-hub/). It goes from an empty server to a Hub with HTTPS and two Workers. Then use the [Production Checklist](/docs/self-hosting/production-checklist/) before other people sign in.

## Set up and run the Hub

{{< cards >}}
  {{< card link="/docs/self-hosting/production-checklist/" title="Production Checklist" icon="check-circle" subtitle="What must be true before your team uses the Hub." >}}
  {{< card link="/docs/self-hosting/run-modes/" title="Run Modes" icon="server" subtitle="What hub, worker, solo, and dev run, and who must sign in." >}}
  {{< card link="/docs/self-hosting/services/" title="Run as a Service" icon="play" subtitle="Startup at login or boot, status, logs, and saved settings." >}}
  {{< card link="/docs/self-hosting/containers/" title="Run in a Container" icon="cube" subtitle="Docker and Compose, your own image with an agent, and the user." >}}
  {{< card link="/docs/self-hosting/upgrade-backup-remove/" title="Upgrade, Back Up, and Remove" icon="refresh" subtitle="Save the data, install a new version, and go back." >}}
{{< /cards >}}

## Configure the Hub

{{< cards >}}
  {{< card link="/docs/self-hosting/configuration/" title="Configuration" icon="cog" subtitle="Where to set an option, which value wins, and which database to choose." >}}
  {{< card link="/docs/self-hosting/configuration-reference/" title="Configuration Reference" icon="document-text" subtitle="Every option, setting, health endpoint, and metric." >}}
  {{< card link="/docs/self-hosting/reverse-proxy/" title="Reverse Proxy" icon="globe-alt" subtitle="HTTPS with Caddy, nginx, Traefik, HAProxy, or Apache." >}}
{{< /cards >}}

## Manage people and machines

{{< cards >}}
  {{< card link="/docs/self-hosting/managing-workers/" title="Manage Workers" icon="chip" subtitle="Register machines from a script, and move or remove them." >}}
  {{< card link="/docs/self-hosting/worker-browser/" title="Browser Support on a Worker" icon="desktop-computer" subtitle="Prepare a machine for browser tabs." >}}
  {{< card link="/docs/self-hosting/sign-in-providers/" title="Sign-in Providers" icon="key" subtitle="Sign in with GitHub, Google, Apple, or your company account." >}}
  {{< card link="/docs/self-hosting/app-authorization/" title="App Authorization" icon="shield-check" subtitle="Decide which apps can ask your users for access." >}}
  {{< card link="/docs/self-hosting/admin-cli/" title="Administer a Running Hub" icon="terminal" subtitle="Create accounts, end sessions, and issue tokens." >}}
  {{< card link="/docs/self-hosting/recover/" title="Recover Access" icon="support" subtitle="Create the first administrator, or help when nobody can sign in." >}}
{{< /cards >}}

Before you open the Hub to other people, also read the [Trust Model](/docs/security/trust-model/). It states what the Hub can see.

## Where to change what

LeapMux has three places for administration. The app and `leapmux admin` need a running Hub and an administrator who can sign in. `leapmux recover` needs neither. It works directly on the files of the Hub, on the server.

| Task | In the app | `leapmux admin` | `leapmux recover` |
| --- | --- | --- | --- |
| Change the settings of the Hub, such as sign-up, email, and limits | **Preferences → Administration** | `settings`, `captcha`, `rate-limit` | No |
| See the listen addresses | Only in the mode `solo`: **Network access** | `network status` | No |
| Set up sign-in providers | No | `idp` | No |
| Manage apps for all users | **Hub-wide Apps** | `app` | No |
| Create, change, and delete accounts | No | `user` | `create-admin` for the first administrator, and `reset-password` |
| End sessions and tokens of other people | No | `session`, `api-token`, `delegation-token` | No |
| Manage Workers and registration keys | Your own, in the **Workers** section | `worker` for all users | No |
| Change the encryption keys | No | No | `encryption-key` |
| Check or update the database schema | No | No | `db` |

In the modes `hub` and `dev`, you change the listen addresses in the [config file](/docs/self-hosting/configuration/).

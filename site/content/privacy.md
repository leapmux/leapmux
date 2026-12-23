---
title: "Privacy"
description: "What the LeapMux software sends over the network and why, what the leapmux.dev web site collects about a visitor, and what it stores in your browser."
type: docs
breadcrumbs: false
sidebar:
  hide: true
---

This page states what the LeapMux software sends, and what the web site at leapmux.dev collects. The software sends no telemetry, no analytics, and no user data to the LeapMux project.

## The LeapMux software

You run LeapMux on your own machines. The LeapMux project operates no service that receives your code, your chats, or your terminal output.

The person or the organization that runs a LeapMux server decides what happens to its data. [Encryption and Data](/docs/security/encryption-and-data/) describes which data a server and a machine store. The [Trust Model](/docs/security/trust-model/) describes who can read it.

### Requests to other companies

A few features need a server that you do not run. LeapMux contacts it only when you use the feature, with one exception: each of your machines downloads a list of model prices from leapmux.dev once a day.

| Feature | Who receives a request | When |
| --- | --- | --- |
| Model prices | leapmux.dev | Once a day, and when you click **Check for New Prices** in the [Usage view](/docs/agents/usage/#understand-the-cost) |
| Browser tabs | Google | A machine opens its first browser tab, and the version of Chrome for Testing that LeapMux needs is not installed there yet |
| SSH hosts | leapmux.dev and GitHub | A remote machine needs a LeapMux program that LeapMux cannot copy from your own machine, for example for another operating system |
| Command Code and ZCode accounts | The vendor of the agent | You use the agent, or you open the [Usage view](/docs/agents/usage/). LeapMux reads the limits of the account, and gets access tokens for a ZCode plan |
| Pictures in a question of Oh My Pi | The server of the picture | The agent asks you a question with a picture from a web address |
| Pull request status | GitHub | You run `leapmux worktree inspect --verbose` in a repository that is on GitHub |
| Sign-in through another service | That service, such as Google or GitHub | The administrator of the server turned it on, and you use it |
| Bot protection at sign-in | Google or Cloudflare | The administrator of the server turned it on |

The request for the model prices contains no data about you, your machine, or your use of LeapMux. Like every web server, leapmux.dev sees the IP address of the machine that asks.

LeapMux downloads Chrome for Testing also on a computer that has Chrome, because it does not use your own browser unless you select it. You can turn off the three downloads:

- **Model prices:** Set the option [`model_catalog_refresh`](/docs/self-hosting/configuration-reference/#model-catalog-options) to `false`.
- **Browser tabs:** Set the option `browser_download` to `false`. To use another browser, give its path in `browser_executable`. [Browser Support on a Worker](/docs/self-hosting/worker-browser/#set-an-option) shows how to set an option.
- **SSH hosts:** Install `leapmux` on the remote machine yourself, and set **Binary source** to **Existing** in the [advanced options](/docs/machines/ssh-options/#advanced-options) of the machine. The flag of `leapmux ssh connect` is `--binary-source existing`.

Your coding agents send your prompts and parts of your code to the companies that run their models, as they do without LeapMux. The privacy policy of each company covers that.

## This web site

The site is a set of static files. It has no account, no sign-in, no form, and no advertisement.

### Hosting

Cloudflare serves the site. Like every web host, it processes the technical data of each request, such as the IP address and the browser version. It uses this data to deliver the page and to protect the service.

### Measurement of visits

The site uses Real User Monitoring (RUM) of Cloudflare to collect anonymous totals: how fast a page loads, and which pages visitors open. RUM sets no tracking cookie and does not identify a visitor. Cloudflare excludes visitors in the European Union from the measurement.

The site has no other analytics service and no advertising tracker.

### Data in your browser

The site sets no cookie. It keeps two preferences in the local storage of your browser, and neither one leaves your browser:

- The color theme that you chose: light, dark, or system
- The tab that you selected last in a group of tabs on a documentation page

### Search and diagrams

The search runs in your browser. It downloads an index from this site, and it sends no search query to a server. Your browser also draws the diagrams of the documentation with scripts from this site, without a request to another company.

### Downloads and links

The download buttons, the install script, and the Homebrew commands fetch the release files from GitHub. The [privacy statement of GitHub](https://docs.github.com/en/site-policy/privacy-policies/github-general-privacy-statement) covers those requests.

A link to another site, such as the site of a coding agent, is subject to the policy of that site.

## Changes and questions

Event Loop, Inc. operates this site. If Event Loop, Inc. offers a hosted LeapMux service, that service has its own privacy policy.

The history of this page is public in the [LeapMux repository](https://github.com/leapmux/leapmux/commits/main/site/content/privacy.md). For a question about this page, open an issue in [GitHub Issues](https://github.com/leapmux/leapmux/issues).

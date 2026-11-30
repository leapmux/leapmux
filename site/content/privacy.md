---
title: "Privacy"
description: "What the LeapMux web site collects about a visitor, what it stores in the browser, and why the LeapMux software itself sends no data to the project."
type: docs
breadcrumbs: false
sidebar:
  hide: true
---

This page states what the web site at leapmux.dev collects, and what the LeapMux software sends to the project. The short answer for the software is: nothing.

## The LeapMux software

LeapMux is software that you run on your own machines. The LeapMux project operates no service that receives your code, your chats, or your terminal output. The software contains no third-party analytics and no telemetry that reports to the project.

[Legal](/docs/reference/legal/#privacy) states this in full. [Security & Authentication](/docs/admin/security-and-auth/) and [Encryption & Data](/docs/admin/encryption-and-data/) describe which data a LeapMux installation stores, and where.

## This web site

The site is a set of static files. It has no account, no sign-in, no form, and no advertisement.

### Hosting

Cloudflare serves the site. Like every web host, it processes the technical data of each request, such as the IP address and the browser version, to deliver the page and to protect the service.

### Diagrams

A documentation page with a diagram loads the Mermaid library from jsDelivr, a public content delivery network, to draw the diagram in your browser. jsDelivr then processes the technical data of that request, such as the IP address and the browser version. The [privacy policy of jsDelivr](https://www.jsdelivr.com/terms/privacy-policy) covers those requests.

### Usage measurement

The site uses Real User Monitoring (RUM) of Cloudflare to collect anonymous, aggregate numbers: how fast a page loads, and which pages visitors open. RUM sets no tracking cookie and does not identify a visitor. Cloudflare excludes visitors in the European Union from the measurement.

The site has no other analytics service and no advertising tracker.

### Data in your browser

The site sets no cookie. It keeps two kinds of preference in the local storage of your browser, and neither one leaves your browser:

- The color theme that you chose: light, dark, or system.
- The tab that you selected last in a group of tabs on a documentation page.

### Search

The search runs in your browser. It downloads an index from this site, and it sends no search query to a server.

### Downloads and links

The download buttons and the install script fetch the release files from GitHub, and the Homebrew commands fetch them from GitHub also. The [privacy statement of GitHub](https://docs.github.com/en/site-policy/privacy-policies/github-general-privacy-statement) covers those requests.

A link to another site, such as the site of a coding agent, is subject to the policy of that site.

## Changes and questions

Event Loop, Inc. operates this site. The history of this page is public in the [LeapMux repository](https://github.com/leapmux/leapmux/commits/main/site/content/privacy.md). For a question about this page, open an issue in [GitHub Issues](https://github.com/leapmux/leapmux/issues).

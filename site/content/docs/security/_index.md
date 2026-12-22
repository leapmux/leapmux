---
title: "Security"
description: "What a LeapMux server can and cannot see, how sign-in and tokens work, where each secret is stored, and what to do when a device is stolen."
type: docs
weight: 9
sidebar:
  open: false
---

These pages are for the person who runs a Hub, and for the person who reviews one. If you use LeapMux on one computer only, read [Solo mode](/docs/security/trust-model/#solo-mode) and stop there.

{{< cards >}}
  {{< card link="/docs/security/trust-model/" title="Trust Model" icon="shield-check" subtitle="What the Hub can and cannot see, and what the encryption does not protect you from." >}}
  {{< card link="/docs/security/authentication/" title="Sign-in and Elevation" icon="key" subtitle="Who can sign in, why LeapMux asks again, and how long access lasts." >}}
  {{< card link="/docs/security/end-access/" title="End Access" icon="shield-exclamation" subtitle="What to do after a theft, and how to end one kind of access." >}}
  {{< card link="/docs/security/encryption-and-data/" title="Encryption and Data" icon="database" subtitle="Every file and table with data, how it is protected, and how to rotate the keys." >}}
  {{< card link="/docs/security/cryptography/" title="Cryptography" icon="lock-closed" subtitle="The handshake, the algorithms, the limits, and the key formats of the encrypted channel." >}}
{{< /cards >}}

To report a vulnerability, follow the [security policy](https://github.com/leapmux/leapmux/blob/main/SECURITY.md). Do not open a public issue.

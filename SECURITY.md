# Security policy

## Report a vulnerability

Report a vulnerability in LeapMux through
[private vulnerability reporting on GitHub](https://github.com/leapmux/leapmux/security/advisories/new).
The report stays private until a fix is available. Do not open a public issue
for a vulnerability.

A report is most useful when it states these facts:

- The version or the commit that you tested (`leapmux version`)
- The component: the Hub, the Worker, the app in the browser, LeapMux Desktop,
  or the `leapmux` command
- The steps that reproduce the problem
- What an attacker gains

## Supported versions

LeapMux is pre-release software. A fix goes into the `main` branch, and the
newest pre-release holds it. An earlier build receives no fix.

## What LeapMux protects

Read the [Trust Model](https://leapmux.dev/docs/security/trust-model/) before you
report a behavior that it already describes. It states what the Hub can and
cannot see, and what the end-to-end encryption does not protect. Two limits
matter most:

- A Hub that an attacker controls can act as its users on their Workers.
- An agent runs with the rights of the operating system account of its Worker.

[Cryptography](https://leapmux.dev/docs/security/cryptography/) specifies the
protocol.

If somebody stole one of your devices, follow the steps in
[A device was stolen](https://leapmux.dev/docs/security/end-access/#a-device-was-stolen).

# Security policy

## Report a vulnerability

Report a vulnerability in LeapMux through
[private vulnerability reporting on GitHub](https://github.com/leapmux/leapmux/security/advisories/new).
The report stays private until a fix is available. Do not open a public issue
for a vulnerability.

A report is most useful when it states these facts:

- The version or the commit that you tested
- The component: the Hub, the Worker, the Frontend, the desktop app, or the CLI
- The steps that reproduce the problem
- What an attacker gains

## Supported versions

LeapMux is pre-release software. A fix goes into the `main` branch, and the
newest pre-release holds it. An earlier build receives no fix.

## What LeapMux protects

[Security & Authentication](https://leapmux.dev/docs/admin/security-and-auth/)
states the trust model: what the Hub can and cannot see, and what the
end-to-end encryption between the Frontend and the Worker does not protect.
Read it before you report a behavior that the trust model already describes.
[Cryptography & Key Architecture](https://leapmux.dev/docs/admin/cryptography/)
states the protocol.

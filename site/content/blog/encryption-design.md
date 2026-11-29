---
title: "A relay that carries only ciphertext: the encryption design of LeapMux"
description: "How LeapMux encrypts the traffic between your screen and your agents: a hybrid post-quantum Noise_NK handshake, key pinning, hourly rekey, and the limits."
date: 2026-11-29
---

LeapMux runs coding agents on a machine that you own, and you watch them from a browser that can be anywhere. A server in the middle connects the two. This article explains how that server relays the traffic without the keys to read it, and where the protection ends.

The LeapMux documentation calls the three parts the Frontend (your browser or the desktop app), the Hub (the server in the middle), and the Worker (the machine that runs your agents). This article uses the same words.

## The problem

A Worker is often a laptop, a devbox behind a home router, or a GPU server inside a company network. Nothing can connect to it from outside. The Worker therefore dials out to the Hub and keeps a WebSocket open, and the Frontend also connects to the Hub. The Worker needs no open inbound port.

That design solves the network problem and creates a privacy problem. Every chat message, every line of terminal output, and every file passes through the Hub. With TLS alone, the Hub decrypts all of it.

LeapMux adds a second layer. The Frontend and the Worker set up an encrypted channel between themselves, and the Hub forwards the frames of that channel as opaque bytes.

## The handshake

The channel starts with a Noise handshake of the `NK` pattern. In this pattern the responder has a long-term static key that the initiator already knows, and the initiator has none. That matches the roles: a Worker creates its static keys once, when it registers, and a browser tab has no long-term key.

The handshake is hybrid. It combines classical and post-quantum primitives, so the session stays secret while at least one of the two families holds.

| Role | Classical | Post-quantum |
| --- | --- | --- |
| Key exchange | X25519 | ML-KEM-1024 (FIPS 203) |
| Proof of the Worker's identity | The static key of the `NK` pattern | A static ML-KEM-1024 key, and an SLH-DSA-SHAKE-256f signature (FIPS 205) over the handshake hash |
| Transport encryption | ChaCha20-Poly1305 | — |
| Hashing and key derivation | BLAKE2b | — |

In the default mode, four shared secrets go into the session keys: two from X25519 and two from ML-KEM-1024. One exchange of each family uses keys that live only for this handshake. An attacker who records the traffic today and obtains the static keys of the Worker later still cannot decrypt the recording, even with a computer that breaks X25519.

The handshake hash covers the protocol label, the ID of the Worker, and all three static public keys. A different Worker, or the same Worker with different keys, cannot complete the handshake.

The Hub carries both handshake messages. It forwards them without the means to read the result, because it holds none of the private keys.

## Who the caller is

The `NK` pattern leaves the initiator anonymous, and a Worker must know which user sends each request. The Hub fills this gap. It authenticates the user who opens a channel, and it gives the user ID to both ends. The Worker then runs each request under that identity.

This is a deliberate split: the Hub is the authority for identity, and it has no access to content. The last section returns to what that split means for trust.

## Trust on first use

A browser must know that the static keys belong to the right Worker. LeapMux uses the method of SSH: trust on first use. The client records the keys of a Worker at the first successful channel, and it compares them at every later one.

The comparison needs something that a person can check. LeapMux derives a fingerprint of four English words from the public keys, such as `deep-idea-obey-tack`. The Worker writes the same four words to its log when it starts. When the keys differ from the record, the browser stops and shows both fingerprints. Closing that dialog rejects the new keys.

## Long sessions

An agent session can stay open for days, and one key must not protect that much traffic. The Frontend asks for new keys after one hour. The rekey runs inside the encrypted channel, so chats and terminals continue without a pause. Each rekey mixes in a fresh X25519 exchange, and in the default mode fresh ML-KEM-1024 secrets also.

Some limits are fixed, and each one fails closed:

- A frame holds at most 65,519 bytes of plaintext. LeapMux splits a larger message into several frames.
- A key encrypts at most 2³² − 1 frames. The channel requests new keys at half of that number.
- A session key that is older than 70 minutes closes the channel, and the two ends start a new handshake.
- A frame that fails to decrypt closes the channel at once.

## Two implementations, one set of vectors

The Hub, the Worker, and the CLI are Go programs. The Frontend is TypeScript. Two implementations of one protocol can differ in small ways, and a small difference in a cryptographic protocol is a defect.

Both implementations therefore replay the same test vectors: handshake transcripts, key derivation, and rekey sequences in both modes. The vectors are files in the repository, and each test suite reads them. A change that alters the bytes of one implementation fails the tests until the other one matches.

## Where the protection ends

The channel protects the content from a Hub that observes: its database, its logs, and the traffic that it relays hold no plaintext of a chat, a terminal, or a file. The protection has limits, and you should know them before you rely on it.

- **A malicious Hub is outside the model.** The Worker trusts the Hub for the identity of the caller. A Hub that lies about the caller can send requests to a Worker. A browser also runs the Frontend code that the Hub serves. The desktop app carries its own copy of that code, so a remote Hub cannot replace it there.
- **Metadata stays visible.** The Hub stores workspace titles, tab types, and layout. It also sees when messages travel and how large they are.
- **Data at rest on the Worker is not encrypted.** The Worker keeps transcripts and terminal output in a local SQLite file, and its private keys in a JSON file, both readable only by its own user. Protect that machine as you protect your source code.
- **The first contact needs your check.** Trust on first use protects every channel after the first one. Compare the four words with the log of the Worker when the first contact matters.

The practical conclusion: run the Hub yourself, or run everything on one machine, where the Hub is a part of the same program.

## Read more

- [Cryptography & Key Architecture](/docs/admin/cryptography/) — the exact protocol labels, the rekey rules, and the key storage.
- [Security & Authentication](/docs/admin/security-and-auth/) — the trust model, and the full table of what the Hub can and cannot see.
- [Connect a Remote Devbox Behind NAT](/docs/recipes/remote-devbox/) — set up a Worker that dials out.

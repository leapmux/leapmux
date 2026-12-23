---
title: "Cryptography"
description: "The protocol between the app and a Worker for a reviewer: the post-quantum Noise_NK handshake, its algorithms, rekeying, limits, and key formats."
type: docs
weight: 5
llms_full: false
---

This page specifies the encrypted channel between a client and a Worker. It is for a person who reviews the protocol. To know what the channel protects in practice, read [Trust Model](/docs/security/trust-model/) first.

A client is a browser, LeapMux Desktop, the `leapmux` command, or another Worker. The client is the initiator, and the Worker is the responder.

## The handshake

LeapMux uses a hybrid post-quantum `Noise_NK` handshake. `NK` means that the initiator is anonymous and that it knows the static key of the responder. Somebody who only records the traffic must break both P-521 and ML-KEM-1024 to read it.

```mermaid
sequenceDiagram
    participant C as Client
    participant H as Hub (relay)
    participant W as Worker

    C->>H: 1. Ask for the public keys and the mode of the Worker
    H-->>C: Keys (P-521, ML-KEM-1024, SLH-DSA) and mode
    Note over C: Compare the keys with the saved ones
    C->>H: 2. OpenChannel (mode, message 1)
    Note over H: Authenticate the caller
    H->>W: User ID of the caller, message 1
    W-->>H: Mode, signed message 2
    H-->>C: User ID, message 2
    Note over C,W: Both sides hold the session keys
    C->>W: 3. Encrypted Ping over the WebSocket
    W-->>C: Encrypted Pong
    Note over C: On the first contact, save the keys of the Worker
```

Steps 1 and 2 are calls to the Hub over HTTPS. After them, the channel runs over the WebSocket `/ws/channel`. The client uses the channel only after the Ping succeeds. The Ping proves that the Worker holds the matching keys.

### Algorithms

| Purpose | Classical | Post-quantum |
| --- | --- | --- |
| Key agreement with forward secrecy | P-521 ECDH, ephemeral keys | ML-KEM-1024 (FIPS 203), ephemeral key |
| Authentication of the Worker | P-521 exchange with the static key of the Worker (`es`) | Encapsulation to the static ML-KEM-1024 key of the Worker, and an SLH-DSA-SHAKE-256f (FIPS 205) signature over the handshake hash |
| Encryption of the messages | ChaCha20-Poly1305 | |
| Hash and key derivation | BLAKE2b | |

The label of the suite is `Noise_NKhfs+skem+sig_P521+MLKEM1024+SLHDSASHAKE256f_ChaChaPoly_BLAKE2b`. The handshake mixes two P-521 secrets and two ML-KEM secrets into the session keys. The input from P-521 is the raw shared x-coordinate (66 bytes).

### What the transcript covers

The handshake hash covers these values, so a change to one of them makes the handshake fail:

- The label of the suite
- A prologue with the mode ID and the exact Worker ID
- The three static public keys of the Worker
- Every handshake message

The Worker signs this hash in a separate signature domain. The client verifies the signature before it uses the session. Every later frame authenticates its channel ID and its flags.

### What a frame shows

The Hub reads two parts of each frame: the channel ID, and a flag that marks the parts of a split message. It needs them to forward the frame and to limit the size of a message.

The correlation ID, which connects a request with its response, is inside the encrypted part. The Hub therefore cannot see which response belongs to which request. It still sees the size and the time of each frame.

### Mode

`post-quantum` is the only mode, and the default. The client sends the mode ID in the first four bytes of message 1 (big-endian), and the Worker must return the same ID. A missing, unknown, or different ID ends the handshake. There is no fallback to a weaker mode.

The setting is `encryption_mode`, or `--encryption-mode` on the command line. It accepts `pq` and `post_quantum` as other spellings. Any other value stops the start.

### The identity of the caller

The handshake does not authenticate the client. The Hub authenticates the caller and tells the Worker the user ID and the permissions of the caller. The Worker runs every request on the channel with this identity. This is why the encryption [does not protect you from a compromised Hub](/docs/security/trust-model/#what-the-encryption-does-not-protect-you-from).

## Limits of a channel

| Property | Value | Effect |
| --- | --- | --- |
| Message bytes in one frame | 65,511 bytes | LeapMux splits a larger message into several frames. |
| Messages with one key, soft limit | 2³¹ − 1 | The client replaces the key. |
| Messages with one key, hard limit | 2³² − 1 | Encryption and decryption fail. |
| Age of a key | 1 hour | The client replaces the key. |
| Age of a key, hard limit | 70 minutes | The client closes the channel and starts a new handshake. |
| Shortest time between two key replacements | 50 minutes | The Worker refuses an earlier request, unless the soft message limit is reached. |
| A frame that does not decrypt | | The side that detects it closes the channel. |
| One message | 16 MiB by default, at most 64 MiB (`max_message_size_bytes`), plus 64 KiB for the envelope | The Hub enforces this size without decryption. |

The Hub allows one split message at a time for each channel and direction. A Worker refuses a channel ID that is already in use before it does any expensive post-quantum operation.

## Replacing the key of a live channel

The client replaces the key without closing the channel, so chats, terminals, and tunnels continue.

- Each replacement mixes three new secrets into the current key: a P-521 agreement between two ephemeral keys, an encapsulation to the static ML-KEM-1024 key of the Worker, and an ephemeral ML-KEM-1024 exchange.
- Each direction derives its next key with two HKDF steps.
- The receiver keeps the previous key for 10 seconds, for frames that are still on their way.
- The current key authenticates the replacement. Somebody who only learns the current key and listens cannot compute the next key. Somebody who learns the current key and can also change the traffic can forge a replacement.

A client checks the age of the key during use, while the channel is idle, and after the computer wakes up. The end of a credential still [closes the channel](/docs/security/end-access/).

## The keys of a Worker

`leapmux daemon worker register` creates the three static key pairs on the Worker machine. LeapMux does not send the private keys to another machine. They are in [`credentials.json`](/docs/security/encryption-and-data/#on-a-worker), without encryption.

The Hub ties the public keys permanently to the Worker ID, and it refuses a connection with other keys. A Worker therefore cannot change its keys. New keys need a new registration, and that creates a new Worker ID.

A stolen Hub credential of a Worker, without the private keys, cannot answer a handshake. It still allows these actions, so protect the file:

- Get delegation tokens, which act for the owner of the Worker, and end them.
- Replace the live connection of the Worker, which takes the Worker offline.
- Deregister the Worker.
- Read the IDs of the tabs of the Worker, and remove these tabs.

If a registration breaks off, the Worker can complete it later. For this, it must sign a challenge with its private key, and then it gets a new Hub credential.

### Format of the public key

The full public key is the lowercase hexadecimal text of these parts, in this order:

| Part | Size |
| --- | --- |
| P-521 point, uncompressed (SEC 1) | 133 bytes |
| ML-KEM-1024 encapsulation key | 1,568 bytes |
| SLH-DSA-SHAKE-256f public key | 64 bytes |

The short form is the SHA-256 digest of these bytes, as 64 hexadecimal digits. `leapmux daemon worker status` shows the digest in the line `Key SHA-256`. The log of the Worker shows both in the record `worker initialized`, as `public_key_hex` and `key_sha256`.

### Where clients remember the keys

A client trusts the keys of a Worker at the first contact, after the signature and the Ping succeed, and saves them. This is trust on first use (TOFU). At this moment, only the Hub states that the keys belong to the Worker, and the client cannot check it. Later, it does not connect when the keys differ.

| Client | Place | What happens when the key is different |
| --- | --- | --- |
| Browser and LeapMux Desktop | The browser database `leapmux-trust`, separate for each account. The entries end after one year without use. | The app shows both keys and asks you. |
| `leapmux` command | `pins.json`, one for each Hub, in the state directory of the command | The command stops and prints the new digest. |
| A Worker that connects to another Worker | `cross-worker-pins.json` in the state directory of the Worker | The connection fails with the new digest. |

A desktop tunnel uses the keys of the app. It keeps the key that it started with, and it stops when the Hub announces another one.

[Your Machines (Workers)](/docs/machines/workers/) has the steps to compare a changed key and to remove a saved one.

## Conformance

The Go implementation (Worker and `leapmux` command) and the TypeScript implementation (browser and LeapMux Desktop) run the same test vectors for the transcript, the key derivation, and the replacement of keys.

## Related

- [Trust Model](/docs/security/trust-model/) states what the channel protects and what it does not.
- [Encryption and Data](/docs/security/encryption-and-data/) describes the encryption of the database of the Hub.

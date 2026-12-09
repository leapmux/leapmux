---
title: "Cryptography & Key Architecture"
description: "Hybrid post-quantum Noise_NK handshake (ML-KEM-1024 + P-521 + SLH-DSA), transport hardening, hourly in-band rekey, Worker key storage, and TOFU pinning."
type: docs
weight: 12
---

This page specifies the cryptographic protocol, transport hardening, key lifecycle, and trust-on-first-use (TOFU) verification behind LeapMux's end-to-end encrypted (E2EE) Frontend↔Worker channels. For trust boundaries and authentication rules, see [Security & Authentication](/docs/admin/security-and-auth/). For Hub at-rest database encryption, see [Encryption & Data](/docs/admin/encryption-and-data/).

## Hybrid post-quantum `Noise_NK` handshake

Frontend↔Worker traffic uses a signed hybrid post-quantum `Noise_NK` handshake. P-521 and ML-KEM-1024 contribute key material. SLH-DSA-SHAKE-256f authenticates the Worker transcript.

Channel setup runs in two stages:

1. **Handshake over Hub-relayed unary RPCs:** the Frontend fetches the Worker's pinned composite public keys and encryption mode from the Hub, checks its local pin if present and runs the `Noise_NK` handshake through Hub-relayed unary RPCs. The Hub forwards opaque handshake messages without decrypting them.
2. **Multiplexed WebSocket transport:** once session keys exist, the Frontend attaches the channel to `/ws/channel` and round-trips an encrypted liveness `Ping` before returning the channel to the pool.

```mermaid
sequenceDiagram
    participant F as Frontend (Browser / Desktop)
    participant H as Hub (Identity + Relay)
    participant W as Worker (Static Keys)

    F->>H: 1. Fetch Worker composite public keys and mode
    H-->>F: Static keys (P-521 + ML-KEM-1024 + SLH-DSA) + mode
    Note over F: Check existing pin
    F->>H: 2. OpenChannel (mode ID + Noise_NK message 1)
    Note over H: Authenticates caller, binds user identity
    H->>W: ChannelOpened (caller user ID + opaque msg 1)
    W-->>H: Echoed mode ID + signed Noise_NK message 2
    H-->>F: OpenChannel response (caller user ID + opaque msg 2)
    Note over F,W: Session keys derived — attach channel to /ws/channel
    F->>W: 3. Encrypted Ping (relayed over WebSocket)
    W-->>F: Encrypted Pong (proves bidirectional decryption)
    Note over F: Commit the proved key before application traffic
```

### Primitives and protocol labels

| Role | Classical | Post-quantum |
| --- | --- | --- |
| Key exchange | P-521 ECDH | ML-KEM-1024 (FIPS 203) |
| Forward secrecy | Ephemeral P-521 exchange | Ephemeral ML-KEM-1024 exchange |
| Worker static-key authentication | Noise `NK` pre-message + static ML-KEM-1024 encapsulation | Static ML-KEM-1024 encapsulation + `SLH-DSA-SHAKE-256f` (FIPS 205) signature over the handshake hash |
| Transport encryption | ChaCha20-Poly1305 AEAD | — |
| Hashing and key derivation | BLAKE2b | — |

The suite label is `Noise_NKhfs+skem+sig_P521+MLKEM1024+SLHDSASHAKE256f_ChaChaPoly_BLAKE2b`. P-521 public points use 133-byte uncompressed SEC 1 encoding. The key derivation uses the 66-byte raw shared x-coordinate. The handshake mixes two P-521 and two ML-KEM shared secrets into the session keys.

### Transcript and mode

The Hub advertises the supported mode from the live Worker connection. The initiator places its selected mode ID in the first four bytes of the handshake payload. The Worker requires its configured ID and echoes that ID at the start of its response. Both fields use an unsigned big-endian representation. The peers refuse missing, unknown, and mismatched mode IDs without fallback.

The handshake transcript hashes the suite label, a versioned prologue, and all three static public keys. The prologue contains the mode ID and exact Worker ID. The Worker signs the transcript hash in a separate signature domain. The initiator verifies that signature before using its session. Every transport frame authenticates its channel ID, correlation ID, and flags.

Set `--encryption-mode` or `encryption_mode` in YAML. Standalone Workers read `LEAPMUX_WORKER_ENCRYPTION_MODE`. The bundled Worker in solo and dev reads `LEAPMUX_HUB_ENCRYPTION_MODE`. The supported mode and default is `post-quantum`. The configuration accepts `pq` and `post_quantum` as aliases. A literal empty configuration value selects the default. Other values fail validation.

### User identity binding and liveness ping

Because `Noise_NK` leaves the initiator anonymous, the Hub authenticates `OpenChannel` and supplies the caller's user ID to both ends. Every RPC the Worker executes runs under that Hub-verified identity. Before returning a pooled channel, the client round-trips an encrypted no-op `Ping` to verify that the Worker decrypted the session under the matching key.

## Transport hardening and in-band rekey

Encrypted channels enforce fixed limits to prevent desynchronization, nonce exhaustion, and memory abuse:

| Property | Value | Effect |
| --- | --- | --- |
| Max plaintext per frame | `65,519` bytes | Larger payloads are chunked automatically. |
| Nonce exhaustion | Soft: 2³¹ − 1; Hard: 2³² − 1 | Past the soft threshold, the initiator triggers an in-band rekey; past the hard ceiling, encryption/decryption fail closed. |
| Session key max age | 1 hour | Initiator requests an in-band rekey without dropping multiplexed traffic. |
| Session key hard ceiling | 70 minutes | Past this per-epoch age (reset on each rekey), the initiator closes and re-handshakes; the 10-minute margin covers one refused rekey. |
| Minimum rekey interval | 50 minutes | Age-only rekeys inside this window are rejected; soft-nonce exhaustion bypasses this guard. |
| Decrypt failure | Any | Treated as unrecoverable; both ends close the channel immediately. |

Without decrypting payloads, the Hub caps reassembled messages at the negotiated payload ceiling (`max_message_size_bytes`, default 16 MiB, up to 64 MiB) plus 64 KiB of envelope headroom and permits at most one in-flight chunked sequence per channel and direction. Workers fast-reject duplicate channel IDs before running post-quantum handshake operations to prevent CPU-amplification replay attacks.

### In-band rekey

In-band rekey rotates transport keys on a live channel without interrupting chats, terminals, CLI calls, or desktop tunnels:

- Each rekey mixes a fresh P-521 agreement, a fresh encapsulation to the Worker's static ML-KEM-1024 key, and a fresh ephemeral ML-KEM-1024 exchange. Two HKDF applications derive each direction's next key from its current key and those contributions.
- The current traffic key authenticates the rekey frames. The receive direction retains the prior key for about 10 seconds for frames already in flight.
- Fresh key agreement protects the next epoch against passive disclosure of the current traffic key while the fresh secrets stay private. An attacker who controls the current traffic key can forge rekey frames.
- Frontends recheck key age during use, while idle, and on wake from suspend. Hub credential expiration and revocation still close channels.

## Worker identity keys and storage

`leapmux daemon worker register` generates the Worker's long-term composite keypair (`P-521` + `ML-KEM-1024` + `SLH-DSA-SHAKE-256f`) locally:

- **`<state_dir>/pending-registration.json` (mode `0600`):** holds the Hub URL, registration key, and private keys while registration is unfinished; deleted on completion.
- **`<data_dir>/credentials.json` (mode `0600`):** holds the Hub URL, Worker ID, Hub auth token, and private keys in unencrypted JSON. Protect and back it up as a secret.

The Hub pins the public keys permanently to the Worker ID and refuses connections presenting different keys. Because public keys are public, a stolen Worker auth token still allows displacing the live Worker stream, reading tab IDs, minting or revoking delegation tokens for the Worker's owner, or clearing the Worker's tab inventory. Registration recovery requires proof of possession of the pinned private keys and rotates the Worker auth token. Replacing a Worker's keys requires registering a new Worker ID.

Separately from channel E2EE, the Hub encrypts sensitive database columns at rest using its `XChaCha20-Poly1305` key ring and token pepper in `encryption.key`; see [Encryption & Data](/docs/admin/encryption-and-data/).

## Pinning verification and audit

### Compare Worker public keys

The Worker console prints `worker_id`, `public_key_hex`, and `key_sha256` in the `worker initialized` record. For an SSH-hosted Worker, read that record on the remote host in `<remote-state-dir>/worker.log` (under `~/.local/state/leapmux/ssh-worker/`).

The full key is lowercase hexadecimal for the 133-byte P-521 point, 1,568-byte ML-KEM-1024 public key, and 64-byte SLH-DSA public key, in that order. The SHA-256 digest is 64 lowercase hexadecimal digits calculated over those raw bytes. The comparison dialog groups characters visually. Selecting or copying a value preserves its exact text.

### First contact and key replacement

| Client | Local trust | What happens on a key change |
| --- | --- | --- |
| **Browser and Desktop** | Per-account IndexedDB trust store | Compare the announced public key and SHA-256 digest with the Worker console. Choose **Accept** only after they match. |
| **Worker to sibling Worker** | `<state_dir>/cross-worker-pins.json` | The initiating Worker refuses the key and reports the presented SHA-256 digest. |
| **`leapmux` CLI** | `<state-dir>/<scheme>_<hub-host>/pins.json` | The CLI refuses the key and reports the presented SHA-256 digest. |

Clients automatically pin an unpinned Worker after the signature and encrypted Ping succeed. All browser pins for an account expire together after a year without access to that account's pin store. To remove a browser pin, open **Preferences → Advanced → Trusted worker keys**. For the CLI and sibling Worker pin commands, see [Managing Workers](/docs/admin/managing-workers/#tofu-key-pinning).

A browser that loads code from the Hub relies on the integrity of that code. The Hub authenticates the caller and determines the access scope of each channel.

### Tunnel key trust

Desktop tunnels share the account's browser pin rather than keeping a separate trust store:

1. **First contact:** without a pin, **Create** opens a browser channel and pins the Worker after it proves its key.
2. **Shared trust:** new tunnels reuse the browser pin; running tunnels keep their initial key expectation.
3. **Mismatch on reconnect:** if the Hub announces a different key, the tunnel stops before dialing and offers a key review. The review shows the expected and announced full keys and SHA-256 digests.
4. **Exact-key confirmation:** **Verify Worker key** opens a browser channel to review the changed key for that exact Worker and session, returning to a prefilled form that still requires an explicit **Create** click.

### Differential conformance

Both the Go implementation (Hub, Worker, CLI) and the TypeScript Frontend replay shared differential conformance test vectors covering handshake transcripts, key derivation, and in-band rekey.

## See also

- [Security & Authentication](/docs/admin/security-and-auth/) — trust boundaries, session elevation, OAuth, and revocation.
- [Encryption & Data](/docs/admin/encryption-and-data/) — Hub at-rest keystore, rotation, and backups.
- [Managing Workers](/docs/admin/managing-workers/) — Worker registration and pin management commands.

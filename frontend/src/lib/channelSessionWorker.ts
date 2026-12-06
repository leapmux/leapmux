import type { SessionCommand } from './channelSessionProtocol'
import { createChannelSessionEndpoint } from './channelSessionEndpoint'
import { createSlhDsaVerifierClient } from './slhDsaVerifierClient'

// ---------------------------------------------------------------------------
// Channel session worker
//
// Hosts the Noise session of every channel of the tab (see
// channelSessionEndpoint.ts), so that the handshake, the SLH-DSA verification,
// encryption, decryption and the in-band rekey run off the main thread, and the
// main thread never holds a cipher key. One worker serves every channel of the
// tab, and lives until the main thread shuts it down or the page goes away.
//
// This module imports neither channelSessionClient.ts nor channel.ts, so it
// contains no main-thread RPC layer. Its one nested worker verifies public
// SLH-DSA inputs and never receives a cipher key or handshake secret.
// ---------------------------------------------------------------------------

const verifier = createSlhDsaVerifierClient()
const endpoint = createChannelSessionEndpoint({
  post: (event, transfer) => globalThis.postMessage(event, { transfer }),
  closeSelf: () => globalThis.close(),
}, {
  verifySlhDsa: verifier.verify,
  onDispose: verifier.close,
})

globalThis.onmessage = (event: MessageEvent<SessionCommand>) => {
  endpoint.handleCommand(event.data)
}

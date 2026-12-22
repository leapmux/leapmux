/**
 * Where a person reads the key digest of a Worker on its own machine, for the
 * texts that ask them to compare it with the digest that the Hub announced.
 *
 * Both values belong to the command `leapmux daemon worker status`
 * (`printStatusReport` in `backend/cmd/leapmux/lifecycle.go`), which prints
 * the digest in the same form as `keyFingerprintHex`: 64 lowercase
 * hexadecimal digits.
 */
export const WORKER_KEY_COMMAND = 'leapmux daemon worker status'

/** The line of that command which holds the digest. */
export const WORKER_KEY_LINE = 'Key SHA-256'

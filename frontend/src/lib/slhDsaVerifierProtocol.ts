export interface SlhDsaVerifyCommand {
  requestId: number
  signature: Uint8Array
  message: Uint8Array
  publicKey: Uint8Array
}

export type SlhDsaVerifyResult
  = | { requestId: number, valid: boolean }
    | { requestId: number, error: string }

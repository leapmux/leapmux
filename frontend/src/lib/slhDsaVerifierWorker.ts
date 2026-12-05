import type { SlhDsaVerifyCommand, SlhDsaVerifyResult } from './slhDsaVerifierProtocol'
import { formatErrorMessage } from './errors'
import { verifySlhDsaHere } from './slhDsaVerifyHere'

globalThis.onmessage = (event: MessageEvent<SlhDsaVerifyCommand>) => {
  const command = event.data
  let result: SlhDsaVerifyResult
  try {
    result = {
      requestId: command.requestId,
      valid: verifySlhDsaHere(command.signature, command.message, command.publicKey),
    }
  }
  catch (err) {
    result = {
      requestId: command.requestId,
      error: formatErrorMessage(err),
    }
  }
  globalThis.postMessage(result)
}

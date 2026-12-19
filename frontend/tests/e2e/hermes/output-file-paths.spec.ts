import { computedNativeToolOutput } from '../helpers/nativeToolOutput'
import { proveNativeOutputReceipt } from '../helpers/nativeToolOutputFilePaths'
import { captureNativeToolOutput } from '../helpers/nativeToolOutputScenario'
import { hermesTest } from '../hermes-fixtures'
import { readHermesNativeOutput } from './outputFilePaths'

hermesTest('keeps the native shell output path and exact preview after reload', async ({ native }, testInfo) => {
  await captureNativeToolOutput(native, testInfo, {
    output: computedNativeToolOutput({ lineCount: 6000, padding: 48 }),
    callId: 'native-hermes-output-path',
    proof: capture => proveNativeOutputReceipt(capture, testInfo, readHermesNativeOutput),
  })
})

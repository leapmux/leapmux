import { expectNoNativeEditorRequest } from '../helpers/unsupportedEditor'
import { hermesTest } from '../hermes-fixtures'
import { relatedNativeProof } from './scenarios'

hermesTest('completes a native tool without a multiline editor control', async ({ native }) => {
  await expectNoNativeEditorRequest(native, {
    relatedProof: () => relatedNativeProof(native),
  })
})

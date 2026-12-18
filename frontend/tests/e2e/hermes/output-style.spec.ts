import { expectMissingSetting } from '../helpers/unsupportedConfiguration'
import { hermesTest } from '../hermes-fixtures'
import { relatedNativeProof } from './scenarios'

hermesTest('proves the missing output-style setting against native options and a real native tool', async ({ native }) => {
  await expectMissingSetting(native, {
    feature: 'output-style',
    relatedProof: () => relatedNativeProof(native),
  })
})

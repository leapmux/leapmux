import { expectMissingSetting } from '../helpers/unsupportedConfiguration'
import { hermesTest } from '../hermes-fixtures'
import { relatedNativeProof } from './scenarios'

hermesTest('proves the missing swarm-mode setting against native options and a real native tool', async ({ native }) => {
  await expectMissingSetting(native, {
    feature: 'swarm-mode',
    relatedProof: () => relatedNativeProof(native),
  })
})

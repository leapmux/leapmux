import { devinTest } from '../devin-fixtures'
import { exerciseUnsupportedControlThroughPermission } from '../helpers/unsupportedNativeControl'

// Devin offers a client no request that opens a text in an editor.
devinTest('resolves an actual native permission without exposing a multiline editor request', async ({ native }) => {
  await exerciseUnsupportedControlThroughPermission(native, { purpose: 'editor' })
})

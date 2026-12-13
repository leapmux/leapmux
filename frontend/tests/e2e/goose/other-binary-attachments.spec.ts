import { gooseTest } from '../goose-fixtures'
import { exerciseRefusalWithoutUpload } from '../helpers/pdfPathScenario'

gooseTest('other-binary-attachments: keeps refused binary attachments out of the next request', async ({ native }) => {
  await exerciseRefusalWithoutUpload(native, { kind: 'binary', fileName: 'goose-blob.bin' })
})

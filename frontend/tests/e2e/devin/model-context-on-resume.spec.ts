import { devinTest } from '../devin-fixtures'
import { resumePickerScenario } from '../helpers/nativeResumePicker'
import { nativeContext } from './scenarios'

devinTest('continues a closed session chosen from the native picker', async ({ page, leapmuxServer, modelScript }) => {
  await resumePickerScenario({ page, leapmuxServer, modelScript }, nativeContext, { label: 'Devin', sessionList: 'sole-session' })
})

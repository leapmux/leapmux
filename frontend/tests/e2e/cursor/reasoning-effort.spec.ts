import { cursorTest } from '../cursor-fixtures'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { nativeOptionGroup } from '../helpers/nativeScenario'
import { chooseNativeModel, exerciseEffortModelRoundTrip, waitForUnsetEffort } from '../helpers/nativeSettings'
import { expectNoSettingsOptionChosen, waitForNativeSettingsHydrated } from '../helpers/ui'
import { exerciseCursorReasoningEffort, expectCursorNativeSettings } from './settingsScenario'

// Cursor exposes effort as a parameter of the model (`reasoning_effort` on `mock-grok`, defaulting to `low` on a fresh
// config or keeping the model's last parameter in the shared shard config). Switching to `mock-grok` without choosing
// a level stores no effort, reports Cursor's level as observed with no menu option selected, sends that observed level
// on the turn, and keeps the effort unset after reload.
cursorTest('stores no effort for a new agent on a parameterized model and observes Cursor default level', async ({ native, page }) => {
  await waitForNativeSettingsHydrated(page)
  await chooseNativeModel(native, 'mock-grok')
  const agent = await waitForUnsetEffort(native, /^(?:low|xhigh)$/, 'reasoning_effort')
  const observed = nativeOptionGroup(agent, 'reasoning_effort')?.observedValue
  if (observed !== 'low' && observed !== 'xhigh')
    throw new Error(`Expected Cursor observed reasoning_effort to be low or xhigh, got ${String(observed)}.`)
  await expectNoSettingsOptionChosen(page, 'reasoning_effort')

  const request = await sendNativeAnswer(native, 'Reply once at Cursor default effort.', 'Cursor answered at its default effort.')
  expectCursorNativeSettings(request, { model: true, effort: observed })

  await page.reload()
  await waitForNativeSettingsHydrated(page)
  await waitForUnsetEffort(native, observed, 'reasoning_effort')
  await expectNoSettingsOptionChosen(page, 'reasoning_effort')
})

cursorTest('applies the selected native model effort before and after reload', async ({ native }) => {
  await exerciseCursorReasoningEffort(native)
})

// Switching from `mock-grok` with a chosen `xhigh` through `auto` (which has no `reasoning_effort` parameter) drops
// the chosen effort. Cursor remembers `mock-grok`'s last parameter (`xhigh`), so returning to `mock-grok` observes
// `xhigh` without storing it in the Worker or selecting it in the menu.
cursorTest('hides the effort on a model without parameters and observes the effort after the round trip', async ({ native }) => {
  await exerciseEffortModelRoundTrip(native, {
    effortGroupId: 'reasoning_effort',
    model: 'mock-grok',
    chosen: 'xhigh',
    via: 'auto',
    viaEfforts: 'hidden',
    settled: { observed: 'xhigh' },
    nativeProof: request => expectCursorNativeSettings(request, { model: true, effort: 'xhigh' }),
  })
})

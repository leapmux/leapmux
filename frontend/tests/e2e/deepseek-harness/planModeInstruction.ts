import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import { expect } from '@playwright/test'
import { nativeModelInstructionText } from '../helpers/nativeScenario'

const PLAN_MODE = 'You are in plan mode.'
const PLAN_MODE_ENDED = 'Plan mode is inactive. The plan-mode instructions no longer apply.'

/**
 * Check which mode the instructions of a model request state last.
 *
 * DeepSeek Harness keeps every instruction in the conversation, so the text of Plan mode stays after the
 * mode ends. A later instruction then says that it no longer applies.
 */
export function expectDeepseekHarnessPlanMode(request: MockModelRequestRecord, active: boolean): void {
  const instructions = nativeModelInstructionText(request)
  const started = instructions.lastIndexOf(PLAN_MODE)
  const ended = instructions.lastIndexOf(PLAN_MODE_ENDED)
  expect(started, 'the conversation holds the instruction of Plan mode').toBeGreaterThanOrEqual(0)
  expect(started > ended, 'Plan mode is the last mode that the instructions state').toBe(active)
}

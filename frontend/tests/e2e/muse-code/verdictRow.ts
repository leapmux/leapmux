import type { Page } from '@playwright/test'
import type { AutoReviewOutcome } from '../../../src/components/chat/model/notification'
import type { MockModelToolCall } from '../helpers/mockModelScript'
import { expect } from '@playwright/test'
import { messageContents } from '../helpers/ui'

/** The row of a verdict about a tool call. */
export interface MuseVerdictRow {
  toolCall: MockModelToolCall
  outcome: AutoReviewOutcome
  title: string
  rationale?: string
}

/**
 * Require the one auto-review row of the verdict about the command of a tool call in the
 * selected tab. The Worker carries the command into the row of a resolution, whose native
 * frame omits it. Muse offers no approval of a refusal, so no row offers one.
 */
export async function expectVerdictRow(page: Page, verdict: MuseVerdictRow): Promise<void> {
  const command = verdict.toolCall.arguments?.command
  if (typeof command !== 'string')
    throw new TypeError('The verdict row requires the command of a native shell call.')
  const row = messageContents(page).getByTestId('auto-review').filter({ hasText: command })
  await expect(row).toHaveCount(1)
  await expect(row).toHaveAttribute('data-outcome', verdict.outcome)
  await expect(row).toContainText(`${verdict.title}: ${command}`)
  if (verdict.rationale !== undefined)
    await expect(row).toContainText(verdict.rationale)
  await expect(row.getByTestId('auto-review-approve')).toHaveCount(0)
}

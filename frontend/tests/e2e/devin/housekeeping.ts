import type { MockModelRule } from '../helpers/mockModelScript'
import { DEVIN_COMPACTION_MODEL } from '../helpers/devinSurface'
import { DEVIN_JUDGE_MODEL } from '../helpers/devinWire'

/** Select the requests of one model, by the `model` field of the projected body. */
export function requestsOfModel(model: string): MockModelRule['when'] {
  return { body: `"model":"${model}"` }
}

/** The summary that a compaction gets, unless a spec registers a rule of its own. */
export const DEVIN_COMPACTION_SUMMARY = 'DEVINCOMPACTIONSUMMARY of the scripted conversation.'

/**
 * The answers to the requests that Devin sends by itself, in an order that no script controls:
 *
 * - The summary of a compaction.
 * - The judgment of each tool call in the Smart mode, which approves by default.
 *
 * Each rule has high priority, so a rule of a test that matches the same conversation cannot take the request. A spec that
 * needs another answer registers a rule of high priority with another name. A newer rule matches first.
 */
export const DEVIN_HOUSEKEEPING_RULES: readonly MockModelRule[] = [
  {
    name: 'devin-compaction-summary',
    priority: 'high',
    when: requestsOfModel(DEVIN_COMPACTION_MODEL),
    respond: { text: `<summary>${DEVIN_COMPACTION_SUMMARY}</summary>` },
  },
  {
    name: 'devin-tool-judgment',
    priority: 'high',
    when: requestsOfModel(DEVIN_JUDGE_MODEL),
    respond: { text: 'approve: The scripted call is safe.' },
  },
]

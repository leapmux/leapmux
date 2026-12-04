import type { AntigravityStep } from '~/components/chat/providers/antigravity/extractors/toolCommon'
import { antigravityStep } from '~/components/chat/providers/antigravity/extractors/toolCommon'
import { ANTIGRAVITY_STEP_STATUS, ANTIGRAVITY_STEP_TYPE } from '~/generated/contracts/antigravity-protocol'

/*
 * Antigravity CLI's stored steps, for the plugin's own tests. Every test that
 * feeds the plugin a generic tool step builds it here, so one change to that
 * shape reaches all of them.
 */

/** The parts of a generic step that a test sets beside its tool and its arguments. */
export interface AntigravityGenericStepParts {
  /** The generic payload: the step's result and its render info. A step without one omits the field. */
  generic?: unknown
  /** More metadata beside the tool call, such as `sourceTrajectoryStepInfo`. */
  metadata?: Record<string, unknown>
  /** The status of the step, finished by default. */
  status?: string
}

/** A generic step that calls the tool with the arguments, as the parser reads it. */
export function antigravityGenericStep(tool: string, args: Record<string, unknown>, parts: AntigravityGenericStepParts = {}): AntigravityStep {
  const step = antigravityStep({
    type: ANTIGRAVITY_STEP_TYPE.Generic,
    status: parts.status ?? ANTIGRAVITY_STEP_STATUS.Done,
    metadata: {
      ...parts.metadata,
      toolCall: {
        id: `${tool}-call`,
        name: tool,
        argumentsJson: JSON.stringify(args),
      },
    },
    ...(parts.generic === undefined
      ? {}
      : { generic: parts.generic }),
  })
  if (!step)
    throw new Error(`The ${tool} step does not parse.`)
  return step
}

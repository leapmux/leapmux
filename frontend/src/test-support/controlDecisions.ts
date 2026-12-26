import type { ControlDecision } from '~/generated/proto/leapmux/v1/agent_control_pb'

/** The kinds of a decision, and the value of each. */
export type DecisionKind = NonNullable<ControlDecision['kind']['case']>
export type DecisionValue<K extends DecisionKind> = Extract<ControlDecision['kind'], { case: K }> extends { value: infer V } ? V : never

/** The value of one decision of kind `kind`, or a failure for a decision of another kind. */
export function decisionValue<K extends DecisionKind>(decision: ControlDecision | undefined, kind: K): DecisionValue<K> {
  if (decision?.kind.case !== kind)
    throw new Error(`the decision is ${decision?.kind.case ?? 'absent'}, not ${kind}`)
  return (decision.kind as { value: unknown }).value as DecisionValue<K>
}

import type { ControlQuestion, QuestionOption } from '../model/question'

/** The word in brackets at the start or at the end of a label. No protocol of an agent has a field for it. */
const RECOMMENDED_MARK = /^\s*[([（]\s*recommended\s*[)\]）]|[([（]\s*recommended\s*[)\]）]\s*$/i

/** Whether the agent recommends the option. A description does not count, because it often compares several options. */
export function isRecommendedOption(option: QuestionOption): boolean {
  return RECOMMENDED_MARK.test(option.label)
}

/** Whether `count` chosen options satisfy the question's native selection counts. */
export function selectionWithinLimits(question: ControlQuestion | undefined, count: number): boolean {
  const min = question?.minimumSelections
  const max = question?.maximumSelections
  if (min !== undefined && count < min)
    return false
  if (max !== undefined && count > max)
    return false
  return true
}

/**
 * Why **Use Recommended** cannot answer a question that takes only its own options, or undefined when it can.
 * LeapMux never chooses for the agent: without one clear recommendation, the user decides.
 */
export function recommendationGap(question: ControlQuestion): string | undefined {
  const count = question.options.filter(isRecommendedOption).length
  if (count === 0)
    return 'has no recommended option. Choose one yourself.'
  if (question.multiSelect !== true && count > 1)
    return 'has more recommended options than it accepts. Choose yourself.'
  if (selectionWithinLimits(question, count))
    return undefined
  return count > (question.maximumSelections ?? Infinity)
    ? 'has more recommended options than it accepts. Choose yourself.'
    : 'needs more options than the recommended ones. Choose yourself.'
}

/**
 * Why **Use Recommended** is off, or the empty string when it can answer every open question. A question that also
 * takes text never turns it off, because the agent reads the sentence and decides.
 */
export function recommendedBlockedReason(questions: readonly ControlQuestion[], isAnswered: (index: number) => boolean): string {
  for (const [index, question] of questions.entries()) {
    if (question.allowCustomText !== false || isAnswered(index))
      continue
    const gap = recommendationGap(question)
    if (gap !== undefined)
      return `${questions.length > 1 ? `Question ${index + 1}` : 'This question'} ${gap}`
  }
  return ''
}

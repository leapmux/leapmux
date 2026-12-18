import type { QuestionRequest } from '../helpers/providerToolCalls'
import { expect } from '@playwright/test'
import { devinTest } from '../devin-fixtures'
import { chooseQuestionOption, exerciseQuestionAnswer, exerciseQuestionPages, exerciseTypedQuestionAnswer, pickQuestionOption } from '../helpers/nativeQuestion'
import { exerciseQuestionIsolation } from '../helpers/nativeQuestionIsolation'
import { controlButton, questionPagination } from '../helpers/ui'

const COLOR: QuestionRequest = {
  question: 'Pick a color.',
  header: 'Color',
  options: [
    { label: 'Blue', description: 'Use blue.' },
    { label: 'Green', description: 'Use green.' },
  ],
}

const SIZE: QuestionRequest = {
  question: 'Pick a size.',
  header: 'Size',
  options: [
    { label: 'Small', description: 'Use small.' },
    { label: 'Large', description: 'Use large.' },
  ],
}

devinTest('answers a native question and resumes the turn', async ({ native }) => {
  const { result } = await exerciseQuestionAnswer(native, {
    questions: [COLOR],
    callId: 'color-question',
    prompt: 'Ask me to pick a color.',
    answer: 'The answer was recorded.',
    reply: chooseQuestionOption('Green', native),
  })
  expect(result).toContain('Green')
  expect(result).not.toContain('Blue')
})

devinTest('preserves answers across native question pages and reloads', async ({ native }) => {
  await exerciseQuestionPages(native)
})

// Devin refuses an accepted form that leaves a question open, so the Worker sends the given answers with a decline.
devinTest('keeps the given answer when another question stays open', async ({ native }) => {
  const { result } = await exerciseQuestionAnswer(native, {
    questions: [COLOR, SIZE],
    callId: 'partial-questions',
    reply: async (banner) => {
      await pickQuestionOption(banner, 'Green')
      await questionPagination(native.page).locator('button').nth(1).click()
      await expect(banner).toContainText(SIZE.question)
      await controlButton(native.page, 'submit').click()
    },
  })
  expect(result).toContain('Green')
  for (const unchosen of ['Blue', 'Small', 'Large'])
    expect(result).not.toContain(unchosen)
})

devinTest('returns a custom native answer after its draft survives reload', async ({ native }) => {
  await exerciseTypedQuestionAnswer(native)
})

devinTest('keeps a native question on its owner tab and workspace after reload', async ({ native }) => {
  await exerciseQuestionIsolation(native, { customAnswerDraft: true })
})

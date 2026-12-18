import { expect } from '@playwright/test'
import { chooseQuestionOption, exerciseQuestionAnswer, exerciseQuestionPages, exerciseTypedQuestionAnswer } from '../helpers/nativeQuestion'
import { exerciseQuestionIsolation } from '../helpers/nativeQuestionIsolation'
import { savedControlAnswer } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'
import { clarifyAnswers } from './questionResult'

hermesTest('returns the exact chosen answer and keeps the saved answer after reload', async ({ native }) => {
  const { result } = await exerciseQuestionAnswer(native, {
    questions: [
      {
        question: 'Choose a route',
        header: 'Route',
        options: [
          { label: 'First', description: 'Use the first route.' },
          { label: 'Second', description: 'Use the second route.' },
        ],
      },
    ],
    callId: 'native-route-question',
    prompt: 'Ask the scripted route question.',
    answer: 'The native question completed.',
    reply: chooseQuestionOption('Second', native),
    readResult: clarifyAnswers,
  })
  expect(result).toBe('"Second"')
  await expect(savedControlAnswer(native.page)).toHaveText('Choose a route: Second')
  await native.page.reload()
  await expect(savedControlAnswer(native.page)).toHaveText('Choose a route: Second')
})

hermesTest('preserves the answers across the pages of one native request and reloads', async ({ native }) => {
  await exerciseQuestionPages(native, { readResult: clarifyAnswers })
})

hermesTest('returns a typed answer after its draft survives reload', async ({ native }) => {
  await exerciseTypedQuestionAnswer(native, { readResult: clarifyAnswers })
})

hermesTest('keeps a native question on its owner tab and workspace after reload', async ({ native }) => {
  await exerciseQuestionIsolation(native, { customAnswerDraft: true })
})

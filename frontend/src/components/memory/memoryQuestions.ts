/**
 * The questions about the memory that only the user can answer, in the words of the app.
 *
 * LeapMux asks when the remote of a clone changed, or when a file of the default branch holds a confirmed entry now.
 */

import type { MemoryNames } from './memoryNames'
import type {
  MemoryFilePassage,
  MemoryRemoteChange,
  MemoryRequest,
  MemoryRequestView,
} from '~/generated/proto/leapmux/v1/memory_pb'
import type { MemoryStore, QuestionAnswer } from '~/stores/memory.store'
import { timestampMs } from '@bufbuild/protobuf/wkt'
import { createMemo } from 'solid-js'
import { showInfoToast } from '~/components/common/Toast'
import { MemoryRequestState } from '~/generated/proto/leapmux/v1/memory_pb'
import { showHiddenCharacters, showHiddenInCode } from '~/lib/hiddenCharacters'
import { basename } from '~/lib/paths'
import { keyOfLevel, levelKey } from './levelKeys'
import { blockOf } from './memoryNotice'
import { showMemoryErrorToast } from './memoryNotices'

export type QuestionSubject
  = | { kind: 'fileMatch', passage: MemoryFilePassage | undefined }
    | { kind: 'remoteChange', remote: MemoryRemoteChange }

/** The two answers of a question. They stand in this order, and the second one is the main button. */
interface AnswerWords {
  deny: string
  allow: string
  /** What another device decided. */
  denied: string
  allowed: string
}

const FILE_ANSWERS: AnswerWords = { deny: 'Keep', allow: 'Delete', denied: 'The entry was kept.', allowed: 'The entry was deleted.' }
const REMOTE_ANSWERS: AnswerWords = { deny: 'Start Empty', allow: 'Keep', denied: 'The memory of the new remote starts empty.', allowed: 'The memory was kept.' }

export interface MemoryQuestion {
  view: MemoryRequestView
  request: MemoryRequest
  subject: QuestionSubject
  /** "Delete an entry", or the name of a clone. Each text of a question has a sign for each hidden character. */
  title: string
  /** Why the question exists: "In AGENTS.md on main" or "The remote changed". */
  reason: string
  /** Where the entry stands, or what the question is. */
  place: string
  /** The title of the entry. Empty for remoteChange. */
  entryTitle: string
  /** The text of the entry. Empty for remoteChange. */
  entryText: string
  words: AnswerWords
  /** Why nobody can allow it now. The sidebar and the dialog show it, and the main button of the dialog is off. */
  refusal: string | undefined
  /** Why the user must look at the texts in the dialog before an approval, or `undefined`. */
  reviewReason: string | undefined
  /** What the sidebar says in place of the text: the refusal. */
  note: string | undefined
  /** Milliseconds since the Unix epoch. */
  askedAt: number
}

/** Put a question into words. Undefined for a question of a newer LeapMux. */
export function memoryQuestion(view: MemoryRequestView, names: MemoryNames): MemoryQuestion | undefined {
  const { request } = view
  if (!request)
    return undefined
  const { question } = request
  const refusal = view.refusal || undefined
  const common = {
    view,
    request,
    refusal,
    reviewReason: refusal,
    note: refusal,
    askedAt: request.askedAt
      ? timestampMs(request.askedAt)
      : 0,
  }
  switch (question.case) {
    case 'fileMatch': {
      const { passage } = question.value
      const entry = view.present?.entry
      const level = keyOfLevel(entry?.level) ?? (passage && levelKey('repository', passage.repositoryKey))
      return {
        ...common,
        subject: { kind: 'fileMatch', passage },
        title: 'Delete an entry',
        reason: fileText(passage),
        place: level ? showHiddenCharacters(names.nameOf(level)) : '',
        entryTitle: entry?.title ? showHiddenCharacters(entry.title) : '',
        entryText: entry?.text ? showHiddenCharacters(entry.text) : '',
        words: FILE_ANSWERS,
      }
    }
    case 'remoteChange':
      return {
        ...common,
        subject: { kind: 'remoteChange', remote: question.value },
        title: showHiddenInCode(basename(question.value.folder) || question.value.folder),
        reason: 'The remote changed',
        place: 'Keep its memory?',
        reviewReason: refusal ?? 'Review both repositories before keeping their shared memory.',
        entryTitle: '',
        entryText: '',
        words: REMOTE_ANSWERS,
      }
    default:
      return undefined
  }
}

/** "In AGENTS.md on main", with a sign for each hidden character. */
export function fileText(passage: { path: string, defaultBranch: string } | undefined): string {
  if (!passage)
    return 'In a file now'
  return showHiddenInCode(passage.defaultBranch
    ? `In ${passage.path} on ${passage.defaultBranch}`
    : `In ${passage.path}`)
}

/** The questions that wait, also the snoozed ones. Empty while Shared Memory is Off. */
export function createMemoryQuestions(store: MemoryStore, names: MemoryNames) {
  return createMemo((): readonly MemoryQuestion[] => {
    if (blockOf(store.status()) || !(store.settings()?.enabled ?? false))
      return []
    return store.requests().flatMap(view => memoryQuestion(view, names) ?? [])
  })
}

/** What became of an answer. `ended`: the question was over before, so the answer changed nothing. */
export type AnswerResult = 'answered' | 'ended' | 'failed'

/** Send an answer. A message says why it changed nothing when someone else already decided it. */
export async function answerQuestion(store: MemoryStore, question: MemoryQuestion, answer: Pick<QuestionAnswer, 'allow'>): Promise<AnswerResult> {
  const { view, words } = question
  try {
    const { request, byOther } = await store.decide({
      requestId: view.requestId,
      expectedChangeId: view.changeId,
      ...answer,
    })
    if (byOther) {
      const decided = request?.request
      showInfoToast(decided?.state === MemoryRequestState.WITHDRAWN
        // It ended without an answer, and the machine says why.
        ? request!.refusal
        : `Someone already answered this. ${decided?.state !== MemoryRequestState.ALLOWED
          ? words.denied
          : words.allowed}`)
      return 'ended'
    }
    return 'answered'
  }
  catch (err) {
    showMemoryErrorToast(err, 'your answer')
    return 'failed'
  }
}

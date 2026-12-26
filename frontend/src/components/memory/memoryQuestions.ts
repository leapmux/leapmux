/**
 * The questions about the memory that only the user can answer, in the words of the app.
 *
 * An agent asks for a change, or LeapMux asks itself: the remote of a clone changed, or a file of the
 * default branch holds a confirmed entry now.
 */

import type { MemoryNames } from './memoryNames'
import type { TextPiece } from './textChange'
import type { MemoryEntryDraft, MemoryFilePassage, MemoryLevel, MemoryRemoteChange, MemoryRequest, MemoryRequestView } from '~/generated/proto/leapmux/v1/memory_pb'
import type { MemoryStore, QuestionAnswer } from '~/stores/memory.store'
import { timestampMs } from '@bufbuild/protobuf/wkt'
import { createMemo } from 'solid-js'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { showInfoToast, showWarnToast, showWarnToastWithLoggedCause } from '~/components/common/Toast'
import { MemoryRequestState } from '~/generated/proto/leapmux/v1/memory_pb'
import { formatErrorMessage } from '~/lib/errors'
import { basename } from '~/lib/paths'
import { isUnconfirmed } from '~/stores/memory.store'
import { keyOfLevel, levelKey, levelOfKey, levelParts } from './levelKeys'
import { blockOf } from './memoryNotice'
import { memoryShell } from './memoryShell'
import { textChange } from './textChange'
import { noAnswerText, undoEntries } from './useMemoryWriter'

/** What a change does with its entry. */
export type ChangeKind = 'add' | 'edit' | 'move' | 'restore' | 'delete'

/** The two answers of a question. They stand in this order, and the second one is the main button. */
interface AnswerWords {
  deny: string
  allow: string
  /** What another device decided. */
  denied: string
  allowed: string
}

const CHANGE_ANSWERS: AnswerWords = { deny: 'Deny', allow: 'Allow', denied: 'The entry was denied.', allowed: 'The entry was allowed.' }
const FILE_ANSWERS: AnswerWords = { deny: 'Keep', allow: 'Delete', denied: 'The entry was kept.', allowed: 'The entry was deleted.' }
const REMOTE_ANSWERS: AnswerWords = { deny: 'Start Empty', allow: 'Keep', denied: 'The memory of the new remote starts empty.', allowed: 'The memory was kept.' }

const CHANGE_TITLES: Record<ChangeKind, string> = {
  add: 'Add an entry',
  edit: 'Change an entry',
  move: 'Move an entry',
  restore: 'Restore an entry',
  delete: 'Delete an entry',
}

export interface WorkspaceOnly {
  level: MemoryLevel
  /** The title of the workspace. */
  name: string
  /**
   * What happens to the entry that the agent wants to change: it stays, and the workspace gets an entry of its own.
   * Undefined for a new entry.
   */
  stays: string | undefined
}

export interface MemoryQuestion {
  view: MemoryRequestView
  request: MemoryRequest
  /** What an agent wants to do. Undefined for a question of LeapMux itself. */
  change: ChangeKind | undefined
  /** The clone whose remote changed. */
  remote: MemoryRemoteChange | undefined
  /** The passage of a file that holds the entry now. */
  passage: MemoryFilePassage | undefined
  /** "Change an entry", or the name of a clone. */
  title: string
  /** Why the question exists: "Codex asks". */
  reason: string
  /** Where the entry is, or what the question is. */
  place: string
  /** What the entry says, with the words that change. Empty for a changed remote. */
  pieces: readonly TextPiece[]
  words: AnswerWords
  /** Why the main button is off. */
  refusal: string | undefined
  /** The answer **Allow for This Workspace Only**. Undefined when the agent cannot get it. */
  workspaceOnly: WorkspaceOnly | undefined
  /** Whether the user can write the text of the entry before they allow it. */
  canEdit: boolean
  /** Milliseconds since the Unix epoch. */
  askedAt: number
}

function changeKind(request: MemoryRequest, view: MemoryRequestView): ChangeKind {
  const { seen } = request
  const { proposed } = view
  if (request.question.case === 'change' && request.question.value.change.case === 'delete')
    return 'delete'
  if (!seen)
    return 'add'
  if (proposed && proposed.title === seen.title && proposed.text === seen.text) {
    return keyOfLevel(proposed.level) === keyOfLevel(seen.level)
      ? 'restore'
      : 'move'
  }
  return 'edit'
}

/** The entry that a proposal changes: the present one, or the one that the agent saw when it is another one now. */
export function entryBefore({ request, view }: Pick<MemoryQuestion, 'request' | 'view'>): Pick<MemoryEntryDraft, 'title' | 'text' | 'level'> | undefined {
  return view.outdated
    ? request.seen
    : view.present?.entry ?? request.seen
}

/** What the box of a question shows: the changed words of the text, and of the title when it changes also. */
function changedWords(before: Pick<MemoryEntryDraft, 'title' | 'text'> | undefined, after: Pick<MemoryEntryDraft, 'title' | 'text'> | undefined): TextPiece[] {
  const text = (after ?? before)?.text ?? ''
  if (!before || !after)
    return text ? [{ kind: 'same', text }] : []
  const title = before.title === after.title
    ? []
    : textChange(before.title, after.title)
  const changed = before.text === after.text
    ? title.length > 0
      ? []
      : [{ kind: 'same' as const, text }]
    : textChange(before.text, after.text)
  return title.length > 0 && changed.length > 0
    ? [...title, { kind: 'same', text: '\n' }, ...changed]
    : [...title, ...changed]
}

function changeQuestion(view: MemoryRequestView, request: MemoryRequest, names: MemoryNames): MemoryQuestion {
  const before = entryBefore({ request, view })
  const { proposed } = view
  const change = changeKind(request, view)
  const agent = request.askedBy?.actor.case === 'agent'
    ? request.askedBy.actor.value
    : undefined
  const from = keyOfLevel(before?.level)
  const to = keyOfLevel(proposed?.level) ?? from
  const nameOf = (key: typeof from) => key ? names.nameOf(key) : ''
  const workspaceId = agent?.workspaceId ?? ''
  const canNarrow = (change === 'add' || change === 'edit' || change === 'restore') && !view.outdated && to !== undefined && levelParts(to).kind !== 'workspace'
    && (memoryShell()?.activeWorkspaces().some(({ id }) => id === workspaceId) ?? false)
  return {
    view,
    request,
    change,
    remote: undefined,
    passage: undefined,
    title: CHANGE_TITLES[change],
    reason: agent
      ? `${agentProviderLabel(agent.provider)} asks`
      : 'An agent asks',
    place: from !== undefined && from !== to
      ? `${nameOf(from)} → ${nameOf(to)}`
      : nameOf(to),
    pieces: changedWords(before, change === 'delete' ? before : proposed),
    words: CHANGE_ANSWERS,
    refusal: view.outdated
      ? change === 'delete'
        ? 'The entry changed since the agent asked, so you can only deny.'
        : 'The entry changed since the agent asked. Edit the text, or deny.'
      : undefined,
    workspaceOnly: canNarrow
      ? {
          level: levelOfKey(levelKey('workspace', workspaceId)),
          name: nameOf(levelKey('workspace', workspaceId)),
          // The change of an entry of this workspace changes the entry itself.
          stays: change === 'edit' && from !== levelKey('workspace', workspaceId)
            ? `The entry in ${nameOf(from)} stays as it is.`
            : undefined,
        }
      : undefined,
    canEdit: change !== 'delete',
    askedAt: request.askedAt
      ? timestampMs(request.askedAt)
      : 0,
  }
}

/** Put a question into words. Undefined for a question of a newer LeapMux. */
export function memoryQuestion(view: MemoryRequestView, names: MemoryNames): MemoryQuestion | undefined {
  const { request } = view
  if (!request)
    return undefined
  const { question } = request
  const common = {
    view,
    request,
    change: undefined,
    remote: undefined,
    passage: undefined,
    workspaceOnly: undefined,
    canEdit: false,
    askedAt: request.askedAt
      ? timestampMs(request.askedAt)
      : 0,
  }
  switch (question.case) {
    case 'change':
      return changeQuestion(view, request, names)
    case 'fileMatch': {
      const { passage } = question.value
      const entry = view.present?.entry
      const level = keyOfLevel(entry?.level) ?? (passage && levelKey('repository', passage.repositoryKey))
      return {
        ...common,
        passage,
        title: CHANGE_TITLES.delete,
        reason: fileText(passage),
        place: level ? names.nameOf(level) : '',
        pieces: changedWords(entry, entry),
        words: FILE_ANSWERS,
        refusal: view.outdated
          ? 'The entry or the file changed since LeapMux asked, so you can only keep it.'
          : undefined,
      }
    }
    case 'remoteChange':
      return {
        ...common,
        remote: question.value,
        title: basename(question.value.folder) || question.value.folder,
        reason: 'The remote changed',
        place: 'Keep its memory?',
        pieces: [],
        words: REMOTE_ANSWERS,
        refusal: undefined,
      }
    default:
      return undefined
  }
}

/** "In AGENTS.md on main". */
export function fileText(passage: { path: string, defaultBranch: string } | undefined): string {
  if (!passage)
    return 'In a file now'
  return passage.defaultBranch
    ? `In ${passage.path} on ${passage.defaultBranch}`
    : `In ${passage.path}`
}

/**
 * The questions that wait, also the snoozed ones. There are none while the memory is off, and while no machine
 * can save an answer.
 */
export function createMemoryQuestions(store: MemoryStore, names: MemoryNames) {
  return createMemo((): readonly MemoryQuestion[] => store.settings()?.enabled && !blockOf(store.status())
    ? store.requests().flatMap(view => memoryQuestion(view, names) ?? [])
    : [])
}

/** Send an answer. It resolves true when the question is over, and it says itself why it is not. */
export async function answerQuestion(store: MemoryStore, question: MemoryQuestion, answer: Omit<QuestionAnswer, 'requestId' | 'expectedChangeId'>): Promise<boolean> {
  const { view, words } = question
  try {
    const { request, savedEntry, byOther } = await store.decide({ requestId: view.requestId, expectedChangeId: view.changeId, ...answer })
    const { workspaceOnly } = question
    if (savedEntry && workspaceOnly) {
      showInfoToast([`Saved for ${workspaceOnly.name} only.`, workspaceOnly.stays].filter(Boolean).join(' '), {
        label: 'Undo',
        run: () => void undoEntries(store, [savedEntry]),
      })
    }
    if (byOther) {
      const decided = request?.request
      showInfoToast(`Someone already answered this. ${decided?.state !== MemoryRequestState.ALLOWED
        ? words.denied
        : decided.savedEntryId
          ? 'The change was saved as a new entry.'
          : words.allowed}`)
    }
    return true
  }
  catch (err) {
    if (isUnconfirmed(err))
      showWarnToastWithLoggedCause(`${noAnswerText(err, 'your answer')} Try again.`, err)
    else
      showWarnToast(formatErrorMessage(err), err)
    return false
  }
}

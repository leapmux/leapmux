import type { SearchController } from './createSearchController'
import type { ReviewJumpTarget } from '~/components/review/reviewJump'
import type { FileAnchored } from '~/lib/draftCommentFileAnchor'
import type { QuakeTerminalStore } from '~/stores/quakeTerminal.store'
import type { SideChatsStore } from '~/stores/sideChats.store'
import type { Tab } from '~/stores/tab.types'
import type { TabView } from '~/stores/tabView'
import { showWarnToast, showWarnToastWithLoggedCause } from '~/components/common/Toast'
import { sideChatAnchor } from '~/components/sidechat/sideChatSource'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { needsMergeBase } from '~/lib/anchorPlacement'
import { repoKey } from '~/stores/repoGit'
import { setReviewBase } from '~/stores/reviewBases'

/** Goes to the place that a side chat is about. A chat about lines gets a card between them, in the active workspace. */
export function showSideChatSource(chatId: string, deps: {
  sideChats: Pick<SideChatsStore, 'get' | 'openSaved' | 'collapse'>
  jumpToAnchor: (workerId: string, anchored: FileAnchored, target: Pick<ReviewJumpTarget, 'kind' | 'id'>) => void
}): void {
  const { sideChats } = deps
  const conversation = sideChats.get(chatId)
  const source = conversation?.source
  const anchor = sideChatAnchor(source)
  const target = anchor?.target
  if (!source || !target)
    return
  // A selection in rendered text has no line, so only the other two kinds get a card in the file.
  if (target.case === 'fileDiff' || target.case === 'fileLines') {
    // A chat without a question has no Worker. Only the footer of its file shows it, so its card is there already.
    if (conversation?.workerId)
      sideChats.openSaved(conversation.workerId, chatId, { kind: 'code' })
    sideChats.collapse(chatId, false)
    // Lines of a merge base show only against their own base. The base menu of the checkout shows the choice.
    if (needsMergeBase(anchor))
      setReviewBase(repoKey(source.workerId, target.value.workingDir), source.baseRef)
  }
  // A side chat records no repository and no branch.
  deps.jumpToAnchor(source.workerId, { anchor, repoRoot: '', branchName: '' }, { kind: 'sideChat', id: chatId })
}

const AGENT_CLOSED: Record<ReviewJumpTarget['kind'], string> = {
  comment: 'The agent tab for this comment is no longer open.',
  sideChat: 'The agent tab for this side chat is no longer open.',
}

/**
 * Shows the message of an agent that has no tab. After a failover, the message belongs to an earlier attempt of the
 * agent that has the tab now.
 */
export async function jumpToAttemptMessage(
  { workerId, agentId, seq, messageId, kind }: { workerId: string, agentId: string, seq: bigint, messageId: string, kind: ReviewJumpTarget['kind'] },
  deps: {
    /** The tab that the agent has now. */
    resolveTab: (agentId: string) => Promise<Tab | undefined>
    showAttemptMessage: SearchController['showAttemptMessage']
    /** Whether the user started no other jump after this one. */
    isCurrent: () => boolean
  },
): Promise<void> {
  const liveTab = await deps.resolveTab(agentId)
  if (!deps.isCurrent())
    return
  if (!liveTab || liveTab.id === agentId) {
    showWarnToast(AGENT_CLOSED[kind])
    return
  }
  deps.showAttemptMessage(liveTab, { agentId, workerId, targetSeq: seq, targetMessageId: messageId })
}

const TERMINAL_CLOSED: Record<ReviewJumpTarget['kind'], string> = {
  comment: 'The terminal for this comment is no longer open.',
  sideChat: 'The terminal for this side chat is no longer open.',
}

/** Shows the terminal that a draft comment or a side chat is about: its tab, or the Quake panel of its folder. */
export async function jumpToTerminal(
  { workerId, terminalId, workingDir, kind }: { workerId: string, terminalId: string, workingDir: string, kind: ReviewJumpTarget['kind'] },
  deps: {
    tabView: Pick<TabView, 'getById'>
    quakeStore: Pick<QuakeTerminalStore, 'findTabOfTerminal' | 'open'>
    revealTab: (tab: Tab) => void
    /** Whether the user started no other jump after this one. */
    isCurrent: () => boolean
  },
): Promise<void> {
  const terminalTab = deps.tabView.getById(TabType.TERMINAL, terminalId)
  if (terminalTab) {
    deps.revealTab(terminalTab)
    return
  }
  // A Quake terminal has no tab of its own. Its panel shows over any tab of its folder.
  let tab: Tab | undefined
  try {
    tab = await deps.quakeStore.findTabOfTerminal(terminalId, { workerId, workingDir })
  }
  catch (err) {
    if (deps.isCurrent())
      showWarnToastWithLoggedCause('Could not find out whether the terminal is still open. Try again.', err)
    return
  }
  if (!deps.isCurrent())
    return
  if (!tab) {
    showWarnToast(TERMINAL_CLOSED[kind])
    return
  }
  deps.revealTab(tab)
  void deps.quakeStore.open(tab)
}

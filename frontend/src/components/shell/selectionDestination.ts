import type { MruAgentEditorDeps } from './mruAgentEditorDeps'
import type { AgentSelectionDestination, SelectionSource } from '~/components/common/selectionDestination'
import type { AgentTab, Tab } from '~/stores/tab.types'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { cleanPath, detectFlavor, isAbsolute, pathEq, relativizePath, resolvePath, untildify } from '~/lib/paths'
import { getEditorRef, insertIntoAgentEditor } from '~/stores/editorRef.store'
import { isSteerableAgentTab } from '~/stores/tab.helpers'

/** What the ranks of an agent for a source read. */
export interface SourceAgentRankDeps {
  visibleAgentIds: () => ReadonlySet<string>
  checkout: (source: SelectionSource) => string
}

/** Whether `tab` is on the Worker and the checkout of `source`. */
export function onCheckoutOf(source: SelectionSource, checkout: SourceAgentRankDeps['checkout']): (tab: Tab) => boolean {
  const workerId = source.workerId
  const path = workerId ? checkout(source) : ''
  if (!path)
    return () => false
  const flavor = detectFlavor(path)
  const normalized = cleanPath(path, flavor)
  return tab => tab.workerId === workerId && pathEq(cleanPath(checkout(tab), flavor), normalized, flavor)
}

/** The agent of a source, and the source with each field that it lacks and that the agent knows. */
export function withSourceAgent(tabs: readonly Tab[], source: SelectionSource | undefined): { owner: Tab | undefined, context: SelectionSource } {
  const owner = source?.agentId
    ? tabs.find(tab => tab.type === TabType.AGENT && tab.id === source.agentId)
    : undefined
  return {
    owner,
    context: {
      agentId: source?.agentId,
      workerId: source?.workerId ?? owner?.workerId,
      gitToplevel: source?.gitToplevel ?? owner?.gitToplevel,
      workingDir: source?.workingDir ?? owner?.workingDir,
    },
  }
}

/**
 * The two first ranks of an agent for a source: the agent of the source, and then a visible agent on the
 * same checkout. Each resolver adds its own ranks after them.
 */
export function rankSourceAgent(
  tabs: readonly Tab[],
  source: SelectionSource | undefined,
  accepts: (tab: Tab) => tab is AgentTab,
  deps: SourceAgentRankDeps,
): AgentTab | undefined {
  const { owner, context } = withSourceAgent(tabs, source)
  if (owner && accepts(owner))
    return owner
  const sameCheckout = onCheckoutOf(context, deps.checkout)
  return tabs.filter(accepts).find(tab => sameCheckout(tab) && deps.visibleAgentIds().has(tab.id))
}

export function createSelectionDestinationResolver(deps: MruAgentEditorDeps & {
  isArchived: () => boolean
  acceptsComposerText: (agentId: string) => boolean
  visibleAgentIds: () => ReadonlySet<string>
  checkout: (source: SelectionSource) => string
  homeDir: (workerId: string) => string
}): (source?: SelectionSource) => AgentSelectionDestination | undefined {
  const isWritableAgent = (tab: Tab): tab is AgentTab =>
    tab.type === TabType.AGENT && isSteerableAgentTab(tab)
    && deps.acceptsComposerText(tab.id) && getEditorRef(tab.id)?.writable() !== false
  return (source) => {
    if (deps.isArchived())
      return undefined
    const tabs = deps.mruTabs()
    const { context } = withSourceAgent(tabs, source)
    const workerId = context.workerId
    const target = rankSourceAgent(tabs, source, isWritableAgent, deps) ?? tabs.find(isWritableAgent)
    if (!target)
      return undefined

    const title = target.title?.trim() || agentProviderLabel(target.agentProvider)
    const unavailable = () => deps.notify?.(`The composer for ${title} no longer accepts this insertion.`)
    return {
      agentId: target.id,
      workerId: target.workerId ?? '',
      title,
      formatSourcePath: (path) => {
        if (!workerId)
          return path
        const homeDir = deps.homeDir(workerId)
        const expanded = untildify(path, homeDir)
        const base = context.workingDir
        const absolute = base && !isAbsolute(expanded) && !expanded.startsWith('~')
          ? resolvePath(base, expanded)
          : expanded
        return isAbsolute(absolute) && target.workerId === workerId
          ? relativizePath(absolute, target.workingDir, homeDir)
          : absolute
      },
      insert: (markdown, mode = 'block') => {
        // The menu can stay open while the workspace switches or the tab closes.
        const live = deps.isArchived()
          ? undefined
          : deps.mruTabs().find(tab => tab.id === target.id && isWritableAgent(tab))
        if (!live || insertIntoAgentEditor(live.id, markdown, mode, {
          canInsert: () => deps.acceptsComposerText(live.id),
          onDropped: unavailable,
        }) === 'refused') {
          unavailable()
          return false
        }
        deps.activate(live)
        return true
      },
    }
  }
}

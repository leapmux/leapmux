import type { MruAgentEditorDeps } from './mruAgentEditorDeps'
import type { AgentSelectionDestination, SelectionSource } from '~/components/common/selectionDestination'
import type { AgentTab, Tab } from '~/stores/tab.types'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { cleanPath, detectFlavor, isAbsolute, pathEq, relativizePath, resolvePath, untildify } from '~/lib/paths'
import { getEditorRef, insertIntoAgentEditor } from '~/stores/editorRef.store'
import { isSteerableAgentTab } from '~/stores/tab.helpers'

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
    const owner = source?.agentId
      ? tabs.find(tab => tab.type === TabType.AGENT && tab.id === source.agentId)
      : undefined
    const sourceContext = {
      ...owner,
      ...source,
    }
    const workerId = sourceContext.workerId
    const checkout = workerId
      ? deps.checkout(sourceContext)
      : ''
    const visibleAgentIds = checkout
      ? deps.visibleAgentIds()
      : undefined
    const flavor = detectFlavor(checkout)
    const normalizedCheckout = cleanPath(checkout, flavor)
    const target = (owner && isWritableAgent(owner)
      ? owner
      : undefined) ?? tabs.find(tab =>
      visibleAgentIds?.has(tab.id)
      && tab.workerId === workerId
      && isWritableAgent(tab)
      && pathEq(cleanPath(deps.checkout(tab), flavor), normalizedCheckout, flavor),
    ) ?? tabs.find(isWritableAgent)
    if (!target || target.type !== TabType.AGENT)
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
        const base = sourceContext.workingDir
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

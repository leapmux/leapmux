import type { SelectionDestination, SelectionSource } from '~/components/common/selectionDestination'
import type { MruAgentEditorDeps } from '~/stores/editorRef.store'
import type { AgentTab, Tab } from '~/stores/tab.types'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { cleanPath, detectFlavor, isAbsolute, pathEq, relativizePath, resolvePath, untildify } from '~/lib/paths'
import { getEditorRef, insertIntoAgentEditor } from '~/stores/editorRef.store'
import { isSteerableAgentTab } from '~/stores/tab.helpers'

function isWritableAgent(tab: Tab): tab is AgentTab {
  return tab.type === TabType.AGENT && isSteerableAgentTab(tab) && getEditorRef(tab.id)?.writable() !== false
}

export function createSelectionDestinationResolver(deps: MruAgentEditorDeps & {
  isArchived: () => boolean
  visibleAgentIds: () => ReadonlySet<string>
  checkout: (source: SelectionSource) => string
  homeDir: (workerId: string) => string
}): (source?: SelectionSource) => SelectionDestination | undefined {
  return (source) => {
    if (deps.isArchived())
      return undefined
    const tabs = deps.mruTabs()
    const ownTab = source?.agentId
      ? tabs.find(tab => tab.id === source.agentId && isWritableAgent(tab))
      : undefined
    const workerId = source?.workerId
    const checkout = source?.workerId
      ? deps.checkout(source)
      : ''
    const visibleAgentIds = checkout
      ? deps.visibleAgentIds()
      : undefined
    const flavor = detectFlavor(checkout)
    const normalizedCheckout = cleanPath(checkout, flavor)
    const target = ownTab ?? tabs.find(tab =>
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
      title,
      formatSourcePath: (path) => {
        if (!workerId || target.workerId !== workerId)
          return path
        const homeDir = deps.homeDir(workerId)
        const expanded = untildify(path, homeDir)
        const base = source?.workingDir
        const absolute = base && !isAbsolute(expanded) && !expanded.startsWith('~')
          ? resolvePath(base, expanded)
          : expanded
        return isAbsolute(absolute)
          ? relativizePath(absolute, target.workingDir, homeDir)
          : path
      },
      insert: (markdown) => {
        // The menu can stay open while the workspace switches or the tab closes.
        const live = deps.isArchived()
          ? undefined
          : deps.mruTabs().find(tab => tab.id === target.id && isWritableAgent(tab))
        if (!live || insertIntoAgentEditor(live.id, markdown, 'block', unavailable) === 'refused') {
          unavailable()
          return
        }
        deps.activate(live)
      },
    }
  }
}

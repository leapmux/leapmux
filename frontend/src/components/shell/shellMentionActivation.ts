import type { LocalLinkActivationSource } from './localLinkActivation'
import type { MentionActivationRequest } from '~/components/chat/markdownMentionChips'
import type { LevelKey } from '~/components/memory/levelKeys'
import type { PathFlavor } from '~/lib/paths'
import type { Tab } from '~/stores/tab.types'
import { libraryArtifactAddress } from '~/components/artifacts/artifactCatalog'
import { artifactGroupAddress } from '~/components/artifacts/artifactGroupData'
import { levelKey } from '~/components/memory/levelKeys'
import { ignoreRepeatsUntilRelease } from '~/lib/heldKey'

export interface ShellMentionActivationDeps {
  findLiveTab: (tabId: string) => Tab | undefined
  revealTab: (tab: Tab) => void
  selectWorkspace: (workspaceId: string) => void
  revealWorkersSection: () => void
  openMemory: (target: { entryId?: string, level?: LevelKey }) => void
  openAutomation: (automationId: string) => void
  activeTabWorkerId: () => string | undefined
  activeWorkspaceId: () => string | undefined
  openArtifact: (address: ReturnType<typeof libraryArtifactAddress>, target: { workerId: string, workspaceId: string }) => void
  openArtifactGroup: (address: ReturnType<typeof artifactGroupAddress>, target: { workerId: string, workspaceId: string }) => void
  activateLocalLink: (rawHref: string, source: LocalLinkActivationSource) => void
  workerHomeDir: (workerId: string) => string
  workerFlavor: (workerId: string) => PathFlavor
}

export function createShellMentionActivator(deps: ShellMentionActivationDeps): (req: MentionActivationRequest) => void {
  return (req) => {
    const { mention, localLinks } = req
    if (mention.kind === 'agent' || mention.kind === 'terminal' || mention.kind === 'browser' || mention.kind === 'tab') {
      const tab = deps.findLiveTab(mention.id)
      if (tab) {
        ignoreRepeatsUntilRelease({ key: 'Enter' })
        deps.revealTab(tab)
      }
      return
    }
    if (mention.kind === 'workspace') {
      deps.selectWorkspace(mention.id)
      return
    }
    if (mention.kind === 'worker') {
      deps.revealWorkersSection()
      return
    }
    if (mention.kind === 'memory') {
      deps.openMemory({ entryId: mention.id })
      return
    }
    if (mention.kind === 'role') {
      deps.openMemory({ level: levelKey('role', mention.id) })
      return
    }
    if (mention.kind === 'automation') {
      deps.openAutomation(mention.id)
      return
    }
    if (mention.kind === 'artifact') {
      const workerId = mention.params.worker || deps.activeTabWorkerId() || ''
      const workspaceId = deps.activeWorkspaceId() ?? ''
      if (workerId && workspaceId) {
        deps.openArtifact(libraryArtifactAddress(mention.id, mention.params.rev ?? ''), {
          workerId,
          workspaceId,
        })
      }
      return
    }
    if (mention.kind === 'artifact-group') {
      const workerId = mention.params.worker || deps.activeTabWorkerId() || ''
      const workspaceId = deps.activeWorkspaceId() ?? ''
      if (workerId && workspaceId) {
        deps.openArtifactGroup(artifactGroupAddress(mention.id, { case: 'library', value: true }), {
          workerId,
          workspaceId,
        })
      }
      return
    }
    if (mention.kind === 'file' || mention.kind === 'dir' || mention.kind === 'branch' || mention.kind === 'worktree') {
      const workerId = mention.params.worker
      const path = mention.kind === 'branch' ? mention.params.dir : mention.id
      if (!path)
        return
      const workingDir = mention.kind === 'worktree' ? path : mention.params.dir || ''
      if (workerId) {
        const sameWorkerDir = localLinks?.workerId === workerId ? localLinks.workingDir : ''
        const resolvedWorkingDir = workingDir || sameWorkerDir
        const baseDir = resolvedWorkingDir || (localLinks?.workerId === workerId ? localLinks.baseDir : '')
        deps.activateLocalLink(path, {
          literalPath: true,
          workerId,
          baseDir,
          workingDir: resolvedWorkingDir,
          homeDir: deps.workerHomeDir(workerId),
          flavor: deps.workerFlavor(workerId),
        })
      }
      else if (localLinks?.workerId) {
        localLinks.onActivate(path, { literalPath: true, workingDir: workingDir || undefined })
      }
    }
  }
}

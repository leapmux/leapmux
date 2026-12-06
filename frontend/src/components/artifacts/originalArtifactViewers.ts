import type { ArtifactLink } from './artifactLinks'
import type { ArtifactTab } from '~/stores/tab.types'
import { createSignal } from 'solid-js'

type Viewer = Pick<ArtifactTab, 'id' | 'workspaceId' | 'workerId' | 'artifactAddress'>

interface OriginalViewer {
  link: ArtifactLink
  owner: string
}

export function createOriginalArtifactViewers(
  currentOwner: () => string | undefined,
  closeViewer: (workerId: string, tabId: string) => Promise<void>,
) {
  const [originals, setOriginals] = createSignal<readonly OriginalViewer[]>([])
  return {
    remember(link: ArtifactLink, owner: string) {
      setOriginals(entries => [
        ...entries.filter(entry => entry.owner !== owner || entry.link.workerId !== link.workerId || entry.link.sourceId !== link.sourceId),
        { link, owner },
      ])
    },
    clear() {
      setOriginals([])
    },
    closeFor(tab: Viewer | undefined) {
      const owner = currentOwner()
      const ref = tab?.artifactAddress?.ref
      if (!tab || !owner || !ref)
        return undefined
      const entry = originals().findLast(viewer => viewer.owner === owner && tab.id !== viewer.link.sourceId
        && tab.workerId === viewer.link.workerId && tab.workspaceId === viewer.link.workspaceId
        && ref.artifactId === viewer.link.artifactId && ref.revisionId === viewer.link.revisionId)
      if (!entry)
        return undefined
      const { link } = entry
      return async () => {
        if (currentOwner() !== owner || !originals().includes(entry))
          return false
        await closeViewer(link.workerId, link.sourceId)
        setOriginals(entries => entries.filter(item => item !== entry))
        return true
      }
    },
  }
}

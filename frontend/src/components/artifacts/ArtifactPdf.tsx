import type { ArtifactPdfSurfaceProps } from './ArtifactPdfSurface'
import { createLazyArtifactSurface } from './lazyArtifactSurface'

export const ArtifactPdf = createLazyArtifactSurface<ArtifactPdfSurfaceProps>({
  load: async () => (await import('./ArtifactPdfSurface')).ArtifactPdfSurface,
  loadingMessage: 'Loading PDF preview…',
  unavailableMessage: 'The PDF preview is unavailable.',
  keepMounted: true,
})

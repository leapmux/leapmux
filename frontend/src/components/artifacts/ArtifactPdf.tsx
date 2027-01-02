import type { ArtifactPdfSurfaceProps } from './ArtifactPdfSurface'
import { createLazySurface } from '~/components/common/lazySurface'

export const ArtifactPdf = createLazySurface<ArtifactPdfSurfaceProps>({
  load: async () => (await import('./ArtifactPdfSurface')).ArtifactPdfSurface,
  loadingMessage: 'Loading PDF preview…',
  unavailableMessage: 'The PDF preview is unavailable.',
  keepMounted: true,
})

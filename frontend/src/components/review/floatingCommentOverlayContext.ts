import type { Component } from 'solid-js'
import type { FloatingCommentOverlayProps } from './FloatingCommentOverlay'
import { createStableContext } from '~/lib/createStableContext'

/**
 * Provides `FloatingCommentOverlay` to nested markdown/artifact components
 * (`ArtifactOccurrence`) without introducing a static circular dependency
 * through `MarkdownText`.
 */
export const FloatingCommentOverlayContext = createStableContext<Component<FloatingCommentOverlayProps> | undefined>(
  'components/review/FloatingCommentOverlayContext',
  undefined,
)

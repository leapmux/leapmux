import type { Component } from 'solid-js'
import type { FloatingCommentOverlayProps } from './FloatingCommentOverlay'
import { createContext } from 'solid-js'

/**
 * Provides `FloatingCommentOverlay` to nested markdown/artifact components
 * (`ArtifactOccurrence`) without introducing a static circular dependency
 * through `MarkdownText`.
 */
export const FloatingCommentOverlayContext = createContext<Component<FloatingCommentOverlayProps> | undefined>(undefined)

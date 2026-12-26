import type { Component } from 'solid-js'
import Pin from 'lucide-solid/icons/pin'

/**
 * The pin that marks a pinned tab or place.
 *
 * `role="img"` is load-bearing, as it is on `StatusDot`: a screen reader may drop
 * the `aria-label` of an element that has no role.
 */
export const PinnedMarker: Component<{ class?: string, testId?: string }> = props => (
  <span class={props.class} role="img" aria-label="Pinned" data-testid={props.testId}>
    <Pin size={12} aria-hidden="true" />
  </span>
)

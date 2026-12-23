import type { Component } from 'solid-js'
import type { BannerActionsProps, BannerContentProps } from '~/components/chat/controls/types'
import { ControlRequestActions as BannerActions, ControlRequestContent as BannerContent } from '~/components/chat/ControlRequestBanner'

/**
 * The two banner halves, with the prompt that the composer supplies in the app.
 *
 * `ControlRequestContent` and `ControlRequestActions` classify nothing: they take
 * the request's prompt as a prop. A test renders one half as its own root, with no
 * composer above it, so these wrappers pass the request's own prompt. The prop is a
 * getter, so a test that swaps the request swaps the prompt.
 */
type HarnessContentProps = Omit<BannerContentProps, 'controlSurface'>
type HarnessActionsProps = Omit<BannerActionsProps, 'controlSurface'>

export const ControlRequestContent: Component<HarnessContentProps> = props => (
  <BannerContent {...props} controlSurface={props.request?.prompt} />
)

export const ControlRequestActions: Component<HarnessActionsProps> = props => (
  <BannerActions {...props} controlSurface={props.request?.prompt} />
)

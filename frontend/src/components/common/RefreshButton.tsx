import type { Component } from 'solid-js'
import type { IconButtonSize } from './IconButton'
import type { IconSizeName } from '~/components/common/Icon'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import { createSignal, onCleanup, onMount, splitProps } from 'solid-js'
import { IconButton, IconButtonState } from './IconButton'
import * as styles from './RefreshButton.css'

interface RefreshButtonProps {
  'onClick': (e: MouseEvent) => void
  'disabled'?: boolean | undefined
  /** Continuously spins the icon and disables the button while a refresh is in flight. */
  'loading'?: boolean | undefined
  'title'?: string
  'class'?: string
  /** Icon size token. Default: 'sm' */
  'iconSize'?: IconSizeName
  /** Container size token. Default: 'sm' */
  'size'?: IconButtonSize
  'data-testid'?: string | undefined
}

function prefersReducedMotion(): boolean {
  return typeof window !== 'undefined'
    && window.matchMedia?.('(prefers-reduced-motion: reduce)').matches === true
}

export const RefreshButton: Component<RefreshButtonProps> = (props) => {
  const [local, rest] = splitProps(props, [
    'onClick',
    'disabled',
    'loading',
    'class',
    'iconSize',
    'size',
  ])
  const [animating, setAnimating] = createSignal(false)
  const [finishingLoading, setFinishingLoading] = createSignal(false)
  let buttonEl: HTMLButtonElement | undefined

  const handleClick = (e: MouseEvent) => {
    const reducedMotion = prefersReducedMotion()
    local.onClick(e)
    if (reducedMotion)
      return
    if (local.loading) {
      // A controlled refresh can settle before one full 360deg turn (or before
      // the first paint). Keep `styles.loading` until `animationiteration`
      // completes the current turn so the icon never snaps back mid-rotation.
      if (!animating())
        setFinishingLoading(true)
      return
    }
    if (!finishingLoading())
      setAnimating(true)
  }

  const handleAnimationStart = () => {
    if (local.loading && !animating() && !prefersReducedMotion())
      setFinishingLoading(true)
  }

  const handleAnimationIteration = () => {
    if (!local.loading)
      setFinishingLoading(false)
  }

  const handleAnimationEnd = () => {
    if (local.loading && !prefersReducedMotion())
      setFinishingLoading(true)
    setAnimating(false)
  }

  const handleAnimationCancel = () => {
    setAnimating(false)
    setFinishingLoading(false)
  }

  onMount(() => {
    const el = buttonEl
    if (!el)
      return
    el.addEventListener('animationcancel', handleAnimationCancel)
    onCleanup(() => el.removeEventListener('animationcancel', handleAnimationCancel))
  })

  const buttonClass = () => {
    const parts: string[] = []
    if (local.class)
      parts.push(local.class)
    if (animating())
      parts.push(styles.spinning)
    else if (local.loading || finishingLoading())
      parts.push(styles.loading)
    return parts.join(' ')
  }

  return (
    <IconButton
      ref={(el) => { buttonEl = el }}
      icon={RefreshCw}
      iconSize={local.iconSize ?? 'sm'}
      size={local.size ?? 'sm'}
      state={local.disabled || local.loading
        ? IconButtonState.Disabled
        : IconButtonState.Enabled}
      data-refreshing={local.loading
        ? 'true'
        : undefined}
      onClick={handleClick}
      class={buttonClass()}
      onAnimationStart={handleAnimationStart}
      onAnimationIteration={handleAnimationIteration}
      onAnimationEnd={handleAnimationEnd}
      {...rest}
    />
  )
}

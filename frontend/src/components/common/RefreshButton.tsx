import type { Component } from 'solid-js'
import type { IconButtonSize } from './IconButton'
import type { IconSizeName } from '~/components/common/Icon'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import { createEffect, createSignal, splitProps } from 'solid-js'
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
  'data-testid'?: string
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

  // Clear one-shot click feedback whenever a controlled `loading` spin takes
  // over; infinite animations never fire `onAnimationEnd`, so leaving it set
  // would trigger an unintended extra spin after `loading` returns to false.
  createEffect(() => {
    if (local.loading)
      setAnimating(false)
  })

  const handleClick = (e: MouseEvent) => {
    const reducedMotion = typeof window !== 'undefined'
      && window.matchMedia?.('(prefers-reduced-motion: reduce)').matches === true
    if (!local.loading && !reducedMotion)
      setAnimating(true)
    local.onClick(e)
  }

  const buttonClass = () => {
    const parts: string[] = []
    if (local.class)
      parts.push(local.class)
    if (local.loading)
      parts.push(styles.loading)
    else if (animating())
      parts.push(styles.spinning)
    return parts.join(' ')
  }

  return (
    <IconButton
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
      onAnimationEnd={() => setAnimating(false)}
      {...rest}
    />
  )
}

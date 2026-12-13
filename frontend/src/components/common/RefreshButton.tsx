import type { Component } from 'solid-js'
import type { IconButtonSize } from './IconButton'
import type { IconSizeName } from '~/components/common/Icon'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import { createSignal, splitProps } from 'solid-js'
import { IconButton, IconButtonState } from './IconButton'
import * as styles from './RefreshButton.css'

interface RefreshButtonProps {
  'onClick': (e: MouseEvent) => void
  'disabled'?: boolean
  /** Continuously spins the icon and disables the button while a refresh is in flight. */
  'loading'?: boolean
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

  const handleClick = (e: MouseEvent) => {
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

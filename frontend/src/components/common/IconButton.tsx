import type { LucideIcon } from 'lucide-solid'
import type { Component, ComponentProps, JSX } from 'solid-js'
import type { IconSizeName } from './Icon'
import { Show, splitProps } from 'solid-js'
import { Icon } from './Icon'
import * as styles from './IconButton.css'
import { Spinner } from './Spinner'
import { Tooltip } from './Tooltip'

// ---------------------------------------------------------------------------
// Types
// ---------------------------------------------------------------------------

export enum IconButtonState {
  Enabled = 'enabled',
  Active = 'active',
  Disabled = 'disabled',
  Loading = 'loading',
}

export type IconButtonSize = 'sm' | 'md' | 'lg' | 'xl'

type ButtonHtmlAttributes = Omit<
  ComponentProps<'button'>,
  'class' | 'style' | 'disabled' | 'onClick' | 'children' | 'title'
>

export interface IconButtonProps extends ButtonHtmlAttributes {
  /** The lucide-solid icon component to render. */
  icon: LucideIcon
  /** Icon size token name. Default: 'sm' */
  iconSize?: IconSizeName
  /** Container size token. Default: none (intrinsic sizing). */
  size?: IconButtonSize
  /** Button state. Default: Enabled */
  state?: IconButtonState
  /** Additional CSS class(es). */
  class?: string
  /** Inline styles. */
  style?: JSX.CSSProperties
  /** Click handler. */
  onClick?: JSX.EventHandlerUnion<HTMLButtonElement, MouseEvent>
  /** Tooltip text shown on hover (rendered via portal to escape overflow:hidden). */
  title?: string
  /** Extra content rendered after the icon (e.g., dropdown arrow). */
  children?: JSX.Element
}

// ---------------------------------------------------------------------------
// Component
// ---------------------------------------------------------------------------

const sizeClassMap: Record<IconButtonSize, string> = {
  sm: styles.sizeSm,
  md: styles.sizeMd,
  lg: styles.sizeLg,
  xl: styles.sizeXl,
}

export const IconButton: Component<IconButtonProps> = (props) => {
  const [local, rest] = splitProps(props, [
    'icon',
    'iconSize',
    'size',
    'state',
    'class',
    'style',
    'onClick',
    'title',
    'aria-label',
    'children',
  ])

  const state = () => local.state ?? IconButtonState.Enabled
  const iconSz = () => local.iconSize ?? 'sm'
  const isDisabled = () =>
    state() === IconButtonState.Disabled || state() === IconButtonState.Loading
  const isLoading = () => state() === IconButtonState.Loading

  const isActive = () => state() === IconButtonState.Active

  const classes = () => {
    const parts: string[] = [styles.base]
    if (isActive())
      parts.push(styles.active)
    if (local.size)
      parts.push(sizeClassMap[local.size])
    if (local.class)
      parts.push(local.class)
    return parts.join(' ')
  }

  return (
    // `''` rather than undefined: `Tooltip` decides by truthiness, so the
    // empty string is its documented spelling for "nothing to show" and the
    // reactive read inside the JSX stays. Forward an explicit `aria-label` so
    // `Tooltip` preserves it when `title` differs (such as a shortcut hint or
    // disabled reason) instead of overwriting it with `title`.
    <Tooltip text={local.title ?? ''} ariaLabel={local['aria-label'] ?? true}>
      <button
        type="button"
        class={classes()}
        style={local.style}
        disabled={isDisabled()}
        // oxlint-disable-next-line solid/reactivity -- native event binding; onClick identity doesn't change at runtime
        onClick={local.onClick}
        {...rest}
      >
        <Show when={isLoading()} fallback={<Icon icon={local.icon} size={iconSz()} />}>
          <Spinner size={iconSz()} />
        </Show>
        {local.children}
      </button>
    </Tooltip>
  )
}

import type { Component, JSX } from 'solid-js'
import { children, Show } from 'solid-js'
import { compactControl } from '~/components/common/CompactControl.css'
import { Spinner } from '~/components/common/Spinner'
import * as styles from '../ControlRequestBanner.css'

/** Providers supply their native actions to one shared, wrapping row. */
export interface ControlActionRowProps {
  /** Actions that do not answer the request, such as Stop and Use Recommended. */
  secondary?: JSX.Element
  /** Question pagination. It wraps together with the decisions, so the primary action never stands alone below it. */
  navigation?: JSX.Element
  /** Options that qualify the decision. */
  leading?: JSX.Element
  /** Decisions on the request. */
  primary: JSX.Element
}

/** Action buttons use the compact metrics that switches and small pill groups share. */
export function actionButtonClass(outline?: boolean): string {
  return outline === true
    ? `${compactControl} outline`
    : compactControl
}

export interface ControlActionButtonProps {
  label: string
  /** What a screen reader hears while the action runs, such as "Submitting…". */
  busyLabel: string
  busy: boolean
  outline?: boolean | undefined
  disabled?: boolean | undefined
  testId: string
  onClick: () => void
  onMouseDown?: JSX.EventHandler<HTMLButtonElement, MouseEvent> | undefined
}

/**
 * An action button that shows only a circle while its action runs. The hidden label keeps its place, so the button
 * keeps its width and no button of the row moves.
 */
export const ControlActionButton: Component<ControlActionButtonProps> = props => (
  <button
    type="button"
    class={`${actionButtonClass(props.outline)} ${styles.controlActionButton}`}
    aria-label={props.busy ? props.busyLabel : undefined}
    disabled={props.disabled === true || props.busy}
    onMouseDown={event => props.onMouseDown?.(event)}
    onClick={() => props.onClick()}
    data-testid={props.testId}
  >
    <span style={{ visibility: props.busy ? 'hidden' : undefined }}>{props.label}</span>
    <Show when={props.busy}>
      <span class={styles.controlActionBusy}><Spinner /></span>
    </Show>
  </button>
)

export const ControlActionRow: Component<ControlActionRowProps> = (props) => {
  const secondary = children(() => props.secondary)
  const navigation = children(() => props.navigation)
  const leading = children(() => props.leading)
  const primary = children(() => props.primary)
  return (
    <div class={styles.controlFooter} data-testid="control-footer">
      <Show when={secondary.toArray().length > 0}>
        <div class={styles.controlFooterSecondary}>{secondary()}</div>
      </Show>
      <Show when={navigation.toArray().length > 0 || leading.toArray().length > 0 || primary.toArray().length > 0}>
        <div class={styles.controlFooterDecisions}>
          <Show when={navigation.toArray().length > 0}>
            <div class={styles.controlFooterNavigation}>{navigation()}</div>
          </Show>
          <Show when={leading.toArray().length > 0}>
            <div class={styles.controlRequestSwitches}>{leading()}</div>
          </Show>
          <div class={styles.controlFooterPrimaryDecisions}>{primary()}</div>
        </div>
      </Show>
    </div>
  )
}

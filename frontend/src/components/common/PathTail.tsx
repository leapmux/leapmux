import type { Component } from 'solid-js'
import { createMemo, Show } from 'solid-js'
import { Tooltip } from '~/components/common/Tooltip'
import { splitPathTail } from '~/lib/paths'
import * as styles from './PathTail.css'

export interface PathTailProps {
  /** Filesystem path to display with prefix-first truncation. */
  'path': string
  /** Optional class merged onto the outer wrapper alongside `pathTail`. */
  'class'?: string | undefined
  /** Render the directory prefix in `--muted-foreground` so the trailing name stands out. */
  'mutedPrefix'?: boolean | undefined
  /** Render the trailing segment with medium font weight. */
  'strongName'?: boolean | undefined
  /**
   * Show the full path in a `<Tooltip>` on hover. Pass `true` to reuse `path`
   * (shown only when clipped), or pass an explicit string such as the full
   * unrelativized path (shown always when it differs from `path`, or only when
   * clipped when it matches `path`).
   */
  'tooltip'?: string | boolean | undefined
  'data-testid'?: string | undefined
  'data-full-path'?: string | undefined
}

/**
 * Renders a filesystem path as a shrinkable parent prefix, its separator, and
 * a non-shrinking final segment (`prefix + sep + name === path`). Narrow
 * containers ellipsize the prefix while keeping the filename or folder name
 * visible.
 */
export const PathTail: Component<PathTailProps> = (props) => {
  const parts = createMemo(() => splitPathTail(props.path))
  const tooltipText = () => (props.tooltip === true
    ? props.path
    : typeof props.tooltip === 'string'
      ? props.tooltip
      : '')
  const tooltipShowWhen = () => (tooltipText() === props.path
    ? 'clipped'
    : 'always')
  const nameClass = () => {
    const classes = [styles.pathTailName]
    if (parts().sep)
      classes.push(styles.pathTailNameWithSep)
    if (props.strongName)
      classes.push(styles.pathTailNameStrong)
    return classes.join(' ')
  }
  const renderSpan = () => (
    <span
      class={props.class
        ? `${styles.pathTail} ${props.class}`
        : styles.pathTail}
      data-testid={props['data-testid']}
      data-full-path={props['data-full-path']}
    >
      <Show when={parts().prefix}>
        <span
          class={props.mutedPrefix
            ? `${styles.pathTailPrefix} ${styles.pathTailPrefixMuted}`
            : styles.pathTailPrefix}
        >
          {parts().prefix}
        </span>
      </Show>
      <Show when={parts().sep}>
        <span
          class={props.mutedPrefix
            ? `${styles.pathTailSep} ${styles.pathTailPrefixMuted}`
            : styles.pathTailSep}
        >
          {parts().sep}
        </span>
      </Show>
      <span class={nameClass()}>
        {parts().name}
      </span>
    </span>
  )
  return (
    <Show when={tooltipText()} fallback={renderSpan()}>
      {text => <Tooltip text={text()} showWhen={tooltipShowWhen()}>{renderSpan()}</Tooltip>}
    </Show>
  )
}

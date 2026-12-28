import type { JSX } from 'solid-js'
import { Show } from 'solid-js'
import { joinClassNames } from '~/lib/classNames'
import { ClippedText } from './ClippedText'
import * as styles from './ViewerHeader.css'

/** The title and controls stay above the viewer's scroll container. */
export function ViewerHeader(props: {
  title?: string | undefined
  leading?: JSX.Element
  children?: JSX.Element
  class?: string
  testId?: string
}) {
  return (
    <header class={joinClassNames(styles.header, props.class)} data-viewer-header="" data-testid={props.testId}>
      <div class={styles.leading}>
        <Show when={props.title}>
          {title => (
            <h2 class={styles.title}>
              <ClippedText text={title()} focusWhenClipped />
            </h2>
          )}
        </Show>
        {props.leading}
      </div>
      <div class={styles.controls}>{props.children}</div>
    </header>
  )
}

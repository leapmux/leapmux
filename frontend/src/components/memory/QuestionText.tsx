import type { Component } from 'solid-js'
import type { TextPiece } from './textChange'
import { For, Match, Switch } from 'solid-js'
import * as styles from './memory.css'

/** What a question changes in a text. The old words are struck through, and the new ones stand after them. */
export const QuestionText: Component<{ pieces: readonly TextPiece[] }> = props => (
  <For each={props.pieces}>
    {({ kind, text }) => (
      <Switch fallback={text}>
        <Match when={kind === 'old'}>
          <del class={styles.oldText}>{text.trimEnd()}</del>
          {/\s$/.test(text) && ' '}
        </Match>
        <Match when={kind === 'new'}>
          <ins class={styles.newText}>{text.trimEnd()}</ins>
          {/\s$/.test(text) && ' '}
        </Match>
      </Switch>
    )}
  </For>
)

/** Both texts as a whole, for a tooltip that has no colours. */
export function questionTooltip(pieces: readonly TextPiece[]): string {
  const without = (kind: TextPiece['kind']) => pieces.filter(piece => piece.kind !== kind).map(piece => piece.text).join('').trim()
  const before = without('new')
  const after = without('old')
  return before === after
    ? after
    : [before && `Now: ${before}`, `Proposed: ${after}`].filter(Boolean).join('\n')
}

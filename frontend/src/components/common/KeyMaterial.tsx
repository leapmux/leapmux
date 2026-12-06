import type { Component } from 'solid-js'
import Check from 'lucide-solid/icons/check'
import Copy from 'lucide-solid/icons/copy'
import { createMemo, createSignal, createUniqueId, For } from 'solid-js'
import { copyTextToClipboard } from '~/lib/clipboard'
import { IconButton } from './IconButton'
import * as styles from './KeyMaterial.css'

interface KeyMaterialValueProps {
  value: string
  class?: string | undefined
  testId?: string | undefined
}

export interface KeyMaterialPart {
  text: string
  group: 'a' | 'b' | null
  gapAfter: boolean
}

/** Split canonical key text into neutral structure and colored content groups. */
export function tokenizeKeyMaterial(value: string): KeyMaterialPart[] {
  let groupIndex = 0
  return (value.match(/^SHA256:|\S{1,4}|\s+/gu) ?? []).map((text, index, all) => {
    const neutral = text === 'SHA256:' || /^\s+$/u.test(text)
    const group = neutral
      ? null
      : groupIndex++ % 2 === 0
        ? 'a'
        : 'b'
    return {
      text,
      group,
      gapAfter: /\S$/u.test(text) && /^\S/u.test(all[index + 1] ?? ''),
    }
  })
}

/** Group adjacent characters visually. The text nodes hold the original value. */
export const KeyMaterialValue: Component<KeyMaterialValueProps> = (props) => {
  const parts = createMemo(() => tokenizeKeyMaterial(props.value))
  return (
    <code class={[styles.value, props.class].filter(Boolean).join(' ')} data-testid={props.testId}>
      <For each={parts()}>
        {part => (
          <span
            class={styles.group}
            classList={{
              [styles.groupA]: part.group === 'a',
              [styles.groupB]: part.group === 'b',
              [styles.gapAfter]: part.gapAfter,
            }}
            data-key-material-group={part.group ?? undefined}
          >
            {part.text}
          </span>
        )}
      </For>
    </code>
  )
}

interface KeyMaterialProps extends KeyMaterialValueProps {
  label: string
  copyLabel: string
  scrollable?: boolean
}

export const KeyMaterial: Component<KeyMaterialProps> = (props) => {
  const labelId = createUniqueId()
  const [copied, setCopied] = createSignal<string>()
  const hasCopied = () => copied() === props.value
  const actionLabel = () => hasCopied()
    ? 'Copied'
    : props.copyLabel

  async function copy(): Promise<void> {
    const text = props.value
    if (await copyTextToClipboard(text))
      setCopied(text)
  }

  return (
    <div class={styles.field}>
      <div class={styles.heading}>
        <span id={labelId}>{props.label}</span>
        <IconButton
          icon={hasCopied()
            ? Check
            : Copy}
          title={actionLabel()}
          aria-label={actionLabel()}
          onClick={() => void copy()}
        />
      </div>
      <div
        class={styles.well}
        classList={{ [styles.scrollable]: props.scrollable }}
        role={props.scrollable ? 'region' : undefined}
        tabIndex={props.scrollable ? 0 : undefined}
        aria-labelledby={props.scrollable ? labelId : undefined}
      >
        <KeyMaterialValue value={props.value} class={props.class} testId={props.testId} />
      </div>
    </div>
  )
}

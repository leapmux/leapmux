import type { Component } from 'solid-js'
import { createMemo, createSignal, createUniqueId, For, Show } from 'solid-js'
import { MarkdownText } from '~/components/chat/MarkdownText'
import { CollapsibleToggle } from '~/components/common/CollapsibleToggle'
import * as styles from './memory.css'

/** A text with more than this many characters or lines starts collapsed. */
const LONG_TEXT = { characters: 600, lines: 8 }

/** Text of an agent kept as plain text, with inline backtick spans styled as code and never parsed as full Markdown. */
const PlainText: Component<{ text: string }> = (props) => {
  // Every second piece stood between two backticks.
  const pieces = createMemo(() => props.text.split(/`([^`\n]+)`/).map((text, i) => ({ text, isCode: i % 2 === 1 })))
  return (
    <For each={pieces()}>
      {({ text, isCode }) => (isCode
        ? <code class={styles.inlineCode}>{text}</code>
        : text)}
    </For>
  )
}

export interface MemoryTextProps {
  text: string
  /**
   * Whether only the user can write this text, as the instructions of a level and of a role. It shows its Markdown then.
   * An agent can write an entry, so an entry stays plain text with inline code styled: a formatted link would hide its target.
   */
  formatted?: boolean
}

/** A text of the memory. A long one shows its start, until the user opens it. */
export const MemoryText: Component<MemoryTextProps> = (props) => {
  const id = createUniqueId()
  const [open, setOpen] = createSignal(false)
  const isLong = createMemo(() => props.text.length > LONG_TEXT.characters || props.text.split('\n').length > LONG_TEXT.lines)
  return (
    <>
      <Show
        when={props.formatted}
        fallback={(
          <p id={id} class={styles.entryText} classList={{ [styles.entryTextClipped]: isLong() && !open() }}>
            <PlainText text={props.text} />
          </p>
        )}
      >
        <div id={id} class={styles.formattedText} classList={{ [styles.formattedTextClipped]: isLong() && !open() }}>
          <MarkdownText text={props.text} />
        </div>
      </Show>
      <Show when={isLong()}>
        <CollapsibleToggle expanded={open()} onToggle={() => setOpen(on => !on)} moreLabel="Show More" controls={id} />
      </Show>
    </>
  )
}

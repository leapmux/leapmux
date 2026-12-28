import type { JSX } from 'solid-js'
import type { ChatImageResolution } from './chatImageResolve'
import type { MessageContextResolver } from './messageContextResolver'
import { createEffect, createMemo, createSignal, Match, on, onCleanup, Switch } from 'solid-js'
import { PanZoomImage } from '~/components/common/PanZoomImage'
import * as styles from '~/components/fileviewer/FileViewer.css'
import { decodeImageBytes } from '~/lib/imageBlocks'
import { mermaidDiagrams } from '~/lib/markdownSegments'
import { getCachedMarkdownDocument, requestMarkdownDocument } from '~/lib/renderMarkdown'
import { requestMermaidSvg } from '~/lib/renderMermaid'
import { resolveChatImage } from './chatImageResolve'
import { MermaidViewport } from './MermaidBlock'

/**
 * An IMAGE tab resolves a tool image or Mermaid diagram from its message.
 *
 * The tab stores only `(agentId, seq, imageIndex)`, so this component does the
 * finding -- from the chat store's loaded window when the message is still
 * there, else with one `GetAgentMessages` lookup over E2EE. That indirection is the
 * point: the pixels never enter tab state, so the hub never sees them and no
 * screenshot rides along in a layer that is swept and mirrored for other
 * reasons.
 *
 * Rendering reuses `PanZoomImage` -- the same pane, toolbar and pinch-zoom the
 * file viewer uses for an image on disk.
 */
export function ChatImageViewer(props: {
  workerId: string
  agentId: string
  seq: bigint
  imageIndex: number
  /** The tab title supplies alternative text when the provider supplies no image description. */
  title?: string
  messages: MessageContextResolver | undefined
}): JSX.Element {
  const [resolution, setResolution] = createSignal<ChatImageResolution>({ status: 'pending' })

  // The tile passes each prop through a getter over the whole image tab, so a
  // patch of the tab notifies every prop, even one whose value it kept. A memo
  // passes the notification on only when its value changes.
  const workerId = createMemo(() => props.workerId)
  const agentId = createMemo(() => props.agentId)
  const seq = createMemo(() => props.seq)
  const imageIndex = createMemo(() => props.imageIndex)
  const messages = createMemo(() => props.messages)

  // `on()` keeps these values as the complete dependency list. A bare effect
  // tracks whatever its body reads, and this body reads the chat store:
  // `resolveChatImage` is async, so it runs synchronously as far as the first
  // `await`, and when the message is already in the loaded window it reaches
  // none -- `getLoadedMessageBySeq` walks `messagesByAgent` inside the effect.
  // The effect then re-runs for every row the agent appends, and each re-run
  // resets the resolution to `pending`: `PanZoomImage` unmounts, its blob URL is
  // revoked, the pan is lost, and the image decodes again. `on()` runs the body
  // untracked, and the memos above change only with a value, so only a new
  // reference resolves again.
  createEffect(on(
    () => ({
      workerId: workerId(),
      agentId: agentId(),
      seq: seq(),
      imageIndex: imageIndex(),
      messages: messages(),
    }),
    (ref) => {
      let live = true
      onCleanup(() => {
        live = false
      })
      setResolution({ status: 'pending' })
      // A resolution that lands after the props moved on belongs to a reference
      // nobody is looking at; writing it would show the previous tab's image.
      void resolveChatImage(ref, ref.messages).then((next) => {
        if (live)
          setResolution(next)
      })
    },
  ))

  // A memo, not a plain accessor: an image is megabytes, and base64-decoding it
  // again on any unrelated reactive tick in this component would be the most
  // expensive thing on the screen. It recomputes only when the resolution does.
  const bytes = createMemo(() => {
    const r = resolution()
    return r.status === 'ready'
      ? decodeImageBytes(r.source)
      : null
  })
  const imageDescription = () => {
    const r = resolution()
    return r.status === 'ready'
      ? r.source.description
      : undefined
  }

  // Once the document is ready, stop tracking unrelated Markdown worker
  // completions. A new message must not reset a diagram's zoom or pan.
  const diagramSource = createMemo(() => {
    const current = resolution()
    if (current.status !== 'markdown')
      return undefined
    const options = { artifactBlocks: true }
    const document = getCachedMarkdownDocument(current.text, options)
      ?? requestMarkdownDocument(current.text, undefined, options)
    if (!document)
      return undefined
    const segment = document.kind === 'rich' ? mermaidDiagrams(document.segments)[current.index] : undefined
    return segment && !segment.open ? { source: segment.source, createdAt: current.createdAt } : null
  })
  const diagram = createMemo(() => {
    const input = diagramSource()
    if (!input)
      return input
    const result = requestMermaidSvg(input.source, { createdAt: input.createdAt })
    if (!result)
      return undefined
    return result.ok ? { result, source: input.source } : null
  })

  return (
    <Switch fallback={<div class={styles.loadingState}>Loading image…</div>}>
      <Match when={diagram()}>
        {shown => <MermaidViewport result={shown().result} source={shown().source} />}
      </Match>
      <Match when={diagram() === null}>
        <div class={styles.errorState}>This diagram is unavailable.</div>
      </Match>
      <Match when={bytes()}>
        {decoded => (
          <PanZoomImage
            content={decoded().content}
            mimeType={decoded().mimeType}
            name={imageDescription() || props.title || 'Image'}
          />
        )}
      </Match>
      <Match when={resolution().status === 'gone'}>
        <div class={styles.errorState}>
          This image is no longer in the conversation.
        </div>
      </Match>
      <Match when={resolution().status === 'error'}>
        <div class={styles.errorState}>
          {(resolution() as { status: 'error', message: string }).message}
        </div>
      </Match>
      {/* Resolved, and the bytes will not decode. `ImageResultView` draws a
          click target only for an image `imageRenderInfo` accepts, and this
          decoder now asks the same function, so a picture the row drew always
          decodes here.
          It stays reachable on purpose for the case the click cannot cover: the
          tab stores (agent, seq, index) rather than the bytes, so a message that
          merges in place can put a different source at index N between the click
          and the re-resolve. The alternative is the `fallback` below --
          "Loading image…" forever, on a tab that will never load. A sentence
          beats a spinner. */}
      <Match when={resolution().status === 'ready'}>
        <div class={styles.errorState}>
          This image cannot be displayed here.
        </div>
      </Match>
    </Switch>
  )
}

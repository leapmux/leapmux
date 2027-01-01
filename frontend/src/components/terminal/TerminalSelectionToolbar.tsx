import type { Terminal } from '@xterm/xterm'
import type { Component } from 'solid-js'
import type { FileAttachment } from '~/components/chat/attachments'
import type { SelectionAction } from '~/components/common/SelectionActions'
import type { SelectionCommentTarget } from '~/components/common/selectionComment'
import { create } from '@bufbuild/protobuf'
import { createEffect, createMemo, createSignal, on, onCleanup, Show, untrack, useContext } from 'solid-js'
import { toReviewDraftAttachments } from '~/components/chat/attachments'
import { ContextSelectionComposer } from '~/components/common/ContextSelectionActions'
import { SelectionActions } from '~/components/common/SelectionActions'
import { createSelectionToolbar, SelectionToolbar } from '~/components/common/SelectionToolbar'
import { FloatingCommentOverlay } from '~/components/review/FloatingCommentOverlay'
import { useSideChatStarter } from '~/components/sidechat/sideChatStarter'
import { ReviewCommentAnchorSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { boundingBox } from '~/lib/boundingBox'
import { copyTextToClipboard } from '~/lib/clipboard'
import { fenceCode } from '~/lib/quoteUtils'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { useUnsavedComment } from '~/stores/unsavedComments'
import { terminalLineCount, terminalSelectionRects } from './terminalSelection'

/** What the toolbar needs to describe a terminal. */
export interface TerminalSelectionSource {
  workerId: string
  terminalId: string
  title: string
  workingDir: string
}

/** The toolbar and the comment editor of a selection in a terminal. */
export const TerminalSelectionToolbar: Component<{
  terminal: Terminal
  /** The element that the terminal is in. */
  host: HTMLElement
  source: TerminalSelectionSource
  /** False while the terminal is off screen, and while Find owns the selection. */
  enabled: boolean
  workspaceArchived?: boolean | undefined
}> = (props) => {
  const resolveDestination = useContext(ContextSelectionComposer)
  const draftComments = useContext(DraftCommentsContext)
  const terminal = untrack(() => props.terminal)
  // The text from the time of the selection. A program can draw over the selected rows, and then the terminal
  // holds another text at the same place.
  const [text, setText] = createSignal('')
  const unsavedComment = useUnsavedComment<{ target: SelectionCommentTarget, rect: DOMRect | undefined }>(draftComments?.unsavedComments, () => `terminal:${props.source.workerId}:${props.source.terminalId}`)
  const pendingComment = () => unsavedComment().target()

  const toolbarTarget = () => {
    if (!untrack(text))
      return null
    const rects = terminalSelectionRects(terminal)
    const last = rects.at(-1)
    return {
      anchor: last ?? { top: 0, bottom: 0, right: 0 },
      rects,
      clipFrom: props.host,
      nativeSelection: false,
    }
  }
  const toolbar = createSelectionToolbar({ target: toolbarTarget, onTargetGone: () => toolbar.hide() })

  const show = () => {
    const target = toolbarTarget()
    if (target) {
      toolbar.showAt(target)
      // The selection can already be out of view.
      toolbar.scheduleReposition()
    }
  }
  const onSelection = () => untrack(() => {
    setText(terminal.getSelection())
    if (text() && props.enabled)
      show()
    else
      toolbar.hide()
  })
  const listeners = [
    terminal.onSelectionChange(onSelection),
    // Output, a scroll, and a new size move the selected rows.
    terminal.onRender(() => toolbar.scheduleReposition()),
    terminal.onResize(() => toolbar.scheduleReposition()),
  ]
  // A primary press starts another selection, or ends this one, and only the end of the press tells which one.
  // `onSelectionChange` cannot tell it: xterm compares the range with the last one that it reported, which
  // `clearSelection` does not reset, so it reports nothing when a drag selects the same cells again. Any other
  // button keeps the selection, and with it the toolbar.
  const host = untrack(() => props.host)
  const page = host.ownerDocument
  const onPress = (event: MouseEvent) => {
    if (event.button !== 0)
      return
    toolbar.hide()
    // The press can end outside the terminal.
    page.addEventListener('mouseup', onSelection, { capture: true, once: true })
  }
  host.addEventListener('mousedown', onPress, true)
  onCleanup(() => {
    host.removeEventListener('mousedown', onPress, true)
    page.removeEventListener('mouseup', onSelection, true)
    for (const listener of listeners)
      listener.dispose()
  })
  createEffect(on(() => props.enabled, enabled => enabled && untrack(text) ? show() : toolbar.hide(), { defer: true }))

  const origin = () => ({ workerId: props.source.workerId, workingDir: props.source.workingDir })
  const destination = createMemo(() => text() ? resolveDestination?.(origin()) : undefined)
  const sideChat = useSideChatStarter({
    workerId: () => props.source.workerId,
    label: () => props.source.title,
    origin,
  })
  const anchor = () => create(ReviewCommentAnchorSchema, {
    target: {
      case: 'terminal',
      value: {
        terminalId: props.source.terminalId,
        terminalTitle: props.source.title,
        workingDir: props.source.workingDir,
        lineCount: terminalLineCount(text()),
      },
    },
  })
  const selectionRect = () => {
    return boundingBox(terminalSelectionRects(terminal)) ?? props.host.getBoundingClientRect()
  }
  /** An action that worked clears the selection, and that hides the toolbar. */
  const finish = (succeeded: boolean) => {
    if (succeeded)
      terminal.clearSelection()
  }

  const handleAction = (action: SelectionAction) => {
    const selected = text()
    if (action === 'copy') {
      void copyTextToClipboard(selected).then(finish)
      return
    }
    finish(destination()?.insert(fenceCode(selected)) === true)
  }
  const saveComment = async (body: string, attachments: readonly FileAttachment[]): Promise<boolean> => {
    const pending = pendingComment()
    if (!pending || !draftComments)
      return false
    await draftComments.addComment(props.source.workerId, {
      comment: {
        anchor: pending.target.anchor,
        quotedHunk: pending.target.quotedHunk,
        body,
        attachments: toReviewDraftAttachments(attachments),
      },
    })
    return true
  }

  return (
    <>
      <SelectionToolbar controller={toolbar}>
        <SelectionActions
          subject="Terminal selection"
          destinationTitle={destination()?.title}
          testId={action => `${action}-selection-button`}
          onAction={handleAction}
          comment={draftComments
            ? {
                disabledReason: props.workspaceArchived ? 'Unarchive this workspace to add comments.' : undefined,
                onStart: () => {
                  unsavedComment().setTarget({ target: { anchor: anchor(), quotedHunk: text() }, rect: selectionRect() })
                  finish(true)
                },
              }
            : undefined}
          sideChat={sideChat()
            ? {
                disabledReason: sideChat()!.disabledReason(),
                agentTitle: sideChat()!.agentTitle(),
                onStart: () => finish(sideChat()!.start({ anchor: anchor(), excerpt: text(), rect: selectionRect(), element: props.host })),
              }
            : undefined}
        />
      </SelectionToolbar>
      <Show when={pendingComment()}>
        {pending => (
          <FloatingCommentOverlay
            container={() => props.host}
            workerId={() => props.source.workerId}
            comments={() => []}
            pendingTarget={() => pending().target}
            pendingAnchorRect={() => pending().rect}
            onSavePending={saveComment}
            onCancelPending={() => unsavedComment().close()}
            pendingDraft={unsavedComment()}
            disabled={props.workspaceArchived}
          />
        )}
      </Show>
    </>
  )
}

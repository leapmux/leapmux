import type { ToolHeaderActionsCallerProps, ToolHeaderActionsLayoutProps } from './messageActions'
import ArrowsFromAxisDashedHorizontal from 'lucide-solid/icons/arrows-from-axis-dashed-horizontal'
import ArrowsToAxisDashedHorizontal from 'lucide-solid/icons/arrows-to-axis-dashed-horizontal'
import { describe, expect, it, vi } from 'vitest'
import { buildMessageActions, leadingActions, trailingActions } from './messageActions'

function ids(caller?: ToolHeaderActionsCallerProps, layout?: ToolHeaderActionsLayoutProps) {
  return buildMessageActions(caller, layout).map(a => a.id)
}

describe('buildMessageActions', () => {
  it('offers nothing for a row with no actions', () => {
    expect(ids()).toEqual([])
    expect(ids({}, {})).toEqual([])
  })

  it('offers only the JSON copy for a plain message', () => {
    expect(ids({}, {
      onCopyJson: () => {},
    })).toEqual(['copy-json'])
  })

  it('adds the quotable pair when the provider extracted text', () => {
    expect(ids(
      {
        onCopyMarkdown: () => {},
        onReply: () => {},
      },
      {
        onCopyJson: () => {},
      },
    )).toEqual(['copy-json', 'copy-markdown', 'quote'])
  })

  it('adds the tool-result actions the provider metadata gates', () => {
    expect(ids(
      {
        onCopyContent: () => {},
      },
      {
        onCopyJson: () => {},
        hasDiff: true,
        onToggleDiffView: () => {},
        onToggleExpand: () => {},
      },
    )).toEqual([
      'copy-json',
      'copy-content',
      'diff-view',
      'expand',
    ])
  })

  it('withholds the diff toggle when the result has no diff', () => {
    // `hasDiff` and the handler are separate gates, and both must hold.
    expect(ids({}, {
      onToggleDiffView: () => {},
    })).toEqual([])
    expect(ids({}, { hasDiff: true })).toEqual([])
  })

  it('labels each copy for its own scope', () => {
    const actions = buildMessageActions(
      {
        onCopyMarkdown: () => {},
        onCopyContent: () => {},
        copyContentLabel: 'Copy Command',
      },
      {
        onCopyJson: () => {},
      },
    )
    expect(actions.map(a => a.label)).toEqual(['Copy Raw JSON', 'Copy Markdown', 'Copy Command'])
  })

  it('falls back to a bare Copy when the renderer named no content label', () => {
    const [action] = buildMessageActions({
      onCopyContent: () => {},
    }, {})
    // The suite's own contract: an onCopyContent caller gets one action; the guard is type-level alone.
    if (action === undefined)
      throw new Error('expected a copy action')
    expect(action.label).toBe('Copy')
  })

  it('reports the copied state in the label', () => {
    const actions = buildMessageActions(
      {
        onCopyMarkdown: () => {},
        markdownCopied: true,
      },
      {
        onCopyJson: () => {},
        jsonCopied: true,
      },
    )
    expect(actions.map(a => a.label)).toEqual(['Copied', 'Copied'])
  })

  it('uses the label and icon for the action each toggle performs', () => {
    const unified = buildMessageActions({}, {
      hasDiff: true,
      diffView: 'unified',
      onToggleDiffView: () => {},
      expanded: false,
      onToggleExpand: () => {},
    })
    expect(unified.map(a => a.label)).toEqual(['Switch to Split View', 'Expand'])
    expect(unified.find(a => a.id === 'expand')?.icon).toBe(ArrowsFromAxisDashedHorizontal)

    const split = buildMessageActions({}, {
      hasDiff: true,
      diffView: 'split',
      onToggleDiffView: () => {},
      expanded: true,
      onToggleExpand: () => {},
    })
    expect(split.map(a => a.label)).toEqual(['Switch to Unified View', 'Collapse'])
    expect(split.find(a => a.id === 'expand')?.icon).toBe(ArrowsToAxisDashedHorizontal)
  })

  it('uses the renderer expand label when the row supplies one', () => {
    const [action] = buildMessageActions({}, {
      onToggleExpand: () => {},
      expandLabel: 'Show 40 more lines',
    })
    // An expand toggle always yields its action; the guard is type-level alone.
    if (action === undefined)
      throw new Error('expected an expand action')
    expect(action.label).toBe('Show 40 more lines')
  })

  it('runs the handler the caller supplied', () => {
    const onReply = vi.fn()
    const [action] = buildMessageActions({ onReply }, {})
    // An onReply caller always gets its quote action; the guard is type-level alone.
    if (action === undefined)
      throw new Error('expected a reply action')
    action.run()
    expect(onReply).toHaveBeenCalledTimes(1)
  })

  // The expand toggle sits inside a header that is itself click-to-expand.
  it('marks only the expand toggle as needing the event stopped', () => {
    const actions = buildMessageActions(
      {
        onReply: () => {},
      },
      {
        onCopyJson: () => {},
        onToggleExpand: () => {},
      },
    )
    expect(actions.filter(a => a.stopPropagation).map(a => a.id)).toEqual(['expand'])
  })
})

describe('the Ask in Side Chat action', () => {
  const caller = { onCopyMarkdown: () => {}, onCopyContent: () => {}, onReply: () => {}, onPaste: () => {}, onAskSideChat: vi.fn(), sideChatAgentTitle: 'Planner' }
  const actions = () => buildMessageActions(caller, { onCopyJson: () => {} })

  it('stands before Paste, so the reversed menu shows it after Paste', () => {
    expect(actions().map(a => a.id)).toEqual(['copy-json', 'copy-markdown', 'copy-content', 'side-chat', 'paste', 'quote'])
    expect(leadingActions(actions(), false).map(a => a.id)).toEqual(['copy-json', 'copy-markdown', 'copy-content', 'side-chat', 'paste', 'quote'])
    expect(leadingActions(actions(), true).map(a => a.id)).toEqual(['quote', 'paste', 'side-chat', 'copy-json', 'copy-markdown', 'copy-content'])
  })

  it('tells which agent answers, and is absent without one', () => {
    const action = actions().find(a => a.id === 'side-chat')!
    expect(action).toMatchObject({ label: 'Ask in Side Chat…', tooltip: 'Ask in Side Chat → Planner' })
    action.run()
    expect(caller.onAskSideChat).toHaveBeenCalledOnce()
    expect(ids({ onReply: () => {} })).toEqual(['quote'])
  })
})

describe('leadingActions', () => {
  const all = () => buildMessageActions(
    {
      onCopyMarkdown: () => {},
      onCopyContent: () => {},
      onReply: () => {},
    },
    {
      onCopyJson: () => {},
      hasDiff: true,
      onToggleDiffView: () => {},
      onToggleExpand: () => {},
    },
  )

  it('reads copies-then-quote on an ordinary row', () => {
    expect(leadingActions(all(), false).map(a => a.id))
      .toEqual([
        'copy-json',
        'copy-markdown',
        'copy-content',
        'quote',
      ])
  })

  it('moves quote to second on a mirrored row so it lands nearest the bubble', () => {
    expect(leadingActions(all(), true).map(a => a.id))
      .toEqual([
        'quote',
        'copy-json',
        'copy-markdown',
        'copy-content',
      ])
  })

  it('skips an action the row does not offer, in both orders', () => {
    const some = buildMessageActions({
      onReply: () => {},
    }, {
      onCopyJson: () => {},
    })
    expect(leadingActions(some, false).map(a => a.id)).toEqual(['copy-json', 'quote'])
    expect(leadingActions(some, true).map(a => a.id)).toEqual(['quote', 'copy-json'])
  })

  it('never includes a trailing toggle', () => {
    expect(leadingActions(all(), false).map(a => a.id)).not.toContain('expand')
    expect(leadingActions(all(), false).map(a => a.id)).not.toContain('diff-view')
  })
})

describe('trailingActions', () => {
  it('keeps the view toggles in a fixed order', () => {
    const actions = buildMessageActions({}, {
      hasDiff: true,
      onToggleDiffView: () => {},
      onToggleExpand: () => {},
    })
    expect(trailingActions(actions).map(a => a.id)).toEqual(['diff-view', 'expand'])
  })

  it('is empty when the row has neither toggle', () => {
    expect(trailingActions(buildMessageActions({}, {
      onCopyJson: () => {},
    }))).toEqual([])
  })
})

import { afterEach, describe, expect, it, vi } from 'vitest'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { TEST_ACCOUNT, TEST_USER_ID } from '~/test-support/testAccount'

// The caches in memory that hold text of the account outlive a session on purpose.
// A deletion of the account's data must empty each of them.
//
// Each case loads the modules again, because the setup of the suite drops every
// subscriber that a module registered while it loaded.

/** Fill the cache, and return whether it still holds the text of the account. */
type Cache = () => Promise<{ holdsText: () => boolean }>

const caches: Record<string, Cache> = {
  'the rendered Markdown': async () => {
    const { prefetchMarkdownDocument, _getMarkdownCacheSize } = await import('~/lib/renderMarkdown')
    prefetchMarkdownDocument('# Secret plan')
    await settleWorkerReplies()
    expect(_getMarkdownCacheSize()).toBeGreaterThan(0)
    return {
      holdsText: () => _getMarkdownCacheSize() > 0,
    }
  },
  'the drawn diagrams': async () => {
    vi.doMock('~/lib/mermaidWorkerClient', () => ({
      renderMermaidInWorker: async () => ({
        ok: true,
        svg: '<svg/>',
        width: 1,
        height: 1,
        diagramType: 'flowchart',
      }),
    }))
    const { getCachedMermaidSvg, requestMermaidSvg } = await import('~/lib/renderMermaid')
    const source = 'flowchart TD\n  Secret --> Plan'
    requestMermaidSvg(source)
    await vi.waitFor(() => expect(getCachedMermaidSvg(source)).toBeDefined())
    return {
      holdsText: () => getCachedMermaidSvg(source) !== undefined,
    }
  },
  'the diffs of files': async () => {
    const { requestComputedDiff } = await import('~/components/chat/diff/diffWorkerClient')
    // A new object each time, so that only the cache of the contents can answer.
    const request = () => requestComputedDiff({ kind: 'texts', oldText: 'a\nsecret\n', newText: 'b\nsecret\n' })
    request()
    await vi.waitFor(() => expect(request()).toBeDefined())
    return {
      holdsText: () => request() !== undefined,
    }
  },
  'the tokens of code': async () => {
    const { getCachedTokens, setCachedTokens } = await import('~/lib/tokenCache')
    setCachedTokens('ts', 'const secret = 1', [])
    return {
      holdsText: () => getCachedTokens('ts', 'const secret = 1') !== undefined,
    }
  },
  'the parsed HTML': async () => {
    const { applyCachedHtml, _getFragmentCacheSize } = await import('~/lib/htmlFragmentCache')
    applyCachedHtml(document.createElement('div'), '<p>Secret plan</p>')
    return {
      holdsText: () => _getFragmentCacheSize() > 0,
    }
  },
  'the files of an unsent message': async () => {
    const { getAttachments, setAttachments } = await import('~/components/chat/attachments')
    setAttachments('agent-1', [
      { id: 'file-1' } as never,
    ])
    return {
      holdsText: () => getAttachments('agent-1').length > 0,
    }
  },
  'the text that waits for a composer': async () => {
    const { insertIntoAgentEditor, registerEditorRef } = await import('~/stores/editorRef.store')
    insertIntoAgentEditor('agent-1', 'Secret plan')
    return {
      holdsText: () => {
        const set = vi.fn()
        registerEditorRef('agent-1', {
          get: () => '',
          set,
          focus: () => {},
          insert: () => {},
          writable: () => true,
        })()
        return set.mock.calls.length > 0
      },
    }
  },
}

async function signIn() {
  vi.resetModules()
  const storage = await import('~/lib/browserStorage')
  storage.setStorageAccountForTests(TEST_USER_ID)
  return storage
}

afterEach(() => vi.doUnmock('~/lib/mermaidWorkerClient'))

describe('onAccountDataDeleted', () => {
  it.each(Object.entries(caches))('empties %s', async (_, fill) => {
    const storage = await signIn()
    const cache = await fill()

    await storage.deleteAccountData(TEST_ACCOUNT)

    expect(cache.holdsText()).toBe(false)
  })

  it.each(Object.entries(caches))('keeps %s when the same account only signs in again', async (_, fill) => {
    const storage = await signIn()
    const cache = await fill()

    storage.setStorageAccount(TEST_ACCOUNT, { newSession: true })

    expect(cache.holdsText()).toBe(true)
  })
})

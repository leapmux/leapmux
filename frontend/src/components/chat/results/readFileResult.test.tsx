import { render } from '@solidjs/testing-library'
import { describe, expect, it } from 'vitest'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { composedTextContent, queryAllComposed } from '~/test-support/shadowDomQueries'
import { readFileResultFromContent } from '../model/readFileResult'
import { EMPTY_RESULT_NOTICE } from './emptyResultNotice'
import { ReadFileResultBody } from './readFileResult'

describe('ReadFileResultBody with no content', () => {
  // An agent can refuse to read a large file and returns an ACP `rawOutput.content` of
  // "". The row used to answer `Empty file`, which is a claim about the FILE that
  // LeapMux has no evidence for -- the file was 4.8 MB. See RL-037.
  it('states that the result carried nothing, not that the file is empty', () => {
    const { container } = render(() => (
      <ReadFileResultBody source={readFileResultFromContent({ content: '' })} />
    ))
    expect(container.textContent).toContain(EMPTY_RESULT_NOTICE)
    expect(container.textContent).not.toContain('Empty file')
  })

  // A provider that DID say something keeps saying it. The notice is the last
  // resort, never a replacement for a message the result carried.
  it('prefers whatever the result did carry', () => {
    const source = {
      ...readFileResultFromContent({ content: '' }),
      fallbackContent: 'File content (5040000 characters) exceeds maximum allowed characters',
    }
    const { container } = render(() => <ReadFileResultBody source={source} />)
    expect(container.textContent).toContain('exceeds maximum allowed characters')
    expect(container.textContent).not.toContain(EMPTY_RESULT_NOTICE)
  })

  it('renders real content rather than the notice', async () => {
    const { container } = render(() => (
      <ReadFileResultBody source={readFileResultFromContent({ content: 'alpha' })} />
    ))
    await settleWorkerReplies()
    expect(composedTextContent(container)).toContain('alpha')
    expect(composedTextContent(container)).not.toContain(EMPTY_RESULT_NOTICE)
  })
})

describe('ReadFileResultBody output ownership', () => {
  it('marks the text of each read line without marking its line number', async () => {
    const { container } = render(() => <ReadFileResultBody source={readFileResultFromContent({ content: 'alpha\nbeta' })} />)
    await settleWorkerReplies()
    expect(queryAllComposed(container, '[data-tool-output-preview]').map(element => element.textContent)).toEqual(['alpha', 'beta'])
  })

  it('marks the returned fallback text and leaves the empty notice unmarked', () => {
    const refused = {
      ...readFileResultFromContent({ content: '' }),
      fallbackContent: 'File content exceeds maximum allowed characters',
    }
    const withText = render(() => <ReadFileResultBody source={refused} />)
    const outputs = withText.container.querySelectorAll('[data-tool-output-preview]')
    expect(outputs).toHaveLength(1)
    expect(outputs[0]?.textContent).toBe('File content exceeds maximum allowed characters')
    const empty = render(() => <ReadFileResultBody source={readFileResultFromContent({ content: '' })} />)
    expect(empty.container.textContent).toContain(EMPTY_RESULT_NOTICE)
    expect(empty.container.querySelector('[data-tool-output-preview]')).toBeNull()
  })
})

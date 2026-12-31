import type { ElicitationRequest } from '../model/controlPrompt'
import type { ControlDecisionSender } from './types'
import type { ElicitationDecision } from '~/generated/proto/leapmux/v1/agent_control_pb'
import type { ControlRequest } from '~/stores/control.store'
import { fireEvent, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ElicitationAction } from '~/generated/proto/leapmux/v1/agent_control_pb'
import { base64ToUint8Array } from '~/lib/base64'
import { setCompletionMentionsProviderForTests, setFindFilesRpcForTests } from '~/lib/completion/sources/mentionSource'
import { resetSkillSourceCacheForTests } from '~/lib/completion/sources/skillSource'
import { loadEmojiDataset, loadEntityDataset } from '~/lib/completion/unicodeLoader'
import { DEFAULT_THEME_VALUE, themeStore } from '~/lib/themeStore'
import { UNTRUSTED_LINK_ATTRIBUTE } from '~/lib/untrustedLinkAttribute'
import { DEFAULT_THEME_ID } from '~/styles/themes'
import { ControlRequestActions, ControlRequestContent } from '~/test-support/controlRequestBanner'
import { testControlRequest } from '~/test-support/controlRequests'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { renderWithPreferences } from '~/test-support/preferencesProvider'
import { svgFigureColors } from './svgFigureTokens'
import { createControlAnswerState } from './types'

const schema = {
  type: 'object',
  required: ['count', 'enabled', 'color'],
  properties: {
    count: {
      type: 'integer',
      title: 'Count',
      minimum: 0,
      maximum: 3,
    },
    enabled: { type: 'boolean', title: 'Enabled' },
    color: {
      type: 'string',
      title: 'Color',
      oneOf: [
        { const: 'b', title: 'Blue' },
        { const: 'r', title: 'Red' },
      ],
    },
  },
}

/** One elicitation request, with the prompt that the Worker reads from it. */
function elicitationRequest(requestId: string, elicitation: ElicitationRequest, fields: Partial<ControlRequest> = {}): ControlRequest {
  return testControlRequest({
    requestId,
    agentId: 'agent',
    prompt: { kind: 'elicitation', elicitation },
    ...fields,
  })
}

/** The elicitation decision of one call of the sender, with its content read back. */
function decided(onDecide: ReturnType<typeof vi.fn<ControlDecisionSender>>, call = 0): ElicitationDecision & { content: unknown } {
  const decision = onDecide.mock.calls[call]?.[0]
  if (decision?.kind.case !== 'elicitation')
    throw new Error(`call ${call} sent no elicitation decision`)
  const value = decision.kind.value
  return {
    ...value,
    content: value.contentJson === ''
      ? undefined
      : JSON.parse(value.contentJson),
  }
}

/** Both halves of the banner for one request, with a sender that records each decision. */
function renderBanner(request: ControlRequest, onDecide = vi.fn<ControlDecisionSender>().mockResolvedValue('answered')) {
  const answerState = createControlAnswerState()
  renderWithPreferences(() => (
    <>
      <ControlRequestContent request={request} answerState={answerState} />
      <ControlRequestActions request={request} answerState={answerState} onDecide={onDecide} hasEditorContent={false} onTriggerSend={() => {}} />
    </>
  ))
  return { onDecide, answerState }
}

describe('shared elicitation control', () => {
  // A hidden field keeps its default, and a field that a condition turns off
  // drops the answer that the reader typed while it was on.
  it('updates conditional fields and sends hidden defaults with typed answers', async () => {
    const { onDecide } = renderBanner(elicitationRequest('conditional-form', {
      mode: 'form',
      message: '',
      schema: {
        type: 'object',
        properties: {
          choice: { type: 'string', title: 'Choice' },
          details: { type: 'string', title: 'Details', minLength: 1 },
          count: { type: 'integer', title: 'Hidden count', default: 0 },
        },
        required: ['details'],
      },
      fieldRules: [
        {
          key: 'details',
          conditions: [
            { field: 'choice', comparison: 'equal', value: 'yes' },
          ],
        },
        { key: 'count', hidden: true },
      ],
    }))
    expect(screen.queryByLabelText('Hidden count')).not.toBeInTheDocument()
    expect(screen.queryByLabelText('Details *')).not.toBeInTheDocument()
    fireEvent.input(screen.getByLabelText('Choice'), {
      target: { value: 'yes' },
    })
    expect(screen.getByLabelText('Details *')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Approve' })).toBeDisabled()
    fireEvent.input(screen.getByLabelText('Details *'), {
      target: { value: 'stale' },
    })
    fireEvent.input(screen.getByLabelText('Choice'), {
      target: { value: 'no' },
    })
    expect(screen.queryByLabelText('Details *')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }))
    await waitFor(() => expect(onDecide).toHaveBeenCalledOnce())
    const decision = decided(onDecide)
    expect(decision.action).toBe(ElicitationAction.ACCEPT)
    expect(decision.content).toEqual({ choice: 'no', count: 0 })
  })

  it('draws the form and answers it with a zero', async () => {
    const { onDecide } = renderBanner(elicitationRequest('early-form', {
      mode: 'form',
      message: '',
      schema: {
        type: 'object',
        properties: {
          count: { type: 'integer', title: 'Count' },
        },
      },
    }))
    expect(screen.getByTestId('elicitation-form')).toBeVisible()
    fireEvent.input(screen.getByLabelText('Count'), {
      target: { value: '0' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }))
    await waitFor(() => expect(onDecide).toHaveBeenCalledOnce())
    expect(decided(onDecide)).toMatchObject({
      action: ElicitationAction.ACCEPT,
      content: { count: 0 },
    })
  })

  it('filters a long choice list and can clear an optional answer', async () => {
    const { onDecide } = renderBanner(elicitationRequest('choices', {
      mode: 'form',
      message: '',
      schema: {
        type: 'object',
        properties: {
          color: {
            type: 'string',
            title: 'Color',
            enum: [
              'blue',
              'red',
              'green',
              'orange',
              'yellow',
              'pink',
              'white',
              'black',
              'cyan',
              'magenta',
              'lime',
              'brown',
            ],
          },
        },
      },
    }))
    // JSDOM keeps popover children outside its accessibility tree. Browser tests check visibility.
    const trigger = screen.getByRole('button', { name: 'Color' })
    fireEvent.click(trigger)
    fireEvent.input(screen.getByRole('combobox', { name: 'Filter Color', hidden: true }), {
      target: { value: 'green' },
    })
    expect(screen.queryByRole('menuitemradio', { name: 'red', hidden: true })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'green', hidden: true }))
    expect(trigger).toHaveTextContent('green')
    fireEvent.click(trigger)
    fireEvent.input(screen.getByRole('combobox', { name: 'Filter Color', hidden: true }), {
      target: { value: 'no match' },
    })
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Select an option', hidden: true }))
    expect(trigger).toHaveTextContent('Select an option')
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }))
    await waitFor(() => expect(onDecide).toHaveBeenCalledOnce())
    expect(decided(onDecide)).toMatchObject({ action: ElicitationAction.ACCEPT, content: {} })
  })

  it('shows a protected URL and sends approval without form values', async () => {
    const { onDecide } = renderBanner(elicitationRequest('url', {
      mode: 'url',
      message: 'Complete the provider setup.',
      url: 'https://example.com/setup?flow=1',
    }))
    const link = screen.getByRole('link', { name: 'https://example.com/setup?flow=1' })
    expect(link).toHaveAttribute('href', 'https://example.com/setup?flow=1')
    expect(link).toHaveAttribute(UNTRUSTED_LINK_ATTRIBUTE)
    expect(link).toHaveAttribute('rel', 'noopener noreferrer nofollow')
    expect(screen.queryByTestId('elicitation-form')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }))
    await waitFor(() => expect(onDecide).toHaveBeenCalledOnce())
    expect(decided(onDecide)).toMatchObject({ action: ElicitationAction.ACCEPT, contentJson: '', content: undefined })
  })

  it.each([
    'javascript:alert(1)',
    'file:///private/settings',
    'https://user:secret@example.com/',
    '',
  ])('refuses the unusable URL %s and permits rejection', async (url) => {
    const { onDecide } = renderBanner(elicitationRequest('unsafe-url', {
      mode: 'url',
      message: '',
      ...(url === ''
        ? {}
        : { url }),
    }))
    expect(screen.queryByRole('link')).not.toBeInTheDocument()
    expect(screen.getByText('The request contains no usable web link.')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Approve' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Reject' }))
    await waitFor(() => expect(onDecide).toHaveBeenCalledOnce())
    expect(decided(onDecide)).toMatchObject({ action: ElicitationAction.DECLINE, contentJson: '' })
  })

  it('permits cancellation of an unknown interaction mode', async () => {
    const { onDecide } = renderBanner(elicitationRequest('future', {
      mode: 'future-mode',
      message: 'Unknown interaction',
    }))
    expect(screen.getByText(/This request type is not supported/)).toBeVisible()
    expect(screen.getByRole('button', { name: 'Approve' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'More Actions' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Cancel', hidden: true }))
    await waitFor(() => expect(onDecide).toHaveBeenCalledOnce())
    expect(decided(onDecide)).toMatchObject({ action: ElicitationAction.CANCEL, contentJson: '' })
  })

  it('validates multiple choices and omits an untouched optional field', async () => {
    const { onDecide } = renderBanner(elicitationRequest('multiple', {
      mode: 'form',
      message: '',
      schema: {
        type: 'object',
        required: ['colors'],
        properties: {
          colors: {
            type: 'array',
            title: 'Colors',
            minItems: 1,
            maxItems: 1,
            items: {
              type: 'string',
              enum: ['blue', 'red'],
            },
          },
          note: { type: 'string', title: 'Note' },
        },
      },
    }))
    const approve = screen.getByRole('button', { name: 'Approve' })
    expect(approve).toBeDisabled()
    fireEvent.click(screen.getByRole('checkbox', { name: 'blue' }))
    expect(approve).toBeEnabled()
    fireEvent.click(screen.getByRole('checkbox', { name: 'red', hidden: true }))
    expect(approve).toBeDisabled()
    fireEvent.click(screen.getByRole('checkbox', { name: 'blue' }))
    fireEvent.click(approve)
    await waitFor(() => expect(onDecide).toHaveBeenCalledOnce())
    const decision = decided(onDecide)
    expect(decision).toMatchObject({
      action: ElicitationAction.ACCEPT,
      content: {
        colors: ['red'],
      },
    })
    expect(decision.contentJson).not.toContain('note')
  })

  // The prompt of an MCP tool approval, as the Worker reads Codex's.
  it('shows the tool arguments and sends the offered approval duration that the reader chose', async () => {
    const { onDecide } = renderBanner(elicitationRequest('mcp-approval', {
      purpose: 'permission',
      mode: 'form',
      message: 'Allow this tool?',
      schema: { type: 'object', properties: {} },
      arguments: { path: 'sample.py', count: 0 },
      acceptChoices: [
        { key: 'once', label: 'Once' },
        { key: 'session', label: 'Session' },
        { key: 'always', label: 'Always' },
      ],
    }))
    expect(screen.getByText(/sample.py/)).toBeVisible()
    fireEvent.click(screen.getByRole('radio', { name: 'Session' }))
    fireEvent.click(screen.getByRole('button', { name: 'Allow' }))
    await waitFor(() => expect(onDecide).toHaveBeenCalledOnce())
    expect(decided(onDecide)).toMatchObject({ action: ElicitationAction.ACCEPT, acceptChoiceKey: 'session', content: {} })
  })

  it('sends the first accept choice when the reader picks none', async () => {
    const { onDecide } = renderBanner(elicitationRequest('mcp-approval', {
      purpose: 'permission',
      mode: 'form',
      message: 'Allow this tool?',
      schema: { type: 'object', properties: {} },
      acceptChoices: [
        { key: 'once', label: 'Once' },
        { key: 'always', label: 'Always' },
      ],
    }))
    fireEvent.click(screen.getByRole('button', { name: 'Allow' }))
    await waitFor(() => expect(onDecide).toHaveBeenCalledOnce())
    expect(decided(onDecide).acceptChoiceKey).toBe('once')
  })

  it('answers the shared form with every field', async () => {
    const { onDecide } = renderBanner(elicitationRequest('001', { mode: 'form', message: 'Choose the settings.', schema }))
    expect(screen.getByRole('button', { name: 'Approve' })).toBeDisabled()
    fireEvent.input(screen.getByLabelText('Count *'), {
      target: { value: '0' },
    })
    expect(screen.queryAllByRole('combobox')).toHaveLength(0)
    fireEvent.click(screen.getByRole('button', { name: 'Enabled *' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'No', hidden: true }))
    fireEvent.click(screen.getByRole('button', { name: 'Color *' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Blue', hidden: true }))
    expect(screen.getByRole('button', { name: 'Approve' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }))
    await waitFor(() => expect(onDecide).toHaveBeenCalledOnce())
    expect(decided(onDecide)).toMatchObject({
      action: ElicitationAction.ACCEPT,
      content: { count: 0, enabled: false, color: 'b' },
      acceptChoiceKey: '',
    })
  })

  it('retains the form and permits retry after delivery fails', async () => {
    const onDecide = vi.fn<ControlDecisionSender>().mockRejectedValueOnce(new Error('offline')).mockResolvedValue('answered')
    renderWithPreferences(() => (
      <ControlRequestActions
        request={elicitationRequest('form', {
          mode: 'form',
          message: '',
          schema: { type: 'object', properties: {} },
        })}
        answerState={createControlAnswerState()}
        onDecide={onDecide}
        hasEditorContent={false}
        onTriggerSend={() => {}}
      />
    ))
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }))
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('Could not send the answer: offline'))
    expect(screen.getByRole('button', { name: 'Approve' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: 'Reject' }))
    await waitFor(() => expect(onDecide).toHaveBeenCalledTimes(2))
    expect(decided(onDecide, 1)).toMatchObject({ action: ElicitationAction.DECLINE, contentJson: '' })
  })
})

// A send that RESOLVES does not always answer the request: the worker can record
// a response it cannot confirm, and the store then keeps the request open. The
// pending reset lived in the catch alone, so the buttons stayed disabled with no
// way to send again. See SCAN-S8-2.
describe('a form with a secret field', () => {
  const login: ElicitationRequest = {
    mode: 'form',
    message: 'Hermes saves this login in your password manager.',
    schema: {
      type: 'object',
      required: ['identifier', 'password'],
      properties: {
        identifier: { type: 'string', title: 'Username or email' },
        password: { type: 'string', title: 'Password', format: 'password' },
      },
    },
    fieldRules: [
      { key: 'password', secret: true },
    ],
  }

  it('confirms an already saved secret without sending fields or restoring the old value', async () => {
    const { answerState, onDecide } = renderBanner(elicitationRequest('saved', {
      mode: 'form',
      title: 'Confirm saved secret',
      message: 'OpenCode saved PROBE_API_KEY in the global scope.',
      schema: { type: 'object', properties: {}, additionalProperties: false },
    }))
    answerState.setSecrets({ 'elicitation:"value"': 'previous' })
    await settleWorkerReplies()
    await waitFor(() => expect(screen.getByTestId('control-banner')).toHaveTextContent('saved PROBE_API_KEY in the global scope'))
    expect(screen.queryByTestId('elicitation-form')).toBeNull()
    expect(screen.queryByTestId('elicitation-secret-value')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }))
    await waitFor(() => expect(onDecide).toHaveBeenCalledOnce())
    expect(decided(onDecide)).toMatchObject({ action: ElicitationAction.ACCEPT, content: {} })
  })

  it('masks enumerated secrets and ignores saved choices for those fields', async () => {
    const { onDecide, answerState } = renderBanner(elicitationRequest('secret-enum', {
      ...login,
      schema: {
        type: 'object',
        required: ['password'],
        properties: {
          password: {
            type: 'string',
            writeOnly: true,
            enum: ['first', 'second'],
          },
        },
      },
    }))
    answerState.setChoices({ 'elicitation:"password"': '"first"' })
    const input = screen.getByTestId('elicitation-secret-password')
    expect(input).toHaveAttribute('type', 'password')
    expect(input).toHaveValue('')
    const approve = screen.getByRole('button', { name: 'Approve' })
    expect(approve).toBeDisabled()
    fireEvent.input(input, {
      target: { value: 'invalid' },
    })
    expect(approve).toBeDisabled()
    fireEvent.input(input, {
      target: { value: 'second' },
    })
    fireEvent.click(approve)
    await waitFor(() => expect(onDecide).toHaveBeenCalledOnce())
    expect(decided(onDecide).content).toEqual({ password: 'second' })
  })

  it('masks the secret, keeps it out of the durable choices, and sends it', async () => {
    const { onDecide, answerState } = renderBanner(elicitationRequest('login', login))
    const password = screen.getByTestId('elicitation-secret-password') as HTMLInputElement
    expect(password.type).toBe('password')
    expect(password).toHaveAccessibleName('Password *')
    expect((screen.getByLabelText('Username or email *') as HTMLInputElement).type).toBe('text')
    fireEvent.input(screen.getByLabelText('Username or email *'), {
      target: { value: 'ada@example.com' },
    })
    expect(screen.getByRole('button', { name: 'Approve' })).toBeDisabled()
    fireEvent.input(password, {
      target: { value: 'hunter2' },
    })
    expect(JSON.stringify(answerState.choices())).not.toContain('hunter2')
    expect(Object.values(answerState.secrets())).toEqual(['hunter2'])
    expect(screen.getByRole('button', { name: 'Approve' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }))
    await waitFor(() => expect(onDecide).toHaveBeenCalledOnce())
    expect(decided(onDecide)).toMatchObject({
      action: ElicitationAction.ACCEPT,
      content: { identifier: 'ada@example.com', password: 'hunter2' },
    })
  })
})

describe('a form with a text area and placeholders', () => {
  const notes: ElicitationRequest = {
    mode: 'form',
    message: '',
    schema: {
      type: 'object',
      properties: {
        notes: { type: 'string', title: 'Notes', default: 'First line\nSecond line' },
        name: { type: 'string', title: 'Name' },
        token: { type: 'string', title: 'Token' },
      },
    },
    fieldRules: [
      { key: 'notes', multiline: true, placeholder: 'Write here' },
      { key: 'name', placeholder: 'A short name' },
      { key: 'token', secret: true, placeholder: 'The API token' },
    ],
  }

  // A multiline text shows a text area that keeps its line breaks, and each field shows its placeholder.
  it('shows a text area and the placeholders, and sends the text with its line breaks', async () => {
    const { onDecide } = renderBanner(elicitationRequest('notes', notes))
    const area = screen.getByLabelText('Notes') as HTMLTextAreaElement
    expect(area.tagName).toBe('TEXTAREA')
    expect(area.value).toBe('First line\nSecond line')
    expect(area.placeholder).toBe('Write here')
    const name = screen.getByLabelText('Name') as HTMLInputElement
    expect(name.tagName).toBe('INPUT')
    expect(name.placeholder).toBe('A short name')
    expect((screen.getByTestId('elicitation-secret-token') as HTMLInputElement).placeholder).toBe('The API token')
    fireEvent.input(area, {
      target: { value: 'One\nTwo' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }))
    await waitFor(() => expect(onDecide).toHaveBeenCalledOnce())
    expect(decided(onDecide)).toMatchObject({
      action: ElicitationAction.ACCEPT,
      content: { notes: 'One\nTwo' },
    })
  })
})

describe('a form with pictures', () => {
  const deck: ElicitationRequest = {
    mode: 'form',
    message: 'Review the logos.',
    schema: {
      type: 'object',
      properties: {
        card1: {
          title: 'Keep the new logo?',
          type: 'boolean',
          oneOf: [
            { const: true, title: 'Keep' },
            { const: false, title: 'Drop' },
          ],
        },
      },
    },
    fieldRules: [
      {
        key: 'card1',
        pictures: [
          {
            kind: 'raster',
            src: 'data:image/png;base64,iVBORw==',
            alt: 'The new logo',
            width: 3,
            height: 2,
          },
        ],
      },
    ],
  }

  // An SVG whose markup would act if the page held it: a script, a marked element, an embedded frame.
  const activeSvg = '<svg xmlns="http://www.w3.org/2000/svg" width="5000" height="5000"><script>window.svgRan = true</script>'
    + '<g id="svg-marker"><rect width="10" height="10"/></g><foreignObject><iframe src="https://example.com"></iframe></foreignObject></svg>'
  const svgDeck = (markup: string): ElicitationRequest => ({
    ...deck,
    fieldRules: [
      {
        key: 'card1',
        pictures: [
          {
            kind: 'vector',
            markup,
            alt: 'The chart',
          },
        ],
      },
    ],
  })
  /** The markup that the data URL of a drawn SVG carries. */
  const drawnSvg = (picture: HTMLImageElement): string => {
    const prefix = 'data:image/svg+xml;base64,'
    const src = picture.getAttribute('src') ?? ''
    expect(src.startsWith(prefix)).toBe(true)
    return new TextDecoder().decode(base64ToUint8Array(src.slice(prefix.length)))
  }

  // The form draws an SVG through an <img> alone, whose secure static mode runs no script and loads nothing. No part of
  // the SVG enters the page: no inline svg, object, embed or frame. A fixed box holds the picture, so the size that the
  // SVG states cannot take over the layout.
  it('draws an SVG through an img alone, in a fixed box', () => {
    renderBanner(elicitationRequest('deck', svgDeck(activeSvg)))
    const page = document.body
    const picture = screen.getByTestId('elicitation-picture-card1') as HTMLImageElement
    expect(picture.tagName).toBe('IMG')
    expect(drawnSvg(picture)).toBe(activeSvg.replace('<svg', `<svg color="${svgFigureColors(themeStore.resolvedVariant()).fg}" font-family="sans-serif"`))
    expect(picture).toHaveAccessibleName('The chart')
    expect(picture.hasAttribute('width')).toBe(false)
    expect(picture.hasAttribute('height')).toBe(false)
    expect(picture.dataset.vector).toBe('true')
    expect(page.querySelector('#svg-marker')).toBeNull()
    expect(page.querySelectorAll('script, object, embed, iframe, foreignObject')).toHaveLength(0)
    expect(page.innerHTML).not.toContain('svg-marker')
    expect((window as { svgRan?: boolean }).svgRan).toBeUndefined()
  })

  // An SVG of omp colours itself with figure tokens, which an <img> cannot resolve. The form draws each token in the
  // colour of the theme that shows, and draws the picture again when the theme changes.
  it('draws the figure tokens of an SVG in the colours of the theme', async () => {
    const chart = '<svg xmlns="http://www.w3.org/2000/svg"><rect fill="var(--surface)" stroke="var(--c1)"/><text fill="var(--muted)">A</text></svg>'
    const colorsOf = () => svgFigureColors(themeStore.resolvedVariant())
    const expected = () => `<svg color="${colorsOf().fg}" font-family="sans-serif" xmlns="http://www.w3.org/2000/svg"><rect fill="${colorsOf().surface}" stroke="${colorsOf().c1}"/>`
      + `<text fill="${colorsOf().muted}">A</text></svg>`
    themeStore.applyTheme({ name: DEFAULT_THEME_ID, mode: 'light' })
    try {
      renderBanner(elicitationRequest('deck', svgDeck(chart)))
      const picture = screen.getByTestId('elicitation-picture-card1') as HTMLImageElement
      const light = expected()
      expect(drawnSvg(picture)).toBe(light)
      themeStore.applyTheme({ name: DEFAULT_THEME_ID, mode: 'dark' })
      expect(expected()).not.toBe(light)
      await waitFor(() => expect(drawnSvg(picture)).toBe(expected()))
    }
    finally {
      themeStore.applyTheme(DEFAULT_THEME_VALUE)
    }
  })

  // Each picture of a field shows beside its question, from its data URL, with its alternative text and its size.
  it('shows the pictures of a field beside its question', () => {
    renderBanner(elicitationRequest('deck', deck))
    const picture = screen.getByTestId('elicitation-picture-card1') as HTMLImageElement
    expect(picture.tagName).toBe('IMG')
    expect(picture.getAttribute('src')).toBe('data:image/png;base64,iVBORw==')
    expect(picture).toHaveAccessibleName('The new logo')
    expect(picture.getAttribute('width')).toBe('3')
    expect(picture.getAttribute('height')).toBe('2')
  })
})

describe('a form with a diagram', () => {
  // The description of a field is Markdown, so a mermaid code block in it draws as a diagram, through the chat's own
  // Mermaid renderer and its sanitizer, as Oh My Pi's own form draws the <pre class="mermaid"> of a card.
  it('draws a mermaid code block of a description as a diagram', async () => {
    renderBanner(elicitationRequest('diagram', {
      mode: 'form',
      message: 'Which findings should I fix?',
      schema: {
        type: 'object',
        properties: {
          card1: {
            title: 'N+1 queries in /orders',
            description: '```mermaid\nflowchart LR\n  orders --> q1\n```',
            type: 'boolean',
            oneOf: [
              { const: true, title: 'Fix' },
              { const: false, title: 'Ignore' },
            ],
          },
        },
      },
    }))
    await settleWorkerReplies()
    const form = screen.getByTestId('elicitation-form')
    await waitFor(() => expect(form.querySelector('[data-mermaid-card]')).not.toBeNull())
    expect(form).not.toHaveTextContent('```')
  })
})

describe('elicitationActions after a send that leaves the request open', () => {
  it('re-enables its decisions', async () => {
    const { onDecide } = renderBanner(elicitationRequest('open', {
      mode: 'form',
      message: 'Choose the settings.',
      schema: {
        type: 'object',
        properties: {
          count: { type: 'integer', title: 'Count' },
        },
      },
    }))
    fireEvent.input(screen.getByLabelText('Count'), {
      target: { value: '1' },
    })
    const approve = screen.getByRole('button', { name: 'Approve' })
    fireEvent.click(approve)
    await waitFor(() => expect(onDecide).toHaveBeenCalledOnce())
    await waitFor(() => expect(approve).toBeEnabled())
    expect(screen.getByRole('button', { name: 'Reject' })).toBeEnabled()
    fireEvent.click(approve)
    await waitFor(() => expect(onDecide).toHaveBeenCalledTimes(2))
  })
})

describe('elicitation completion boundaries', () => {
  afterEach(() => {
    resetSkillSourceCacheForTests()
    setFindFilesRpcForTests(undefined)
    setCompletionMentionsProviderForTests(undefined)
  })

  it('never attaches completion, triggers RPCs, or auto-replaces on SecretInput, number, or json fields while enabling : and & on free-text fields', async () => {
    await Promise.all([loadEmojiDataset(), loadEntityDataset()])
    const listCommandsRpc = vi.fn()
    const findFilesRpc = vi.fn()
    resetSkillSourceCacheForTests(listCommandsRpc)
    setFindFilesRpcForTests(findFilesRpc)
    setCompletionMentionsProviderForTests(() => [
      { kind: 'memory', id: 'mem_elicit', label: 'Secret Policy' },
    ])

    renderBanner(elicitationRequest('completion-boundaries', {
      mode: 'form',
      message: 'Fill fields.',
      schema: {
        type: 'object',
        properties: {
          secretToken: { type: 'string', title: 'API Token' },
          retries: { type: 'number', title: 'Retries' },
          payload: { type: 'object', title: 'Raw JSON' },
          summary: { type: 'string', title: 'Summary' },
          details: { type: 'string', title: 'Details' },
        },
      },
      fieldRules: [
        { key: 'secretToken', secret: true },
        { key: 'details', multiline: true },
      ],
    }))

    // Secret, number, and JSON fields never attach completion, trigger RPCs, or auto-replace.
    const secretField = screen.getByTestId('elicitation-secret-secretToken') as HTMLInputElement
    const numberField = screen.getByLabelText('Retries') as HTMLInputElement
    const jsonField = screen.getByLabelText('Raw JSON') as HTMLTextAreaElement

    for (const el of [secretField, numberField, jsonField]) {
      for (const sample of ['@Sec', '@skill:dep', ':laugh:', '&middot;']) {
        el.value = sample
        el.setSelectionRange(sample.length, sample.length)
        fireEvent.input(el)
        expect(el.value).toBe(sample)
        expect(el.getAttribute('role')).toBeNull()
        expect(screen.queryByRole('option')).toBeNull()
      }
    }

    // Free-text input and textarea support `:` and `&` auto-replace without `/` or `@`.
    const summaryField = screen.getByLabelText('Summary') as HTMLInputElement
    const detailsField = screen.getByLabelText('Details') as HTMLTextAreaElement

    for (const el of [summaryField, detailsField]) {
      el.value = '/compact'
      el.setSelectionRange(8, 8)
      fireEvent.input(el)
      expect(screen.queryByRole('option')).toBeNull()

      el.value = '@Sec'
      el.setSelectionRange(4, 4)
      fireEvent.input(el)
      expect(screen.queryByRole('option')).toBeNull()

      el.value = ':laugh:'
      el.setSelectionRange(7, 7)
      fireEvent.input(el)
      expect(el.value).toBe('😆')

      el.value = '&middot;'
      el.setSelectionRange(8, 8)
      fireEvent.input(el)
      expect(el.value).toBe('·')
    }

    expect(listCommandsRpc).not.toHaveBeenCalled()
    expect(findFilesRpc).not.toHaveBeenCalled()
  })
})

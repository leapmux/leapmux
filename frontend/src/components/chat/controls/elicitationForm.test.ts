import { createStore } from 'solid-js/store'
import { describe, expect, it } from 'vitest'
import { createElicitationForm, ELICITATION_ACCEPT_CHOICE, elicitationAcceptChoiceKey, elicitationFieldKey, elicitationURL } from './elicitationForm'

const key = elicitationFieldKey

describe('elicitation form', () => {
  it('validates schemas read from the reactive control store', () => {
    const [state] = createStore({
      schema: {
        type: 'object',
        properties: {
          count: { type: 'integer' },
        },
      },
    })
    expect(createElicitationForm(state.schema).read({ [key('count')]: '0' })).toEqual({
      content: { count: 0 },
    })
  })

  it('keeps an explicit empty default and leaves the provider schema unchanged', () => {
    const schema = Object.freeze({
      type: 'object',
      required: ['label'],
      properties: {
        label: { type: 'string', default: '' },
      },
    })
    const form = createElicitationForm(schema)
    expect(form.read({})).toEqual({
      content: { label: '' },
    })
    expect(Reflect.ownKeys(schema)).toEqual(['type', 'required', 'properties'])
  })

  it('refuses to silently round integers in numeric and structured fields', () => {
    const form = createElicitationForm({
      type: 'object',
      properties: {
        count: { type: 'integer' },
        data: { type: 'object' },
      },
    })
    expect(form.read({ [key('count')]: '9007199254740993' }).error).toBeTruthy()
    expect(form.read({ [key('data')]: '{"id":9007199254740993}' }).error).toBeTruthy()
  })

  it('preserves zero, false, empty strings, and optional omission', () => {
    const form = createElicitationForm({
      type: 'object',
      properties: {
        count: { type: 'integer', minimum: 0, maximum: 3 },
        enabled: { type: 'boolean' },
        label: { type: 'string' },
        optional: { type: 'number' },
      },
      required: ['count', 'enabled', 'label'],
    })
    expect(form.read({ [key('count')]: '0', [key('enabled')]: 'false', [key('label')]: '' })).toEqual({
      content: { count: 0, enabled: false, label: '' },
    })
    expect(form.read({}).error).toBeTruthy()
    expect(form.read({ [key('count')]: '-1', [key('enabled')]: 'false', [key('label')]: '' }).error).toBeTruthy()
  })

  it('preserves enum wire values and supports multi-select defaults', () => {
    const form = createElicitationForm({
      type: 'object',
      properties: {
        color: {
          type: 'string',
          oneOf: [
            { const: 'b', title: 'Blue' },
          ],
          default: 'b',
        },
        tags: {
          type: 'array',
          items: {
            type: 'string',
            enum: ['x', 'y'],
            enumNames: ['First', 'Second'],
          },
          default: ['x'],
        },
      },
    })
    expect(form.fields[0]?.options).toEqual([
      { value: '"b"', label: 'Blue' },
    ])
    expect(form.fields[1]?.type).toBe('multiple')
    expect(form.read({})).toEqual({
      content: {
        color: 'b',
        tags: ['x'],
      },
    })
    expect(form.read({ [key('color')]: '"unknown"' }).error).toBeTruthy()
  })

  // A boolean whose schema titles its two values keeps the titles, such as the yes and the no label of a swipe
  // card, and a boolean without them reads Yes and No.
  it('keeps the titles that a boolean schema gives its values', () => {
    const form = createElicitationForm({
      type: 'object',
      properties: {
        ship: {
          type: 'boolean',
          oneOf: [
            { const: true, title: 'Ship it' },
            { const: false, title: 'Hold' },
          ],
        },
        plain: { type: 'boolean' },
      },
    })
    expect(form.fields[0]?.options).toEqual([
      { value: 'true', label: 'Ship it' },
      { value: 'false', label: 'Hold' },
    ])
    expect(form.fields[1]?.options).toEqual([
      { value: 'true', label: 'Yes' },
      { value: 'false', label: 'No' },
    ])
    expect(form.read({ [key('ship')]: 'false' })).toEqual({
      content: { ship: false },
    })
    expect(form.read({})).toEqual({ content: {} })
  })

  // A rule states that a text holds line breaks and the hint that the field shows while it is empty. The text keeps
  // its line breaks in the content.
  it('reads the multiline and placeholder rules of a field', () => {
    const form = createElicitationForm({
      type: 'object',
      properties: {
        notes: { type: 'string', default: 'First line\nSecond line' },
        name: { type: 'string' },
      },
    }, [
      { key: 'notes', multiline: true },
      { key: 'name', placeholder: 'A short name' },
    ])
    expect(form.fields.map(field => [field.key, field.multiline, field.placeholder])).toEqual([
      ['notes', true, ''],
      ['name', false, 'A short name'],
    ])
    expect(form.read({ [key('notes')]: 'One\nTwo' })).toEqual({
      content: { notes: 'One\nTwo' },
    })
    expect(form.read({})).toEqual({
      content: { notes: 'First line\nSecond line' },
    })
  })

  it('validates nested schemas through JSON fields', () => {
    const form = createElicitationForm({
      type: 'object',
      properties: {
        nested: {
          type: 'object',
          required: ['id'],
          properties: {
            id: { type: 'integer' },
          },
        },
      },
    })
    expect(form.read({ [key('nested')]: '{"id":0}' })).toEqual({
      content: {
        nested: { id: 0 },
      },
    })
    expect(form.read({ [key('nested')]: '{"id":"0"}' }).error).toBeTruthy()
    expect(form.read({ [key('nested')]: '{broken' }).error).toBeTruthy()
  })

  it('keeps special property names as data', () => {
    const form = createElicitationForm(JSON.parse('{"type":"object","properties":{"__proto__":{"type":"string"}}}'))
    const result = form.read({ [key('__proto__')]: 'value' })
    expect(Object.hasOwn(result.content!, '__proto__')).toBe(true)
    expect(Object.getOwnPropertyDescriptor(result.content, '__proto__')?.value).toBe('value')
    expect(Object.getPrototypeOf(result.content)).toBe(Object.prototype)
  })

  it('rejects missing schemas and unresolved references without throwing', () => {
    expect(createElicitationForm(undefined).read({}).error).toBeTruthy()
    expect(createElicitationForm({ $ref: 'https://example.invalid/schema' }).read({ [key('')]: '{}' }).error).toBeTruthy()
  })

  it('accepts an empty object schema', () => {
    expect(createElicitationForm({ type: 'object', properties: {} }).read({})).toEqual({ content: {} })
  })

  it('validates string formats and lengths', () => {
    const form = createElicitationForm({
      type: 'object',
      properties: {
        email: { type: 'string', format: 'email', maxLength: 20 },
      },
      required: ['email'],
    })
    expect(form.read({ [key('email')]: 'a@example.com' }).content).toEqual({ email: 'a@example.com' })
    expect(form.read({ [key('email')]: 'invalid' }).error).toBeTruthy()
    expect(form.read({ [key('email')]: 'longaddress@example.com' }).error).toBeTruthy()
  })

  it('permits only explicit web links without embedded credentials', () => {
    expect(elicitationURL('https://example.com/form')).toBe('https://example.com/form')
    for (const value of [
      undefined,
      '',
      '/relative',
      'javascript:alert(1)',
      'file:///etc/passwd',
      'https://user:pass@example.com',
    ])
      expect(elicitationURL(value)).toBeUndefined()
  })

  // The boundaries of that rule, measured rather than assumed (RL-008). A server sends
  // this URL, so the guard is the only thing between it and a link the reader may click.
  it.each([
    ['http is a web link too', 'http://example.com/form', 'http://example.com/form'],
    ['a scheme is case-insensitive', 'HTTPS://EXAMPLE.COM/Form', 'https://example.com/Form'],
    ['a port, query and fragment survive', 'https://example.com:8443/x?y=1#z', 'https://example.com:8443/x?y=1#z'],
    // A backslash is a path separator to the URL parser, so the HOST is example.com and
    // the look-alike authority lands in the path where it can mislead nobody.
    ['a backslash cannot move the host', 'https://example.com\\@evil.com', 'https://example.com/@evil.com'],
    // The parser renders an internationalized host as punycode, which shows the reader
    // the host a homograph was hiding.
    ['an international host reads as punycode', 'https://例え.テスト/', 'https://xn--r8jz45g.xn--zckzah/'],
  ])('accepts %s', (_name, value, expected) => {
    expect(elicitationURL(value)).toBe(expected)
  })

  it.each([
    ['a bare username', 'https://user@example.com'],
    ['a bare password', 'https://:pass@example.com'],
    // An encoded slash keeps the authority before the `@`, so this stays credentials.
    ['an encoded authority', 'https://example.com%2f@evil.com'],
    ['a scheme-relative link', '//example.com/x'],
    ['whitespace alone', '   '],
    ['a space inside the host', 'https://exa mple.com'],
    ['a data URL', 'data:text/html,<script>alert(1)</script>'],
    ['a blob URL', 'blob:https://example.com/abc'],
    ['a vbscript URL', 'vbscript:msgbox(1)'],
    ['a mixed-case javascript URL', 'JaVaScRiPt:alert(1)'],
    ['a mail link', 'mailto:a@b.com'],
    ['a websocket link', 'ws://example.com/x'],
    ['a file transfer link', 'ftp://example.com/x'],
  ])('refuses %s', (_name, value) => {
    expect(elicitationURL(value)).toBeUndefined()
  })
})

describe('elicitationAcceptChoiceKey', () => {
  const offering = (...keys: string[]) => ({
    mode: 'form',
    message: '',
    acceptChoices: keys.map(key => ({ key, label: key })),
  })

  it('sends the choice that the reader picked', () => {
    expect(elicitationAcceptChoiceKey(offering('once', 'session'), { [ELICITATION_ACCEPT_CHOICE]: 'session' })).toBe('session')
  })

  it('sends the first offered choice when the reader picked none, as the pills draw it', () => {
    expect(elicitationAcceptChoiceKey(offering('once', 'session'), {})).toBe('once')
  })

  it('sends the first offered choice for a pick that the request does not offer', () => {
    expect(elicitationAcceptChoiceKey(offering('once', 'session'), { [ELICITATION_ACCEPT_CHOICE]: 'always' })).toBe('once')
  })

  it('sends a plain accept for a request that offers no choice', () => {
    expect(elicitationAcceptChoiceKey({ mode: 'form', message: '' }, { [ELICITATION_ACCEPT_CHOICE]: 'session' })).toBe('')
    expect(elicitationAcceptChoiceKey(offering(), {})).toBe('')
  })
})

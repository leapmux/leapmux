import { Schema } from '@milkdown/prose/model'
import { describe, expect, it, vi } from 'vitest'
import { exportEditorDocument, isBlankEditorDocument, serializeEditorDocument } from './documentMarkdown'

const schema = new Schema({
  nodes: {
    doc: { content: 'block*' },
    paragraph: { content: 'inline*', group: 'block' },
    text: { group: 'inline' },
    hardbreak: { group: 'inline', inline: true },
    image: { group: 'inline', inline: true },
    heading: { content: 'inline*', group: 'block' },
    code_block: { content: 'text*', group: 'block' },
    horizontal_rule: { group: 'block' },
    blockquote: { content: 'block*', group: 'block' },
  },
})

describe('isBlankEditorDocument', () => {
  it('accepts an empty document and multiple blank paragraphs with hard breaks', () => {
    expect(isBlankEditorDocument(schema.node('doc'))).toBe(true)
    const doc = schema.node('doc', null, [
      schema.node('paragraph'),
      schema.node('paragraph', null, [
        schema.text(' \t\n\u00A0'),
        schema.node('hardbreak'),
      ]),
    ])
    expect(isBlankEditorDocument(doc)).toBe(true)
    const serialize = vi.fn(() => '<br />')
    expect(serializeEditorDocument(doc, serialize)).toBe('')
    expect(serialize).not.toHaveBeenCalled()
  })

  it.each([
    '0',
    '-1',
    '界',
    '<br />',
    'x'.repeat(10_000),
  ])('preserves visible text: %s', (text) => {
    const doc = schema.node('doc', null, [
      schema.node('paragraph'),
      schema.node('paragraph', null, schema.text(text)),
    ])
    expect(isBlankEditorDocument(doc)).toBe(false)
    const serialize = vi.fn(() => `\n${text}\n`)
    expect(serializeEditorDocument(doc, serialize)).toBe(`\n${text}\n`)
    expect(serialize).toHaveBeenCalledExactlyOnceWith(doc)
  })

  it.each([
    'heading',
    'code_block',
    'horizontal_rule',
    'blockquote',
  ])('preserves an empty structured %s block', (type) => {
    expect(isBlankEditorDocument(schema.node('doc', null, schema.node(type)))).toBe(false)
  })

  it('preserves images without text and rejects a non-document node', () => {
    const paragraph = schema.node('paragraph', null, schema.node('image'))
    expect(isBlankEditorDocument(schema.node('doc', null, paragraph))).toBe(false)
    expect(() => isBlankEditorDocument(paragraph)).toThrow('schema document root')
  })
})

describe('exportEditorDocument', () => {
  const paragraph = (...content: string[]) => schema.node('paragraph', null, content.map(text => text === '↵'
    ? schema.node('hardbreak')
    : schema.text(text)))
  // A new document each time, because the export of a block is cached with the block.
  const makeDoc = () => schema.node('doc', null, paragraph('x'))

  it.each([
    ['a needless escape', 'new\\.txt', 'new.txt'],
    ['a hard break', 'a\\\nb', 'a  \nb'],
    ['a hard break in a quote', '> a\\\n> b', '> a  \n> b'],
    ['an empty paragraph', 'a\n\n<br />\n\nb', 'a\n\n\nb'],
    ['two empty paragraphs', 'a\n\n<br />\n\n<br />\n\nb', 'a\n\n\n\nb'],
    ['an empty paragraph in a quote', '> a\n>\n> <br />\n>\n> b', '> a\n>\n>\n> b'],
    ['an empty list item', '- a\n- <br />', '- a\n-'],
  ])('writes the short form of %s', (_name, serialized, expected) => {
    expect(exportEditorDocument(makeDoc(), () => serialized)).toBe(expected)
  })

  it('leaves the same characters in code alone', () => {
    const markdown = '`<br />` and `\\_`\n\n```\na\\\n<br />\n```'
    expect(exportEditorDocument(makeDoc(), () => markdown)).toBe(markdown)
  })

  it('does not write a hard break at the end of a paragraph', () => {
    const serialize = vi.fn(() => 'a')
    exportEditorDocument(schema.node('doc', null, paragraph('a', '↵', '↵')), serialize)
    expect(serialize).toHaveBeenCalledExactlyOnceWith(schema.node('doc', null, paragraph('a')))
  })

  it('returns nothing for a blank document', () => {
    expect(exportEditorDocument(schema.node('doc', null, paragraph()), () => '<br />')).toBe('')
  })

  it('exports only the block that changed', () => {
    const serialize = vi.fn((part: ReturnType<typeof makeDoc>) => part.textContent)
    const unchanged = paragraph('a')
    exportEditorDocument(schema.node('doc', null, [
      unchanged,
      paragraph('b'),
    ]), serialize)
    serialize.mockClear()
    expect(exportEditorDocument(schema.node('doc', null, [
      unchanged,
      paragraph('c'),
    ]), serialize)).toBe('a\n\nc')
    expect(serialize).toHaveBeenCalledOnce()
  })
})

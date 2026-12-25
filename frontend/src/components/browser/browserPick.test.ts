import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ProviderPlugin } from '~/components/chat/providers/registry'
import { create } from '@bufbuild/protobuf'
import { beforeEach, describe, expect, it } from 'vitest'
import { __resetProviderRegistryForTest, registerProvider } from '~/components/chat/providers/registry'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { BrowserPickSchema } from '~/generated/proto/leapmux/v1/browser_pb'
import { formatPickMessage, pickAttachments } from './browserPick'

const BLOCK = [
  '```leapmux-browser-pick',
  'tab: b1 page: p1 url: http://localhost:5173/settings',
  'element: button "Save changes" ref=e42',
  '```',
  'Act on it with `leapmux browser … e42 --tab b1`; for an image, run `leapmux browser screenshot e42 --tab b1`; see `leapmux guide browser`.',
].join('\n')

function pick(init: MessageInitShape<typeof BrowserPickSchema> = {}) {
  return create(BrowserPickSchema, {
    pickId: 'k1',
    pageId: 'p1',
    url: 'http://localhost:5173/settings',
    ref: 'e42',
    role: 'button',
    name: 'Save changes',
    cropPng: new Uint8Array([0x89, 0x50, 0x4E, 0x47]),
    block: BLOCK,
    ...init,
  })
}

/** A plugin that states only its attachment capability. */
function pluginWithImages(image: boolean): ProviderPlugin {
  return {
    transcript: {
      classify: () => ({} as never),
      spanRole: () => 'other',
      extractRow: () => null,
      extractDivider: () => null,
    },
    configuration: {
      attachments: {
        text: true,
        image,
        pdf: false,
        audio: false,
        binary: false,
      },
    },
  }
}

beforeEach(() => {
  __resetProviderRegistryForTest()
  registerProvider(AgentProvider.CLAUDE_CODE, pluginWithImages(true))
  registerProvider(AgentProvider.DEVIN, pluginWithImages(false))
})

describe('formatPickMessage', () => {
  it('puts the note, a blank line, then the block unchanged', () => {
    expect(formatPickMessage(pick(), 'Why is this button grey?'))
      .toBe(`Why is this button grey?\n\n${BLOCK}`)
  })

  it('keeps the block whole after a note that holds a code fence', () => {
    const note = 'Make it look like this:\n```css\n.save { color: red }\n```'
    const message = formatPickMessage(pick(), note)
    expect(message.startsWith(`${note}\n\n`)).toBe(true)
    // The block follows the note, so its own fence opens after the note's
    // fence closed, and it ends the message intact.
    expect(message.slice(note.length + 2)).toBe(BLOCK)
  })

  it('sends the block alone for a note of white space', () => {
    expect(formatPickMessage(pick(), '')).toBe(BLOCK)
    expect(formatPickMessage(pick(), '  \n\t ')).toBe(BLOCK)
  })

  it('trims the white space around a note', () => {
    expect(formatPickMessage(pick(), '\n  Fix the padding.  \n')).toBe(`Fix the padding.\n\n${BLOCK}`)
  })
})

describe('pickAttachments', () => {
  it('attaches the crop as a PNG named after the ref for a provider with image attachments', () => {
    const crop = new Uint8Array([1, 2, 3])
    expect(pickAttachments(pick({ cropPng: crop }), AgentProvider.CLAUDE_CODE)).toEqual([
      { filename: 'pick-e42.png', mimeType: 'image/png', data: crop },
    ])
  })

  it('attaches nothing for a provider without image attachments', () => {
    expect(pickAttachments(pick(), AgentProvider.DEVIN)).toEqual([])
  })

  it('attaches nothing for a provider that no plugin registered, or for no provider', () => {
    expect(pickAttachments(pick(), AgentProvider.CODEX)).toEqual([])
    expect(pickAttachments(pick(), undefined)).toEqual([])
  })

  it('attaches nothing for a pick without a crop', () => {
    expect(pickAttachments(pick({
      cropPng: new Uint8Array(),
    }), AgentProvider.CLAUDE_CODE)).toEqual([])
  })

  it('keeps a file name of word characters whatever the ref holds', () => {
    expect(pickAttachments(pick({ ref: '../e 1' }), AgentProvider.CLAUDE_CODE)[0]?.filename).toBe('pick-___e_1.png')
    expect(pickAttachments(pick({ ref: '' }), AgentProvider.CLAUDE_CODE)[0]?.filename).toBe('pick-element.png')
  })
})

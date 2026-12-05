import type { PreviewRequestIdentity } from './artifactHtmlProtocol'
import { describe, expect, it } from 'vitest'
import { createArtifactHtmlGuest } from './artifactHtmlGuest'
import { parseArtifactHtml } from './artifactHtmlParser'

const identity: PreviewRequestIdentity = { previewId: 'preview-1', runGeneration: 1, requestId: 1 }

describe('createArtifactHtmlGuest', () => {
  it('runs an explicit input and a Promise continuation inside the interpreter', async () => {
    const parsed = parseArtifactHtml(`
      <button id="run">Run</button><p id="status">Waiting</p>
      <script>
        const button = document.getElementById('run');
        const status = document.getElementById('status');
        button.addEventListener('click', () => Promise.resolve().then(() => {
          status.textContent = [typeof fetch, typeof localStorage, typeof Worker].join(',');
        }));
      </script>
    `)
    const guest = await createArtifactHtmlGuest(parsed, false, () => 0)
    try {
      expect(guest.run({ ...identity, type: 'start' })).toEqual([
        { ...identity, type: 'done' },
      ])
      const nodeId = parsed.nodes.find(node => node.tag === 'button')!.id
      const response = guest.run({
        ...identity,
        requestId: 2,
        type: 'input',
        nodeId,
        event: 'click',
      })
      expect(response).toMatchObject([
        {
          type: 'patch',
          ops: [
            { text: 'undefined,undefined,undefined' },
          ],
        },
        { type: 'done' },
      ])
    }
    finally {
      guest.dispose()
    }
  })

  it.each([32, 33])('enforces the pending-job count when the script queues %s jobs', async (jobs) => {
    const parsed = parseArtifactHtml(`<p id="result">0</p><script>
      for (let number = 1; number <= ${jobs}; number++) {
        Promise.resolve().then(() => { document.getElementById('result').textContent = number; });
      }
    </script>`)
    const guest = await createArtifactHtmlGuest(parsed, false, () => 0)
    try {
      const responses = guest.run({ ...identity, type: 'start' })
      if (jobs === 32) {
        expect(responses[0]).toMatchObject({
          type: 'patch',
          ops: expect.arrayContaining([
            { nodeId: 'n0', text: '32' },
          ]),
        })
        expect(responses.at(-1)?.type).toBe('done')
      }
      else {
        expect(responses).toMatchObject([
          {
            type: 'failure',
            reason: expect.stringContaining('pending job limit'),
          },
        ])
      }
    }
    finally {
      guest.dispose()
    }
  })

  it('interrupts a non-yielding host timer without returning a patch', async () => {
    const parsed = parseArtifactHtml('<p>Static</p><script>setTimeout(() => { for (;;) {} }, 1)</script>')
    let interruptChecks = 0
    const guest = await createArtifactHtmlGuest(parsed, false, () => ++interruptChecks)
    try {
      const started = guest.run({ ...identity, type: 'start' })
      expect(started[0]).toMatchObject({ type: 'timerScheduled', timerId: '1', delayMs: 1 })
      const response = guest.run({
        ...identity,
        requestId: 2,
        type: 'timer',
        timerId: '1',
      })
      expect(response).toMatchObject([
        {
          type: 'failure',
          reason: expect.stringContaining('time limit'),
        },
      ])
    }
    finally {
      guest.dispose()
    }
  })
})

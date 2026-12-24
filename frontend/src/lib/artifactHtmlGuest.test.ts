import type { PreviewRequestIdentity } from './artifactHtmlProtocol'
import { QuickJSRuntime } from 'quickjs-emscripten'
import { describe, expect, it, vi } from 'vitest'
import { createArtifactHtmlGuest } from './artifactHtmlGuest'
import { parseArtifactHtml } from './artifactHtmlParser'
import { GUEST_PROTOCOL_CONFIG, HTML_PREVIEW_LIMITS } from './artifactHtmlProtocol'

const identity: PreviewRequestIdentity = { previewId: 'preview-1', runGeneration: 1, requestId: 1 }

describe('createArtifactHtmlGuest', () => {
  it('dispatches a nested click to its projected button with the original target', async () => {
    const parsed = parseArtifactHtml(`<button id="run"><span id="label">Run</span></button><p id="status">Waiting</p>
      <script>
        document.getElementById('run').addEventListener('click', function (event) {
          document.getElementById('status').textContent = [event.target.id, event.currentTarget.id, this.id].join(',');
        });
      </script>`)
    const guest = await createArtifactHtmlGuest(parsed, {
      now: () => 0,
    })
    try {
      expect(guest.run({ ...identity, type: 'start' })).toMatchObject([
        { type: 'done' },
      ])
      const nodeId = parsed.nodes.find(node => node.tag === 'span')!.id
      expect(guest.run({
        ...identity,
        requestId: 2,
        type: 'input',
        nodeId,
        event: 'click',
      })).toMatchObject([
        {
          type: 'patch',
          ops: [
            { text: 'label,run,run' },
          ],
        },
        { type: 'done' },
      ])
    }
    finally {
      guest.dispose()
    }
  })

  it('normalizes live controls without changing their initial attributes', async () => {
    const parsed = parseArtifactHtml(`<input id="range" type="range" min="1" max="9" step="2" value="5">
      <input id="number" type="number" value="2"><p id="status">Waiting</p>
      <script>
        const range = document.getElementById('range');
        const number = document.getElementById('number');
        range.value = '20';
        const maximum = range.value;
        range.value = '4';
        number.value = 'invalid';
        const status = document.getElementById('status');
        status.textContent = [maximum, range.value, range.getAttribute('value'), number.value, number.getAttribute('value')].join(',');
        range.addEventListener('input', () => { status.textContent = [range.value, range.getAttribute('value')].join(','); });
      </script>`)
    const guest = await createArtifactHtmlGuest(parsed, {
      now: () => 0,
    })
    try {
      const rangeId = parsed.nodes.find(node => node.tag === 'input')!.id
      expect(guest.run({ ...identity, type: 'start' })).toMatchObject([
        {
          type: 'patch',
          ops: [
            { attribute: 'value', nodeId: rangeId, value: '9' },
            { attribute: 'value', nodeId: rangeId, value: '5' },
            { attribute: 'value', value: '' },
            { text: '9,5,5,,2' },
          ],
        },
        { type: 'done' },
      ])
      expect(guest.run({
        ...identity,
        requestId: 2,
        type: 'input',
        nodeId: rangeId,
        event: 'input',
        value: '7',
      })).toMatchObject([
        {
          type: 'patch',
          ops: [
            { text: '7,5' },
          ],
        },
        { type: 'done' },
      ])
    }
    finally {
      guest.dispose()
    }
  })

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
    const guest = await createArtifactHtmlGuest(parsed, {
      now: () => 0,
    })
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

  it('retains scheduled callbacks through motion changes and accepts new callbacks while paused', async () => {
    const parsed = parseArtifactHtml(`
      <button id="queue">Queue another callback</button><p id="status">Waiting</p>
      <script>
        const status = document.getElementById('status');
        requestAnimationFrame(() => { status.textContent = 'Frame ran'; });
        document.getElementById('queue').addEventListener('click', () => {
          setTimeout(() => { status.textContent = 'Timer ran'; }, 5);
        });
      </script>
    `)
    const guest = await createArtifactHtmlGuest(parsed, {
      now: () => 0,
    })
    try {
      expect(guest.run({ ...identity, type: 'start' })).toMatchObject([
        { type: 'timerScheduled', timerId: '1', frame: true },
        { type: 'done' },
      ])
      expect(guest.run({
        ...identity,
        requestId: 2,
        type: 'motion',
        reducedMotion: false,
      })).toMatchObject([
        { type: 'done' },
      ])
      expect(guest.run({
        ...identity,
        requestId: 3,
        type: 'motion',
        reducedMotion: true,
      })).toMatchObject([
        { type: 'done' },
      ])

      const nodeId = parsed.nodes.find(node => node.tag === 'button')!.id
      expect(guest.run({
        ...identity,
        requestId: 4,
        type: 'input',
        nodeId,
        event: 'click',
      })).toMatchObject([
        {
          type: 'timerScheduled',
          timerId: '2',
          frame: false,
          delayMs: 5,
        },
        { type: 'done' },
      ])
      expect(guest.run({
        ...identity,
        requestId: 5,
        type: 'motion',
        reducedMotion: false,
      })).toMatchObject([
        { type: 'done' },
      ])
      for (const [index, text] of ['Frame ran', 'Timer ran'].entries()) {
        expect(guest.run({
          ...identity,
          requestId: 6 + index,
          type: 'timer',
          timerId: String(index + 1),
        })).toMatchObject([
          {
            type: 'patch',
            ops: [
              { text },
            ],
          },
          { type: 'done' },
        ])
      }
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
    const guest = await createArtifactHtmlGuest(parsed, {
      now: () => 0,
    })
    try {
      const responses = guest.run({ ...identity, type: 'start' })
      if (jobs === 32) {
        expect(responses[0]).toMatchObject({
          type: 'patch',
          ops: Array.from({ length: jobs }, (_, index) => ({
            nodeId: 'n0',
            text: String(index + 1),
          })),
        })
        expect(responses.map(frame => frame.type)).toEqual(['patch', 'done'])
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

  it('delivers the patch from a handled Promise rejection before completion', async () => {
    const parsed = parseArtifactHtml('<p id="result">Waiting</p><script>Promise.reject(new Error("Empty sample")).catch(() => { document.getElementById("result").textContent = "No samples"; });</script>')
    const guest = await createArtifactHtmlGuest(parsed, {
      now: () => 0,
    })
    try {
      expect(guest.run({ ...identity, type: 'start' })).toEqual([
        {
          ...identity,
          type: 'patch',
          ops: [
            { nodeId: 'n0', text: 'No samples' },
          ],
        },
        { ...identity, type: 'done' },
      ])
    }
    finally {
      guest.dispose()
    }
  })

  it('refuses a finite continuation chain that still has work after the job cap', async () => {
    const parsed = parseArtifactHtml('<p id="result">Waiting</p><script>let rows = 34; function readRow() { if (--rows > 0) Promise.resolve().then(readRow); else document.getElementById("result").textContent = "Finished"; } Promise.resolve().then(readRow);</script>')
    const guest = await createArtifactHtmlGuest(parsed, {
      now: () => 0,
    })
    try {
      expect(guest.run({ ...identity, type: 'start' })).toMatchObject([
        {
          type: 'failure',
          reason: expect.stringContaining('pending job limit'),
        },
      ])
    }
    finally {
      guest.dispose()
    }
  })

  it.each([1000, 1001])('checks the one-second limit after an input takes %i ms', async (elapsed) => {
    const parsed = parseArtifactHtml(`<button>Run</button><script>
      document.querySelector('button').addEventListener('click', () => console.log('finished'))
    </script>`)
    const now = vi.fn(() => 0)
    const guest = await createArtifactHtmlGuest(parsed, { now })
    try {
      expect(guest.run({ ...identity, type: 'start' })).toMatchObject([
        { type: 'done' },
      ])
      const input = {
        ...identity,
        requestId: 2,
        type: 'input',
        nodeId: parsed.nodes[0]!.id,
        event: 'click',
      } as const
      now.mockReturnValueOnce(0).mockReturnValue(elapsed)
      const result = guest.run(input)
      if (elapsed === 1000) {
        expect(result).toMatchObject([
          { type: 'log', text: 'finished' },
          { type: 'done' },
        ])
      }
      else {
        expect(result).toMatchObject([
          { type: 'failure', reason: 'The script exceeded its execution time limit.' },
        ])
      }
    }
    finally {
      guest.dispose()
    }
  })

  it('interrupts a timer callback while its finite calculation is still executing', async () => {
    const parsed = parseArtifactHtml(`<p id="result">Static</p><script>
      setTimeout(() => {
        let sum = 0;
        for (let sample = 0; sample < 100_000; sample++) sum += sample % 11;
        document.getElementById('result').textContent = sum;
      }, 1);
    </script>`)
    const setInterruptHandler = QuickJSRuntime.prototype.setInterruptHandler
    let timerInProgress = false
    let interruptObserved = false
    let currentTime = 0
    const registerInterrupt = vi.spyOn(QuickJSRuntime.prototype, 'setInterruptHandler').mockImplementation(function (this: QuickJSRuntime, callback) {
      setInterruptHandler.call(this, (runtime) => {
        if (timerInProgress)
          currentTime = HTML_PREVIEW_LIMITS.sliceMs + 1
        const interrupt = callback(runtime)
        if (timerInProgress && interrupt)
          interruptObserved = true
        return interrupt
      })
    })
    try {
      const guest = await createArtifactHtmlGuest(parsed, {
        now: () => currentTime,
      })
      try {
        expect(guest.run({ ...identity, type: 'start' })).toMatchObject([
          { type: 'timerScheduled', timerId: '1', delayMs: 1 },
          { type: 'done' },
        ])
        timerInProgress = true
        expect(guest.run({
          ...identity,
          requestId: 2,
          type: 'timer',
          timerId: '1',
        })).toMatchObject([
          {
            type: 'failure',
            reason: expect.stringContaining('time limit'),
          },
        ])
        expect(interruptObserved).toBe(true)
      }
      finally {
        guest.dispose()
      }
    }
    finally {
      registerInterrupt.mockRestore()
    }
  })

  it('reads the browser control value while retaining the original value attribute', async () => {
    const parsed = parseArtifactHtml(`<input id="scale" type="range" min="100" max="120">
      <input id="toggle" type="checkbox" checked><p id="result"></p><script>
        const scale = document.getElementById('scale');
        const toggle = document.getElementById('toggle');
        document.getElementById('result').textContent =
          [scale.value, scale.getAttribute('value'), toggle.value, toggle.checked].join('|');
      </script>`)
    const [range, checkbox] = parsed.nodes.filter(node => node.tag === 'input')
    const controls = new Map([
      [
        range!.id,
        { nodeId: range!.id, value: '110', checked: false },
      ],
      [
        checkbox!.id,
        { nodeId: checkbox!.id, value: 'on', checked: false },
      ],
    ])
    const guest = await createArtifactHtmlGuest(parsed, {
      now: () => 0,
      controls,
    })
    try {
      expect(guest.run({ ...identity, type: 'start' })).toMatchObject([
        {
          type: 'patch',
          ops: [
            { text: '110||on|false' },
          ],
        },
        { type: 'done' },
      ])
    }
    finally {
      guest.dispose()
    }
  })

  it('refuses to replace projected element descendants with text', async () => {
    const parsed = parseArtifactHtml('<p id="summary"><strong id="value">Static</strong></p><script>document.getElementById("summary").textContent = "Changed";</script>')
    const guest = await createArtifactHtmlGuest(parsed, {
      now: () => 0,
    })
    try {
      expect(guest.run({ ...identity, type: 'start' })).toMatchObject([
        {
          type: 'failure',
          reason: expect.stringContaining('outside the preview profile'),
        },
      ])
    }
    finally {
      guest.dispose()
    }
  })

  it('supports querySelectorAll, data/aria/hidden mutations, stopPropagation, and virtual document clicks', async () => {
    const parsed = parseArtifactHtml(`
      <div id="root">
        <button id="toggle" type="button" data-filter="a" aria-pressed="false">Toggle</button>
        <div id="menu" class="popover" data-open="false" hidden>Menu</div>
        <button id="outside" type="button">Outside</button>
      </div>
      <script>
        const toggle = document.querySelector('button[data-filter="a"]');
        const popovers = document.querySelectorAll('.popover[data-open]');
        toggle.addEventListener('click', (event) => {
          event.stopPropagation();
          toggle.setAttribute('aria-pressed', 'true');
          popovers.forEach((el) => {
            el.setAttribute('data-open', 'true');
            el.hidden = false;
          });
        });
        document.addEventListener('click', () => {
          popovers.forEach((el) => {
            el.setAttribute('data-open', 'false');
            el.hidden = true;
          });
        });
      </script>
    `)
    expect(parsed.diagnostics).toEqual([])
    const toggleId = parsed.nodes.find(node => node.attributes.some(attr => attr.name === 'id' && attr.value === 'toggle'))!.id
    const menuId = parsed.nodes.find(node => node.attributes.some(attr => attr.name === 'id' && attr.value === 'menu'))!.id
    const outsideId = parsed.nodes.find(node => node.attributes.some(attr => attr.name === 'id' && attr.value === 'outside'))!.id
    const guest = await createArtifactHtmlGuest(parsed, {
      now: () => 0,
    })
    try {
      expect(guest.run({ ...identity, type: 'start' })).toEqual([
        { ...identity, type: 'done' },
      ])
      // Clicking toggle stops propagation so document click listener does not immediately close the menu.
      expect(guest.run({
        ...identity,
        requestId: 2,
        type: 'input',
        nodeId: toggleId,
        event: 'click',
      })).toEqual([
        {
          ...identity,
          requestId: 2,
          type: 'patch',
          ops: [
            { nodeId: toggleId, attribute: 'aria-pressed', value: 'true' },
            { nodeId: menuId, attribute: 'data-open', value: 'true' },
            { nodeId: menuId, attribute: 'hidden', value: null },
          ],
        },
        { ...identity, requestId: 2, type: 'done' },
      ])
      // Clicking outside bubbles to virtual document listener and closes the menu.
      expect(guest.run({
        ...identity,
        requestId: 3,
        type: 'input',
        nodeId: outsideId,
        event: 'click',
      })).toEqual([
        {
          ...identity,
          requestId: 3,
          type: 'patch',
          ops: [
            { nodeId: menuId, attribute: 'data-open', value: 'false' },
            { nodeId: menuId, attribute: 'hidden', value: true },
          ],
        },
        { ...identity, requestId: 3, type: 'done' },
      ])
    }
    finally {
      guest.dispose()
    }
  })

  it('supports hasAttribute, removeAttribute, matches, and closest on virtual elements', async () => {
    const parsed = parseArtifactHtml(`
      <section class="panel" data-section="queue">
        <div class="row">
          <button id="btn" type="button" data-state="active">Clear</button>
          <span id="out">initial</span>
        </div>
      </section>
      <script>
        const btn = document.getElementById('btn');
        const out = document.getElementById('out');
        const panel = btn.closest('section.panel[data-section="queue"]');
        const hadBefore = btn.hasAttribute('data-state');
        const matched = btn.matches('button[data-state="active"]');
        btn.removeAttribute('data-state');
        const hadAfter = btn.hasAttribute('data-state');
        out.textContent = [Boolean(panel), hadBefore, matched, hadAfter].join(',');
      </script>
    `)
    expect(parsed.diagnostics).toEqual([])
    const btnId = parsed.nodes.find(node => node.attributes.some(attr => attr.name === 'id' && attr.value === 'btn'))!.id
    const outId = parsed.nodes.find(node => node.attributes.some(attr => attr.name === 'id' && attr.value === 'out'))!.id
    const guest = await createArtifactHtmlGuest(parsed, {
      now: () => 0,
    })
    try {
      expect(guest.run({ ...identity, type: 'start' })).toEqual([
        {
          ...identity,
          type: 'patch',
          ops: [
            { nodeId: btnId, attribute: 'data-state', value: null },
            { nodeId: outId, text: 'true,true,true,false' },
          ],
        },
        { ...identity, type: 'done' },
      ])
    }
    finally {
      guest.dispose()
    }
  })

  it('synchronizes textarea and select values and preserves textarea newlines', async () => {
    const parsed = parseArtifactHtml(`
      <select id="env">
        <optgroup label="Targets">
          <option value="staging">Staging</option>
          <option value="prod" selected>Production</option>
          <option>Custom Label</option>
        </optgroup>
      </select>
      <textarea id="notes" rows="3">First line</textarea>
      <p id="status">init</p>
      <script>
        const env = document.getElementById('env');
        const notes = document.getElementById('notes');
        const status = document.getElementById('status');
        status.textContent = env.value + '|' + notes.value;
        env.addEventListener('change', () => {
          status.textContent = env.value;
          env.value = 'Custom Label';
        });
        notes.addEventListener('input', () => {
          notes.value = notes.value + '\\nsecond';
        });
      </script>
    `)
    expect(parsed.diagnostics).toEqual([])
    const envId = parsed.nodes.find(node => node.tag === 'select')!.id
    const notesId = parsed.nodes.find(node => node.tag === 'textarea')!.id
    const statusId = parsed.nodes.find(node => node.tag === 'p')!.id
    const guest = await createArtifactHtmlGuest(parsed, {
      now: () => 0,
    })
    try {
      expect(guest.run({ ...identity, type: 'start' })).toEqual([
        {
          ...identity,
          type: 'patch',
          ops: [
            { nodeId: statusId, text: 'prod|First line' },
          ],
        },
        { ...identity, type: 'done' },
      ])
      expect(guest.run({
        ...identity,
        requestId: 2,
        type: 'input',
        nodeId: envId,
        event: 'change',
        value: 'staging',
      })).toEqual([
        {
          ...identity,
          requestId: 2,
          type: 'patch',
          ops: [
            { nodeId: statusId, text: 'staging' },
            { nodeId: envId, attribute: 'value', value: 'Custom Label' },
          ],
        },
        { ...identity, requestId: 2, type: 'done' },
      ])
      expect(guest.run({
        ...identity,
        requestId: 3,
        type: 'input',
        nodeId: notesId,
        event: 'input',
        value: 'alpha',
      })).toEqual([
        {
          ...identity,
          requestId: 3,
          type: 'patch',
          ops: [
            { nodeId: notesId, attribute: 'value', value: 'alpha\nsecond' },
          ],
        },
        { ...identity, requestId: 3, type: 'done' },
      ])
    }
    finally {
      guest.dispose()
    }
  })

  it('defaults select to the first enabled option, normalizes unknown select values and CRLF textarea writes, and supports option.selected', async () => {
    const parsed = parseArtifactHtml(`
      <select id="tier">
        <option value="locked" disabled>Locked</option>
        <option id="opt-free" value="free">Free</option>
        <option id="opt-pro" value="pro">Pro</option>
      </select>
      <textarea id="bio">initial</textarea>
      <p id="out">wait</p>
      <script>
        const tier = document.getElementById('tier');
        const pro = document.getElementById('opt-pro');
        const bio = document.getElementById('bio');
        const initialTier = tier.value;
        const initialBio = bio.value;
        tier.value = 'nonexistent';
        const afterUnknown = tier.value;
        pro.selected = true;
        const selectedState = pro.selected;
        pro.selected = false;
        bio.value = 'line1\\r\\nline2\\rline3';
        document.getElementById('out').textContent = [initialTier, initialBio, afterUnknown, selectedState, pro.selected].join('|');
      </script>
    `)
    expect(parsed.diagnostics).toEqual([])
    const tierId = parsed.nodes.find(node => node.tag === 'select')!.id
    const proId = parsed.nodes.find(node => node.attributes.some(attr => attr.name === 'id' && attr.value === 'opt-pro'))!.id
    const bioId = parsed.nodes.find(node => node.tag === 'textarea')!.id
    const outId = parsed.nodes.find(node => node.tag === 'p')!.id
    const guest = await createArtifactHtmlGuest(parsed, {
      now: () => 0,
      controls: new Map([
        [
          bioId,
          { nodeId: bioId, value: 'typed before run', checked: false },
        ],
      ]),
    })
    try {
      expect(guest.run({ ...identity, type: 'start' })).toEqual([
        {
          ...identity,
          type: 'patch',
          ops: [
            { nodeId: tierId, attribute: 'value', value: '' },
            { nodeId: proId, attribute: 'selected', value: true },
            { nodeId: proId, attribute: 'selected', value: null },
            { nodeId: bioId, attribute: 'value', value: 'line1\nline2\nline3' },
            { nodeId: outId, text: 'free|typed before run||true|false' },
          ],
        },
        { ...identity, type: 'done' },
      ])
    }
    finally {
      guest.dispose()
    }
  })

  it('rejects guest textContent writes on select and textarea and href mutations on anchors', async () => {
    const cases = [
      `<a id="doc" href="https://example.test/docs">Docs</a><script>document.getElementById('doc').setAttribute('href', 'https://evil.test');</script>`,
      `<select id="s"><option>A</option></select><script>document.getElementById('s').textContent = 'nope';</script>`,
      `<textarea id="t">ok</textarea><script>document.getElementById('t').textContent = 'nope';</script>`,
    ]
    for (const markup of cases) {
      const parsed = parseArtifactHtml(markup)
      expect(parsed.diagnostics, markup).toEqual([])
      const guest = await createArtifactHtmlGuest(parsed, {
        now: () => 0,
      })
      try {
        expect(guest.run({ ...identity, type: 'start' }), markup).toMatchObject([
          {
            type: 'failure',
            reason: expect.stringContaining('outside the preview profile'),
          },
        ])
      }
      finally {
        guest.dispose()
      }
    }
  })

  it('enforces runtime-injected GUEST_PROTOCOL_CONFIG attribute allowlists and selector limits in the guest', async () => {
    const exactLengthClass = 'a'.repeat(48)
    const exactLengthParts: string[] = []
    let remainingLength = GUEST_PROTOCOL_CONFIG.maxSelectorLength
    while (remainingLength > 68) {
      exactLengthParts.push(`div.${exactLengthClass}`)
      remainingLength -= `div.${exactLengthClass}`.length + 1
    }
    exactLengthParts.push(`div.${'b'.repeat(remainingLength - 4)}`)
    const exactLengthSelector = exactLengthParts.join(' ')
    expect(exactLengthSelector).toHaveLength(GUEST_PROTOCOL_CONFIG.maxSelectorLength)
    const tooLongSelector = `.${'a'.repeat(GUEST_PROTOCOL_CONFIG.maxSelectorLength)}`
    const exactSegments = Array.from({ length: GUEST_PROTOCOL_CONFIG.maxSelectorSegments }).fill('div').join(' ')
    const tooManySegments = Array.from({ length: GUEST_PROTOCOL_CONFIG.maxSelectorSegments + 1 }).fill('div').join(' ')
    const exactTokens = `div${'.a'.repeat(GUEST_PROTOCOL_CONFIG.maxCompoundTokens - 1)}`
    const tooManyTokens = `div${'.a'.repeat(GUEST_PROTOCOL_CONFIG.maxCompoundTokens)}`
    const parsed = parseArtifactHtml(`
      <div id="wrap" data-role="card"><button id="btn" aria-pressed="true" disabled>Go</button></div>
      <p id="out"></p>
      <script>
        const checks = [];
        checks.push(Boolean(document.querySelector('[data-role="card"] > button[aria-pressed="true"][disabled]')));
        checks.push(document.querySelector(${JSON.stringify(exactLengthSelector)}) === null);
        checks.push(document.querySelector(${JSON.stringify(exactSegments)}) === null);
        checks.push(document.querySelector(${JSON.stringify(exactTokens)}) === null);
        for (const bad of [
          '[href="https://example.test"]',
          '[title="x"]',
          '[class="card"]',
          '[data-1bad="x"]',
          ${JSON.stringify(tooLongSelector)},
          ${JSON.stringify(tooManySegments)},
          ${JSON.stringify(tooManyTokens)},
        ]) {
          try {
            document.querySelector(bad);
            checks.push('accepted');
          } catch (err) {
            checks.push(err instanceof TypeError ? 'rejected' : 'other');
          }
        }
        document.getElementById('out').textContent = checks.join(',');
      </script>
    `)
    expect(parsed.diagnostics).toEqual([])
    const guest = await createArtifactHtmlGuest(parsed, {
      now: () => 0,
    })
    try {
      const outId = parsed.nodes.find(node => node.tag === 'p')!.id
      expect(guest.run({ ...identity, type: 'start' })).toMatchObject([
        {
          type: 'patch',
          ops: [
            {
              nodeId: outId,
              text: 'true,true,true,true,rejected,rejected,rejected,rejected,rejected,rejected,rejected',
            },
          ],
        },
        { type: 'done' },
      ])
    }
    finally {
      guest.dispose()
    }
  })

  it('keeps scoped query work independent of unrelated rows', async () => {
    // QuickJS checks the clock periodically as it runs bytecode. Count those
    // checks during the click so document setup and CPU speed do not affect the test.
    async function clickChecks(siblings: number) {
      const parsed = parseArtifactHtml(`
        ${'<div><button></button></div>'.repeat(siblings)}
        <section id="row"><div><button id="first"></button></div> <button id="last"></button></section>
        <button></button>
        <script>
          const row = document.getElementById('row')
          row.addEventListener('click', () => {
            for (let i = 0; i < 32; i++) {
              if (row.querySelector('button').id !== 'first') throw new Error('Unexpected first button')
              if (row.querySelectorAll('button').map(b => b.id).join() !== 'first,last') throw new Error('Unexpected order')
            }
            console.log('checked both queries')
          })
        </script>`)
      expect(parsed.diagnostics).toEqual([])
      const now = vi.fn(() => 0)
      const guest = await createArtifactHtmlGuest(parsed, { now })
      try {
        expect(guest.run({ ...identity, type: 'start' })).toMatchObject([
          { type: 'done' },
        ])
        const nodeId = parsed.nodes.find(node => node.tag === 'section')!.id
        now.mockClear()
        expect(guest.run({
          ...identity,
          requestId: 2,
          type: 'input',
          nodeId,
          event: 'click',
        })).toMatchObject([
          { type: 'log', text: 'checked both queries' },
          { type: 'done' },
        ])
        return now.mock.calls.length
      }
      finally {
        guest.dispose()
      }
    }
    // The first interrupt can fall anywhere in the interpreter's check interval.
    const baseline = await clickChecks(0)
    expect(await clickChecks(500)).toBeLessThanOrEqual(baseline + 1)
  })

  it('matches across the scope boundary and sees class changes on the next query', async () => {
    const parsed = parseArtifactHtml(`
      <div class="marker"></div>
      <section id="row">Row <button id="toggle" class="active">Toggle</button></section>
      <section><button class="active">Outside</button></section>
      <script>
        const row = document.getElementById('row')
        const toggle = row.querySelector('.marker + section > .active')
        const initial = row.querySelectorAll('.active')
        toggle.classList.remove('active')
        console.log(initial.length, initial[0] === toggle, row.querySelectorAll('.active').length)
        console.log(row.querySelectorAll('*').length, toggle.querySelector('*'), toggle.querySelectorAll('*').length)
      </script>`)
    expect(parsed.diagnostics).toEqual([])
    const guest = await createArtifactHtmlGuest(parsed, {
      now: () => 0,
    })
    try {
      expect(guest.run({ ...identity, type: 'start' })).toMatchObject([
        { type: 'log', text: '1 true 0' },
        { type: 'log', text: '1 null 0' },
        {
          type: 'patch',
          ops: [
            { attribute: 'class', value: '' },
          ],
        },
        { type: 'done' },
      ])
    }
    finally {
      guest.dispose()
    }
  })

  it('stops at the match limit across branches of a deeply nested scope', async () => {
    const { nodeDepth, maxQueryMatches } = HTML_PREVIEW_LIMITS
    const nested = `${'<div>'.repeat(nodeDepth - 1)}<span id="deep"></span>${'</div>'.repeat(nodeDepth - 1)}`
    const parsed = parseArtifactHtml(`<span id="outside"></span><section id="root">
      ${nested}${'<span></span>'.repeat(maxQueryMatches - 2)}
      <div><span id="last"></span></div><span id="extra"></span>
    </section>
    <script>
      const root = document.getElementById('root')
      const matches = root.querySelectorAll('span')
      console.log(root.querySelector('section'), matches.length, matches[0].id, matches[matches.length - 1].id)
    </script>`)
    expect(parsed.diagnostics).toEqual([])
    const guest = await createArtifactHtmlGuest(parsed, {
      now: () => 0,
    })
    try {
      expect(guest.run({ ...identity, type: 'start' })).toMatchObject([
        { type: 'log', text: `null ${maxQueryMatches} deep last` },
        { type: 'done' },
      ])
    }
    finally {
      guest.dispose()
    }
  })

  it('matches max-segment descendant selectors across querySelector, matches, and closest', async () => {
    const parsed = parseArtifactHtml(`
      <div class="l1"><div class="l2"><div class="l3"><div class="l4"><div class="l5"><div class="l6"><div class="l7"><span id="leaf" class="l8">ok</span></div></div></div></div></div></div></div>
      <p id="out"></p>
      <script>
        const deepSel = '.l1 .l2 .l3 .l4 .l5 .l6 .l7 .l8';
        const leaf = document.querySelector(deepSel);
        const matched = leaf ? leaf.matches(deepSel) : false;
        const ancestor = leaf ? leaf.closest('.l1 .l2 .l3 .l4 .l5 .l6') : null;
        document.getElementById('out').textContent = [Boolean(leaf), matched, Boolean(ancestor)].join(',');
      </script>
    `)
    expect(parsed.diagnostics).toEqual([])
    const guest = await createArtifactHtmlGuest(parsed, {
      now: () => 0,
    })
    try {
      const outId = parsed.nodes.find(node => node.tag === 'p')!.id
      expect(guest.run({ ...identity, type: 'start' })).toMatchObject([
        {
          type: 'patch',
          ops: [
            { nodeId: outId, text: 'true,true,true' },
          ],
        },
        { type: 'done' },
      ])
    }
    finally {
      guest.dispose()
    }
  })

  it('matches long sibling chains with general-sibling (~) and adjacent-sibling (+) combinators in linear time without stack overflow', async () => {
    const items = `<span class="start"></span>${'<span class="item"></span>'.repeat(300)}`
    const parsed = parseArtifactHtml(`
      <div>${items}</div>
      <p id="out"></p>
      <script>
        const missed = document.querySelectorAll('.miss ~ span ~ span ~ span ~ span ~ span ~ span ~ span').length;
        const matched = document.querySelectorAll('.start ~ .item ~ .item ~ .item').length;
        const adj = document.querySelectorAll('.start + .item').length;
        document.getElementById('out').textContent = [missed, matched, adj].join(',');
      </script>
    `)
    expect(parsed.diagnostics).toEqual([])
    const guest = await createArtifactHtmlGuest(parsed, {
      now: () => 0,
    })
    try {
      const outId = parsed.nodes.find(node => node.tag === 'p')!.id
      expect(guest.run({ ...identity, type: 'start' })).toMatchObject([
        {
          type: 'patch',
          ops: [
            { nodeId: outId, text: '0,256,1' },
          ],
        },
        { type: 'done' },
      ])
    }
    finally {
      guest.dispose()
    }
  })

  it('accepts detailed SVG updates and enforces the live geometry limit across clicks', async () => {
    const path = 'M0 0'.repeat(16384)
    const shape = `<path d="${path}"/>`
    const parsed = parseArtifactHtml(`<svg><path id="p"/>${shape.repeat(7)}<path id="q"/></svg>
      <button>Update</button><script>
        document.getElementById('p').setAttribute('d', 'M0 0'.repeat(16384))
        document.querySelector('button').addEventListener('click', () => document.getElementById('q').setAttribute('d', 'M1 1'))
      </script>`)
    expect(parsed.diagnostics).toEqual([])
    const guest = await createArtifactHtmlGuest(parsed, {
      now: () => 0,
    })
    try {
      expect(guest.run({ ...identity, type: 'start' })[0]).toMatchObject({
        type: 'patch',
        ops: [
          { attribute: 'd', value: path },
        ],
      })
      const nodeId = parsed.nodes.find(node => node.tag === 'button')!.id
      expect(guest.run({
        ...identity,
        requestId: 2,
        type: 'input',
        nodeId,
        event: 'click',
      })[0]).toMatchObject({ type: 'failure', reason: 'The script exceeded the SVG geometry limit.' })
    }
    finally {
      guest.dispose()
    }
  })

  it('resets the SVG write limit per operation and releases removed geometry', async () => {
    const { svgGeometryLength, totalSvgGeometryLength } = HTML_PREVIEW_LIMITS
    const points = '0,0 '.repeat(svgGeometryLength / 4)
    const writes = totalSvgGeometryLength / svgGeometryLength
    const polygon = `<polygon points="${points}"/>`
    const parsed = parseArtifactHtml(`<svg>${polygon.repeat(writes - 1)}<polyline/><path/></svg>
      <button>Switch shape</button>
      <script>
        const line = document.querySelector('polyline')
        const points = document.querySelector('polygon').getAttribute('points')
        for (let i = 0; i < ${writes}; i++)
          line.setAttribute('points', points)
        document.querySelector('button').addEventListener('click', () => {
          line.removeAttribute('points')
          document.querySelector('path').setAttribute('d', 'M0 0'.repeat(${svgGeometryLength / 4}))
        })
      </script>`)
    expect(parsed.diagnostics).toEqual([])
    const guest = await createArtifactHtmlGuest(parsed, {
      now: () => 0,
    })
    try {
      const lineId = parsed.nodes.find(node => node.tag === 'polyline')!.id
      const pathId = parsed.nodes.find(node => node.tag === 'path')!.id
      const start = guest.run({ ...identity, type: 'start' })
      expect(start[0]).toMatchObject({
        type: 'patch',
        ops: Array.from({ length: writes }, () => ({ nodeId: lineId, attribute: 'points', value: points })),
      })
      const nodeId = parsed.nodes.find(node => node.tag === 'button')!.id
      expect(guest.run({
        ...identity,
        requestId: 2,
        type: 'input',
        nodeId,
        event: 'click',
      })).toMatchObject([
        {
          type: 'patch',
          ops: [
            { nodeId: lineId, attribute: 'points', value: null },
            {
              nodeId: pathId,
              attribute: 'd',
              value: 'M0 0'.repeat(svgGeometryLength / 4),
            },
          ],
        },
        { type: 'done' },
      ])
    }
    finally {
      guest.dispose()
    }
  })

  it('exposes document.body for reading and toggling class and data-* attributes while rejecting textContent writes', async () => {
    const parsed = parseArtifactHtml(`
      <body class="show-guide" data-mode="light">
        <button id="toggle">Toggle</button>
        <p id="status"></p>
        <script>
          const status = document.getElementById('status')
          status.textContent = document.body.getAttribute('class') + '|' + document.body.getAttribute('data-mode')
          document.getElementById('toggle').addEventListener('click', () => {
            document.body.classList.toggle('dark')
            document.body.setAttribute('data-mode', 'dark')
          })
        </script>
      </body>
    `)
    expect(parsed.diagnostics).toEqual([])
    const guest = await createArtifactHtmlGuest(parsed, {
      now: () => 0,
    })
    try {
      const statusId = parsed.nodes.find(node => node.attributes.some(a => a.name === 'id' && a.value === 'status'))!.id
      const toggleId = parsed.nodes.find(node => node.attributes.some(a => a.name === 'id' && a.value === 'toggle'))!.id
      expect(guest.run({ ...identity, type: 'start' })).toMatchObject([
        {
          type: 'patch',
          ops: [
            { nodeId: statusId, text: 'show-guide|light' },
          ],
        },
        { type: 'done' },
      ])
      expect(guest.run({
        ...identity,
        requestId: 2,
        type: 'input',
        nodeId: toggleId,
        event: 'click',
      })).toMatchObject([
        {
          type: 'patch',
          ops: [
            { nodeId: 'body', attribute: 'class', value: 'show-guide dark' },
            { nodeId: 'body', attribute: 'data-mode', value: 'dark' },
          ],
        },
        { type: 'done' },
      ])
    }
    finally {
      guest.dispose()
    }

    const blockedText = parseArtifactHtml('<body><script>document.body.textContent = "wiped"</script></body>')
    const blockedGuest = await createArtifactHtmlGuest(blockedText, {
      now: () => 0,
    })
    try {
      expect(blockedGuest.run({ ...identity, type: 'start' })[0]).toMatchObject({
        type: 'failure',
        reason: 'The script requested a change outside the preview profile.',
      })
    }
    finally {
      blockedGuest.dispose()
    }
  })
})

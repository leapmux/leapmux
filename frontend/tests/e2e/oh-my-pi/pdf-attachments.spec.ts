import type { PDFPathRoute } from '../helpers/pdfPathScenario'
import { expect } from '@playwright/test'
import { withCleanup } from '../helpers/cleanup'
import { systemText } from '../helpers/mockModelScript'
import { selectedAgentTabId } from '../helpers/nativeScenario'
import { createOutputGate } from '../helpers/outputGate'
import { exercisePDFChild, exercisePDFPathRoute, openPDFWorkspace, pdfApprovalButton, pdfRouteTitle, withPDFChildApprovals } from '../helpers/pdfPathScenario'
import { bashToolCall, ohMyPiYieldToolCall } from '../helpers/providerToolCalls'
import { steerQueuedInput } from '../helpers/steer'
import { HELD_CHILD_NAME, HELD_CHILD_TITLE, openHeldChildTab } from '../helpers/subagentRegistry'
import { assistantBubbles } from '../helpers/ui'
import { ohMyPiTest } from '../ohmypi-fixtures'
import { ohMyPiHeldChild } from './childScenario'
import { readOhMyPiPDFToolResult } from './pdfToolResult'
import { nativeContext } from './scenarios'

for (const route of ['ordinary', 'nested', 'before'] satisfies PDFPathRoute[]) {
  ohMyPiTest(pdfRouteTitle(route), async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    const directory = await openPDFWorkspace(context, route === 'nested')
    await exercisePDFPathRoute(context, route, { directory, wrapOutput: true })
  })
}

const childInstruction = 'You are operating on a piece of work assigned to you by the main agent.'

/**
 * omp moves a running command to the background when a message for the agent arrives (`bash.ts`, reason "incoming
 * message"):
 * - The idle child waits on its own background job. omp 19.4.10 removed the `async` flag of bash, so no argument starts
 *   a command in the background. A steer that reaches the child before its held command runs therefore moves the
 *   command to the background at once. The child answers the steer, and its run pauses until the job ends.
 * - The steer of the active child moves the child's ready command to the background.
 *
 * The read of the PDF can then run while a background job holds the session shell, and omp notes the fork of the shell
 * after the output (`readOhMyPiPDFToolResult`).
 */
for (const active of [false, true]) {
  ohMyPiTest(`delivers a PDF to the addressed child on ${active ? 'active child steer' : 'idle child send'}`, async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    context.readToolResult = readOhMyPiPDFToolResult
    const directory = await openPDFWorkspace(context, false)
    const parentId = await selectedAgentTabId(page)
    const job = createOutputGate(directory)
    const readyCommand = 'printf child-ready'
    const steer = 'Keep the idle job running in the background.'
    const waiting = 'The child is waiting for its background job.'
    const output = 'OMP_IDLE_CHILD_JOB_OUTPUT'
    if (!active) {
      await modelScript.rule({
        name: 'the child waits for its job',
        when: {
          system: childInstruction,
          user: steer,
          body: 'backgrounded as leapmux-hold',
        },
        respond: { text: waiting },
        once: true,
      }, {
        name: 'the child yields after the job',
        when: {
          system: childInstruction,
          lastMessage: { text: output },
        },
        respond: {
          toolCalls: [
            ohMyPiYieldToolCall('idle-yield', 'Background job completed'),
          ],
        },
        once: true,
      })
    }
    const held = ohMyPiHeldChild()
    const child = await withPDFChildApprovals(context, () => openHeldChildTab(context, {
      ...held,
      childTurn: {
        system: childInstruction,
        ...held.childTurn,
        lastMessage: { role: 'user' },
      },
      ...(!active
        ? {
            rootTurnsAfterSpawn: [
              { text: 'Waiting for the child.' },
              { text: 'The child completed the job.' },
            ],
          }
        : {}),
      heldAnswer: {
        toolCalls: [
          active
            ? bashToolCall(context.provider, 'child-ready', readyCommand)
            : bashToolCall(context.provider, 'idle-job', job.hold(`printf %s ${output}`)),
        ],
      },
    }), pdfApprovalButton(page, parentId, HELD_CHILD_TITLE)
      .or(pdfApprovalButton(page, parentId, HELD_CHILD_NAME)), async () => { job.release() })
    const release = async () => {
      job.release()
      await child.release()
    }
    await withCleanup(async () => {
      if (!active) {
        await withPDFChildApprovals(context, async () => {
          await steerQueuedInput(page, { message: steer, match: steer })
          await child.release()
          await expect(assistantBubbles(page).filter({ hasText: waiting })).toBeVisible()
        }, pdfApprovalButton(page, child.childId, output), release)
      }
      await exercisePDFChild(context, {
        directory,
        wrapOutput: true,
        owner: request => systemText(request.protocol, request.body).includes(childInstruction)
          ? 'target'
          : 'other',
      }, {
        parentId,
        childId: child.childId,
        active,
        ...(active
          ? { beforeReadApproval: readyCommand }
          : {}),
        release,
        finish: active
          ? child.finish
          : async () => {
            // The Worker remains busy until the outstanding job settles. The reply proves the read completed.
            await expect(assistantBubbles(page).filter({ hasText: /PDFANSWER[a-f0-9]{32}/ })).toBeVisible()
            job.release()
            await child.finish()
          },
        matches: marker => ({ system: childInstruction, body: marker }),
        complete: text => active
          ? {
              text,
              toolCalls: [
                ohMyPiYieldToolCall('steered-child-yield', 'PDF read completed'),
              ],
            }
          : { text },
      })
    }, release)
  })
}

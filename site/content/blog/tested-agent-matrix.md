---
title: "Every cell is a test: how LeapMux builds its agent feature matrix"
description: "LeapMux supports 31 coding agents. A JSON file and one browser test for each cell produce the support matrix on this site. This is how it works."
date: 2026-11-29
---

LeapMux runs many coding agents behind one interface, and each agent has its own protocol and its own gaps. A reader who chooses an agent needs to know which features work with it. This article explains how the [feature matrix](/docs/reference/supported-agents/) answers that question, and why nobody writes its cells by hand.

On the day of this article, the matrix has 31 agents and 36 features: 1,116 cells.

## The problem with a support table

A support table that a person maintains decays. An agent ships a new version each week, a feature that worked stops working, and the table continues to show a check mark. The reader finds out when the feature fails.

A second problem is the word "supported". For one agent, plan mode means a native mode of the agent with an approval step. For another agent, it means a prompt prefix. A table that hides this difference does not help the reader.

LeapMux treats the table as output of the test suite, and not as documentation.

## One file holds the state

One JSON file in the repository holds every cell. This is the cell for Claude Code and the feature "pause and resume a session goal", with its detail note shortened:

```json
{
  "support": "agent-limit",
  "userNote": "Claude Code can set and clear a goal. It has no command to pause or resume a goal. See the [`/goal` documentation](https://code.claude.com/docs/en/goal).",
  "detailNote": "…",
  "spec": "frontend/tests/e2e/claude-code/session-goal-pause-and-resume.spec.ts",
  "audit": "unsupported",
  "testStatus": "passed",
  "verified": true
}
```

The `support` field has three possible values, and the difference between the last two matters to the reader:

- **Supported.** The feature works.
- **The agent does not offer it.** The agent has no such feature, so no interface can add it.
- **LeapMux does not support it yet.** The agent has the feature, and LeapMux lacks the integration.

A cell that is not supported must explain itself twice. The user note is the short explanation that this site shows. The detail note is the evidence for the maintainers: which version was tested, and which source states the limit. A validator refuses a limited cell without both notes.

## One test for each cell

Each cell points at one browser test, and the path follows a rule: the directory is the agent, and the file is the feature. The validator checks the rule, checks that the file exists, checks that no two cells share a test, and checks that the test passed. A new feature therefore adds one row and 31 tests, and a new agent adds one column and 36 tests.

A test for a cell that the agent does not offer is still a real test. It shows that LeapMux refuses the action, so that the interface never offers a feature that does nothing.

## A real agent and a scripted model

Each test starts the real command-line program of the agent. A test with a stand-in for the agent tests only the stand-in.

The model is different. A real model costs money, answers slowly, and answers differently each time. The tests therefore point each agent at a local model server that follows a script. The test states what the model says in each turn, and the server fails the test when the agent sends a request that the script does not expect.

This test checks that a message can steer a running Claude Code turn:

```ts
const start = await modelScript.queue(
  { text: 'A report.', gate: 'claude-code-steer-mid-turn-hold-1' },
  { text: 'STEERED' },
)
await sendMessage(page, modelScript.prompt('Write a 2,000-word technical report about Go concurrency.'))
await modelScript.waitForGate('claude-code-steer-mid-turn-hold-1')

const nextPrompt = 'Stop the report now and reply with the single word STEERED.'
await steerQueuedInput(page, { message: modelScript.prompt(nextPrompt), match: 'Stop the report' })
await modelScript.releaseGate('claude-code-steer-mid-turn-hold-1')

const request = await modelScript.requestAt(start + 1)
expect(nativeUserStrings(request.body).join('\n')).toContain(nextPrompt)
```

The gate holds the first model turn open, so the agent is busy at a known moment. The test then steers the turn in the browser. The last line is the proof: it reads the request that Claude Code sent to the model, and it finds the steering message there. The test proves more than a button that looks right. It proves that the instruction reached the model.

## The site reads the same file

The site build mounts the JSON file as data. The matrix page, the [page of each agent](/agents/), and the excerpt on the home page all come from it, so they cannot disagree. A script then reads the built pages and compares each cell with the file.

The detail notes never reach the site. They hold evidence that helps a maintainer and would only confuse a reader.

## The limits

- **The model is scripted.** The matrix states what the integration does. It says nothing about how well a model writes code.
- **An agent changes after the test.** The agents update themselves, and a new version can break a cell before the next run of the suite. The notes state the version that was checked where it matters.
- **The suite does not run in CI.** It runs on a development machine that has the agent programs installed, and the JSON file records the result of each test.
- **Not every behavior is a cell.** The matrix covers the features that differ between agents. Chat and tool calls work with every agent, so they are not rows.

## Read more

- [Supported Agents](/docs/reference/supported-agents/) — the full matrix, with the definition of each feature.
- [Agents](/agents/) — one page for each agent, with its notes and its setup steps.
- [Coding Agents](/docs/using/coding-agents/) — how to use the features that the matrix lists.

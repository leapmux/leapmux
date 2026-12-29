# Choosing Agents

Use these steps to pick roles, providers, models, and efforts before you open child tabs. Steps 2 (count rules), 4 (contrast), and 5 (depth) apply only to **leapmux-review** and **leapmux-council**. For **leapmux-delegate** and **leapmux-handoff**, follow only step 1 (what the user states) and step 3 (readiness).

## 1. The user decides first

For **leapmux-review** and **leapmux-council**, choose agents in this priority order:

1. **Stated providers:** use explicit `--provider` flags or providers the user specified, in the user's order.
2. **Stated role (`--role <role>`):** use that role. Check `leapmux role list --json`; if the role does not exist, say so and list the available roles. Never substitute another role.
3. **Match by "When to use it":** when the user states neither providers nor a role, read `leapmux role list --json`. If a role's `"When to use it"` fits the task, use that role and say so in your report.
4. **Candidate fallback:** when no provider and no role match, fill places with contrasting candidates in steps 2 to 5. For single-agent commands such as **leapmux-delegate** and **leapmux-handoff**, omitting `--provider`, `--model`, `--effort`, or `--permissions` inherits the user's `opened-by-agents` launch defaults (`leapmux agent defaults --context opened-by-agents`) when installed on the target Worker, ahead of your own provider.

For a role, `--reviewers <n>` and `--members <n>` cap how many ready agents of that role open.

When the user states providers, models, efforts, or a count directly:

- Take stated providers in the order of the user.
- When a stated number is smaller than the stated providers, open the first ones that are ready.
- Without a stated number, open all stated providers that are ready.
- A stated provider that is not ready gets no silent replacement: tell the user which one is left out, and why.
- Without a stated provider, a stated model selects the agents: take the ready agents that list it before every other candidate.
- One stated model does not change the number. Several stated models without a number open one agent for each model.
- Pass a stated model (`--model`) and a stated effort (`--effort`) to each agent that lists them. Tell the user about each agent that starts without one of them.

## 2. Fill remaining places with candidates

When no role is chosen, use candidates for places that are still free:

- Without a stated provider, fill up to the stated or default number.
- With stated providers, fill only up to a larger stated number, or up to the two members that a council always needs.
- In your report, list each agent that the user did not state.
- When nothing that the user stated is ready, stop and tell the user.

Read your own provider, model, and vendor with `leapmux agent get self --options --json`, inside an agent tab only. Read the available agents on the target Worker with `leapmux agent providers --worker <worker> --json` (or `leapmux agent providers --json` for `self`).

## 3. Check readiness

Run `leapmux doctor --provider <name> --worker <worker> --json` for each stated provider, candidate, or role agent before you open a tab.

- Pass the Worker on which the agent will open. `self` is your own Worker, inside a tab only.
- **For a chosen role:** read `leapmux role get "$ROLE" --json`, then check each agent of the role with `can_start: true` using `leapmux doctor --provider <provider> --worker <worker> --json` and keep only agents whose readiness is `ready`, because `can_start` means only installed and allowed on this Worker, not signed in or ready to start. Report any skipped agent with its `reason` or diagnostic `hint`.
- Use only an agent whose readiness is `ready`.
- For another result, take the next agent that steps 1 and 2 allow, and give the user the `hint` from the diagnostic.
- A check also stores the live models of the agent, which step 4 reads. Many agents list no model before their first check.

## 4. Pick contrasting vendors

Skip this step for agents from a role: do not apply vendor-contrast filtering or overrides to a role's agents, because the user chose them explicitly.

Read the models of each ready agent — stated or candidate — with:

```sh
leapmux agent providers <name> --worker <worker> --options --json
```

Use the same Worker as in step 3.

- Choose models whose `vendor` differs from yours and from each other.
- A stated provider or model wins over contrast. Say in your report when two agents then use models of the same vendor.
- An agent with models of several vendors can run the same model as you by default. OpenCode, Pi, Oh My Pi, GitHub Copilot, and Hermes are examples, and their `vendor` values show it. Always pass `--model` for such an agent.
- An empty `vendor` means unknown, so prefer a known one.

## 5. Set depth

- For a council and for a deep review, pass the highest `effort` that the chosen model lists, unless the user states one.
- When only one provider is ready and you need two or more agents, choose different models of it, unless the user states the model.

## 6. Handle a failed start

When an agent does not start, close its tab and open the next agent that steps 1 and 2 allow as the fallback. Never repeat an agent that is signed out.

# Anonymous Cross-Examination Protocol (Round 2)

Use this round only when the members of a council disagree about something that changes the decision.

## Rules

1. **Hide the names.** Call the members `Member A`, `Member B`, `Member C`, and so on in the prompts. A member must judge the arguments, not the companies that made the models. Give the names only in your report to the user.
2. **Ask for evidence.** A member changes its position only for evidence from the code, or for an error that it finds in its own answer.
3. **Run one round.** Run another one only when the user asks for it.

## Write the prompts

For each member, write a file such as `$LEAPMUX_DIR/tmp/council-r2-a.md`, `$LEAPMUX_DIR/tmp/council-r2-b.md`, and so on, containing concise summaries of every other member's position under their anonymous labels (`Member B`, `Member C`, …). Use this template:

```markdown
Below are independent analyses from the other council members (Member B, ...):

### Member B
<short summary of the position of Member B, its most important code references, and its proposal>

Answer these questions:
1. Which specific claims from the other members hold up against the code?
2. Which claims are wrong, incomplete, or depend on an unverified assumption? Cite exact file paths and symbols.
3. Does your recommendation change? If yes, state the exact new evidence that changed your mind. If no, state the decisive trade-off.

Analysis only. Do NOT modify tracked repository files or git state. Read-only inspection, running tests, builds, linters, or probes to verify claims, and temporary scratch files are allowed.

<Insert the participant instructions from the tab status guide. Use Checking claims as the example.>
```

## Send them, and wait

Keep `--key leapmux-council` and start a fresh count for this round. For three members, start at `R2 0/3 replies`. Count complete answers as in the first round.

Send each member its prompt file and wait for all open members with `--any`:

```sh
leapmux agent send "$C1" --file "$LEAPMUX_DIR/tmp/council-r2-a.md" --queue
leapmux agent send "$C2" --file "$LEAPMUX_DIR/tmp/council-r2-b.md" --queue
leapmux agent wait "$C1" "$C2" --any --timeout 15m --json
```

For more than two members, send each additional member its file and include every member ID in the `wait` command. Answer requests as in the first round, and wait again with `--any` until every member is `idle`. Then read each member's answer:

```sh
leapmux agent messages "$C1" --limit 2 --markdown
leapmux agent messages "$C2" --limit 2 --markdown
```

## Read the result

When all answers are in, show `Reconciling` without a percentage.

- Separate what the code proves from a trade-off that the user must decide.
- When a member changed its position without new evidence, tell the user. That agreement has no weight.
- Close all members with `leapmux agent close "$C1" "$C2" --worktree keep` (listing every member ID) when nobody needs them.

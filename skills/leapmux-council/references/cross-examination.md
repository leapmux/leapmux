# Anonymous Cross-Examination Protocol (Round 2)

Use this round only when the members of a council disagree about something that changes the decision.

## Rules

1. **Hide the names.** Call the members `Member A` and `Member B` in the prompts. A member must judge the argument, not the company that made the model. Give the names only in your report to the user.
2. **Ask for evidence.** A member changes its position only for evidence from the code, or for an error that it finds in its own answer.
3. **Run one round.** Run another one only when the user asks for it.

## Write the prompts

Write `$LEAPMUX_DIR/tmp/council-r2-a.md` for the first member, with the answer of `Member B`. Write `$LEAPMUX_DIR/tmp/council-r2-b.md` for the second member, with the answer of `Member A`. Use this template:

```markdown
Below is an independent analysis from another council member (Member B):

<short summary of the position of Member B, its most important code references, and its proposal>

Answer these questions:
1. Which specific claims from Member B hold up against the code?
2. Which claims are wrong, incomplete, or depend on an unverified assumption? Cite exact file paths and symbols.
3. Does your recommendation change? If yes, state the exact new evidence that changed your mind. If no, state the decisive trade-off.

Analysis only. Do NOT modify tracked repository files or git state. Read-only inspection, running tests, builds, linters, or probes to verify claims, and temporary scratch files are allowed.
```

## Send them, and wait

```sh
leapmux agent send "$C1" --file "$LEAPMUX_DIR/tmp/council-r2-a.md"
leapmux agent send "$C2" --file "$LEAPMUX_DIR/tmp/council-r2-b.md"
leapmux agent wait "$C1" "$C2" --any --timeout 15m --json
```

Answer requests as in the first round, and wait again with `--any` until both members are `idle`. Then read the answers:

```sh
leapmux agent messages "$C1" --limit 2 --markdown
leapmux agent messages "$C2" --limit 2 --markdown
```

## Read the result

- Separate what the code proves from a trade-off that the user must decide.
- When a member changed its position without new evidence, tell the user. That agreement has no weight.
- Close the members with `leapmux agent close "$C1" "$C2" --worktree keep` when nobody needs them.

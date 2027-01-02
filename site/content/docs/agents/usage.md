---
title: "Usage and Limits"
description: "See how much of your agent subscriptions is left, how many tokens your agents used, and what they cost at API prices, on all of your machines in one view."
type: docs
weight: 8
---

The **Usage** view answers two questions: how much of your subscription limits is left, and how many tokens your agents used. It covers every agent on every machine that is connected to LeapMux.

Press `⌘U` / `Ctrl+U` to open it as a tab. The tab has three modes: **Overview**, **Limits**, and **Sessions**.

{{< video-clip src="usage-dashboard" alt="The Usage tab: the user hides Cache read in the daily chart, switches to Limits to see the quota windows and the credit balances, expands a session in Sessions to see its turns, and opens the Usage Limits summary from the sidebar" caption="Overview shows what you used, Limits shows what is left, and Sessions shows each conversation." >}}

## See how much is left

{{< tip-of-the-day >}}
Click the Usage section in the sidebar to see which limit you reach first, when it resets, and which agents use tokens now.
{{< /tip-of-the-day >}}

The **Usage** section of the left sidebar always shows the limits that you will reach first. Click it to open the **Usage Limits** summary. Click **Refresh Limits** beside the section heading to update the limits without opening the summary. When the sidebar is collapsed, the button with the chart shows the highest percentage.

{{< screenshot src="usage-quick-popover" alt="The Usage Limits summary above the Usage section of the sidebar: three accounts with their percentages and reset times, one credit balance, and three agents that use tokens now" caption="The summary lists each account, the time of its reset, and the agents that use tokens now." >}}

For more detail, click **Open Usage Tab**, or choose **Limits** in the tab. It shows these parts:

- **Rolling quota windows:** One card for each account, with each limit of the plan, such as a 5-hour window and a 7-day window. LeapMux counts an account once, also when several machines use it. When you use two or more accounts with one agent, one more card shows their combined use. The mark **Overage** means that you use more than the plan includes, which can cost extra.
- **Credit, budget & prepaid balances:** Credits and prepaid money, in the unit of the provider.
- **Pay-as-you-go agents:** What you spent with an agent that has no plan limit.
- **Burning now & waiting for reset:** The agents that use tokens now, and the agents that wait until a limit resets. **Focus Tab** opens the tab, **Interrupt** stops the turn, and **Cancel Retry** removes a planned retry.

{{< screenshot src="usage-limits" alt="The Usage tab in Limits mode: cards for a Claude Code, a Codex, and an OpenCode account with their 5-hour and 7-day windows, and a Codex credit balance" caption="The thin mark on each bar shows the even pace. A bar beyond the mark uses the limit too fast." >}}

Use the agent and Worker filters to choose which limits to show. You can select several entries in each menu. For example, select Claude Code and Codex, then select three Workers to see those two agents on those machines. Choose the first entry in a menu to clear that filter.

Click **Refresh Usage** beside the tab heading to update the readings for the selected agents and Workers.

The thin mark on a bar shows how much you would have used by now at an even pace. The line below the bar states the result: **Lasts to reset**, or the time until you reach the limit. The **Pace** button sets whether LeapMux counts five workdays or all seven days of a week.

LeapMux shows a limit only when the agent or its provider reports one. An agent that you use with an API key has no plan limit.

The launcher also shows the percentage in its list of agents, so you can choose another agent before you reach a limit. When the selected agent is near a limit, or will reach it before the reset, the launcher shows that limit above the message box too. For example, `Claude Code 74% 5h · ~1h 9m` means that 74% of the 5-hour window is used, and that you reach the limit in about 1 hour and 9 minutes at this pace.

## See what you used

Choose **Overview**. It shows the last 30 days at first. Change the period with **Today**, **7d**, **30d**, or **Custom…**, and switch between **Tokens** and **Est. cost**.

{{< screenshot src="usage-overview" alt="The Usage tab in Overview mode: the nearest limits, the token total with a list of agents, and a chart with one stacked bar for each day" caption="Click an agent to see only that agent. Click it again to show all agents." >}}

In **Overview** and **Sessions**, you can also select several accounts, models, or project folders. **Refresh Usage** keeps your filters. When you include activity outside LeapMux, the selected Workers first read the local histories you gave them permission to read. They then update the totals.

The chart splits the tokens into five parts:

| Part | What it counts |
| --- | --- |
| **Uncached input** | Input that the model read for the first time |
| **Cache read** | Input that the provider had stored from an earlier request, at a lower price |
| **Cache write** | Input that the provider stored for a later request |
| **Output** | The text of the answers |
| **Reasoning** | The thinking of the model |

**Cache read** is usually the largest part. Click it below the chart to hide it and to see the other parts better.

Below the chart, **Cache hit rate** and four more totals follow. The **Breakdown** table lists the same tokens for each model, machine, or working folder, and a calendar shows the last eight weeks.

## Look into one conversation

Choose **Sessions**, and click a session to see its turns. Each turn states its model, its tokens, and its cost. A subagent has its own rows below the turn that started it, and LeapMux does not count its tokens twice.

For Antigravity CLI, **Breakdown** and the model filter group all effort levels of a model. For example, `gemini-4-neon-high` and `gemini-4-neon-low` both count toward `gemini-4-neon`. **Sessions** shows the effort separately when the agent reports it.

Hermes stores only the totals of each model in a session. So a Hermes session shows these totals instead of its turns, and LeapMux counts them on the day of the first request.

Click **Jump** to go to a turn in the chat, or **Open Child** to open the tab of a subagent.

{{< screenshot src="usage-sessions" alt="The Usage tab in Sessions mode with one expanded session that lists four turns with their model, tokens, cost, and a Jump button" caption="Live tab marks a session with an open tab. External marks a session from outside LeapMux, or from a tab that you closed." >}}

## Include sessions from outside LeapMux

LeapMux counts the agents that run in LeapMux. It can also read the session files of the same agents in your own terminal, but only when you allow it.

The first time you open the tab, it asks **Include local CLI history?** Choose one answer:

- **Enable All:** Read the files of every agent that LeapMux found.
- **Choose Agents…:** Select the agents.
- **LeapMux Only:** Read no files.

LeapMux only reads these files. To change your answer, open **Preferences → Usage**. To hide the outside sessions for a moment, click **Scope: All Activity**.

## Understand the cost

The cost is an estimate at API prices. **It is not the bill of your subscription.** For each turn, LeapMux uses the first of these prices that exists:

1. The cost that the agent reports.
2. Your own price for the model.
3. The price list of LeapMux. It gives the price that applied on the day of the turn.

A model without a price shows **Plan quota**. To add a price, click **Set Price** beside the model in the **Breakdown** table.

For Antigravity CLI, a price you set for `gemini-4-neon` applies to all its effort levels. A price you set for `gemini-4-neon-high` takes precedence for that variant.

Each machine downloads the newest price list from leapmux.dev once a day. To download it now, click **Set Price**, and then **Check for New Prices**. You can [turn the download off](/docs/self-hosting/configuration-reference/#model-catalog-options). The machine then uses the prices that came with its version of LeapMux.

## Hide names, and export the data

- **Redact PII** hides account emails, organization names, and folder names. Turn it on before you share your screen.
- **Export** saves the view as CSV or JSON. The file follows the filters and **Redact PII**.

Each machine keeps its own usage history for 92 days, and the Hub does not get it. You can change the number of days for each machine under **Preferences → Usage**. [Preferences](/docs/preferences/settings/) lists the other options.

## Use the command line

[`leapmux usage`](/docs/reference/commands/usage/) prints the same numbers. The default period is the last seven days.

```sh
leapmux usage                     # totals, cache hit rate, and estimated cost
leapmux usage limits              # quota windows, balances, and active agents
leapmux usage prices opus         # the price and the context window of one model
leapmux usage sessions --json     # one entry for each session
```

## If something goes wrong

- **A card says "Stale":** The number is older than 15 minutes. Click **Refresh Usage**. Each Worker waits at least one minute between manual requests to the same provider. A provider can require a longer wait.
- **A machine is offline:** Check the Worker filter for the connection status. **Overview** includes saved totals only when the period and filters match. Select the online Workers to leave out saved totals.
- **The tab does not open:** At least one machine must be online to open a new **Usage** tab.

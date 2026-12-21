---
title: "Usage & Limits"
description: "Track token consumption, cache efficiency, live overage usage, estimated API-equivalent cost, deduplicated rolling quota windows, credit balances, and active burning tabs across all Workers."
type: docs
weight: 11
---

The **Usage** view aggregates token metrics, estimated API-equivalent costs, subscription quota headroom, credit balances, active burning tabs, and scheduled usage-limit retries across all connected Workers and coding-agent providers. Open it at any time with `Cmd+U` (`Ctrl+U` on Linux and Windows), from the collapsible **Usage** section in the left sidebar, or from the collapsed sidebar rail pill.

{{< video-clip src="usage-dashboard" alt="Walkthrough of the Usage dashboard toggling Cache Read on the daily stacked chart, switching to Limits to inspect rolling quota windows and credit balances, expanding a session in Sessions to inspect per-turn token buckets, and opening the frosted sidebar Usage Limits quick popover" caption="Inspect daily token buckets and cache efficiency in Overview, rolling quota windows and balances in Limits, per-turn breakdowns in Sessions, and live headroom from the sidebar quick popover." >}}

## Sidebar Usage section and quick popover

{{< tip-of-the-day >}}
Click the Usage section in the sidebar (or press Cmd+U / Ctrl+U) to inspect tightest quota windows, balances, and active burning tabs across every Worker.
{{< /tip-of-the-day >}}

Every workspace includes a collapsible **Usage** section right below **Workers** in the left sidebar, expanded by default. You can collapse, reorder, or drag it to the right sidebar like any other sidebar section. When the sidebar collapses to its 45px rail, a compact pill icon displays the tightest active utilization percentage.

Clicking the sidebar summary opens the frosted **Usage Limits** quick popover:

- **Rolling quota windows** sorted by exhaustion risk, deduplicated across Workers sharing the same provider account, with pace ticks and **Overage** badges when active.
- **Balances** summarizing credit, budget, and prepaid allowances in their native units (such as remaining USD credits or AI Credits).
- **Burning Now** and **Waiting for Reset** rows with one-click **Focus** links to active agent tabs.
- **Offline Worker status** showing when cached snapshots from disconnected Workers are displayed, plus an **Open Usage Tab** button.

{{< screenshot src="usage-quick-popover" alt="The collapsible Usage sidebar section and frosted Usage Limits quick popover showing rolling quota windows and reset times" >}}

## Overview mode

The **Usage** workspace tab (`Cmd+U` / `Ctrl+U`) is deduplicated per workspace — pressing the shortcut again focuses the existing Usage tab instead of opening a second one.

**Overview** combines quota urgency and historical spend in one scrollable dashboard:

- **Tightest Active Limits** cards across the top show the highest-risk rolling windows and balances; click any card to jump directly to **Limits**.
- **Hero summary card** displays **Processed Tokens** or **Estimated API-Equivalent Cost**, the percentage delta versus the prior period, an explicit pricing coverage note (`API-equivalent estimate · X% priced · Not your subscription bill`), live-session overage token share when overage occurs, and a clickable **By Provider** ranking to filter the view.
- **Stacked usage chart** plots the five mutually exclusive token buckets (**Uncached Input**, **Cache Read**, **Cache Write**, **Output**, **Reasoning**) over days or hours. Click any legend chip to toggle a series and rescale the Y-axis.
- **Totals strip** summarizes **Cache Hit Rate**, **Est. Cache Savings**, **Output + Reasoning** (with reasoning share), **Subagent Share** (linked without double-counting), and **Active Days**.
- **Sortable Breakdown table** groups usage by **Model**, **Worker**, or **Workspace / Project**, with inline **Set Price** actions on model rows, followed by an 8-week **Activity Heatmap**.
- **Toolbar controls** filter by date range (`Today`, `7d`, `30d`, `Custom`), scope (`All Activity` vs. `LeapMux Only`), Worker, and provider account, toggle **Redact PII** (hiding workspace names, emails, and org names in both the UI and clipped tooltips), and export RFC 4180 CSV or JSON reports.

{{< screenshot src="usage-overview" alt="Usage tab in Overview mode showing tightest active limits, token totals, provider ranking, stacked usage chart, and model breakdown" >}}

## Limits and live operational control

Switch to **Limits** to inspect subscription headroom and intervene in active token burn:

- **Rolling Quota Windows** group windows by provider account and deduplicate identical accounts reported by multiple Workers. When you use two or more accounts for the same provider, a **Pooled** bar displays weighted combined headroom across accounts.
- **Pace ticks** mark expected utilization at the current point in the reset window. Toggle between **Workday (5d/wk)** and **Continuous (24/7)** pace modes to see whether current burn lasts to reset or risks exhausting early.
- **Credit, Budget & Prepaid Balances** display native units (`$18.50 remaining`, `$12.50 / $50.00`, `145 / 300 AIC`, or `Unlimited`) without fabricating percentages when no cap exists, and mark active overage credit use.
- **Pay-As-You-Go & Routed Providers** lists metered spend for providers without subscription window caps.
- **Burning Now & Waiting for Reset** connects directly to live LeapMux tabs and the retry scheduler, showing live tokens per minute, context fill percentage, **Focus Tab**, two-click **Interrupt**, and **Cancel Retry**.

Use **Refresh (5m cache)** in the header to trigger an on-demand quota refresh across online Workers while respecting per-provider rate-limit cooldowns.

{{< screenshot src="usage-limits" alt="Usage tab in Limits mode showing deduplicated rolling quota windows with pace ticks, credit balances, and live operational controls" >}}

## Sessions and turn inspector

Switch to **Sessions** to search and inspect individual conversations across both **Live Tab** sessions and opt-in **External** local CLI sessions:

- Expand any session row to inspect every recorded turn with per-turn token buckets (**Uncached In**, **Cache Read**, **Cache Write**, **Out / Rsn**), model ID, overage badge, and estimated or reported cost.
- Child subagent runs appear indented beneath their parent root turn and are linked without double-counting parent tokens.
- Use **Jump** on a root turn or **Open Child** on a subagent turn to navigate straight to that tab.

{{< screenshot src="usage-sessions" alt="Usage tab in Sessions mode with an expanded coding-agent session showing per-turn token buckets, costs, and Jump actions" >}}

## Agent Launcher headroom badges

When you open the Agent Launcher to start a new agent, provider rows display compact quota headroom badges scoped to the selected Worker so you can spot near-limit windows before starting a new session.

## Pricing estimates, overrides, and history scans

LeapMux resolves per-turn costs in three layers without making network requests at runtime:

1. **Provider-reported cost** when the agent CLI reports an authoritative USD total.
2. **User price overrides and aliases** configured per model pattern via **Set Price** in the Breakdown table or in **Preferences → Usage**.
3. **Embedded offline pricing catalog** built from LiteLLM model rates and a curated baseline (refreshed weekly at build time). Models absent from all three layers stay marked **Plan quota** instead of showing a fabricated `$0.00`.

Local CLI history scanning is strictly opt-in per provider and Worker. On your first visit to the Usage tab, a banner lets you enable all detected providers, choose specific providers, or keep tracking restricted to **LeapMux Only**. You can adjust scan consent, retention days, pace mode, and model pricing overrides at any time in [Settings & Preferences](/docs/using/settings/).

## CLI parity

Inspect the same multi-Worker aggregates, deduplicated quotas, and sessions from your terminal or scripts with [`leapmux usage`](/docs/reference/commands/usage/):

```bash
leapmux usage                       # Overview totals, cache hit rate, and cost estimate
leapmux usage limits                # Deduplicated rolling windows, balances, and burning tabs
leapmux usage sessions --json       # Machine-readable session summaries
```

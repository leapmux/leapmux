---
title: "Automations"
description: "Run agents or terminal commands on a schedule or when a check fails, inspect their runs and cleanup, and restore changes that agents made."
type: docs
weight: 5
sidebar:
  open: false
---

An **Automation** starts an agent or runs a terminal command on one of your machines. A schedule, a check, or a webhook can start a run. Each Automation has its own workspace in the left sidebar and keeps a list of its runs.

{{< cards >}}
  {{< card link="/docs/automations/create-an-automation/" title="Create an Automation" icon="clock" subtitle="Choose the machine, folder, schedule or check, condition, and notification options." >}}
  {{< card link="/docs/automations/checks/" title="Checks and Conditions" icon="terminal" subtitle="Write check commands and Only if conditions with the right exit codes, shells, and tested examples." >}}
  {{< card link="/docs/automations/runs/" title="Runs, Cleanup, and Changes by Agents" icon="collection" subtitle="Inspect runs, control how many stay on disk, and restore changes that agents made." >}}
  {{< card link="/docs/guides/automations-and-roles/" title="Automate Recurring Work with Roles" icon="sparkles" subtitle="End-to-end guide combining repository roles, launch defaults, shared memory, and three Automation YAML examples." >}}
{{< /cards >}}

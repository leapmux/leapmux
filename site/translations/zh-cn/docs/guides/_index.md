---
title: "指南"
description: "从头到尾完成一项任务：并行运行智能体、审查更改、修复页面、检查合并后的工作、通过 CI 运行智能体、托管 Hub，或构建应用。"
type: docs
weight: 2
sidebar:
  open: false
source_blob: f51327a481879741b39d5972c5bdad6b04e2d2fe
---

每篇指南都带您从头到尾完成一项任务。如果您尚未在 LeapMux 中启动过智能体，请从[快速入门](/docs/getting-started/quick-start/)开始。

## 使用智能体工作 {#work-with-your-agents}

{{< cards >}}
  {{< card link="/docs/guides/parallel-agents/" title="并行运行智能体" icon="view-grid" subtitle="将一项任务分配给两个智能体，让它们各自在单独的 worktree 中工作，然后合并结果。" >}}
  {{< card link="/docs/guides/review-a-change/" title="审查更改并发送评论" icon="document-text" subtitle="查看差异，将单行连同评论发回给智能体，然后提交。" >}}
  {{< card link="/docs/guides/fix-a-page-element/" title="点选页面元素并修复" icon="globe-alt" subtitle="在开发服务器的页面上点击有问题的内容，并将其发送给智能体。" >}}
  {{< card link="/docs/guides/second-opinion-review/" title="听取另一个智能体的意见" icon="users" subtitle="让另一家公司的智能体审查更改。" >}}
  {{< card link="/docs/guides/verify-parallel-work/" title="合并前验证并行工作" icon="check-circle" subtitle="测试多个分支合并后的更改，同时保持各个分支不变。" >}}
{{< /cards >}}

## 自动化与托管 {#automate-and-host}

{{< cards >}}
  {{< card link="/docs/automations/create-an-automation/" title="创建自动化" icon="clock" subtitle="在您自己的机器上按计划或在检查失败时运行智能体。" >}}
  {{< card link="/docs/guides/automations-and-roles/" title="使用角色自动化定期任务" icon="sparkles" subtitle="结合仓库角色、启动默认值、共享记忆和自动化，处理 CI、摘要和拉取请求分类审查。" >}}
  {{< card link="/docs/guides/run-in-ci/" title="通过 CI 运行智能体" icon="refresh" subtitle="通过 CI 作业在您自己的机器上构建，并获得智能体的审查结果。" >}}
  {{< card link="/docs/guides/host-a-hub/" title="在自己的服务器上托管 Hub" icon="server" subtitle="从一台全新的 Linux 服务器开始，完成 HTTPS、管理员和两个 Worker 的设置。" >}}
  {{< card link="/docs/guides/build-an-app/" title="基于 LeapMux 构建应用" icon="code" subtitle="注册您自己的应用，获取令牌，并完成首次调用。" >}}
{{< /cards >}}

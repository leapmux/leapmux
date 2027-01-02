---
title: "Automatizar tarefas recorrentes com funções"
description: "Combine funções de repositório, padrões de inicialização, memória compartilhada e automações: corrija a CI, envie resumos e faça triagem de PRs do Dependabot."
type: docs
weight: 9
source_blob: b6b9094710fb14638c937a7d7437e589fe67df66
---

Este guia combina [funções de repositório](/docs/workspace/shared-memory/#share-roles-in-a-repository), [padrões de inicialização](/docs/agents/permissions/#launch-defaults), [memória compartilhada](/docs/workspace/shared-memory/) e [automações](/docs/automations/) em uma única rotina recorrente para um repositório Git. Ao final, sua máquina monitora a CI em `main`, envia um resumo nas manhãs dos dias úteis e faz a triagem de pull requests do Dependabot por conta própria.

## Antes de começar {#before-you-begin}

Você precisa de:

- Uma máquina (Worker) online, com pelo menos um agente de programação instalado e com login feito.
- Um checkout Git nessa máquina, como `~/src/payments-api`, com login feito na GitHub CLI (`gh`).
- A [memória compartilhada](/docs/workspace/shared-memory/#turn-the-shared-memory-on) ativada em **Preferences → Memory**, para que as execuções compartilhem fatos e instruções do repositório.
- Os [padrões de inicialização](/docs/agents/permissions/#launch-defaults) configurados em **Preferences → Agents** para **New automations** (padrão: permissões **Smart**). As funções substituem apenas os campos que definem; por isso, os padrões de inicialização fornecem o restante.

## 1. Definir funções reutilizáveis em `.leapmux/conf/roles.yaml` {#1-define-reusable-roles-in-leapmuxconfrolesyaml}

Crie `.leapmux/conf/roles.yaml` na raiz do seu repositório para que cada automação e cada colega de equipe compartilhem as mesmas funções. Cada função lista `when` (para que agentes e skills saibam quando escolhê-la), `instructions` e uma lista ordenada de agentes em `agents` com opções de reserva. O LeapMux inicia o primeiro agente da lista que está instalado e permitido nessa máquina.

```yaml
roles:
  - name: CI Fixer
    when: Diagnose a failed CI workflow on main and prepare a minimal fix.
    instructions: |
      Reproduce the failure locally before editing code.
      Commit the fix and a regression test on the run branch, push, and open a draft pull request.
      Never merge a pull request or push directly to main.
    agents:
      - provider: claude
        model: opus
        effort: high
        permissions: smart
      - provider: codex
        model: gpt-5.5
        effort: high
        permissions: smart

  - name: Reviewer
    when: Review pull requests for correctness, breaking changes, and missing tests.
    instructions: |
      Inspect the full diff and CI status.
      Report only defects that you can prove in the code.
      Never merge, approve, or push without explicit permission.
    agents:
      - provider: codex
        model: gpt-5.5
        effort: xhigh
        permissions: smart
      - provider: claude
        model: opus
        effort: high
        permissions: smart

  - name: Morning Digest
    when: Summarize recent repository activity and open risks each weekday morning.
    instructions: |
      Read only; change no files and open no pull requests.
      Keep the summary under 10 bullet points with links to open pull requests and failed runs.
    agents:
      - provider: claude
        model: sonnet
        effort: medium
        permissions: smart
```

Verifique se o LeapMux lê o arquivo sem erros:

```sh
leapmux role list --dir ~/src/payments-api
```

Você vê `CI Fixer`, `Reviewer` e `Morning Digest` com origem `repository`.

## 2. Escrever três arquivos de automação {#2-write-three-automation-files}

Salve cada automação como um arquivo YAML. Substitua `~/src/payments-api` pelo caminho do seu checkout no Worker e altere `zone` para o seu fuso horário IANA.

Em um arquivo de automação, `agent.worktree` define **Branch prefix** para **Create New Worktree**. O LeapMux acrescenta a data e a hora ao nome do branch de cada execução; por isso, `worktree: automation/ci` cria branches que começam com `automation/ci-`.

### Corrigir a CI com falha em `main` {#fix-broken-ci-on-main}

Esta automação consulta a CI em `main` a cada 10 minutos. A verificação sai com `126` se o `gh` falhar (para que uma queda de rede nunca inicie um agente), sai com `0` quando a CI passa ou quando um pull request `automation/ci-*` já aguarda revisão e sai com `1` quando a CI falha. Com `notify_when_done: false`, execuções silenciosas não aparecem na barra lateral, a menos que o agente chame `leapmux notify`.

Salve como `ci-fixer.yaml`:

```yaml
name: Fix CI on main
agent:
  role: CI Fixer
  working_dir: ~/src/payments-api
  worktree: automation/ci
  base_branch: origin/main
events:
  - check: |
      run=$(gh run list --branch main --workflow CI --event push --limit 1 \
        --json conclusion,url --jq '.[0] | "\(.conclusion) \(.url)"') || exit 126
      open=$(gh pr list --state open --limit 100 --json headRefName,url \
        --jq '[.[] | select(.headRefName | startswith("automation/ci-"))][0].url // ""') || exit 126
      case $run in
        failure*|timed_out*|startup_failure*) ;;
        *) exit 0 ;;
      esac
      [ -z "$open" ] || exit 0
      echo "CI failed on main: ${run#* }"
      exit 1
    every: 10m
    title: CI failed on main
instruction: |
  Investigate the failed CI run reported by the check output.
  1. Check whether an open pull request on an `automation/ci-*` branch already addresses this failure. If so, end immediately.
  2. Read the failing workflow logs, reproduce the failure locally, and commit a minimal fix with a regression test.
  3. Push the branch, open a draft pull request linking the failed run, and run `leapmux notify` with the pull request URL.
  4. If you cannot reproduce or fix the failure safely, run `leapmux notify` with the root cause and stop.
stop_after: 2h
notify_when_done: false
```

### Resumo matinal do repositório em dias úteis {#weekday-morning-repository-digest}

Esta automação roda em dias úteis às `09:00`, com até 15 minutos de atraso aleatório (`random_delay: 15m`). Com `notify_when_done: true`, a execução concluída aparece em [Abas que precisam de você](/docs/workspace/attention/) quando o resumo está pronto.

Salve como `morning-digest.yaml`:

```yaml
name: Morning repository digest
agent:
  role: Morning Digest
  working_dir: ~/src/payments-api
events:
  - time: weekdays 09:00
    zone: UTC
    random_delay: 15m
    missed: run-once
instruction: |
  Summarize the last 24 hours of activity on main, open pull requests waiting for review, and any failing workflows.
  Highlight blockers first and keep the report concise.
stop_after: 30m
notify_when_done: true
```

### Fazer triagem de pull requests do Dependabot com `only_if` {#triage-dependabot-pull-requests-with-only_if}

Esta automação roda diariamente às `09:00` somente quando há pelo menos um pull request aberto do Dependabot. Em `only_if`, o código de saída `0` inicia a execução, `1` pula a execução e `2` relata um erro se o `gh` falhar.

Salve como `dependabot-triage.yaml`:

```yaml
name: Triage Dependabot PRs
agent:
  role: Reviewer
  working_dir: ~/src/payments-api
  worktree: automation/dependabot
  base_branch: origin/main
events:
  - time: daily 09:00
    zone: UTC
    random_delay: 15m
    missed: run-once
only_if: |
  prs=$(gh pr list --author "app/dependabot" --state open --json number --jq 'length') || exit 2
  [ "${prs:-0}" -gt 0 ]
instruction: |
  Review all open Dependabot pull requests in this repository.
  1. Check each diff, changelog, and CI status.
  2. If no open Dependabot pull requests remain, end immediately.
  3. Run `leapmux notify` with a short table of which pull requests look safe to merge and which need manual attention.
stop_after: 1h
notify_when_done: false
```

## 3. Testar, criar e rodar as automações {#3-test-create-and-run-the-automations}

Teste cada arquivo antes de criar a automação. `leapmux automation test --file <path>` valida o YAML, verifica se a função é resolvida e roda todos os comandos `check` e `only_if` sem iniciar um agente:

```sh
leapmux automation test --file ci-fixer.yaml
leapmux automation test --file morning-digest.yaml
leapmux automation test --file dependabot-triage.yaml
```

Confirme se cada comando exibe o código de saída e a saída esperados. Em seguida, crie as automações no seu Worker:

```sh
leapmux automation create ci-fixer.yaml
leapmux automation create morning-digest.yaml
leapmux automation create dependabot-triage.yaml
```

Inicie uma execução manual para verificar o fluxo completo sem esperar a programação:

```sh
leapmux automation run "Morning repository digest"
```

Cada automação aparece como o próprio workspace na barra lateral esquerda, e a execução manual abre uma aba dentro de **Morning repository digest**.

## 4. Inspecionar execuções e revisar alterações de agentes {#4-inspect-runs-and-review-agent-changes}

- **Inspecionar execuções:** Abra o menu **`⋯`** de um workspace de automação na barra lateral esquerda e escolha **Show Runs…** (ou rode `leapmux automation runs "Fix CI on main"`) para ver o estado, a duração e as worktrees mantidas de cada execução, pausar com **Pause** ou iniciar uma execução com **Run Now**.
- **Revisar alterações de agentes em automações:** Se um agente criar, editar ou excluir uma automação, [Abas que precisam de você](/docs/workspace/attention/) mostra **New Automation**, **Changed Automation** ou **Deleted Automation**. Clique em **Review…** para inspecionar cada campo alterado ou em **Restore** para restaurar uma versão anterior.
- **Revisar alterações de agentes em funções e padrões de inicialização:** Quando um agente cria, edita ou exclui uma função da conta, edita instruções, ativa ou desativa a memória compartilhada ou altera padrões de inicialização, a alteração é aplicada imediatamente e gera um cartão em **Tabs That Need You**. Clique em **Review…** para inspecionar as alterações acumuladas e as versões anteriores, clique em **Restore** para reverter (inclusive restaurando entradas excluídas junto com uma função) ou clique em **Acknowledge** para manter o estado atual.
- **Deixar um agente escrever novas automações:** Instale as [Agent Skills](/docs/cli/agent-skills/) em **Preferences → Developer Tools**, chame `/leapmux-automations` em qualquer aba de agente e descreva a programação ou a verificação desejada. O agente escreve o YAML, testa cada verificação com `leapmux automation test --file <path>` e cria a automação para você.

## Próximos passos {#next-steps}

- [Criar uma automação](/docs/automations/create-an-automation/) — todas as opções do formulário **New Automation**.
- [Verificações e condições](/docs/automations/checks/) — códigos de saída, regras de shell e mais exemplos testados.
- [Execuções, limpeza e alterações feitas por agentes](/docs/automations/runs/) — retenção, limpeza de worktrees e confiança em pastas.
- [Memória compartilhada e funções](/docs/workspace/shared-memory/) — funções da conta, níveis da memória e **Tidy Up Regularly…**.

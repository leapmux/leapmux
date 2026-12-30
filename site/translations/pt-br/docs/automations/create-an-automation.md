---
title: "Criar uma automação"
description: "Crie uma automação no LeapMux: configure horários ou verificações, atraso aleatório, condição Only if, Quiet ou Tell Me e execução pela CLI."
type: docs
weight: 1
source_blob: 92031f02a7168732f433a5f9cba8e5bc69edb9fb
---

Uma automação inicia um agente de programação em uma das suas máquinas em um horário programado, quando um comando de verificação falha ou quando você mesmo a inicia. Esta página mostra como criar uma automação e como as opções dela funcionam.

## Antes de começar {#before-you-begin}

Você precisa de:

- Uma máquina (Worker) online, com o programa do agente instalado e com login feito.
- Uma pasta para o agente, ou **Scratch** para criar uma pasta vazia nova em cada execução.

## Criar uma automação no aplicativo {#create-one-in-the-app}

1. Abra o menu **`⋯`** ao lado de **Workspaces** na barra lateral esquerda e escolha **New Automation…**, ou rode **New Automation…** pela [paleta de comandos](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette).
2. Digite um **Name** para a automação. Quando você salva, o LeapMux cria um workspace com esse nome.
3. Em **Starts on**, adicione um ou mais eventos:
   - **Time:** uma programação como `weekdays 09:00` ou `0 */6 * * *`, um fuso horário, um atraso em **Start** e o que fazer se a máquina estiver desligada (**Missed**).
   - **Check:** um comando e a frequência com que ele roda. Consulte [Verificações e condições](/docs/automations/checks/).
4. Em **Each run starts**, escolha a máquina, a pasta, o modo do Git, a função, o agente e as permissões.
   - Para **Create New Worktree** e **Create New Branch**, informe um **Branch prefix** (prefixo do branch). Cada execução cria um branch exclusivo que começa com esse prefixo.
   - Uma nova automação começa com os seus [padrões de inicialização](/docs/agents/permissions/#launch-defaults) para novas automações (agente, modelo, nível de esforço e permissões). Você pode alterá-los no formulário.
   - Uma função pode vir da sua conta ou de `.leapmux/conf/roles.yaml` no repositório. Cada execução lê `.leapmux/conf/roles.yaml` da pasta de trabalho da automação, e não da nova worktree que a execução cria.
5. Escreva a tarefa na caixa de instruções. Um comando de barra no início da instrução não roda como comando.
6. Clique em **Change…** ao lado de **Run Options** para definir uma condição, um limite de tempo ou notificações.
7. Clique em **Create Automation**.

{{< screenshot src="automation-form" alt="Caixa de diálogo da automação com Name e eventos de Starts on na parte superior, e Each run starts com máquina, pasta, Scratch, modo Git, Branch prefix, Base branch e instrução na parte inferior" caption="O formulário de automação mostra Name e os eventos de Starts on na parte superior, e Each run starts na parte inferior." >}}

Para editar uma automação mais tarde, abra o menu **`⋯`** do workspace dela na barra lateral e escolha **Edit…**. Para iniciar uma execução imediatamente sem esperar um evento, escolha **Run Now** ou **Run Now with Text…** no mesmo menu.

## Combinar programações, verificações e condições {#combine-schedules-checks-and-conditions}

Uma automação pode ter mais de um evento em **Starts on** e também pode ter um comando **Only if** em **Run Options**.

| O que você quer | Como escrever |
| --- | --- |
| Iniciar quando qualquer um de vários eventos disparar (**OR**) | Adicione vários eventos em **Starts on**. Cada evento inicia uma execução própria. |
| Iniciar somente quando duas verificações ou condições forem ambas verdadeiras (**AND**) | Combine-as com `&&` em um único comando de verificação ou em **Only if**. |

Com **Create New Worktree** ou **Scratch**, eventos diferentes da mesma automação podem rodar em paralelo, enquanto um único evento nunca se sobrepõe a si mesmo. Em uma pasta compartilhada, apenas uma execução roda por vez. Consulte [Execuções sobrepostas](/docs/automations/runs/#overlapping-runs) para saber como verificações, programações e **Run Now** se comportam enquanto uma execução está em execução.

### Distribuir execuções com Start (atraso aleatório) {#spread-runs-with-start-random-delay}

Em um evento de horário, **Start** define uma janela de atraso aleatório após o horário programado, como **Up to 15 Minutes Later**. Para cada execução, o LeapMux escolhe um momento aleatório dentro dessa janela, evitando que programações marcadas para a hora cheia acessem um serviço externo todas ao mesmo tempo.

### Controlar execuções com Only if {#control-runs-with-only-if}

**Only if** é um comando que roda antes de cada execução programada ou disparada por verificação. O código de saída `0` permite que a execução comece, `1` pula a execução e `2` ou superior indica um erro.

- Uma condição roda antes de cada execução; por isso, para um evento de verificação, ela pode rodar a cada intervalo.
- **Run Now** não consulta a condição. Essa opção inicia a execução diretamente.
- A página [Verificações e condições](/docs/automations/checks/) mostra como escrever um comando **Only if** sem ocultar erros.

## Escolher Quiet ou Tell Me {#choose-quiet-or-tell-me}

Em **Run Options**, **When a run ends** define o que acontece quando uma execução termina sem problemas:

- **Quiet** (padrão): uma execução concluída não aparece em [Abas que precisam de você](/docs/workspace/attention/) nem reproduz o som de fim de turno. O agente ainda pode notificar você com `leapmux notify`.
- **Tell Me**: uma execução concluída aparece em **Tabs That Need You** e reproduz o som de fim de turno.

Nos dois modos, uma pergunta, uma solicitação de aprovação, uma falha e uma execução que atinge o limite de tempo continuam chegando até você. Consulte [Execuções, limpeza e alterações feitas por agentes](/docs/automations/runs/#notifications-and-attention).

## Criar e testar pela linha de comando {#create-and-test-from-the-command-line}

Escreva uma automação em um arquivo YAML, teste os comandos de verificação dela sem criar uma execução e salve-a no Worker:

```sh
leapmux automation test --file ci-watch.yaml
leapmux automation create ci-watch.yaml
leapmux automation run "Watch CI on main"
```

Use `leapmux automation apply ci-watch.yaml` para atualizar uma automação existente a partir do mesmo arquivo, ou `leapmux automation export <automation>` para gravar uma automação existente em YAML. Um agente com a [skill `leapmux-automations`](/docs/cli/agent-skills/) também pode escrever, testar e salvar automações para você.

Consulte [Comandos de automação](/docs/reference/commands/automations/) para ver todos os comandos e opções.

## Páginas relacionadas {#related}

- [Verificações e condições](/docs/automations/checks/): códigos de saída, shells, limites de saída e exemplos testados.
- [Execuções, limpeza e alterações feitas por agentes](/docs/automations/runs/): ciclo de vida das execuções, limpeza de worktrees e restauração de edições feitas por agentes.
- [Memória compartilhada e funções](/docs/workspace/shared-memory/#tidy-up-regularly): crie uma automação que mantenha a memória compartilhada organizada.

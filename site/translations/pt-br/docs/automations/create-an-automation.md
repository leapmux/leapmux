---
title: "Criar uma automação"
description: "Crie uma automação no LeapMux: configure horários ou verificações, atraso aleatório, condição Only if, Quiet ou Tell Me e execução pela CLI."
type: docs
weight: 1
source_blob: 16afe5adc70b241e1e25b7e69a05563f6314f48d
---

Crie uma automação para iniciar um agente ou rodar um comando de terminal em um horário programado, após uma verificação ou por meio de um webhook. Você também pode iniciar uma execução manualmente.

## Antes de começar {#before-you-begin}

Você precisa de:

- Uma máquina (Worker) online. Para as execuções de agente, instale o programa do agente e faça login.
- Uma pasta de trabalho, ou **Scratch** para criar uma pasta vazia nova em cada execução.

## Criar uma automação no aplicativo {#create-one-in-the-app}

1. Abra o menu **`⋯`** ao lado de **Workspaces** na barra lateral esquerda e escolha **New Automation…**, ou rode **New Automation…** pela [paleta de comandos](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette).
2. Digite um **Name** para a automação. Quando você salva, o LeapMux cria um workspace com esse nome.
3. Em **Starts on**, adicione um ou mais eventos:
   - **Time:** uma programação como `weekdays 09:00` ou `0 */6 * * *`, um fuso horário, um atraso em **Start** e o que fazer se a máquina estiver desligada (**Missed**).
   - **Check:** um comando e a frequência com que ele roda. Consulte [Verificações e condições](/docs/automations/checks/).
   - **Webhook:** um endpoint HTTPS que inicia uma execução quando um sistema externo notifica o LeapMux. Consulte [Iniciar a partir de um webhook](#start-from-a-webhook).
4. Em **Each run starts**, escolha **Agent** ou **Terminal**. Escolha a máquina, a pasta e o modo do Git.
   - Para **Create New Worktree** e **Create New Branch**, informe um **Branch prefix** (prefixo do branch). Cada execução cria um branch exclusivo que começa com esse prefixo.
   - Uma execução de agente começa com os seus [padrões de inicialização](/docs/agents/permissions/#launch-defaults) para novas automações (agente, modelo, nível de esforço e permissões). Você pode alterá-los no formulário.
   - Uma função pode vir da sua conta ou de `.leapmux/conf/roles.yaml` no repositório. Cada execução lê `.leapmux/conf/roles.yaml` da pasta de trabalho da automação, e não da nova worktree que a execução cria.
5. Especifique a tarefa.
   - Para **Agent**, escolha uma função, um agente e as permissões. Escreva as instruções em Markdown. Um comando de barra no início da instrução não roda como comando.
   - Para **Terminal**, selecione o shell e digite o comando. O Worker roda o comando diretamente com a sua conta do sistema operacional. O shell recebe o comando salvo sem a saída da verificação nem o texto do webhook.
6. Clique em **Change…** ao lado de **Run Options** para definir uma condição, um limite de tempo ou notificações.
7. Clique em **Create Automation**.

{{< screenshot src="automation-form" alt="Formulário de automação com Name e eventos de Starts on na parte superior, e Each run starts com máquina, pasta, Scratch, modo Git, Branch prefix, Base branch e instrução na parte inferior" caption="O formulário de automação mostra Name e os eventos de Starts on na parte superior, e Each run starts na parte inferior." >}}

Para editar uma automação mais tarde, abra o menu **`⋯`** do workspace dela na barra lateral e escolha **Edit…**. O LeapMux abre **Configuration** na aba da automação. Para iniciar uma execução imediatamente sem esperar um evento, escolha **Run Now** no mesmo menu. Em uma execução com agente, **Run Now with Text…** adiciona uma mensagem.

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

## Iniciar a partir de um webhook {#start-from-a-webhook}

Um evento de webhook inicia uma automação quando um script externo, um job de CI ou um serviço envia uma solicitação HTTPS ao Hub. Escolha um destes dois modos:

| Modo | Escopo necessário | Corpo | Worker offline |
| --- | --- | --- | --- |
| **Doorbell** | `automation:fire` | Somente vazio | Retorna `503` |
| **Sealed Mailbox** | `automation:deposit` | Payload com criptografia de ponta a ponta | Fica na fila do Hub por até 24 horas |

{{< screenshot src="automation-webhook" alt="Formulário de automação que mostra um evento Webhook com os modos Doorbell e Sealed Mailbox, URL do endpoint, controles de segredo de assinatura e limite de taxa" caption="Configure um evento de webhook Doorbell ou Sealed Mailbox em Starts on." >}}

- **Doorbell:** Envia uma notificação vazia para acionar um Worker online. Use este modo quando a própria automação lê o estado mais recente (por exemplo, rodando `gh` ou `git fetch`).
- **Sealed Mailbox:** Criptografa o corpo e os cabeçalhos da solicitação com a chave pública do Worker antes de enviá-los ao Hub; assim, o Hub armazena apenas o texto cifrado e coloca os eventos na fila enquanto o Worker está offline. A caixa de entrada de cada Worker comporta até 256 eventos pendentes ou 16 MiB.
- **Segredo de assinatura:** Cada evento de webhook **Sealed Mailbox** pode verificar uma assinatura HMAC-SHA256 no Worker (eventos Doorbell carregam um corpo vazio e não usam segredos de assinatura). O Worker armazena o segredo fora do YAML da automação. Gerencie esse segredo no formulário ou com `leapmux automation webhook secret set`, `rotate` e `clear`.
- **Limites de taxa e deduplicação:** Defina **Max runs per hour** no evento e envie um cabeçalho com o ID de entrega do emissor para evitar execuções duplicadas em novas tentativas. Inspecione entregas recentes com `leapmux automation webhook deliveries <automation>`.
- **Disparar a partir de um script ou relay:** Rode `leapmux automation fire` para um Doorbell, `leapmux automation fire --seal` para criptografar e depositar um payload ou `leapmux automation relay` ao lado de um emissor externo de webhooks para selar o corpo bruto e o cabeçalho de assinatura com a chave pública fixada do Worker e encaminhá-los à caixa de correio do Hub para verificação no Worker. Conecte-se ao Worker uma vez enquanto ele estiver online para que a CLI fixe a chave pública do Worker; depois disso, você pode selar eventos mesmo enquanto o Worker estiver offline.

## Escolher Quiet ou Tell Me {#choose-quiet-or-tell-me}

Em **Run Options**, **When a run ends** define o que acontece quando uma execução termina sem problemas:

- **Quiet** (padrão): uma execução concluída não aparece em [Abas que precisam de você](/docs/workspace/attention/) nem reproduz o som de fim de turno. O agente ainda pode notificar você com `leapmux notify`.
- **Tell Me**: uma execução concluída aparece em **Tabs That Need You** e reproduz o som de fim de turno.

Nos dois modos, uma pergunta, uma solicitação de aprovação, uma falha e uma execução que atinge o limite de tempo continuam chegando até você. Consulte [Execuções, limpeza e alterações feitas por agentes](/docs/automations/runs/#notifications-and-attention).

## Criar e testar pela linha de comando {#create-and-test-from-the-command-line}

Para uma execução em terminal, use uma seção `terminal` no lugar de `agent` e `instruction`. Este exemplo roda `git status` de segunda a sexta-feira. Substitua `/src/api` pela pasta do seu repositório.

```yaml
name: Repository status
events:
  - time: weekdays 09:00
terminal:
  working_dir: /src/api
  command: |
    git status --short
```

Salve o exemplo como `ci-watch.yaml`. Crie a automação e inicie uma execução.

```sh
leapmux automation create ci-watch.yaml
leapmux automation run "Repository status"
```

Se o arquivo incluir verificações ou uma condição **Only if**, use `leapmux automation test --file ci-watch.yaml` para testá-las sem iniciar uma execução.

Use `leapmux automation apply ci-watch.yaml` para atualizar uma automação existente a partir do mesmo arquivo, ou `leapmux automation export <automation>` para gravar uma automação existente em YAML. Um agente com a [skill `leapmux-automations`](/docs/cli/agent-skills/) também pode escrever, testar e salvar automações para você.

Consulte [Comandos de automação](/docs/reference/commands/automations/) para ver todos os comandos e opções.

## Páginas relacionadas {#related}

- [Verificações e condições](/docs/automations/checks/): códigos de saída, shells, limites de saída e exemplos testados.
- [Execuções, limpeza e alterações feitas por agentes](/docs/automations/runs/): ciclo de vida das execuções, limpeza de worktrees e restauração de edições feitas por agentes.
- [Memória compartilhada e funções](/docs/workspace/shared-memory/#tidy-up-regularly): crie uma automação que mantenha a memória compartilhada organizada.

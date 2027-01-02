---
title: "Abas que precisam de você"
description: "Veja agentes em espera nos workspaces, responda a solicitações de aprovação na barra lateral, revise mudanças e silencie o som de fim de turno num dispositivo."
type: docs
weight: 4
source_blob: 771e5d95040ec7f7fbebaa9d82958d20bb0f943b
---

Na barra lateral esquerda, a lista abaixo de **Workspaces** mostra quais agentes aguardam uma resposta. Você pode aprovar um comando ali sem sair do chat que está lendo.

{{< screenshot src="attention-list" alt="Lista abaixo de Workspaces em que Check retries pede permissão para rodar go test ./... em Refunds. Trace retention aguarda uma resposta em Telemetry." caption="Para aprovar ou recusar o comando, clique em Allow ou Deny. Para responder à pergunta no chat, clique em Trace retention." >}}

## Entender a lista {#read-the-list}

Clique em uma aba da lista para abri-la. Para ir à próxima aba da lista, pressione `⌘J` / `Ctrl+J`. No Windows ou no Linux, se o terminal estiver em foco, pressione `Ctrl+Shift+J`. O atalho ignora os itens sem aba, como as perguntas sobre a memória compartilhada.

O sino ao lado de **Workspaces** mostra o número de itens. Para ocultar ou mostrar a lista, clique no sino. O sino desaparece quando a lista está vazia.

A lista abrange todos os workspaces que não estão arquivados. De início, ela mostra até quatro itens. Para ver os demais, clique em **Show N More**.

| Ordem | O que aparece |
| --- | --- |
| 1 | Agentes que aguardam permissão, uma resposta ou a aprovação de um plano |
| 2 | [Perguntas sobre a memória compartilhada](#review-changes-to-memory-roles-and-launch-defaults), [alertas de automação](/docs/automations/runs/#notifications-and-attention) e cartões de revisão das alterações feitas pelos agentes |
| 3 | Erros e terminais encerrados |
| 4 | Turnos concluídos, execuções concluídas de automações configuradas com **Tell Me** e novas saídas de terminal |

Um turno vai da sua mensagem até a última resposta do agente. Se uma aba já estiver visível, a lista omite os erros e as atualizações dessa aba. As solicitações que exigem uma resposta sua continuam aparecendo.

Normalmente, a lista ignora as [abas silenciadas e delegadas](/docs/workspace/tabs/#tab-notifications). Em dois casos, você ainda pode precisar responder.

- Uma aba filha delegada aguarda permissão ou uma resposta e a aba pai para ou permanece ociosa.
- Uma [execução de automação](/docs/automations/runs/#notifications-and-attention) aguarda a sua resposta, mesmo que você tenha silenciado a aba da execução.

## Abrir a visão geral {#open-overview}

Pressione `⇧⌘O` / `Ctrl+Shift+O`, escolha **Toggle Overview** na paleta de comandos ou escolha **Overview** no menu da seção de workspaces. Selecione **Current Workspace** ou **All Workspaces** para mudar o escopo da visão geral.

Para manter a visão geral ao lado do seu trabalho, clique em **Open in Tab**. A aba mantém o escopo e o intervalo de tempo que você selecionou.

A visão geral reúne os itens que precisam da sua atenção, os agentes em atividade e um resumo da atividade recente. Em **Since you were away (digest)**, escolha **Last Visit**, **1h**, **24h** ou **7d**. O resumo contabiliza turnos concluídos, tarefas, execuções de automações e o uso registrado pelos Workers conectados.

{{< screenshot src="workspace-overview" alt="Visão geral com as seções Needs attention, Active & working e Since you were away (digest)." >}}

Na linha de comando, rode `leapmux tree` para ver o estado atual ou `leapmux digest --since 24h` para ver a atividade recente.

## Responder a um agente {#answer-an-agent}

Antes de decidir, leia o comando ou o nome do arquivo abaixo do título da aba.

- **Allow** aprova a ação. **Deny** recusa a ação. **Deny & Stop** também encerra o turno.
- A seta ao lado de **Allow** oferece opções para aprovar a ação e mudar o modo de permissão pelo restante da sessão.
- **Review…** aparece no lugar de **Allow** nas alterações de arquivos e quando a barra lateral não consegue mostrar a solicitação completa. Antes de decidir, examine a solicitação na caixa de diálogo. Se o LeapMux não tiver todos os argumentos, clique em **Open Chat**.

No caso de uma pergunta ou de um plano, clique no título da aba e responda no chat. Para saber o que cada aprovação permite, consulte [Responder pela barra lateral](/docs/agents/permissions/#answer-from-the-sidebar).

## Revisar alterações na memória, nas funções e nos padrões de inicialização {#review-changes-to-memory-roles-and-launch-defaults}

Quando um cartão de revisão aparece, a alteração já está em vigor. O agente pode continuar trabalhando enquanto você revisa a alteração.

Um cartão aparece quando um agente altera uma função, as instruções, as configurações da memória ou os [padrões de inicialização](/docs/agents/permissions/#launch-defaults), mesmo com a memória compartilhada desativada. Também aparecem cartões para [alterações de alto impacto nas entradas de memória](/docs/workspace/shared-memory/#review-what-agents-change) e [alterações em automações](/docs/automations/runs/#when-an-agent-changes-an-automation).

Para comparar o estado atual com a versão 1 e examinar as versões anteriores, clique em **Review…**. Um aviso em âmbar aparece no cartão e na caixa de diálogo quando a alteração ativa **Bypass** ou seleciona um agente que roda sem pedir permissão.

{{< screenshot src="launch-defaults-approval-dialog" alt="Caixa de diálogo Changed Launch Defaults com um aviso em âmbar sobre Bypass, os padrões atuais e um botão Restore para cada versão anterior" caption="Confira as permissões atuais antes de decidir se quer restaurar uma versão anterior." >}}

Somente você pode descartar ou adiar um cartão de revisão. Não é possível adiar um cartão **Deleted Automation**. Ao descartar o cartão de revisão de uma automação, você exclui as versões anteriores salvas para essa alteração.

- Para manter a alteração, clique em **×** no cartão ou em **Dismiss** na caixa de diálogo.
- Para desfazer uma alteração, clique em **Restore**. Se houver várias versões anteriores disponíveis, clique em **Restore…** e escolha a versão desejada. Ao restaurar uma função excluída, você também restaura as entradas excluídas junto com ela.
- Para remover uma nova entrada ou função, clique em **Delete**. Se a nova função já tiver entradas ou tiver sido editada depois da criação, o LeapMux abre primeiro a caixa de diálogo de revisão.

Com a memória compartilhada ativada, há duas perguntas que você precisa responder antes que o LeapMux faça uma alteração.

- Se um agente iniciou a tarefa de adicionar uma entrada confirmada a `AGENTS.md` ou `CLAUDE.md`, o LeapMux pergunta o que fazer quando o texto é incorporado ao branch padrão. Escolha **Keep** ou **Delete** para a entrada da memória. O arquivo permanece inalterado.
- Se um checkout do Git passar a apontar para outro repositório remoto, escolha **Start Empty** ou clique em **Review…** para comparar os repositórios antes de manter a memória compartilhada.

## Ocultar ou remover um item {#hide-or-remove-an-item}

Para ocultar uma solicitação por 30 minutos, clique no ícone de despertador. Para escolher outro prazo, clique na seta ao lado do despertador e escolha **2 Hours** ou **Until Tomorrow at 9:00**.

{{< screenshot src="attention-snooze" alt="Menu do despertador de Trace retention com as opções 30 Minutes, 2 Hours e Until Tomorrow at 9:00" caption="Quando você adia uma solicitação, ela fica oculta. O agente continua aguardando a sua resposta." >}}

Um item adiado pode reaparecer antes do prazo se algo novo acontecer na aba ou se um agente editar o mesmo item novamente.

- Para descartar uma atualização, clique em **×**. Uma solicitação permanece na lista até que alguém responda a ela ou o agente a cancele.
- Para remover da lista os turnos concluídos e as novas saídas de terminal, clique em **Clear Done**. Os itens adiados reaparecem mesmo assim.

O botão **Clear Done** aparece quando a lista tem mais de quatro itens e inclui pelo menos um turno concluído ou alguma nova saída de terminal. Se a lista ocultar algum item de outro tipo, clique primeiro em **Show N More**.

## Ver o que você ainda não revisou {#see-what-you-did-not-review}

Quando três ou mais workspaces têm alterações que você ainda não [marcou como visualizadas](/docs/guides/review-a-change/), um aviso na seção **Workspaces** informa quantas linhas você ainda precisa revisar. Clique no aviso e escolha um workspace para ver os arquivos alterados. Os [workspaces fixados](/docs/workspace/workspaces/#find-your-way-in-the-sidebar) não entram na contagem.

## Ouvir quando um turno termina {#hear-when-a-turn-ends}

O LeapMux pode reproduzir um som quando um agente termina um turno, aguarda uma resposta ou é encerrado. Somente a aba do navegador ou a janela do aplicativo para desktop que você usou por último reproduz o som, no máximo uma vez por minuto.

Uma aba silenciada não emite som. Uma aba delegada emite som apenas quando uma solicitação de aprovação ou uma pergunta dessa aba exige uma resposta sua. Para saber em que outros casos o LeapMux não emite som, consulte [Notificações (Notifications)](/docs/preferences/settings/#notifications).

Um sino riscado ao lado de **Workspaces** indica que o som está desativado. Para silenciar apenas um dispositivo, altere a configuração nesse dispositivo.

1. Abra **Preferences → Notifications**.
2. Ao lado de **Turn-end sound**, clique em **Account default** e escolha **Override on This Device**. Se você pular essa etapa, mudará o som da conta inteira.
3. Escolha **None**.

{{< screenshot src="attention-sound" alt="Menu Account default ao lado de Turn-end sound com as opções Use Account Default e Override on This Device" caption="Escolha Override on This Device antes de selecionar None." >}}

## Usar a linha de comando {#use-the-command-line}

Liste as abas que precisam de você. O comando inclui as abas silenciadas e delegadas e ignora as abas cuja exibição foi adiada. Para ver o modo de notificação de cada aba, adicione `--json`.

```sh
leapmux tab list --attention
```

Substitua `<tab>` pelo ID de uma aba. O primeiro comando adia por duas horas a exibição da aba na lista. O segundo descarta uma atualização. Não é possível descartar uma solicitação que ainda aguarda resposta.

```sh
leapmux tab snooze <tab> --duration 2h
leapmux tab dismiss <tab>
```

Use estes [comandos](/docs/reference/commands/memory/) para as perguntas e os cartões de revisão sobre a memória compartilhada, as funções e os padrões de inicialização. Os cartões de automações têm [comandos próprios](/docs/reference/commands/automations/).

| Tarefa | Comando |
| --- | --- |
| Listar os cartões de revisão | `leapmux memory notices` |
| Descartar um cartão ou desfazer uma alteração | `leapmux memory dismiss <notice>` ou `leapmux memory revert <notice>` |
| Restaurar uma função excluída e as entradas dela | `leapmux role restore <role>` |
| Listar as perguntas | `leapmux memory requests` |
| Responder a uma pergunta | `leapmux memory approve <change>` ou `leapmux memory deny <change>` |
| Adiar um cartão ou uma pergunta | `leapmux memory snooze <id>` |

## Páginas relacionadas {#related}

- [Permissões e aprovações](/docs/agents/permissions/): decida com que frequência um agente pergunta algo a você.
- [Workspaces](/docs/workspace/workspaces/): encontre uma aba na barra lateral e agrupe os seus workspaces por repositório.
- [Atalhos de teclado](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette): encontre uma solicitação de aprovação, uma aba ou um arquivo com a paleta de comandos.

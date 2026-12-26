---
title: "Abas que precisam de você"
description: "Encontre o agente que espera por você em qualquer workspace, responda pela barra lateral, decida sobre a memória compartilhada e ouça um som no fim de um turno."
type: docs
weight: 4
source_blob: 41b4c8deae10f8690a37ffd834ee7034423d9d23
---

O LeapMux lista as abas que precisam de você logo abaixo do título **Workspaces**, na barra lateral esquerda. Esta página mostra como entender a lista, como responder a um agente nela e como ocultar um item por algum tempo.

## Entender a lista {#read-the-list}

A lista abrange todos os seus workspaces que não estão arquivados. Os itens mais urgentes aparecem primeiro:

1. Agentes que esperam por uma permissão, por uma resposta ou pela aprovação de um plano.
2. Perguntas sobre a [memória compartilhada](#answer-a-question-about-the-memory). Os agentes continuam trabalhando enquanto elas estão pendentes.
3. Erros e terminais encerrados.
4. Turnos concluídos e nova atividade em terminais. Um turno é o trabalho de um agente desde a sua mensagem até a última resposta dele.

Clique em um item para ir até a aba dele ou pressione `⇧⌘A` / `Ctrl+Shift+A` para ir até o próximo. A lista mostra no máximo quatro itens. Para ver o restante, clique em **Show N More**.

A lista não mostra um erro nem uma atualização de uma aba que está na sua tela. Ela também não mostra os turnos concluídos de uma [aba filha](/docs/workspace/open-a-tab/#open-a-child-tab).

Para ocultar ou mostrar a lista, clique no sino ao lado de **Workspaces**. O sino desaparece quando a lista está vazia.

## Responder a um agente {#answer-an-agent}

Um item de permissão mostra o comando ou o arquivo. Para responder, clique em **Allow** ou em **Deny**. A seta ao lado de **Allow** abre um menu. As opções dele permitem a ação e, em seguida, mudam o modo de permissão da sessão. A seção [Responder pela barra lateral](/docs/agents/permissions/#answer-from-the-sidebar) explica cada botão.

No caso de uma pergunta ou de um plano, clique no item e responda no chat.

## Responder a uma pergunta sobre a memória {#answer-a-question-about-the-memory}

No modo **Smart** da memória, um agente pergunta a você antes de adicionar uma entrada para todos os agentes ou para uma função e antes de alterar uma entrada que você confirmou. O item mostra o novo texto e, no caso de uma alteração, também o atual.

- **Allow** salva a alteração, e **Deny** a recusa.
- A seta ao lado de **Allow** oferece mais duas opções. **Edit Before Allowing…** (editar antes de permitir) permite que você primeiro corrija o texto. **Allow for This Workspace Only** (permitir somente neste workspace) salva o texto para os agentes deste workspace, e todos os outros agentes mantêm o que têm.
- Para ver por que o agente pergunta, ou para recusar com um motivo, clique no item.

O próprio LeapMux pergunta sobre mais duas coisas: se deve manter uma entrada confirmada que agora está no `AGENTS.md` e se deve manter a memória de um repositório cujo repositório remoto mudou. A seção [Decidir o que os agentes podem alterar](/docs/workspace/shared-memory/#decide-what-agents-may-change) mostra como receber menos perguntas desse tipo.

## Ocultar ou remover um item {#hide-or-remove-an-item}

- O ícone de despertador, **Snooze for 30 Minutes** (adiar por 30 minutos), oculta uma solicitação por 30 minutos. A seta ao lado também oferece **2 Hours** e **Until Tomorrow at 9:00**. O item volta antes disso quando algo novo acontece na aba. O agente não percebe que você adiou a solicitação e continua esperando pela sua resposta.
- **×** remove um item que não pergunta nada. Uma solicitação ou uma pergunta permanece na lista até que alguém responda a ela ou o agente a cancele.
- **Clear Done** remove da lista os turnos concluídos e a nova atividade. Um item que você ocultou com **Snooze** ainda volta. O botão aparece quando a lista tem mais de quatro itens.

## Ver o que você ainda não revisou {#see-what-you-did-not-review}

Quando três ou mais workspaces têm alterações que você ainda não [marcou como visualizadas](/docs/guides/review-a-change/), um aviso abaixo de **In Progress** informa quantas linhas você ainda precisa revisar. Clique no aviso e escolha um workspace para abrir a lista de arquivos alterados dele. Um [workspace fixado](/docs/workspace/workspaces/#find-your-way-in-the-sidebar) não é considerado.

## Ouvir quando um turno termina {#hear-when-a-turn-ends}

O LeapMux reproduz um som quando um agente termina um turno, espera pela sua resposta ou é encerrado. **Preferences → Notifications → Turn-end sound** muda o som. Um sino riscado ao lado de **Workspaces** significa que o som está desativado.

Somente a última janela que você usou reproduz o som. Cada aba do navegador e cada janela do aplicativo para desktop conta como uma janela, qualquer que seja o workspace que ela mostre. Para manter um dispositivo em silêncio, siga estas etapas nesse dispositivo:

1. Abra **Preferences → Notifications**.
2. Clique em **Account default** ao lado de **Turn-end sound** e escolha **Override on This Device**. Sem essa etapa, a sua próxima escolha se aplica a todos os seus dispositivos.
3. Escolha **None**.

## Usar a linha de comando {#use-the-command-line}

Exiba a lista, oculte o item de uma aba por duas horas ou remova o item:

```sh
leapmux tab list --attention
leapmux tab snooze <tab> --duration 2h
leapmux tab dismiss <tab>
```

As perguntas sobre a memória têm comandos próprios: `leapmux memory requests` as lista, e `leapmux memory approve <change>`, `deny` e `snooze` respondem a uma delas ou a ocultam.

`leapmux tab list --attention` também mostra os turnos concluídos das abas filhas. Esses turnos não aparecem na barra lateral.

## Páginas relacionadas {#related}

- [Permissões e aprovações](/docs/agents/permissions/): decida com que frequência um agente pergunta algo a você.
- [Workspaces](/docs/workspace/workspaces/): encontre uma aba na barra lateral e agrupe os seus workspaces por repositório.
- [Atalhos de teclado](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette): encontre uma solicitação de aprovação, uma aba ou um arquivo com a paleta de comandos.

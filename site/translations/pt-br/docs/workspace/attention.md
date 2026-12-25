---
title: "Abas que precisam de você"
description: "Encontre o agente que espera por você em qualquer workspace, responda pela barra lateral, oculte um item por um tempo e ouça um som quando um turno termina."
type: docs
weight: 4
source_blob: baaf7c388f049abbe28cf898a557420795d5f4f8
---

O LeapMux lista as abas que precisam de você logo abaixo do título **Workspaces**, na barra lateral esquerda. Esta página mostra como entender a lista, como responder a um agente nela e como ocultar um item por algum tempo.

## Entender a lista {#read-the-list}

A lista abrange todos os seus workspaces que não estão arquivados. Os itens mais urgentes aparecem primeiro:

1. Agentes que esperam por uma permissão, por uma resposta ou pela aprovação de um plano.
2. Erros e terminais encerrados.
3. Turnos concluídos e nova atividade em terminais. Um turno é o trabalho de um agente desde a sua mensagem até a última resposta dele.

Clique em um item para ir até a aba dele ou pressione `⇧⌘A` / `Ctrl+Shift+A` para ir até o próximo. A lista mostra no máximo quatro itens. Para ver o restante, clique em **Show N More**.

A lista não mostra um erro nem uma atualização de uma aba que está na sua tela. Ela também não mostra os turnos concluídos de uma [aba filha](/docs/workspace/open-a-tab/#open-a-child-tab).

Para ocultar ou mostrar a lista, clique no sino ao lado de **Workspaces**. O sino desaparece quando a lista está vazia.

## Responder a um agente {#answer-an-agent}

Um item de permissão mostra o comando ou o arquivo. Para responder, clique em **Allow** ou em **Deny**. A seta ao lado de **Allow** abre um menu. As opções dele permitem a ação e, em seguida, mudam o modo de permissão da sessão. A seção [Responder pela barra lateral](/docs/agents/permissions/#answer-from-the-sidebar) explica cada botão.

No caso de uma pergunta ou de um plano, clique no item e responda no chat.

## Ocultar ou remover um item {#hide-or-remove-an-item}

- O ícone de despertador, **Snooze for 30 Minutes** (adiar por 30 minutos), oculta uma solicitação por 30 minutos. A seta ao lado também oferece **2 Hours** e **Until Tomorrow at 9:00**. O item volta antes disso quando algo novo acontece na aba. O agente não percebe que você adiou a solicitação e continua esperando pela sua resposta.
- **×** remove um item que não seja uma solicitação. Uma solicitação permanece na lista até que você responda a ela ou o agente a cancele.
- **Clear Done** remove todos os turnos concluídos e toda a nova atividade. O botão aparece quando a lista tem mais de quatro itens.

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

`leapmux tab list --attention` também mostra os turnos concluídos das abas filhas. Esses turnos não aparecem na barra lateral.

## Páginas relacionadas {#related}

- [Permissões e aprovações](/docs/agents/permissions/): decida com que frequência um agente pergunta algo a você.
- [Workspaces](/docs/workspace/workspaces/): encontre uma aba na barra lateral e arquive trabalhos antigos.
- [Atalhos de teclado](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette): encontre uma solicitação de aprovação, uma aba ou um arquivo com a paleta de comandos.

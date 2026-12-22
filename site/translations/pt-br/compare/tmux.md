---
title: "LeapMux e tmux"
description: "Compare o LeapMux com o tmux para agentes de programação: um workspace com chats, diffs e worktrees, ou terminais simples, e quando escolher cada um."
weight: 1
source_blob: f1944155640dbb3441fe8fbc8124641e67c80365
---

O `tmux` é um multiplexador de terminais. Ele mantém shells ativos em uma máquina, e muitas pessoas rodam cada agente de programação em um dos painéis dele. O LeapMux é um workspace para agentes de programação, com um chat para cada agente, diffs e worktrees do Git.

As afirmações sobre o `tmux` nesta página descrevem o que o manual e o repositório dele informavam em {{< compare-checked >}}.

## A principal diferença {#the-main-difference}

O `tmux` mostra o terminal de cada programa e não sabe que programa é esse. Ele pode marcar uma janela que emite o sinal sonoro do terminal. A versão de desenvolvimento também pode mostrar um estado, como `blocked`, quando o agente o informa pelo protocolo OSC 7501.

O LeapMux usa o protocolo nativo de cada agente. Por isso, ele mostra um chat, o diff de cada edição e as solicitações de aprovação dos agentes que as têm. Ele sabe se um agente está trabalhando ou esperando por você e lista os agentes que estão esperando.

## Correspondência entre os conceitos {#how-the-concepts-map}

{{< compare-table tool="tmux" >}}

Para conhecer as teclas e os comandos do dia a dia, consulte [Suas tarefas diárias do tmux](/docs/getting-started/migrating/#your-daily-tmux-tasks).

## Escolha o tmux quando {#choose-tmux-when}

- Você quer uma ferramenta pequena, que pode ser instalada em quase qualquer máquina Unix, sem aplicativo e sem página da web.
- Você trabalha em um terminal por SSH e não quer mais nada.
- Você roda um ou dois agentes, e a interface de terminal deles é suficiente.
- Você precisa de uma ferramenta que é estável há muitos anos. O LeapMux é um software em pré-lançamento.
- Você precisa de uma licença de código aberto permissiva. O `tmux` usa a licença ISC, e o LeapMux tem [código-fonte disponível (source-available)](/docs/reference/legal/).

## Escolha o LeapMux quando {#choose-leapmux-when}

- Você roda vários agentes e perde de vista qual deles está esperando por você.
- Você quer que o LeapMux crie uma worktree do Git para cada agente e avise você antes de excluir trabalho sem commit.
- Você quer ler os diffs de todos os agentes em uma única interface e citar linhas de um diff para o agente.
- Seus agentes rodam em uma máquina atrás de NAT, e você não quer abrir uma porta SSH.
- Você quer acessar seus agentes em um navegador, inclusive no celular.
- Você quer scripts que aguardam um agente e leem a resposta dele como JSON, e não a partir da tela.

## Usar os dois {#use-both}

Você pode iniciar o `tmux` em uma aba de terminal do LeapMux, porque a aba é um terminal completo. Mantenha uma sessão do `tmux` para tarefas longas do shell e rode seus agentes como abas do LeapMux.

## Migrar do tmux {#move-from-tmux}

A página [Migrar do tmux ou de outra ferramenta](/docs/getting-started/migrating/) mostra o passo a passo. Você pode continuar uma conversa que iniciou com um agente no `tmux`.

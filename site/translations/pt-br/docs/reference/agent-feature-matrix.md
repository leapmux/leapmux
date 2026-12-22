---
title: "Matriz de recursos dos agentes"
description: "Compare os agentes de programação do LeapMux em uma única tabela: quais recursos funcionam com cada um, quais não funcionam e qual comando o LeapMux procura."
type: docs
weight: 3
llms_full: false
source_blob: 105dbbc500b5620ce576660348150ee8dfc22b0e
---

Esta página mostra quais recursos do LeapMux funcionam com cada agente de programação. O LeapMux roda {{< agent-provider-count >}} agentes de programação, e todos eles têm um chat e mostram as chamadas de ferramentas enquanto trabalham.

{{< agent-logos >}}

Para ver somente um agente, abra a página dele, como a do [Claude Code](/agents/claude-code/) ou a do [Codex](/agents/codex/). Cada página contém as etapas de instalação, o modo de permissão de um novo agente e as limitações desse agente. A página [Agentes compatíveis](/agents/) lista todos eles.

## Como ler a matriz {#how-to-read-the-matrix}

- Um símbolo em cada célula informa se o recurso funciona. A legenda acima da primeira tabela explica os símbolos.
- Clique no nome de um recurso para ler a definição dele abaixo das tabelas.
- Clique em um `†` para ler uma nota sobre esse agente ou sobre esse recurso do agente.

Os mantenedores do LeapMux declaram o suporte em cada célula, e um teste de ponta a ponta automatizado o comprova. Uma nota informa a versão do agente quando uma limitação é específica dessa versão.

## Matriz de recursos {#feature-matrix}

{{< matrix >}}

## Comandos que o LeapMux procura {#commands-that-leapmux-looks-for}

O LeapMux lista um agente no launcher quando a máquina que roda seus agentes tem um destes comandos. O nome de cada agente leva à página dele.

{{< agent-commands >}}

O LeapMux procura o comando por meio do seu shell de login; portanto, um comando definido no perfil do seu shell também é encontrado. Quando um agente não aparecer, consulte [Resolver problemas de agentes e terminais](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher).

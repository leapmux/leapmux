---
title: "LeapMux e cmux"
description: "Compare o LeapMux com o cmux, o aplicativo nativo para Mac com terminais, chats e abas de navegador: plataformas, máquinas remotas e quando escolher cada um."
weight: 4
source_blob: 11ed6bd1b454d5497b9892908938709ee372de9a
---

O cmux é um aplicativo nativo para Mac que reúne terminais, chats com agentes e abas de navegador Chromium. O LeapMux faz um trabalho semelhante de outra maneira: ele é um servidor com uma interface web e roda em macOS, Linux e Windows.

Esta página descreve o cmux NEXT, a versão que o cmux.com oferece como download principal. O cmux NEXT é uma versão prévia e muda todos os dias. A versão mais antiga é o cmux classic, que é diferente em vários pontos. As afirmações sobre o cmux descrevem o que o site, a documentação e o repositório dele informavam em {{< compare-checked >}}.

## A principal diferença {#the-main-difference}

O cmux reúne tudo em um único aplicativo no seu Mac. Qualquer agente roda em um terminal próprio. Um agente que usa o Agent Client Protocol (ACP) também pode aparecer como um chat, que mostra as chamadas de ferramentas e os diffs dele. O cmux desenha um contorno ao redor de cada painel que precisa de atenção. Um assistente chamado Chief pode iniciar agentes e acompanhá-los.

O LeapMux separa a interface das máquinas. A mesma interface funciona no aplicativo para desktop e em qualquer navegador. Os agentes rodam no seu computador, em hosts SSH ou em máquinas atrás de NAT que estabelecem uma conexão de saída com um servidor de retransmissão hospedado por você. O LeapMux mostra uma única interface de chat para todos os agentes compatíveis.

As duas ferramentas criam worktrees do Git, preparam uma máquina remota por SSH e mostram abas de navegador que os agentes podem controlar. Em ambas, os agentes podem continuar em execução depois que você fecha a janela.

## Correspondência entre os conceitos {#how-the-concepts-map}

{{< compare-table tool="cmux" >}}

## Escolha o cmux quando {#choose-cmux-when}

- Você trabalha em um Mac e quer um aplicativo nativo. O cmux é escrito em Swift, sobre um núcleo em Rust, e lê a sua configuração do Ghostty.
- Você quer abas de navegador no seu Mac, com extensões do Chrome e com os cookies do seu próprio Chrome. O LeapMux roda o navegador na máquina do agente e não importa cookies.
- Você quer ver imediatamente qual painel precisa de você. O cmux desenha um contorno ao redor dele. O LeapMux coloca um ponto na aba, e a barra lateral esquerda lista as abas que esperam por você.
- Você quer que o fornecedor hospede as máquinas que rodam seus agentes. O cmux vende máquinas na nuvem, e o LeapMux não hospeda nada.
- Você quer um aplicativo para iPhone. O aplicativo do cmux está em versão beta. O LeapMux não tem aplicativo para celular, mas funciona no navegador do celular.
- Você precisa de uma licença de código aberto. O aplicativo cmux usa a GPL 3.0 ou posterior. O LeapMux tem [código-fonte disponível (source-available)](/docs/reference/legal/).

## Escolha o LeapMux quando {#choose-leapmux-when}

- Você trabalha no Linux ou no Windows, ou quer a interface completa em um navegador. O aplicativo cmux exige um Mac. O programa de terminal `cmux-tui` roda em macOS e Linux e tem uma interface web. O site do cmux também menciona o Windows, mas não encontramos nenhuma versão para esse sistema.
- Seus agentes rodam em uma máquina atrás de NAT, e você quer acessá-la de qualquer navegador por meio de um servidor de retransmissão hospedado por você. O aplicativo cmux acessa suas máquinas por SSH ou Tailscale. O programa separado `cmux-tui` também pode usar o Iroh ou um servidor de retransmissão criptografado que você mesmo compila e hospeda.
- Você quer hospedar todas as partes do servidor sem uma licença comercial. A maior parte do software de servidor do cmux usa a BUSL 1.1, que exige uma licença comercial para uso em produção, mesmo quando você o hospeda por conta própria. O LeapMux permite o uso interno em uma empresa.
- Você quer várias pessoas em um único servidor, cada uma com login próprio e workspaces privados.
- Você quer que um novo agente comece com as aprovações ativadas. Um novo chat no cmux começa com acesso total, e você pode mudar isso em uma configuração. O LeapMux nunca desativa as aprovações por conta própria, mas [alguns agentes](/docs/agents/permissions/#what-a-new-agent-can-do), como o Pi, nunca pedem aprovação.
- Você quer saber o que funciona em cada um dos {{< agent-provider-count >}} agentes compatíveis antes de começar. Cada célula da [Matriz de recursos dos agentes](/docs/reference/agent-feature-matrix/) é comprovada por um teste de ponta a ponta bem-sucedido.

## Usar os dois {#use-both}

Mantenha o cmux como seu terminal e use o comando `leapmux` em um painel do cmux para iniciar e controlar agentes nas suas máquinas do LeapMux. O comando funciona em qualquer terminal. A página [Usar a linha de comando](/docs/cli/cli-guide/) mostra como instalá-lo e fazer login.

## Migrar do cmux {#move-from-cmux}

O LeapMux abre as worktrees do cmux como elas estão, porque são worktrees comuns do Git. A página [Migrar do tmux ou de outra ferramenta](/docs/getting-started/migrating/) mostra o passo a passo.

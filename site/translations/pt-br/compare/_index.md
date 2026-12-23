---
title: "Comparação"
description: "Compare o LeapMux com tmux, Orca, Herdr, cmux, T3 Code e Paseo: o que é cada ferramenta, quantos agentes ela roda e quando cada uma é a melhor escolha."
breadcrumbs: false
cascade:
  type: docs
source_blob: 324ea5122a03ff9993096acada021f8e87c87197
---

O LeapMux é uma das várias ferramentas que rodam agentes de programação em paralelo. Esta seção o compara com seis delas. Cada página informa quando a outra ferramenta é a melhor escolha.

{{< cards >}}
  {{< card link="/compare/tmux/" title="LeapMux e tmux" icon="terminal" subtitle="Um multiplexador de terminais em que muitas pessoas rodam os próprios agentes." >}}
  {{< card link="/compare/orca/" title="LeapMux e Orca" icon="view-grid" subtitle="Um aplicativo de código aberto para desktop que roda agentes em paralelo em worktrees do Git." >}}
  {{< card link="/compare/herdr/" title="LeapMux e Herdr" icon="collection" subtitle="Um aplicativo e multiplexador de terminais de código aberto para agentes em terminais." >}}
  {{< card link="/compare/cmux/" title="LeapMux e cmux" icon="desktop-computer" subtitle="Um aplicativo nativo para Mac com terminais, chats com agentes e abas de navegador." >}}
  {{< card link="/compare/t3-code/" title="LeapMux e T3 Code" icon="chat-alt-2" subtitle="Uma interface de código aberto para agentes no desktop, na web e no celular." >}}
  {{< card link="/compare/paseo/" title="LeapMux e Paseo" icon="device-mobile" subtitle="Um ambiente de código aberto para agentes no desktop, na web e no celular." >}}
{{< /cards >}}

## Em resumo {#the-short-answer}

Escolha o **LeapMux** quando seus agentes rodarem nas suas próprias máquinas, algumas delas estiverem atrás de NAT e você mesmo quiser hospedar o servidor de retransmissão. Ele também é a escolha certa para várias pessoas em um único servidor, cada uma com login próprio e workspaces privados.

Outra ferramenta é a melhor escolha nestes casos:

- **Você precisa de uma licença de código aberto.** Os aplicativos das seis ferramentas têm uma licença desse tipo. O LeapMux tem código-fonte disponível (source-available).
- **Você quer um aplicativo nativo para celular.** Orca, Herdr, cmux, T3 Code e Paseo têm um aplicativo nativo, e os do Orca e do cmux estão em versão beta. O LeapMux funciona no navegador do celular.
- **Você quer pull requests e um editor ao lado dos seus agentes.** Orca, T3 Code e Paseo oferecem as duas coisas. O LeapMux não oferece nenhuma delas: um agente ou o `gh` abre o pull request.
- **Você quer um script de preparação para cada nova worktree.** Orca, T3 Code e Paseo rodam esse tipo de script. Orca e Paseo também copiam arquivos que o Git ignora, como `.env`. O LeapMux cria a worktree somente a partir do Git.
- **Você quer um produto finalizado, com uma comunidade grande.** O LeapMux é um software em pré-lançamento e muda com frequência.

## Número de agentes {#the-number-of-agents}

O LeapMux tem uma visualização de chat para {{< agent-provider-count >}} agentes, e cada célula da [Matriz de recursos dos agentes](/docs/reference/agent-feature-matrix/) é comprovada por um teste automatizado de ponta a ponta. Qualquer outro agente de linha de comando roda em uma aba de terminal. Algumas das ferramentas são compatíveis com mais agentes:

- O Orca configura 42 agentes e tem um chat estruturado para 20 deles.
- O Paseo tem 11 agentes integrados e um catálogo de 37 ou mais agentes que usam o Agent Client Protocol (ACP).
- O T3 Code tem 9 agentes integrados e roda qualquer agente do registro do ACP.
- Herdr, cmux e `tmux` rodam qualquer agente em um terminal. O aplicativo de terminal do Herdr mostra o estado de 27 agentes, e o cmux mostra como chat os agentes que usam o ACP.

## O que é cada ferramenta {#what-each-tool-is}

{{< compare-table >}}

As afirmações sobre as outras ferramentas repetem o que os sites, a documentação e os repositórios delas informavam em {{< compare-checked >}}. Esses produtos mudam, portanto consulte os sites deles antes de decidir.

## Próximos passos {#next-steps}

- [Início rápido](/docs/getting-started/quick-start/): rode dois agentes lado a lado em cerca de cinco minutos.
- [Migrar do tmux ou de outra ferramenta](/docs/getting-started/migrating/): leve o seu trabalho com você.
- [Modelo de confiança](/docs/security/trust-model/): saiba o que o servidor de retransmissão pode e não pode ver.

---
title: "LeapMux e Paseo"
description: "Compare o LeapMux com o Paseo, o ambiente de código aberto para agentes de programação: contas, retransmissão, SSH, agentes e quando escolher cada um."
weight: 6
source_blob: e79b0caf241fb407aa574742f53db92066fa140a
---

O Paseo é um ambiente de desenvolvimento de código aberto para agentes de programação. Um daemon roda na máquina em que está o seu código. Um aplicativo para desktop, um aplicativo web, aplicativos para celular e uma ferramenta de linha de comando se conectam a ele. Entre as ferramentas destas páginas, o Paseo é a mais próxima do LeapMux: ambos mantêm os agentes em máquinas que você escolhe e têm um servidor de retransmissão que transporta tráfego com criptografia de ponta a ponta.

As afirmações sobre o Paseo nesta página descrevem o que o site, a documentação e os repositórios dele informavam em {{< compare-checked >}}.

## A principal diferença {#the-main-difference}

O Paseo conecta seus dispositivos a um ou mais daemons. Um daemon pode ter várias contas, e você pode convidar colegas de equipe com permissões limitadas. Todas as contas de um daemon compartilham os workspaces dele. Um programa separado, o Paseo Hub, inicia agentes a partir do GitHub, do Linear, do Slack, do Discord, de horários programados e de webhooks. O Paseo também tem um editor, comentários em diffs, pull requests, recursos de voz e plugins.

O LeapMux não precisa de um servidor separado em um único computador nem para máquinas que você acessa por SSH. Para máquinas atrás de NAT e para várias pessoas, você hospeda um único servidor. Seus dispositivos e as máquinas que rodam agentes se conectam a ele, e cada pessoa faz login e tem workspaces privados. O LeapMux tem um visualizador de arquivos, mas não tem editor nem plugins. Ele tem abas de navegador que também funcionam em um navegador web, relatórios salvos e janelas flutuantes.

Nenhuma das duas ferramentas envia relatórios de uso.

## Correspondência entre os conceitos {#how-the-concepts-map}

{{< compare-table tool="paseo" >}}

## Escolha o Paseo quando {#choose-paseo-when}

- Você quer mais agentes. O Paseo tem 11 agentes integrados, um catálogo de 37 ou mais agentes ACP e provedores personalizados. O LeapMux é compatível com {{< agent-provider-count >}} agentes.
- Você quer aplicativos nativos para iOS e Android, com entrada por voz e notificações push. O LeapMux não tem aplicativo para celular, mas funciona no navegador do celular.
- Você quer acesso remoto sem hospedar nada. O Paseo opera um servidor de retransmissão que não exige conta.
- Você quer que os colegas de equipe vejam e usem os mesmos workspaces. Os workspaces do LeapMux são sempre privados.
- Você quer um editor, comentários em diffs e pull requests na mesma janela do agente.
- Você quer agentes que sejam iniciados a partir do GitHub, do Linear, do Slack ou do Discord, ou quer plugins ou um SDK para TypeScript. O LeapMux tem [Automações](/docs/automations/) programadas e disparadas por verificações nas suas máquinas, mas não tem webhooks nem integrações de chat.
- Você quer que uma nova worktree rode um script de preparação ou receba arquivos ignorados, como `.env`. O LeapMux cria a worktree somente a partir do Git.
- Você precisa de uma licença de código aberto. O Paseo usa a licença Apache 2.0, e o LeapMux tem [código-fonte disponível (source-available)](/docs/reference/legal/).

## Escolha o LeapMux quando {#choose-leapmux-when}

- Você quer que um servidor de retransmissão hospedado por você seja a forma normal de acessar uma máquina atrás de NAT. O Paseo também pode usar um servidor de retransmissão hospedado por você, mas o padrão dele é o servidor operado pelo próprio Paseo. Uma nova instalação do Paseo mantém a retransmissão desativada.
- Você quer várias pessoas em um único servidor, cada uma com workspaces privados e login próprio, como uma chave de acesso ou o login da sua empresa.
- Você quer adicionar uma máquina por SSH sem instalar a ferramenta nela antes. Para SSH, o Paseo precisa de um daemon que você tenha instalado e iniciado nessa máquina.
- Você quer abas de navegador em um navegador web ou no celular, controladas em conjunto por você e por um agente. As abas de navegador do Paseo funcionam somente no aplicativo para desktop.
- Você quer uma troca de chaves que também proteja contra futuros computadores quânticos. O LeapMux usa um handshake híbrido pós-quântico, e o servidor de retransmissão do Paseo usa X25519. A página [Criptografia](/docs/security/cryptography/) apresenta os detalhes.
- Você quer saber o que funciona em cada agente antes de começar. Cada célula da [Matriz de recursos dos agentes](/docs/reference/agent-feature-matrix/) é comprovada por um teste de ponta a ponta bem-sucedido.

## Migrar do Paseo {#move-from-paseo}

O LeapMux abre as worktrees do Paseo como elas estão, porque são worktrees comuns do Git. A página [Migrar do tmux ou de outra ferramenta](/docs/getting-started/migrating/) mostra o passo a passo.

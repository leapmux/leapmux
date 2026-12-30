---
title: "LeapMux e Orca"
description: "Compare o LeapMux com o Orca, aplicativo de código aberto para desktop que roda agentes em paralelo: máquinas remotas, retransmissão e quando escolher cada um."
weight: 2
source_blob: d7e9bab88d689f649e172200c66b512462d342c6
---

O Orca é um aplicativo de código aberto para desktop que roda vários agentes de programação lado a lado, cada um na própria worktree do Git. O LeapMux faz o mesmo. A principal diferença é o servidor de retransmissão: com o LeapMux, você mesmo hospeda esse servidor, e ele conecta máquinas atrás de NAT ao aplicativo para desktop e a qualquer navegador.

As afirmações sobre o Orca nesta página descrevem o que o site, a documentação e o repositório dele informavam em {{< compare-checked >}}.

## A principal diferença {#the-main-difference}

O Orca reúne uma parte maior do trabalho de desenvolvimento em um único aplicativo. Ele tem um editor de código, notas em linhas de diff, pull requests, issues, plugins e bots que recebem tarefas de aplicativos de chat. O Orca também tem aplicativos para celular e um cliente web que você emparelha com o seu próprio servidor Orca.

O LeapMux se concentra mais nos agentes e nas máquinas. Em um único computador, ele não precisa de um servidor separado. Para máquinas atrás de NAT, você hospeda um servidor de retransmissão, e cada máquina estabelece uma conexão de saída com ele. O tráfego entre a sua tela e a máquina tem criptografia de ponta a ponta com um handshake híbrido pós-quântico. A página [Modelo de confiança](/docs/security/trust-model/) explica o que o servidor de retransmissão pode e não pode ver.

As duas ferramentas rodam agentes no seu computador, preparam uma máquina remota por SSH e mostram abas de navegador que os agentes podem controlar.

## Correspondência entre os conceitos {#how-the-concepts-map}

{{< compare-table tool="orca" >}}

## Escolha o Orca quando {#choose-orca-when}

- Você quer mais agentes. O Orca configura 42 agentes e tem um chat estruturado para 20 deles. O LeapMux é compatível com {{< agent-provider-count >}} agentes.
- Você quer aplicativos para iOS e Android, com notificações push e ditado por voz. Os aplicativos do Orca estão em versão beta. O LeapMux não tem aplicativo para celular, mas funciona no navegador do celular.
- Você quer bots que recebam tarefas do Slack, do Discord, do Telegram, do GitHub ou do Linear, ou de um webhook. O LeapMux tem [Automações](/docs/automations/) programadas e disparadas por verificações, mas não tem integrações de chat nem webhooks.
- Você quer um editor, notas em linhas de diff, pull requests ou plugins no mesmo aplicativo.
- Você quer que uma nova worktree rode um script de preparação ou receba arquivos ignorados, como `.env`. O LeapMux cria a worktree somente a partir do Git.
- Você precisa de uma licença de código aberto. O Orca usa a licença MIT, e o LeapMux tem [código-fonte disponível (source-available)](/docs/reference/legal/).
- Você quer um produto já lançado, com uma comunidade grande. O LeapMux é um software em pré-lançamento.

## Escolha o LeapMux quando {#choose-leapmux-when}

- Seus agentes rodam em uma máquina atrás de NAT, e você quer acessá-la de qualquer navegador sem uma VPN. O Orca também tem um cliente web, mas ele precisa de um caminho de rede até o servidor Orca, como o Tailscale.
- Você quer hospedar o servidor de retransmissão por conta própria. O Orca também tem um servidor de retransmissão com criptografia de ponta a ponta. Esse servidor é operado pelo Orca, exige uma conta do Orca e é usado somente pelo aplicativo para celular.
- Seus agentes rodam em hosts SSH, e você quer usar com eles o mesmo chat que tem no seu próprio computador. No Orca, um chat em um host SSH é uma visualização do terminal do agente, e não o chat estruturado dele.
- Você quer que um novo agente comece com as aprovações ativadas. O Orca inicia a maioria dos agentes sem solicitações de aprovação, e você pode mudar isso em uma configuração. O LeapMux nunca desativa as aprovações por conta própria, mas [alguns agentes](/docs/agents/permissions/#what-a-new-agent-can-do), como o Pi, nunca pedem aprovação.
- Você quer várias pessoas em um único servidor, cada uma com login próprio e workspaces privados.
- Você não quer relatórios de uso. O Orca envia eventos de uso do produto, a menos que você desative o envio, e o LeapMux não envia nenhum.
- Você quer saber o que funciona em cada agente antes de começar. Cada célula da [Matriz de recursos dos agentes](/docs/reference/agent-feature-matrix/) é comprovada por um teste de ponta a ponta bem-sucedido.

## Migrar do Orca {#move-from-orca}

O LeapMux abre as worktrees do Orca como elas estão, porque são worktrees comuns do Git. A página [Migrar do tmux ou de outra ferramenta](/docs/getting-started/migrating/) mostra o passo a passo.

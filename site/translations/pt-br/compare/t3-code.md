---
title: "LeapMux e T3 Code"
description: "Compare o LeapMux com o T3 Code, a interface de código aberto para agentes de programação: acesso remoto, criptografia, layout e quando escolher cada um."
weight: 5
source_blob: a226f182c308a3330793bc584a0b74459abf23a0
---

O T3 Code é uma interface de código aberto para agentes de programação. Um servidor do T3 Code roda na máquina em que está o seu código, e um aplicativo para desktop, um aplicativo web e aplicativos para celular mostram as mesmas threads. O LeapMux tem uma estrutura semelhante. A principal diferença é o caminho até a sua máquina quando você está fora: você mesmo hospeda o servidor de retransmissão do LeapMux, e o tráfego que passa por ele tem criptografia de ponta a ponta.

As afirmações sobre o T3 Code nesta página descrevem o que o site, a documentação e o repositório dele informavam em {{< compare-checked >}}.

## A principal diferença {#the-main-difference}

O T3 Code foi projetado para uma conversa por vez. Cada tarefa é uma thread, e uma thread pode ter a própria worktree do Git, terminais, um navegador e o pull request que ela produz. Para acesso a partir de outro dispositivo, o T3 Code oferece o T3 Connect. Esse serviço do fornecedor exige uma conta e usa um túnel da Cloudflare. A documentação do T3 Connect descreve a criptografia de cada conexão de rede, e não a criptografia do seu dispositivo até a sua máquina. Sem o T3 Connect, o T3 Code funciona por LAN, Tailscale ou SSH.

O LeapMux foi projetado para muitos agentes em uma única tela. As abas compartilham a janela em tiles divididos, grades e janelas flutuantes. Em um único computador, ele não precisa de um servidor separado. Para acesso externo, você hospeda um servidor de retransmissão, e cada máquina estabelece uma conexão de saída com ele. O aplicativo e a máquina estabelecem um canal com criptografia de ponta a ponta por meio do servidor de retransmissão. A página [Modelo de confiança](/docs/security/trust-model/) explica o que esse servidor ainda pode ver.

As duas ferramentas preparam um host SSH para você e transmitem abas de navegador da máquina do agente para o seu dispositivo.

## Correspondência entre os conceitos {#how-the-concepts-map}

{{< compare-table tool="t3-code" >}}

## Escolha o T3 Code quando {#choose-t3-code-when}

- Você quer aplicativos nativos para iOS e Android, com um alerta quando um agente termina ou precisa de uma resposta. O LeapMux não tem aplicativo para celular, mas funciona no navegador do celular.
- Você quer acesso remoto sem hospedar nada. O T3 Connect exige uma conta e é gratuito para até três máquinas.
- Você quer revisar e mesclar pull requests e gerenciar issues no mesmo aplicativo que os seus agentes.
- Você quer um agente que não é compatível com o LeapMux. O T3 Code tem 9 agentes integrados e também roda agentes do registro do ACP. O LeapMux é compatível com {{< agent-provider-count >}} agentes.
- Você quer trocar de agente no meio de uma conversa, por exemplo, do Claude para o Codex. No LeapMux, cada aba mantém o próprio agente, e você transfere o trabalho para uma nova aba.
- Você quer mover uma conversa, junto com as alterações sem commit, para outra máquina.
- Você quer que uma nova worktree rode um script de preparação. O LeapMux cria a worktree somente a partir do Git.
- Você desenvolve aplicativos para celular e quer simuladores de dispositivos ao lado da conversa.
- Você precisa de uma licença de código aberto. O T3 Code usa a licença MIT, e o LeapMux tem [código-fonte disponível (source-available)](/docs/reference/legal/).

## Escolha o LeapMux quando {#choose-leapmux-when}

- Seus agentes rodam em uma máquina atrás de NAT, e você quer hospedar o servidor de retransmissão por conta própria, com criptografia de ponta a ponta entre o seu aplicativo e essa máquina. Com o T3 Code, você usa o serviço T3 Connect do fornecedor ou uma VPN, como o Tailscale.
- Você quer muitos agentes em uma única tela, lado a lado e em janelas flutuantes.
- Você quer várias pessoas em um único servidor, cada uma com login próprio e workspaces privados. O T3 Code pode compartilhar uma thread com um convidado, que não precisa de conta. Esse é um recurso experimental, e o link funciona por 24 horas.
- Você quer que um novo agente comece com as aprovações ativadas. Uma nova thread no T3 Code começa com acesso total, e você pode mudar isso em uma configuração. O LeapMux nunca desativa as aprovações por conta própria, mas [alguns agentes](/docs/agents/permissions/#what-a-new-agent-can-do), como o Pi, nunca pedem aprovação.
- Você não quer relatórios de uso. O T3 Code envia eventos de uso, a menos que você desative o envio, e o LeapMux não envia nenhum.
- Você quer saber o que funciona em cada agente antes de começar. Cada célula da [Matriz de recursos dos agentes](/docs/reference/agent-feature-matrix/) é comprovada por um teste de ponta a ponta bem-sucedido.

## Migrar do T3 Code {#move-from-t3-code}

O LeapMux abre as worktrees do T3 Code como elas estão, porque são worktrees comuns do Git. A página [Migrar do tmux ou de outra ferramenta](/docs/getting-started/migrating/) mostra o passo a passo.

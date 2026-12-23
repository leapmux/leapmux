---
title: "LeapMux e Herdr"
description: "Compare o LeapMux com o Herdr, o aplicativo e multiplexador de código aberto para agentes: chat ou terminal, retransmissão ou SSH, e quando escolher cada um."
weight: 3
source_blob: 136d56d0c3b2e8554c47a2eb33e291105f50d33e
---

O Herdr é um conjunto de programas de código aberto para agentes de programação que rodam em terminais. O aplicativo Herdr é um aplicativo nativo para desktop. O Herdr TUI é um programa separado e mais antigo, que roda dentro de um terminal. O LeapMux faz um trabalho semelhante de outra maneira: ele usa o protocolo de cada agente e alcança máquinas atrás de NAT por meio de um servidor de retransmissão hospedado por você.

As afirmações sobre o Herdr nesta página descrevem o que o site, a documentação e os repositórios dele informavam em {{< compare-checked >}}.

## A principal diferença {#the-main-difference}

O Herdr roda cada agente em um terminal real e mantém a interface do agente como ela é. Ele acessa outras máquinas por SSH, sem conta e sem servidor de retransmissão. Um agente pode reescrever o layout, os painéis e os menus do aplicativo Herdr.

O LeapMux mostra uma única interface de chat para todos os agentes, com o diff de cada edição e as solicitações de aprovação dos agentes que as têm. Ele também se conecta a outras máquinas por SSH sem exigir uma conta. Quando uma máquina está atrás de NAT, ela estabelece uma conexão de saída com um servidor de retransmissão hospedado por você. O tráfego que passa pelo servidor de retransmissão tem criptografia de ponta a ponta, e a página [Modelo de confiança](/docs/security/trust-model/) explica o que esse servidor ainda pode ver.

As duas ferramentas preparam um host SSH para você e mantêm os agentes em execução nele quando o seu computador entra em suspensão.

## Correspondência entre os conceitos {#how-the-concepts-map}

{{< compare-table tool="herdr" >}}

## Escolha o Herdr quando {#choose-herdr-when}

- Você quer cada agente na própria interface de terminal, sem alterações.
- Você quer um aplicativo para iPhone, iPad ou Android, com uma lista dos agentes que precisam de você e com ditado por voz. O LeapMux não tem aplicativo para celular, mas funciona no navegador do celular.
- Você quer que o celular se conecte diretamente a cada máquina por SSH, sem nenhum servidor entre eles. Um celular acessa o LeapMux pelo endereço web do seu servidor LeapMux.
- Você quer modificar o próprio cliente, por meio de layouts e mods escritos por um agente ou de plugins do Herdr TUI.
- Você precisa de uma licença de código aberto. O Herdr usa a licença Apache 2.0, e o LeapMux tem [código-fonte disponível (source-available)](/docs/reference/legal/).

## Escolha o LeapMux quando {#choose-leapmux-when}

- Você quer uma única interface de chat para {{< agent-provider-count >}} agentes, com diffs que você possa citar para o agente.
- Seus agentes rodam em uma máquina atrás de NAT, e você não quer abrir uma porta SSH nela.
- Você quer a interface completa em um navegador, sem instalar nada no computador que está à sua frente.
- Você quer várias pessoas em um único servidor, cada uma com login próprio e workspaces privados.
- Você quer abas de navegador que você e um agente controlem em conjunto, e relatórios que fiquem salvos como [artefatos](/docs/workspace/artifacts/).
- Você quer um script que exija um esquema JSON para a resposta de um agente. As duas ferramentas têm comandos que aguardam um agente e exibem JSON.
- Você não quer relatórios de uso. O aplicativo Herdr envia um relatório anônimo por dia, a menos que você desative o envio, e o LeapMux não envia nenhum.

## Migrar do Herdr {#move-from-herdr}

O LeapMux abre as worktrees do Herdr como elas estão, porque são worktrees comuns do Git. A página [Migrar do tmux ou de outra ferramenta](/docs/getting-started/migrating/) mostra o passo a passo.

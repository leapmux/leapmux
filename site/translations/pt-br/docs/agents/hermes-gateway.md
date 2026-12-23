---
title: "Reiniciar o gateway do Hermes"
description: "Reinicie o serviço em segundo plano das suas abas do Hermes no LeapMux: o que é encerrado, as etapas no aplicativo e o significado de cada resultado."
type: docs
weight: 8
source_blob: 8e9442eddfccd8b07054671cafc1754e910d9081
---

Esta página mostra como reiniciar o gateway do Hermes pelo LeapMux, por exemplo, para carregar uma configuração alterada ou uma nova versão do Hermes. O LeapMux nunca reinicia o gateway por conta própria.

O Hermes roda as sessões em um único serviço em segundo plano, o gateway do Hermes. O gateway atende as suas abas do Hermes e também os seus chats, bots e jobs do Hermes fora do LeapMux. Por isso, você reinicia o gateway inteiro, e não uma única aba. Quando você fecha uma aba do Hermes, o LeapMux interrompe o trabalho daquela sessão, e o gateway continua.

{{< callout type="warning" >}}
Uma reinicialização afeta todos os perfis do Hermes que o gateway atende, inclusive fora do LeapMux. Ela pode encerrar chats, bots e jobs, e os programas deles podem precisar se conectar novamente. No Linux, ela também pode encerrar comandos ainda em execução que foram iniciados por gateways do Hermes que já terminaram.
{{< /callout >}}

## Antes de começar {#before-you-begin}

O LeapMux pode reiniciar o gateway quando todas estas condições são atendidas:

- A máquina pertence a você no LeapMux e está online.
- Não há trabalho em execução no gateway.
- O gateway roda como um serviço da sua conta de usuário: `hermes-gateway.service` no systemd, no Linux, ou `ai.hermes.gateway` no launchd, no macOS.

O LeapMux não reinicia gateways no Windows.

## Reiniciar o gateway {#restart-the-gateway}

1. Clique com o botão direito em uma aba do Hermes ou abra o menu da máquina na seção **Workers** da barra lateral. Escolha **Restart Hermes Gateway…**.
2. Escolha as máquinas. Um Worker é o programa que roda os seus agentes em uma máquina. **This Worker**, que já vem selecionado, reinicia somente o gateway desta máquina. **All Workers** também inclui as suas outras máquinas que têm uma aba do Hermes conectada.
3. Leia o número de perfis e os avisos. Abra **View Affected Gateways** para ver cada perfil e para deixar de fora um gateway de outra máquina.
4. Clique em **Restart Gateway** em até 60 segundos. Depois desse tempo, clique primeiro em **Check Again**.

**Ready** significa que um novo gateway atende os mesmos perfis. Verifique os seus outros programas do Hermes e conecte-os novamente quando for necessário. O LeapMux não altera a configuração do serviço.

## Se algo der errado {#if-something-goes-wrong}

A caixa de diálogo pode recusar a reinicialização antes que ela comece:

- **“Gateway is busy.”** (O gateway está ocupado.) Há trabalho em execução no gateway. Aguarde até que ele termine e clique em **Check Again**.
- **“A verified Hermes user service is required.”** (É necessário um serviço verificado de usuário do Hermes.) O gateway não roda como um serviço da sua conta de usuário, ou o Hermes não usa a pasta `~/.hermes`. Nesse caso, reinicie o gateway com o comando `hermes gateway` em um terminal.
- **“Could not match this tab to the verified service.”** (Não foi possível associar esta aba ao serviço verificado.) A aba não tem conexão com esse gateway. Comece novamente pelo menu da máquina na seção **Workers**.
- **“Could not verify activity.”** (Não foi possível verificar a atividade.) O LeapMux não obteve uma resposta utilizável sobre o gateway. Verifique se a máquina está online e se o gateway está em execução. Depois, clique em **Check Again**.

Após a reinicialização, cada gateway mostra um destes resultados:

| Resultado | O que fazer |
| --- | --- |
| **Ready** | A reinicialização funcionou. |
| **Busy** | Alguma atividade começou no gateway depois da verificação; por isso, o LeapMux não o reiniciou. Tente novamente mais tarde. |
| **Skipped** | O gateway mudou depois da verificação, ou a verificação era antiga demais. Inicie a reinicialização novamente. |
| **Refused** | O LeapMux não reiniciou esse gateway. O texto abaixo do resultado informa o motivo. |
| **Unconfirmed** | O LeapMux não sabe o resultado, porque a conexão foi encerrada ou nenhum gateway novo respondeu a tempo. Verifique primeiro a máquina, porque a reinicialização ainda pode acontecer. |
| **Not attempted** | O LeapMux parou depois de um resultado não confirmado, ou a verificação era antiga demais. Inicie a reinicialização novamente para esse gateway. |

## Páginas relacionadas {#related}

- [Hermes no LeapMux](/agents/hermes/): a instalação, as permissões e os limites deste agente.
- [Reiniciar, retomar e bifurcar](/docs/agents/restart-and-fork/): reinicie um agente que tem um programa próprio.
- [Suas máquinas (Workers)](/docs/machines/workers/): reinicie o próprio LeapMux em uma máquina.

---
title: "Opções de SSH e chaves de host"
description: "Defina o usuário, a porta, a chave, a pasta, o transporte e a origem do programa de uma máquina SSH no LeapMux e veja quais chaves de host o LeapMux aceita."
type: docs
weight: 4
source_blob: 85f4100e75dce53a9e6543657f7b7f45bc963970
---

Esta página explica as opções de uma máquina à qual o LeapMux [se conecta por SSH](/docs/machines/ssh-hosts/) e as regras para a chave de host dela. A maioria das máquinas não precisa de nenhuma opção, porque o LeapMux lê o seu `~/.ssh/config`.

Um Worker roda o `ssh` para você. Esta página o chama de gateway. No modo Solo, o gateway é o seu próprio computador. Para outros tipos de instalação, consulte [Escolher a máquina que roda o ssh](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh).

## Opções avançadas {#advanced-options}

No formulário **Connect SSH Host**, clique em **Advanced Options**. Para abrir o formulário de uma máquina salva, escolha **Edit SSH Host…** no menu dela na seção **Workers**. Um campo vazio usa o valor do seu `~/.ssh/config`.

| Opção | O que faz | Padrão |
| --- | --- | --- |
| **User**, **Port**, **ProxyJump** | Substituem os valores da sua configuração de SSH | |
| **Identity file** | A chave privada a ser usada. Ela deve estar em `~/.ssh`. | |
| **Remote dir** | Onde o LeapMux mantém o próprio programa e os dados na máquina | `~/.local/share/leapmux/ssh-worker` |
| **Binary source** | [Como o LeapMux leva o próprio programa para a máquina](#binary-source) | **Auto** |
| **Transport** | [Como a máquina acessa o Hub](#transport) | **Auto** |
| **Auto-connect when LeapMux starts** | Conecta a máquina a cada inicialização do LeapMux | Desativada |
| **Forward local SSH agent** | Permite que programas na máquina usem as suas chaves SSH. Use-a somente para uma máquina em que você confia. | Desativada |
| **Require non-interactive SSH only** | Nunca pede uma senha ou uma frase secreta | Desativada |

## Transporte {#transport}

O transporte é o caminho entre a máquina e o Hub, a parte do LeapMux que retransmite as mensagens. **Auto** sempre usa **SSH bridge**.

| | **SSH bridge** | **Direct** |
| --- | --- | --- |
| Caminho do tráfego | Pela conexão SSH | Da máquina para o Hub |
| O que a máquina deve conseguir acessar | Nada | O endereço HTTP ou HTTPS do Hub |
| Quando o gateway está desligado | Você não consegue acessar a máquina | Você ainda consegue acessar a máquina |
| Depois de **Disconnect SSH** | A máquina fica offline | A máquina continua online |

Escolha **Direct** quando você usa um Hub em um servidor, a máquina consegue abrir o endereço desse Hub e você quer acessar a máquina enquanto o gateway está desligado.

### Direct no modo Solo {#direct-in-solo-mode}

No modo Solo, mantenha **Auto**. Nesse modo, o Hub roda no seu próprio computador, portanto você não consegue acessar a máquina enquanto esse computador está desligado. **Direct** não muda isso.

Se mesmo assim você quiser usar **Direct**, primeiro dê ao seu computador um endereço que a máquina consiga abrir:

1. [Adicione um endereço de rede](/docs/machines/phone-and-other-devices/) que a máquina consiga acessar. Escolha um endereço, e não **All interfaces**.
2. Se você usa `leapmux up` ou se adicionou vários endereços, abra **Preferences → Administration → General**. Defina **Public base URL** como o endereço para a máquina, por exemplo, `http://192.168.1.20:4327`.

Sem essas etapas, a máquina não recebe nenhum endereço ou recebe um com `127.0.0.1` ou `localhost`. Um endereço desse tipo funciona somente no seu próprio computador, portanto a máquina nunca fica online.

## Origem do binário {#binary-source}

O LeapMux precisa do próprio programa na máquina. **Auto** usa a primeira origem que funciona:

1. Uma cópia da mesma versão que o LeapMux colocou na máquina anteriormente
2. Um comando `leapmux` da mesma versão que está instalado na máquina
3. O programa do gateway, se as duas máquinas tiverem o mesmo sistema
4. Um download da versão publicada, feito pela própria máquina ou pelo gateway

As outras escolhas limitam a origem do programa:

| Escolha | O que o LeapMux usa |
| --- | --- |
| **Upload** | A cópia anterior. Se não houver nenhuma, o gateway envia o programa, portanto a máquina não precisa de acesso à internet. |
| **Download** | A cópia anterior. Se não houver nenhuma, a própria máquina baixa a versão publicada. |
| **Existing** | Somente o comando `leapmux` instalado na máquina. Ele deve ter a mesma versão que o LeapMux no gateway. |

Depois de [uma atualização](/docs/machines/ssh-hosts/#update-leapmux-on-the-machine), o LeapMux mantém o programa atualizado para essa máquina, mesmo que você altere **Binary source**. Para substituí-lo, rode `leapmux ssh update <host>` em um terminal fora do LeapMux.

## Chaves de host {#host-keys}

Uma chave de host prova que um servidor é a máquina que você espera. A diretiva `StrictHostKeyChecking` na configuração de SSH do gateway define o que o LeapMux faz com uma chave nova e com uma chave que mudou:

| Valor | Chave nova | Chave que mudou |
| --- | --- | --- |
| `ask` ou `yes`, e também quando nada está definido | O LeapMux pergunta a você | Recusada |
| `accept-new` | Aceita | Recusada |
| `no` ou `off` | Aceita | Aceita, mas nesse caso o SSH recusa senhas e o encaminhamento do agente SSH |

Quando o LeapMux perguntar sobre uma chave nova, [compare a impressão digital](/docs/machines/ssh-hosts/#check-the-key-of-the-machine) antes de aceitá-la. Quando o LeapMux recusar uma chave que mudou, siga as etapas em [SSH host key changed](/docs/machines/ssh-hosts/#ssh-host-key-changed).

## Páginas relacionadas {#related}

- [Adicionar uma máquina por SSH](/docs/machines/ssh-hosts/): conecte, desconecte e atualize uma máquina.
- [Resolver problemas de máquinas e rede](/docs/troubleshooting/workers-and-network/#a-machine-does-not-connect-over-ssh): as mensagens de erro de uma conexão SSH.
- [Modelo de confiança](/docs/security/trust-model/#machines-over-ssh): o que um Hub comprometido pode fazer por meio de um gateway.
- [Comandos para SSH](/docs/reference/commands/workers-and-events/#leapmux-ssh): como definir estas opções pela linha de comando.

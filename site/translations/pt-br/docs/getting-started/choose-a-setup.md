---
title: "Escolher um tipo de instalação"
description: "Decida como rodar o LeapMux: aplicativo ou leapmux up em um computador, mais máquinas por SSH, um Hub para máquinas atrás de firewall ou um para uma equipe."
type: docs
weight: 5
source_blob: 8de471dc3effadef51c87d437353706c2540bfec
---

Esta página ajuda você a decidir como rodar o LeapMux. Se não tiver certeza, comece com o LeapMux Desktop em um único computador. Você pode adicionar mais máquinas depois.

| Sua situação | Instalação | O que você instala | Login |
| --- | --- | --- | --- |
| Você trabalha em um único computador | [LeapMux Desktop](#one-computer) com **Solo** | O aplicativo para desktop | Nenhum |
| Os agentes precisam rodar sem um aplicativo aberto, ou você prefere um navegador web | [`leapmux up`](#one-computer) | O comando `leapmux` | Uma senha |
| Seu código está em máquinas que você acessa por SSH | Uma das duas opções acima, mais [SSH](#more-machines) | Nas outras máquinas, apenas os seus agentes de programação | Nenhum, ou uma senha |
| Seu código está em outra máquina, que não tem uma porta SSH aberta ou que usa o Windows | [Um Hub e um Worker em cada máquina](#more-machines) | O comando `leapmux` em um servidor e em cada máquina | Uma conta |
| Várias pessoas usam o LeapMux | [Um Hub para a equipe](#a-team) | O comando `leapmux` em um servidor e em cada máquina | Uma conta para cada pessoa |

O Hub é o servidor que cuida do seu login e retransmite as mensagens. Um Worker é o programa que roda agentes em uma máquina. A página [Como o LeapMux funciona](/docs/getting-started/how-it-works/) explica os dois. O modo Solo roda um Hub e um Worker juntos, portanto você não precisa configurá-los.

## Um computador {#one-computer}

O LeapMux Desktop e o `leapmux up` usam o modo Solo. Os dois mostram a mesma interface e diferem na forma de execução:

| | LeapMux Desktop | `leapmux up` |
| --- | --- | --- |
| Onde ele aparece | Em uma janela própria | Em um navegador web |
| Quando você fecha a janela | O LeapMux é encerrado, a menos que você ative o ícone da bandeja (no macOS, o ícone da barra de menus) | O LeapMux continua em execução |
| Quando você faz logout do computador | O LeapMux é interrompido | O LeapMux é interrompido, ou continua em execução com `--startup=boot` |
| Rede | Não abre nenhuma porta de rede | Escuta em `127.0.0.1:4327`, apenas para este computador |
| Senha | Nenhuma | Você a define na primeira visita |

Escolha o LeapMux Desktop para o computador em que você trabalha. Escolha o `leapmux up` para um computador em que os agentes precisam rodar mesmo quando ninguém fez login no sistema, como um servidor doméstico. A página [O que é interrompido e o que continua em execução](/docs/machines/keep-agents-running/) compara os dois em detalhes.

Os dois guardam os dados na mesma pasta. Por isso, contêm os mesmos workspaces, e só um deles pode rodar por vez. Encerre o LeapMux Desktop antes de rodar `leapmux up`. Para usar a janela do aplicativo para desktop com o `leapmux up`, selecione **Distributed** na tela inicial e digite `http://127.0.0.1:4327`.

O `leapmux up` instala um serviço que é iniciado novamente a cada login ou junto com o computador. Se quiser voltar a usar apenas o LeapMux Desktop, primeiro [remova esse serviço](/docs/machines/keep-agents-running/#keep-agents-running-with-leapmux-up).

Para instalar qualquer um dos dois, consulte [Instalar o LeapMux](/docs/getting-started/installation/).

## Mais máquinas {#more-machines}

Um agente roda na máquina em que está o código do projeto. Nessa máquina, instale seus agentes de programação e faça login neles. O LeapMux não os copia do seu computador.

Há duas formas de adicionar uma máquina:

| | [Por SSH](/docs/machines/ssh-hosts/) | [Com uma conexão de saída](/docs/machines/outbound-worker/) |
| --- | --- | --- |
| O que é necessário | Seu computador acessa a máquina por SSH | A máquina acessa o seu Hub. Uma instalação no modo Solo também funciona, depois que você [adiciona um endereço de rede](/docs/machines/phone-and-other-devices/). |
| Como o LeapMux chega à máquina | O LeapMux se instala sozinho | Você instala o comando `leapmux` |
| É necessário ter um Hub em um servidor? | Não | Apenas para usar a máquina enquanto o seu próprio computador está desligado |
| Sistemas | Linux (x64, ARM64), macOS com Apple silicon | Linux, macOS com Apple silicon, Windows |
| Portas abertas na máquina | SSH | Nenhuma |
| Quando o seu computador é suspenso | Os agentes continuam em execução, e você volta a acessá-los quando o computador é reativado | Os agentes continuam em execução. Com um Hub em um servidor, você os acessa de qualquer outro dispositivo. |

Escolha SSH quando você já se conecta à máquina com o `ssh`. Essa opção funciona com o LeapMux Desktop e com o `leapmux up`.

Escolha a conexão de saída quando a máquina está atrás de um firewall ou de um roteador doméstico, quando ela usa o Windows ou quando você precisa acessá-la enquanto o seu próprio computador está desligado. A máquina se conecta a um destes Hubs:

- **Um Hub em um servidor:** Você pode usar a máquina a qualquer momento e de qualquer dispositivo. O guia [Hospedar um Hub no seu servidor](/docs/guides/host-a-hub/) mostra essa instalação do início ao fim.
- **O LeapMux no seu próprio computador, no modo Solo:** Essa opção funciona quando a máquina consegue abrir um endereço de rede do seu computador, por exemplo, na mesma rede doméstica ou VPN. Primeiro, [adicione esse endereço](/docs/machines/phone-and-other-devices/). Você pode usar a máquina apenas enquanto o LeapMux está em execução no seu computador.

Quando o LeapMux Desktop está conectado a um Hub, ele também pode rodar agentes no seu próprio computador. Ative **Run local Worker on this device** em **Preferences → Desktop**.

## Um celular ou um segundo computador {#a-phone-or-a-second-computer}

Todos os dispositivos que abrem o mesmo Hub mostram os mesmos workspaces.

- **Com uma instalação no modo Solo:** Defina uma senha e permita que o LeapMux escute em um endereço de rede. A página [Usar um celular ou outro computador](/docs/machines/phone-and-other-devices/) mostra o passo a passo e as regras de segurança.
- **Com um Hub em um servidor:** Abra o endereço do Hub no navegador do dispositivo e faça login.

## Uma equipe {#a-team}

Rode um único Hub em um servidor. Cada pessoa recebe uma conta e adiciona as máquinas que usa. O LeapMux mantém as contas separadas: ninguém vê os workspaces, os agentes ou os terminais de outra pessoa, e não é possível compartilhá-los.

1. Comece pelo guia [Hospedar um Hub no seu servidor](/docs/guides/host-a-hub/).
2. Antes que outras pessoas usem o Hub, siga a [Lista de verificação para produção](/docs/self-hosting/production-checklist/).

Um Hub começa vazio. Os workspaces da sua instalação no modo Solo não são transferidos para ele.

Para testes, ou para um único contêiner que contenha tudo, o modo `dev` roda um Hub e um Worker juntos, com contas e login. Consulte [Modos de execução](/docs/self-hosting/run-modes/).

## Próximos passos {#next-steps}

- [Instalar o LeapMux](/docs/getting-started/installation/): obtenha o aplicativo para desktop ou o comando `leapmux`.
- [Adicionar uma máquina por SSH](/docs/machines/ssh-hosts/): rode agentes em uma máquina que você acessa com o `ssh`.
- [Hospedar um Hub no seu servidor](/docs/guides/host-a-hub/): rode um Hub para você ou para uma equipe.

---
title: "Configurar o Computer Use"
description: "Instale o aplicativo auxiliar, conceda as permissões e ative o Computer Use em um Worker, para que você e seus agentes abram a área de trabalho dele em uma aba."
type: docs
weight: 11
source_blob: 5b11e3630653a4cc753eeb38e2e6549c6ac7efce
---

Esta página mostra como preparar a máquina de um Worker para as [abas de Computer](/docs/workspace/computer/). Faça isso uma única vez em cada máquina que roda um Worker.

O Computer Use vem desativado por padrão em todos os Workers. Você só pode ativar o Computer Use com um comando na máquina do Worker ou com uma alteração no LeapMux Desktop.

## Do que você precisa {#what-you-need}

O Computer Use precisa de um segundo programa na máquina do Worker, o **LeapMux Computer Use**. Esse aplicativo auxiliar captura a tela e envia as entradas. Tanto o pacote do aplicativo para desktop quanto o do comando incluem o aplicativo auxiliar. A imagem de contêiner não o inclui.

- **macOS:** Você precisa do macOS 14 ou posterior e de [duas permissões](/docs/getting-started/operating-system-permissions/#computer-use) para o LeapMux Computer Use.
- **Windows:** Rode o Worker na sessão de área de trabalho do usuário que fez login. Para um Worker em segundo plano, use a [inicialização no login](/docs/getting-started/operating-system-permissions/#windows).
- **Linux:** Para uma área de trabalho isolada, instale `sway` ou `Xvfb`. Para a área de trabalho do usuário que fez login, você precisa de uma sessão X11 e do Pango com o Cairo para desenhar o indicador de controle. Para detectar o [atalho de parada](/docs/getting-started/operating-system-permissions/#linux), o LeapMux precisa de permissão para ler um teclado. O LeapMux Computer Use precisa da versão 2.39 ou posterior da glibc, como no Ubuntu 24.04 e no Debian 13.

O LeapMux nunca instala um serviço com mais privilégios e nunca muda para a sessão de outro usuário.

Um Worker que o LeapMux inicia por SSH recebe apenas o programa `leapmux`. Para usar o Computer Use em um Mac sem o LeapMux Desktop, instale o [pacote completo do comando](/docs/getting-started/installation/#install-the-leapmux-command) e rode o Worker desse pacote. No Linux, instale o pacote nessa máquina e rode o seguinte comando.

```bash
leapmux daemon worker computer install --source ~/.local/bin/leapmux-computer-use
```

### Permissões para macOS {#permissions-for-macos}

Siga as [etapas do macOS](/docs/getting-started/operating-system-permissions/#computer-use) para o **LeapMux Computer Use**. Depois, com o Worker em execução, rode `leapmux daemon worker computer check`.

### Programas para Linux {#programs-for-linux}

Cada um destes programas adiciona uma função. O restante da aba de Computer também funciona sem ele.

| Programa | Área de trabalho | Função |
| --- | --- | --- |
| `wmctrl` | X11 e `Xvfb` | Move, redimensiona, foca e fecha janelas |
| `xclip` | X11 e `Xvfb` | Usa a área de transferência |
| `parec` | X11 | Reproduz o som da área de trabalho |
| `wl-copy`, `wl-paste` | `sway` | Usa a área de transferência |
| `Xwayland` | `sway` | Roda aplicativos X11 |
| `gtk-launch` | Todas as áreas de trabalho | Abre um aplicativo instalado |
| `dbus-daemon` e o pacote `at-spi2-core` | `sway` e `Xvfb` | Lê os botões e os campos dos aplicativos |

Não é possível iniciar um snap em uma área de trabalho virtual. No Ubuntu, o Firefox e o Chromium são snaps; por isso, instale outro pacote de navegador para uma área de trabalho virtual, como o Google Chrome.

Em uma área de trabalho física, inicie os aplicativos Qt com a variável `QT_LINUX_ACCESSIBILITY_ALWAYS_ON=1`. Sem ela, os agentes podem ler os botões e os campos desses aplicativos apenas enquanto um leitor de tela está em execução.

## Ativar o Computer Use {#turn-computer-use-on}

O Computer Use tem dois modos. No modo `observe`, você e seus agentes podem ver a área de trabalho, fazer capturas de tela e ler o texto dela. No modo `control`, você e seus agentes também podem usar o mouse e o teclado.

{{< callout type="warning" >}}
**O modo `control` entrega a área de trabalho aos seus agentes.** Um agente que está no controle pode usar todos os aplicativos abertos com os logins que você fez neles. Também pode responder às solicitações de senha e de administrador do sistema. Quando sabe a sua senha, o agente pode desbloquear a tela. Ative esse modo apenas em uma máquina na qual você aceita isso.
{{< /callout >}}

No launcher ou na aba de Computer, revise o comando. Clique em **Run in Terminal** para rodar o comando nesse Worker, ou clique em **Copy** para rodá-lo por conta própria. O terminal abre em uma janela flutuante ao lado da página, e a página repete a verificação automaticamente quando o comando termina. No celular, o terminal abre no mesmo tile.

Para escolher o modo em um shell na máquina do Worker, rode um destes comandos.

```bash
# Ver e controlar a área de trabalho
leapmux daemon worker computer enable --mode control

# Ou apenas vê-la, fazer capturas de tela e ler o texto dela
leapmux daemon worker computer enable --mode observe
```

O comando altera a política do Worker que roda nesta máquina e mostra o diretório de dados desse Worker. Se mais de um Worker estiver rodando, o comando não altera nada e lista todos. Rode-o novamente com o `--data-dir` do Worker desejado.

Adicione `--data-dir` a cada comando `leapmux daemon worker computer` desta página, para um Worker parado que tem o próprio diretório de dados ou para um Worker que roda com outro `XDG_STATE_HOME`. Sem essa opção, o comando pode alterar outro Worker.

Verifique a política, o aplicativo auxiliar e o que falta:

```bash
leapmux daemon worker computer check
```

Se o Worker estiver em execução, esse comando mostra o que o Worker informa. Caso contrário, ele mostra o que um Worker iniciado a partir deste shell encontraria. Um Worker iniciado de outra forma pode ter outro resultado.

A partir de qualquer máquina, verifique as permissões e os codificadores de vídeo dos seus Workers online:

```bash
leapmux doctor --computer
```

Agora você pode [abrir uma aba de Computer](/docs/workspace/computer/#open-a-computer-tab). Quando ainda falta algo, a aba mostra o que é:

{{< screenshot src="computer-setup-card" alt="Cartão macOS Computer Use setup em uma aba de Computer. O LeapMux Computer Use está instalado e em execução, e tem a permissão para gravar a tela. A permissão para controlar todos os aplicativos tem um X, e o texto abaixo dela mostra as etapas." caption="Corrija o problema de cada linha que tem um X e clique em Check Again." >}}

## Desativar o Computer Use {#turn-computer-use-off}

Este comando desativa o Computer Use em todos os Workers que encontra nesta máquina e encerra as sessões imediatamente:

```bash
leapmux daemon worker computer disable
```

Com `--data-dir`, o comando altera apenas o Worker desse diretório de dados.

No macOS, desativar o Computer Use mantém a cópia do LeapMux Computer Use no diretório de dados do Worker. As permissões também permanecem nos Ajustes do Sistema (System Settings). Para revogar o acesso, desative as permissões ali.

Quando um Worker não aceita a alteração, ou quando o comando não consegue descobrir quais Workers estão em execução, o comando ainda altera os outros Workers. Em seguida, ele mostra cada problema e termina com o código de saída `1`. Nesse caso, o Computer Use ainda pode estar ativado. Reinicie o Worker em que a alteração falhou. Para um Worker que não aparece na saída do comando, rode o comando novamente com o `--data-dir` desse Worker.

## Vídeo em um Worker Linux {#video-on-a-linux-worker}

O LeapMux usa o codificador por hardware da máquina (VA-API ou NVENC). Quando a máquina não tem nenhum, o Worker baixa uma versão fixa da biblioteca OpenH264 da Cisco. Para continuar com JPEG, proíba o download:

```bash
leapmux daemon worker computer enable --allow-openh264-download=false
```

Para permitir o download novamente, use `--allow-openh264-download=true`. Sem `--mode`, o comando mantém o modo que você escolheu antes.

## Páginas relacionadas {#related}

- [Abas de Computer](/docs/workspace/computer/): abra a área de trabalho, compartilhe o controle e grave.
- [Suas máquinas (Workers)](/docs/machines/workers/): adicione outra máquina.

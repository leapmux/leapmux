---
title: "Início rápido"
description: "Instale o LeapMux e rode dois agentes lado a lado, cada um na própria worktree, em cerca de cinco minutos. Depois, revise uma alteração e conclua o trabalho."
type: docs
weight: 2
source_blob: 28be10180eb182b6663e308e8285a739b4351072
---

Em cerca de cinco minutos, você instala o LeapMux e roda dois agentes de programação lado a lado em um mesmo repositório. Depois, você revisa uma alteração e conclui o trabalho. Cada agente trabalha na própria pasta e no próprio branch, portanto um não sobrescreve os arquivos do outro.

## Antes de começar {#before-you-begin}

Você precisa de:

- **Um computador compatível:** um Mac com Apple silicon, um PC com Windows (x64) ou um computador com Linux (x64 ou ARM64).
- **Um agente de programação que funcione no seu terminal:** Abra uma nova janela de terminal e rode o comando do seu agente, como `claude --version` ou `codex --version`. Faça login no agente ali, porque o LeapMux usa esse login e a sua assinatura. No Windows, use o PowerShell para essa verificação. O LeapMux não encontra um agente que você instalou apenas no WSL. Consulte os [agentes compatíveis](/agents/).
- **Um repositório Git:** Ele precisa estar neste computador e ter pelo menos um commit.

## Rodar dois agentes {#run-two-agents}

{{% steps %}}

### Instalar e abrir o LeapMux {#install-and-open-leapmux}

Escolha a aba do seu sistema operacional. Para usar um navegador web em vez do aplicativo para desktop, escolha a última aba.

Ao ser aberto, o LeapMux Desktop mostra uma tela inicial. Mantenha **Solo** selecionado nela. Essa opção roda tudo neste computador e não precisa de conta.

{{< screenshot src="launcher-view" alt="Primeira tela do LeapMux com os cartões Solo e Distributed e o botão Connect. O cartão Solo está selecionado." caption="A tela inicial do LeapMux Desktop." >}}

{{< tabs >}}
{{< tab name="macOS" selected=true >}}
1. [Baixe o LeapMux para macOS](/download/#macos), abra o arquivo `.dmg` e arraste **LeapMux Desktop** para a pasta Aplicativos (Applications). Se você usa o Homebrew, rode este comando em vez de baixar o arquivo:

   {{< install-command kind="homebrew-desktop" >}}

2. Abra o **LeapMux Desktop**. Na primeira vez, a tela inicial também mostra o cartão **Full Disk Access required** (é necessário o Acesso Total ao Disco). O LeapMux precisa dessa permissão para ler as pastas da sua pasta pessoal.
3. Clique em **Open System Settings** e ative **LeapMux Desktop** na lista. Em seguida, o LeapMux é reiniciado automaticamente.
4. Clique em **Connect**.
{{< /tab >}}

{{< tab name="Windows" >}}
1. [Baixe o LeapMux para Windows](/download/#windows) e rode o arquivo `.msi`. Ele não precisa de direitos de administrador.
2. O instalador não tem assinatura de código. Se o Windows alertar sobre um fornecedor desconhecido, você pode [verificar o arquivo](/docs/getting-started/installation/#install-leapmux-desktop). Depois, clique em “Mais informações” (More info) e em “Executar assim mesmo” (Run anyway).
3. Abra o **LeapMux Desktop** pelo menu Iniciar (Start) e clique em **Connect**.
{{< /tab >}}

{{< tab name="Linux" >}}
1. No Debian ou no Ubuntu, [baixe o pacote `.deb`](/download/#linux). Para outra distribuição, use o [AppImage](/docs/getting-started/installation/#install-leapmux-desktop).
2. Na pasta do download, instale o pacote:

   ```sh
   sudo apt install ./leapmux-desktop_*.deb
   ```

3. Abra o **LeapMux Desktop** pelo menu do seu ambiente de desktop e clique em **Connect**.
{{< /tab >}}

{{< tab name="Navegador web" >}}
1. No macOS ou no Linux, instale o comando `leapmux`. Para o Windows, use o [arquivo compactado](/download/#install-from-an-archive).

   {{< install-command kind="install-script" >}}

2. Inicie o LeapMux:

   ```sh
   leapmux up
   ```

   Se o seu terminal não encontrar o `leapmux`, rode `~/.local/bin/leapmux up`.

3. O comando pergunta quando o LeapMux deve ser iniciado automaticamente. Pressione Enter para aceitar a resposta sugerida: quando você fizer login ou, em um servidor Linux sem ambiente de desktop, quando o computador for iniciado.
4. Em `Apply this configuration? [y/N]`, digite `y`. Se você pressionar apenas Enter, o LeapMux não será iniciado. No Windows, o LeapMux também pede a senha da sua conta do Windows.
5. Quando o comando exibir `Solo started.`, abra `http://127.0.0.1:4327` no seu navegador.
6. Digite duas vezes uma nova senha para a conta `solo` e clique em **Set Password**.

Em um servidor, o `sudo` pode pedir a sua senha na etapa 4. Antes da etapa 5, rode `ssh -L 4327:127.0.0.1:4327 <user>@<server>` no seu próprio computador e mantenha esse terminal aberto. Depois, abra o endereço no seu próprio navegador.
{{< /tab >}}
{{< /tabs >}}

Agora você vê o título **Start Working** com um formulário abaixo dele. A documentação chama esse formulário de launcher.

### Iniciar o primeiro agente {#start-the-first-agent}

No formulário, mantenha **Agent** selecionado. A linha acima da caixa de mensagem indica onde o agente trabalha. A linha abaixo dela indica qual agente você usa.

{{< screenshot src="quick-start-launcher" alt="Formulário com o título Start Working: o repositório payments-api está selecionado, o botão do branch mostra Create New Worktree, o nome do branch é explore, e a caixa de mensagem contém a mensagem para o agente" caption="O formulário antes de você clicar em **Send**." >}}

1. Clique no botão de pasta acima da caixa de mensagem. Ele mostra o nome da sua pasta pessoal.
2. Clique na sua pasta pessoal para abri-la e continue até o seu repositório. Você também pode digitar o caminho na caixa acima da lista. Depois, clique em **Use Folder**. Aparece um botão de branch, como `main · Use Current State`.
3. Clique no botão do branch e selecione **Create New Worktree**.
4. Em **Branch name**, substitua o nome sugerido por `explore`.
5. Verifique o agente abaixo da caixa de mensagem. Para usar outro agente ou modelo, clique no nome dele.
6. Digite esta mensagem e clique em **Send**:

   ```text
   Read this repository, and tell me in five sentences what it does. Do not change any file.
   ```

Um chat é aberto, e o agente começa a ler arquivos. A barra lateral esquerda mostra um novo workspace, que contém as suas abas. O título dele é o início da sua mensagem. O LeapMux escolhe o nome do agente, como `Agent Gabe`.

Uma worktree é uma segunda pasta do mesmo repositório, com um branch próprio. O LeapMux a cria ao lado do seu repositório, em `<repository>-worktrees/explore`.

Duas coisas podem pedir a sua resposta:

- **Uma solicitação de aprovação acima da caixa de mensagem:** Um agente pode perguntar antes de rodar um comando ou alterar um arquivo. Clique em **Allow** ou em **Deny**. Consulte [Permissões e aprovações](/docs/agents/permissions/).
- **Uma barra na parte superior do LeapMux Desktop:** Ela oferece ferramentas para uso fora do LeapMux. Clique em **Not Now**. Você pode [configurá-las depois](/docs/cli/developer-tools/).

### Iniciar o segundo agente {#start-the-second-agent}

1. Na barra de abas acima do chat, clique em **New Agent** (o ícone com as estrelas). O formulário é aberto novamente com o mesmo repositório.
2. Clique no botão do branch e selecione **Create New Worktree**.
3. Em **Branch name**, substitua o nome sugerido por `readme-fix`.
4. Digite esta mensagem e clique em **Send**:

   ```text
   Improve one unclear sentence in the README file. Do not change any other file, and do not commit.
   ```

A barra de abas agora contém duas abas. Os dois agentes trabalham ao mesmo tempo.

### Mostrar os dois agentes lado a lado {#show-both-agents-side-by-side}

1. Na extremidade direita da barra de abas, clique em **Split Vertically** (o ícone com duas colunas). Um tile novo e vazio é aberto à direita. Um tile é uma área da janela com a própria barra de abas.
2. Arraste a aba do segundo agente para a barra de abas do novo tile.

{{< screenshot src="quick-start-split" alt="Janela do LeapMux com dois tiles: o primeiro agente descreve o repositório à esquerda, e o segundo agente mostra a alteração dele no arquivo README à direita" caption="Dois agentes trabalham em um mesmo repositório, cada um com tile, pasta e branch próprios." >}}

A caixa de mensagem na parte inferior da janela pertence ao último chat em que você clicou. A documentação chama essa caixa de mensagem de composer.

### Revisar a alteração {#review-the-change}

1. Aguarde até que a linha “Turn ended” (turno encerrado) apareça abaixo da resposta do segundo agente e clique no chat dele.
2. Na barra lateral direita, em **Files**, selecione **Changed**. A lista mostra os arquivos que diferem do último commit desta worktree.
3. Clique no arquivo README. Ele é aberto em uma nova aba, que cobre o chat e mostra o texto antigo e o novo.

Se quiser uma correção, clique na aba do agente para ver o chat novamente e envie uma mensagem. Você também pode [enviar linhas do diff com uma observação](/docs/guides/review-a-change/).

### Concluir o trabalho {#finish-the-work}

1. Volte à aba do segundo agente e envie esta mensagem:

   ```text
   Commit your change with a clear message.
   ```

2. Quando “Turn ended” aparecer novamente, feche a aba do arquivo README e, depois, a aba do agente. A caixa de diálogo **Close Last Tab** é aberta, porque nenhuma outra aba usa esta worktree.
3. Se a caixa de diálogo mostrar **Push**, clique nesse botão para enviar o branch ao `origin`. A caixa de diálogo permanece aberta.
4. Clique em um destes botões e clique nele novamente para confirmar:
   - **Close Anyway** mantém a pasta e o branch no seu disco.
   - **Delete Worktree** exclui a pasta e o branch. Se você não mesclou o branch nem fez push dele, perde os commits.
5. Feche a aba do primeiro agente. Esse agente não alterou nada, portanto clique em **Delete Worktree** e confirme.

O LeapMux não tem um botão para criar um pull request. Peça ao agente que abra um antes de você fechar a aba dele.

### Manter os agentes em execução {#keep-the-agents-running}

Os agentes trabalham apenas enquanto o LeapMux está em execução e o computador não está suspenso.

- **No LeapMux Desktop:** O LeapMux é encerrado quando você fecha a janela dele, e seus agentes param. Para mantê-los em execução, clique no botão **Menu**, no canto superior esquerdo, e abra **Preferences → Desktop**. Ative **Menu bar icon** no macOS, ou **Tray icon** no Windows e no Linux.
- **Em um navegador web:** Você pode fechar o navegador, e seus agentes continuam em execução. Se você escolheu iniciar o LeapMux ao fazer login, ele para quando você faz logout do computador.

Quando você inicia o LeapMux novamente, suas abas e conversas reaparecem. A página [O que para e o que continua em execução](/docs/machines/keep-agents-running/) lista todos os casos.

{{% /steps %}}

## Se algo der errado {#if-something-goes-wrong}

- **Seu agente não aparece, ou você vê “No agents available” (nenhum agente disponível):** Verifique se o comando do agente funciona em uma nova janela de terminal. Depois, abra o menu de agentes abaixo da caixa de mensagem e clique no botão de atualização, na parte superior da lista. A página [Resolver problemas de agentes e terminais](/docs/troubleshooting/agents-and-terminals/) traz mais verificações.
- **O botão do branch não aparece:** A pasta que você selecionou não é a pasta raiz de um repositório Git. Selecione a pasta que contém `.git`.
- **Em um Mac, você não consegue clicar em Connect:** O LeapMux ainda não tem o Acesso Total ao Disco. Refaça a etapa 3 da aba do macOS.
- **Um agente não consegue compilar ou testar o seu projeto:** Uma nova worktree contém apenas os arquivos do seu último commit, portanto não tem a pasta `node_modules` nem o arquivo `.env`. A seção [Preparar uma nova worktree](/docs/workspace/worktrees-and-branches/#prepare-a-new-worktree) mostra uma mensagem que pede ao agente que os adicione.

## Próximos passos {#next-steps}

- [Rodar agentes em paralelo](/docs/guides/parallel-agents/): dê uma tarefa maior a vários agentes.
- [Revisar uma alteração e enviar comentários](/docs/guides/review-a-change/): cite linhas de um diff para o agente e faça push do resultado.
- [Como o LeapMux funciona](/docs/getting-started/how-it-works/): conheça os poucos termos que o restante da documentação usa.
- [Escolher um tipo de instalação](/docs/getting-started/choose-a-setup/): adicione outra máquina, um celular ou uma equipe.

---
title: "Abas de Computer"
description: "Transmita a área de trabalho da máquina de um Worker ao lado dos agentes, compartilhe o controle com um deles, digite segredos em privado e aponte elementos."
type: docs
weight: 11
source_blob: e96e55118366ea459656a880a4afc002bd928a69
---

Uma aba de Computer (**Computer tab**) mostra a área de trabalho da máquina de um Worker ao lado dos seus agentes. Você e um agente a compartilham: um lado controla a área de trabalho enquanto o outro acompanha.

{{< screenshot src="computer-agent-control" alt="Aba de Computer com uma área de trabalho em que um aplicativo mostra faturas. A linha acima da área de trabalho informa qual agente controla este computador, ao lado do botão Take Control. O cursor do agente está sobre o botão Export CSV do aplicativo." caption="Um agente trabalha na área de trabalho. Você acompanha até assumir o controle." >}}

O Computer Use vem desativado por padrão em todos os Workers. Para ativá-lo, primeiro [configure a máquina do Worker](/docs/workspace/computer-setup/).

## Abrir uma aba de Computer {#open-a-computer-tab}

1. Clique em **New Computer** na [barra de abas](/docs/workspace/open-a-tab/) ou pressione `⇧⌘U` / `Ctrl+Shift+U`.
2. Escolha o Worker (**Host Worker**) e o modo de sessão (**Session mode**) e clique em **Open Computer**.

| Modo de sessão | O que mostra | Onde funciona |
| --- | --- | --- |
| **Physical** | A área de trabalho do usuário que fez login. Um Worker pode ter apenas uma aba desse tipo por vez. | macOS, Windows e Linux com X11, mas não com Wayland |
| **Virtual** | Uma área de trabalho isolada sem tela | Apenas no Linux, onde é o padrão |

Antes de abrir a área de trabalho física, feche tudo o que um agente ou outro observador da aba não deve ver. A seção [Proteger os seus segredos](#protect-your-secrets) informa o que eles podem ver.

Uma área de trabalho virtual começa vazia, e os aplicativos dela têm as próprias configurações, sem os logins que você fez. Um agente inicia os programas nela.

## Compartilhar o controle e devolvê-lo {#share-control-and-hand-it-back}

A linha acima da área de trabalho mostra quem está no controle.

| A linha informa | O que você pode fazer |
| --- | --- |
| **An agent controls this computer.** | Acompanhar |
| **You control this computer. Agents wait.** | Usar a área de trabalho. Um agente não pode agir, mas ainda pode ler a tela. |
| **Local user controls this computer. Remote actions are paused.** | Acompanhar, assumir o controle ou passá-lo a um agente. |
| **Nobody controls this virtual desktop. The agent can start at any time.** | Acompanhar ou assumir o controle. |

Em uma aba nova, o usuário local, a pessoa diante da máquina do Worker, controla uma área de trabalho física. Ninguém está diante de uma área de trabalho virtual, portanto um agente trabalha nela sem nenhum clique seu.

- **Take Control** funciona imediatamente, mesmo enquanto um agente age.
- **Resume Agent** passa o controle ao agente em **To:**. Em uma área de trabalho virtual, o agente precisa desse clique apenas depois de pedir a sua ajuda.
- **Hand Back** passa o controle ao agente em **To:**. Quando você não escolheu nenhum, o usuário local fica no controle de uma área de trabalho física, e ninguém fica no controle de uma área de trabalho virtual.

{{< screenshot src="computer-user-control" alt="Linha acima da área de trabalho com o texto “You control this computer. Agents wait.” ao lado dos botões Private Entry e Hand Back." caption="Depois que você assume o controle, a linha oferece Private Entry e Hand Back." >}}

Um agente que não envia nenhuma solicitação por 5 minutos perde o controle. Em uma área de trabalho física, clique em **Resume Agent** para devolver o controle ao agente. Em uma área de trabalho virtual, o agente assume o controle novamente na próxima ação dele. Quando você fecha a sua visualização enquanto está no controle, você perde o controle após 5 minutos. Com isso, em uma área de trabalho virtual, o agente pode agir novamente.

Quando você escolhe outro agente em **To:**, o agente anterior perde o controle imediatamente, e a imagem continua. Em uma área de trabalho física, clique em **Resume Agent** para que o novo agente comece. Em uma área de trabalho virtual, o novo agente pode começar sem nenhum clique seu.

Enquanto você está no controle, está no Private Entry ou grava, nenhum agente pode fechar a aba nem escolher outro agente para ela. Isso também vale para um comando `leapmux` em uma aba de terminal do LeapMux.

Todas as visualizações de uma aba mostram a mesma tela. Enquanto você está no controle, apenas a visualização em que você assumiu o controle pode selecionar a tela.

### Usar a área de trabalho {#use-the-desktop}

Primeiro, clique em **Take Control**.

- **Tela sensível ao toque:** Toque para clicar e deslize para rolar. Quando o botão **1:1** mostra a área de trabalho no tamanho real, mova a imagem com dois dedos. Com um dedo, não é possível arrastar nem clicar com o botão direito.
- **Atalhos do LeapMux:** Permanecem no LeapMux. Para enviá-los à área de trabalho, escolha **Send LeapMux Shortcuts to Desktop** no menu **More Computer Options**. Os atalhos do seu sistema e do seu navegador, como `Ctrl+W`, sempre permanecem na máquina que você usa.
- **Option em um Mac:** `⌥` com uma letra digita o caractere do seu próprio teclado, como `€`. Por isso, a partir de um Mac, você não pode enviar um atalho formado apenas por `Alt` e uma letra.
- **Programas com direitos de administrador no Windows:** O Windows recusa as entradas do LeapMux em um programa desse tipo. O usuário local precisa usar esse programa na própria máquina.

## Parar o controle na máquina {#stop-control-at-the-machine}

Uma pessoa diante da máquina do Worker pode encerrar o controle da área de trabalho física com o atalho de parada: `⌃⌥Esc` no macOS e `Ctrl+Alt+Esc` no Windows e no Linux. Nem um agente nem um observador pode pressioná-lo remotamente. O mouse e as outras teclas da máquina não param o controle.

Uma borda verde-azulada indica a tela que você ou um agente controla. O rótulo na parte superior mostra quem está no controle e qual atalho encerra o controle. Durante o Private Entry, a borda e o ponto ficam na cor âmbar.

No Linux, o indicador aparece nas capturas de tela e nas gravações da área de trabalho física. Quando você clica no indicador, o aplicativo que está por baixo recebe o clique.

{{< callout type="warning" >}}
**O atalho de parada não funciona em todas as situações.** No macOS, ele não tem efeito enquanto um campo de senha está em foco. Primeiro, clique fora do campo. No Windows, o atalho pode não ter efeito enquanto um programa com direitos de administrador está em foco. Para parar o controle em qualquer situação, rode `leapmux daemon worker computer disable` na máquina.
{{< /callout >}}

## Quando o LeapMux pausa a sessão {#when-leapmux-pauses-the-session}

O LeapMux pausa a sessão nestes casos:

- O usuário local pressiona o atalho de parada.
- O usuário que fez login faz logout, ou a máquina muda para a sessão de outro usuário.
- A tela que a aba mostra é desconectada, ou o tamanho ou a posição dela muda. No Windows e no Linux, uma mudança em qualquer tela pausa a sessão.
- Em um Mac, alguém encerra a captura da tela pela barra de menus.
- No Linux, o LeapMux não consegue mais ler nenhum teclado, portanto não consegue detectar o atalho de parada.
- O LeapMux Computer Use é encerrado ou perde a conexão com o Worker.

Uma pausa tira o controle de você ou do agente e solta todas as teclas e os botões do mouse que estão pressionados. A pausa também encerra o som e a gravação, e nenhuma visualização continua mostrando a área de trabalho.

A aba mostra o motivo. Depois de uma pausa, o LeapMux nunca continua sozinho:

1. Conclua a etapa na máquina, como fazer login novamente.
2. Clique em **Hand Back / Resume**. Depois de uma pausa, uma área de trabalho virtual também precisa desse clique. Com isso, o controle fica com o mesmo lado que após um clique em **Hand Back**. No modo `observe`, o botão é **Resume Viewing**.

### Quando o sistema não fornece nenhuma imagem por um tempo {#when-the-system-gives-no-picture-for-a-time}

Uma tela de bloqueio e uma solicitação do sistema não pausam a sessão. O lado que está no controle pode usá-las como qualquer outra janela. Mas o próprio sistema pode retirar a imagem ou recusar as entradas:

- **Windows:** O Windows mostra a tela separada dele para uma permissão ou para o bloqueio.
- **macOS:** A tela entra em repouso, o macOS não fornece nenhuma imagem da tela de bloqueio dele ou o LeapMux Computer Use perdeu a permissão para controlar todos os aplicativos.
- **Linux:** A tela de bloqueio da máquina roda em outro console.

Nesse caso, a aba mostra o motivo sobre a última imagem, e a sessão continua sozinha quando o sistema permite. O mesmo lado permanece no controle. Até a sessão continuar, uma gravação mostra a última imagem.

Enquanto alguém acompanha remotamente a sua área de trabalho física, ou a grava, a sua tela permanece ligada e o seu computador não é bloqueado automaticamente. Isso vale para o macOS, o GNOME e o KDE. Bloqueie o computador por conta própria quando se afastar dele ou feche a visualização.

## Proteger os seus segredos {#protect-your-secrets}

**O LeapMux não oculta nenhum aplicativo.** Um agente, um observador e uma gravação veem tudo o que está na área de trabalho, inclusive um gerenciador de senhas aberto. Um agente que está no controle também pode clicar e digitar no gerenciador de senhas.

- **Feche ou bloqueie o seu gerenciador de senhas** antes de compartilhar a área de trabalho.
- **Os agentes não podem ler o valor de um campo de senha.** Quando o aplicativo mostra a senha na tela, os agentes podem vê-la.
- **O LeapMux não lê uma senha copiada** quando o aplicativo a marcou como privada na área de transferência. Sem essa marca, um agente pode lê-la.

### Private Entry {#private-entry}

Use o Private Entry para digitar um segredo por conta própria. Durante esse tempo, apenas a sua visualização mostra a área de trabalho, e nenhum agente pode ler a tela nem agir.

{{< callout type="warning" >}}
**O Private Entry não cobre a tela da máquina do Worker.** Uma pessoa diante dela continua vendo a área de trabalho. Depois que você sai, os outros observadores e os agentes também voltam a ver a área de trabalho. Antes de sair, feche tudo o que eles não devem ver.
{{< /callout >}}

1. Clique em **Take Control** e, em seguida, em **Private Entry**. O som e a gravação param.
2. Digite o segredo.
3. Clique em **Exit Private Entry**. Você mantém o controle até clicar em **Hand Back**. Para gravar novamente, inicie uma nova gravação.

O Private Entry também termina quando a sua visualização perde a conexão. Nesse caso, você perde o controle.

## Perguntar sobre um elemento {#ask-about-an-element}

1. Clique em **Point & Ask** (uma mira) na barra de ferramentas ou pressione `⇧⌘E` / `Ctrl+Shift+E`.
2. Clique em um elemento ou arraste sobre uma região. Para cancelar, pressione `Esc`.
3. Escreva uma observação. Para enviar a seleção ao agente, escolha o agente em **To:** e clique em **Send**. Para fazer uma pergunta em privado ao lado da seleção, clique em **Ask in Side Chat…**.

Um [chat paralelo](/docs/agents/side-chats/) recebe a sua observação e o texto da seleção. Ele não recebe nenhuma imagem e não pode controlar a área de trabalho, fazer uma captura de tela nem gravar a área de trabalho. Quando você arrasta o cursor sobre uma região, o LeapMux Computer Use lê o texto da imagem selecionada na máquina do Worker. Ele não salva a imagem para o chat paralelo. Se o LeapMux Computer Use não encontrar texto ou não conseguir ler a imagem, selecione outra região.

{{< screenshot src="computer-pick-popover" alt="Caixa abaixo do botão Export CSV selecionado. Ela mostra a função e o nome do botão, o aplicativo, uma imagem do botão, uma observação, o menu To e o botão Send." caption="A caixa mostra o elemento e a imagem dele. O agente os recebe com a sua observação." >}}

Para guardar a imagem do elemento como um [artefato](/docs/workspace/artifacts/), clique em **Save Crop as Artifact**.

## Gravar e revisar {#record-and-review}

- **Save Screenshot as Artifact** guarda uma única imagem da área de trabalho.
- **Start Recording** grava a área de trabalho sem som até você clicar em **Stop Recording**, até a sessão ser pausada ou até o Private Entry começar. Quando você seleciona outra tela, a gravação mantém o tamanho da primeira imagem dela, com faixas pretas.
- **Activity & Recordings** reproduz as gravações e salva uma imagem ou um clipe como artefato. Durante a reprodução, um anel marca cada clique de um agente, e uma caixa marca a área que mudou.

{{< screenshot src="computer-recording-player" alt="Player com uma gravação. Um anel marca um clique no botão Export CSV, e uma caixa marca a área que mudou. A lista Action timeline, ao lado da imagem, mostra o momento do clique." caption="Clique em uma ação da lista para ir ao momento em que a ação ocorreu." >}}

Por 90 dias, **Activity & Recordings** também lista quem esteve no controle, cada ação de um agente, cada pausa e cada alteração da política. Essa lista nunca contém o texto que alguém digitou.

As gravações das abas de Computer e das abas de navegador compartilham 500 MB em cada máquina. Quando o espaço acaba, o LeapMux exclui gravações antigas, começando pelas dos agentes. Quando você fecha a aba de Computer, o LeapMux exclui as gravações dela. Os artefatos permanecem.

## Deixar um agente usar a área de trabalho {#let-an-agent-use-the-desktop}

1. Peça ao agente que abra uma aba de Computer ou escolha o agente em **To:** em uma aba que você abriu.
2. Em uma área de trabalho física, clique em **Resume Agent**.
3. O agente pode pedir a sua ajuda, por exemplo com um login. Nesse caso, a aba mostra o pedido do agente, e você recebe uma notificação no LeapMux e nos canais de mensagens que conectou. Clique em **Take Control**, execute a etapa e clique em **Hand Back**.

{{< callout type="warning" >}}
**Enquanto você está no controle, um agente ainda pode ver a tela.** O agente vê o seu nome de usuário, um código de uso único e as páginas depois do login, mas não o valor de um campo de senha. Inicie o [Private Entry](#private-entry) antes de uma etapa desse tipo.
{{< /callout >}}

Um agente usa os comandos de [`leapmux computer`](/docs/reference/commands/computer/). Em uma área de trabalho Linux, ele pode iniciar qualquer programa da máquina do Worker com os seus direitos, e a permissão `computer:write` autoriza isso.

Os agentes leem os nomes dos botões e dos campos, o que é mais rápido e mais exato do que uma imagem. No Linux, alguns aplicativos, como o Firefox, mostram esses nomes apenas quando um agente os inicia com `leapmux computer app open`. Para ver a lista, rode `leapmux guide computer`.

Quando você já souber quais são as próximas etapas, rode os comandos em lote. Por exemplo, se um formulário tiver um campo com o rótulo Parcel e um botão Submit, rode este comando em um shell Unix.

```sh
printf '%s\n' 'fill --name Parcel "Blue crate"' 'click --name Submit --role button --diff' | leapmux computer run
```

Cada linha busca o rótulo indicado nela. Uma correspondência exata tem prioridade sobre uma correspondência parcial. Se vários controles corresponderem à busca, o LeapMux para a execução do lote e lista as referências dos controles. Use uma referência para selecionar um deles. Um diff lista os controles que apareceram, desapareceram ou mudaram.

- Para verificar se os Ajustes do Sistema (System Settings) receberão o que você digitar, use `leapmux computer wait --app "System Settings" --focused`. Sem `--focused`, basta que uma janela do aplicativo esteja visível, mesmo em segundo plano.
- Para buscar um rótulo ou valor e ver o elemento pai e a posição do controle, use `leapmux computer find Parcel --wait 5s --context`. Para ler o valor do controle encontrado, use `leapmux computer read e5 --value`. Substitua `e5` pela referência que a busca retornou.
- Para ver os controles interativos comuns, use `leapmux computer snapshot -i`. Para limitar o resultado a um ramo da árvore de controles, adicione `--within e5`. Para controles personalizados, use um snapshot completo.
- Para incluir controles fora da área visível, adicione `--offscreen` a `find`. Uma ação com uma referência marcada como `offscreen` pede ao aplicativo que role até o controle. Alguns aplicativos criam os controles apenas quando eles ficam visíveis.
- Arraste de uma referência a outra ou de uma posição a outra. Você também pode indicar um rótulo para a origem e outro para o destino, como em `leapmux computer drag --from-name Amber --to-name Sent`.
- Para ler o texto de uma região retangular, use `leapmux computer ocr --region 100,150,720,400 --plain`. Os números indicam a borda esquerda, a borda superior, a largura e a altura da região, em coordenadas da área de trabalho. Para manter as referências e as coordenadas da área de trabalho, omita `--plain`.

O comando `fill` retorna `confirmed` apenas quando o LeapMux lê o texto solicitado no campo de destino. Uma mudança na imagem não basta para confirmar a entrada. O LeapMux nunca lê o conteúdo de um campo de senha.

Para valores no formato ISO, como `2027-01-15`, `2027-01`, `14:30` ou `2027-01-15T14:30`, o comando `fill` faz uma verificação antes de digitar. Ele compara o navegador e a ordem dos componentes do campo que a interface de acessibilidade informa com os dados da tabela abaixo. Na tabela, Y indica o ano, M o mês, D o dia, h a hora, m o minuto e P o período (AM/PM). Depois de digitar, o comando lê o resultado completo.

| Sistema e navegador | Data | Mês | Hora | Data e hora locais | Formato do campo de texto |
|---|---|---|---|---|---|
| Safari no macOS | MDY, DMY, YMD | — | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Chrome no macOS | MDY, DMY, YMD | MY, YM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Edge no Windows | MDY, DMY, YMD | MY, YM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Chrome no Linux | MDY, DMY, YMD | MY, YM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Firefox (snap) no Linux | MDY, DMY, YMD | YYYY-MM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |

Quando um aplicativo não tem esses nomes, um agente pode reconhecer o texto na imagem. O LeapMux Computer Use faz isso na máquina do Worker, portanto a imagem nunca sai da máquina para essa finalidade.

## Páginas relacionadas {#related}

- [Configurar o Computer Use](/docs/workspace/computer-setup/): prepare uma máquina e ative ou desative o Computer Use.
- [Abas de navegador](/docs/workspace/browser/): compartilhe uma página da web em vez de uma área de trabalho.

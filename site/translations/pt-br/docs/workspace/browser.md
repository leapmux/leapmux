---
title: "Abas de navegador"
description: "Abra uma página da web interativa ao lado dos seus agentes, use-a ou veja um agente usá-la, pergunte sobre um elemento e faça login quando um agente precisar."
type: docs
weight: 10
source_blob: 3309393a318b16b62bbccb1747304fd614d5d952
---

Uma **aba de navegador** mostra uma página da web interativa ao lado dos seus agentes. Você e seus agentes compartilham a página: um lado a controla, e o outro acompanha. O navegador roda na máquina do seu agente, portanto `localhost` é essa máquina. O servidor de desenvolvimento de um agente abre sem um túnel, mesmo em uma máquina remota.

Esta página mostra como você usa o navegador na tela. Os agentes usam comandos, explicados na página [Permitir que um agente use o navegador](/docs/cli/agent-browser/). Para escolher ou restringir o navegador de uma máquina, consulte [Navegador em um Worker](/docs/self-hosting/worker-browser/).

## Abrir uma página {#open-a-page}

1. Selecione a aba do agente cuja página você quer ver. A nova aba de navegador usa a mesma máquina e a mesma pasta.
2. Clique em **New Browser** (um globo) na [barra de abas](/docs/workspace/open-a-tab/) ou pressione `⇧⌘B` / `Ctrl+Shift+B`.
3. Digite um endereço em **URL**, como `localhost:5173`.
4. Clique em **Open**.

A página aparece na aba. Uma linha acima dela informa **You control this browser. Agents wait.** (você controla este navegador, e os agentes aguardam).

A primeira aba de navegador em uma máquina demora mais, porque o LeapMux baixa um navegador de cerca de 200 MB. Ele nunca usa o seu próprio Chrome, portanto uma aba de navegador não tem suas extensões nem seus logins.

Se você não souber a porta, deixe **URL** em branco. A página em branco lista os servidores de desenvolvimento em execução na máquina e o agente ou terminal que roda cada um deles. Para abrir um servidor, clique nele.

O endereço pode ser uma porta, um host ou uma URL completa. Sem `http://` ou `https://`, o LeapMux usa `http://` para uma porta, para `localhost`, para um endereço IP privado e para um nome sem ponto, como `devbox`. Para todos os outros hosts, ele usa `https://`. Uma aba de navegador abre somente endereços `http://` e `https://` e a página em branco `about:blank`, portanto não pode abrir um arquivo com `file://`.

## Usar a página {#use-the-page}

Enquanto você controla a aba, a página recebe seus cliques e teclas, e as ações de copiar e colar usam a sua própria área de transferência.

- **Várias páginas:** Uma aba de navegador pode ter até 16 páginas. Um link que abre uma nova janela adiciona uma página. Alterne entre as páginas no menu **Pages**, que mostra a página atual, como `p1`.
- **Voltar e avançar:** Enquanto uma aba de navegador está em foco, **Go Back** e **Go Forward** percorrem primeiro o histórico da própria página e, em seguida, continuam no seu [histórico de navegação do LeapMux](/docs/workspace/tabs/#navigate-back-and-forward).
- **Testar um layout para celular:** Abra **Viewport Size** e escolha **390 × 844**. Com **Fit to Pane**, a página volta a acompanhar o tamanho do tile.
- **Duas contas ao mesmo tempo:** Cada aba de navegador efêmera tem os próprios cookies. Faça login com uma conta diferente em cada aba ou use um perfil persistente, conforme descrito abaixo.
- **Arquivos:** Quando a página pedir um arquivo, escolha um em **From this device** ou **From Artifacts**. Você pode fornecer no máximo 8 arquivos por vez e 15 MiB no total.
- **No celular:** Toque em um campo de texto para digitar. Se o teclado não abrir, toque em **Show Keyboard**. A página não tem zoom com o gesto de pinça. **Select Element**, **Activity** e **Record** ficam no menu **More** (`⋯`).

## Assumir e devolver o controle {#take-control-and-hand-it-back}

A linha acima da página informa quem controla a aba.

| A linha informa | O que você pode fazer |
| --- | --- |
| **Agents control this browser** (os agentes controlam este navegador) | Acompanhar. A página ignora seus cliques e teclas. |
| **You control this browser. Agents wait.** (você controla este navegador, e os agentes aguardam) | Usar a página. Um agente não pode clicar, digitar nem abrir um endereço. |

{{< screenshot src="browser-tab-agent-control" alt="Aba de navegador com a página de configurações de um aplicativo de cobrança. A barra de ferramentas está desativada, e a linha acima da página informa “Agents control this browser” ao lado do botão que assume o controle." caption="Um agente controla esta aba. Você acompanha até assumir o controle." >}}

Uma aba aberta por um agente começa sob o controle dos agentes. Uma aba aberta por você começa sob o seu controle.

- **Take Control** funciona imediatamente. O botão cancela a ação que o agente executa naquele momento, e o agente recebe um erro.
- **Hand Back** permite que os agentes continuem.
- **To:** seleciona um agente. Os comandos dele usam esta aba por padrão, e ele recebe os elementos que você seleciona.

Enquanto você controla a página, um agente ainda pode lê-la, fazer capturas de tela e gravar a aba.

## Perguntar sobre um elemento {#ask-about-an-element}

Aponte uma parte da página em vez de descrevê-la. A página [Apontar um elemento da página para corrigi-lo](/docs/guides/fix-a-page-element/) mostra um exemplo completo.

1. Clique em **Select Element** (uma mira) na barra de ferramentas ou pressione `⇧⌘E` / `Ctrl+Shift+E`. Se um agente controlar a aba, o LeapMux assume o controle para você e o devolve depois do seu clique.
2. Clique no elemento na página. Em uma tela sensível ao toque, toque no elemento e depois em **Use This Element**. Para cancelar, pressione `Esc`.
3. Escreva sua pergunta ou seu pedido na caixa **Element** e escolha o agente em **To:**.
4. Clique em **Send**. A aba do agente é aberta. Enquanto o agente trabalha, dois outros botões substituem **Send**: **Queue** envia o elemento depois do turno em andamento, e **Steer** o adiciona ao turno em andamento.
5. Se você controlar a aba, clique em **Hand Back** quando o agente precisar da página.

{{< screenshot src="browser-pick-popover" alt="Caixa Element sobre um botão Save selecionado. Ela mostra a função e o nome do botão, o arquivo e a linha do código-fonte, uma imagem do botão, uma observação, o menu To e o botão Send." caption="A caixa mostra o elemento, a linha do código-fonte e uma imagem. O agente os recebe com a sua observação." >}}

O agente também recebe o endereço da página, os estilos e o HTML do elemento e os erros recentes. Ele recebe a imagem somente quando aceita imagens.

Para perguntar sobre o elemento sem enviar uma mensagem ao agente, clique em **Ask in Side Chat…** na parte superior da caixa. A caixa é fechada, e a sua observação se torna a pergunta. Um [chat paralelo](/docs/agents/side-chats/) não recebe a imagem.

A linha do código-fonte exige uma versão de desenvolvimento da página, e alguns frameworks precisam de um plugin. Consulte [Quando a linha do código-fonte aparece](/docs/guides/fix-a-page-element/#when-the-source-line-appears).

## Fazer login para um agente {#sign-in-for-an-agent}

Um agente pode pedir que você realize uma etapa que ele não consegue realizar, como um login ou um captcha.

{{< callout type="warning" >}}
**Um agente pode ler a senha que você envia.** O LeapMux oculta senhas somente em alguns lugares, como o texto em um campo de senha. Ele não oculta os dados que uma solicitação envia, e a sua solicitação de login muitas vezes contém a sua senha. Um agente pode lê-la, mesmo enquanto você controla a aba. Depois que você devolve a aba, o agente usa o site em seu nome e pode ler a sua sessão. Faça login somente com uma conta que você confiaria ao agente, como uma conta de teste.
{{< /callout >}}

1. O LeapMux envia uma notificação: o agente pede que você assuma o controle de uma aba de navegador. Abra a aba. A linha acima da página mostra o pedido do agente.
2. Faça login na página.
3. Clique em **Hand Back**.

## Acompanhar, gravar e salvar {#watch-record-and-save}

- **Activity** lista o que os agentes fizeram nesta aba. Essa lista não inclui as suas próprias ações.
- **Record** grava a aba até que você clique nele novamente. Quando você redimensiona a página durante uma gravação, a gravação mantém o tamanho da primeira imagem dela, com faixas pretas. Para reproduzir uma gravação, abra **Activity**. As gravações de uma máquina compartilham 500 MB. Quando o espaço acaba, o LeapMux exclui gravações antigas, começando pelas dos agentes.
- **Downloads** aparece depois que uma página baixa um arquivo. Escolha um arquivo para salvá-lo no seu dispositivo.
- **More** (`⋯`) salva a página como um [artefato](/docs/workspace/artifacts/): uma captura de tela, um relatório com capturas de tela em três tamanhos ou um relatório de diagnóstico. O relatório de diagnóstico contém uma captura de tela, os erros do console, as solicitações e a atividade.

Quando você fecha a aba de navegador, o LeapMux exclui as gravações e os downloads dela. Os artefatos são mantidos.

### Acompanhar em uma janela separada {#watch-in-a-separate-window}

Quando o navegador roda no seu próprio Mac, clique em **Open in Window** na barra de ferramentas para ver a página em uma janela própria. Enquanto um agente controla a aba, a janela ignora os seus cliques e teclas. Para ocultar a janela, clique em **Hide Window**. Não feche a própria janela, porque nesse caso a página é carregada novamente. Essa janela não existe no Linux nem no Windows.

## Abrir a página no seu próprio navegador {#open-the-page-in-your-own-browser}

No LeapMux Desktop, escolha **More** (`⋯`) → **Open in System Browser**. O aplicativo web não tem esse item.

Para a página `localhost` de uma máquina remota, o LeapMux Desktop primeiro abre um [túnel](/docs/machines/tunnels/). O túnel permanece aberto até que você o exclua. Quando a porta da página já está em uso no seu computador, o túnel usa outra porta, e o LeapMux informa qual é. Nesse caso, um login que espera a primeira porta pode falhar.

## Usar a rede de outra máquina {#use-the-network-of-another-machine}

Uma página normalmente usa a rede da máquina que roda o navegador. Você pode separar as duas no launcher:

- **Run the browser on** é a máquina que roda o navegador.
- **Reach the network of** é a máquina cuja rede a página usa. `localhost` é essa máquina.

Por exemplo, rode o navegador no seu notebook e use a rede de um servidor de compilação que não pode rodar um navegador. Para mudar a rede mais tarde, abra uma nova aba.

## Manter logins com um perfil {#keep-sign-ins-with-a-profile}

Por padrão, uma aba de navegador inicia com um perfil vazio e esquece os logins quando o navegador é encerrado. Para manter cookies e armazenamento local após encerramentos por inatividade e reinicializações da máquina, escolha um **perfil persistente**:

1. Clique em **New Browser** (`⇧⌘B` / `Ctrl+Shift+B`) para abrir o launcher do navegador.
2. Em **Browser profile**, escolha um perfil existente ou clique em **Manage Profiles…** para criar, renomear ou excluir perfis naquele Worker.
3. Clique em **Open**.

{{< screenshot src="browser-profiles" alt="A caixa de diálogo Manage Browser Profiles mostrando perfis persistentes, o status inativo deles e os botões Rename e Delete" caption="Crie, renomeie ou exclua perfis persistentes do navegador naquele Worker." >}}

- **Uma aba por vez:** Cada perfil pertence a uma aba de navegador por vez no Worker desse perfil. Abra um perfil apenas quando nenhuma outra aba estiver usando esse perfil.
- **Armazenado no Worker:** O LeapMux mantém o diretório do perfil no Worker ao qual esse perfil pertence. Encerrar o navegador ou reiniciar o Worker mantém o perfil.
- **Excluir para limpar:** Clique em **Delete** em **Manage Profiles…** (ou rode `leapmux browser profile delete`) para remover o perfil e os dados salvos do navegador. Não é possível excluir um perfil enquanto uma aba estiver usando esse perfil.
- **Barra de ferramentas do navegador:** Uma aba que usa um perfil persistente mostra o nome do perfil na barra de ferramentas do navegador, ao lado da barra de endereços.

## Quando o navegador é encerrado {#when-the-browser-stops}

Uma página continua em execução enquanto você usa outra aba, outro workspace ou outro dispositivo. Ela é encerrada nestes casos:

- **Nenhuma aba de navegador nessa máquina esteve em uso por 15 minutos.** Uma aba está em uso enquanto aparece em uma tela, enquanto grava, enquanto a janela separada dela está aberta e enquanto um agente roda um comando nela.
- **Você arquivou o workspace.**
- **O LeapMux foi reiniciado nessa máquina.**

Quando você abre a aba novamente ou clica em **Start Again** nela, o LeapMux carrega o último endereço da página atual. Em uma aba efêmera, as outras páginas, os logins e o texto não salvo são perdidos. Em uma aba com perfil persistente, os cookies e o armazenamento local retornam quando o navegador é iniciado novamente.

## Se algo der errado {#if-something-goes-wrong}

- **“This Worker cannot run a browser” (este Worker não pode rodar um navegador):** A aba mostra o motivo. Quando um único comando resolve o problema, a aba também mostra esse comando. Clique em **Run in Terminal** para rodar o comando nesse Worker, ou clique em **Copy** para rodá-lo por conta própria. O terminal abre em uma janela flutuante ao lado da aba, e a aba repete a verificação automaticamente quando o comando termina. No celular, o terminal abre no mesmo tile e a aba repete a verificação quando você volta a ela. Consulte [Navegador em um Worker](/docs/self-hosting/worker-browser/).
- **A imagem da página não muda mais:** Escolha **More** (`⋯`) → **Reload Session** para conectar a aba ao navegador novamente.
- **A página teve uma falha inesperada:** O LeapMux abre a página novamente. Se ela falhar outra vez antes de carregar, abra uma nova página com **Pages** → **New Page**.
- **“at most 16 browser tabs run at once on this Worker” (no máximo 16 abas de navegador rodam ao mesmo tempo neste Worker):** Feche as abas de navegador de que você não precisa. Uma aba cujo navegador foi encerrado também conta até que você a feche.
- **O campo de endereço e os botões estão desativados:** Um agente controla a aba. Clique em **Take Control**. Em um workspace arquivado, primeiro desarquive o workspace.

## Páginas relacionadas {#related}

- [Permitir que um agente use o navegador](/docs/cli/agent-browser/): os comandos e o que um agente pode ler.
- [Apontar um elemento da página para corrigi-lo](/docs/guides/fix-a-page-element/): um exemplo do início ao fim.
- [Artefatos](/docs/workspace/artifacts/): guarde, compare e cite uma captura de tela.

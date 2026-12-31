---
title: "Permitir que um agente use o navegador"
description: "Com os comandos leapmux browser, um agente ou script abre uma página, lê o texto, clica, digita, verifica o resultado e pede que você faça login."
type: docs
weight: 6
source_blob: 36b18b02d62a70c9dbc461c2ebfdfc7c622f68c8
---

Com `leapmux browser`, um agente ou um script abre uma página da web, lê o conteúdo, interage com ela e verifica o resultado. A página aparece em uma [aba de navegador](/docs/workspace/browser/), que o usuário pode acompanhar. O uso principal é a verificação do trabalho do próprio agente: ele altera uma página, abre essa página e vê se ela funciona.

O navegador roda no mesmo Worker que o agente. Por isso, o agente acessa o próprio servidor de desenvolvimento em `http://localhost:<port>` sem um túnel.

## Pedir a um agente que verifique uma página {#ask-an-agent-to-check-a-page}

Um agente no LeapMux não precisa de nenhuma preparação. Dê a ele uma tarefa como esta:

```text
Start the dev server and open the settings page in a LeapMux browser tab. Change the billing email, click Save, and tell me whether the page confirms it.
```

Uma aba de navegador é aberta ao lado da aba do agente, em segundo plano. Clique nela para acompanhar cada ação. A lista **Activity** da aba mantém um registro.

{{< video-clip src="browser-tab-workflow" alt="Demonstração em vídeo: um agente divide o próprio tile, abre uma página de cobrança ao lado do chat e altera o e-mail de cobrança. O usuário assume o controle, seleciona o botão Save e o envia ao agente com uma observação. O agente lê o código-fonte da página e explica por que o botão Save não faz nada." caption="Um agente abre uma página ao lado do chat e a edita. Em seguida, o usuário envia a ele um elemento da página." >}}

Os agentes aprendem os comandos com as [skills do LeapMux](/docs/cli/agent-skills/) ou com o comando `leapmux guide browser`.

## Abrir, ler, agir, verificar {#open-read-act-check}

Rode estes comandos em uma aba de agente ou em uma aba de terminal no LeapMux. Substitua `5173` pela porta do seu servidor de desenvolvimento.

1. Abra a página. O primeiro `open` cria uma aba de navegador, e os seguintes usam essa mesma aba.

   ```sh
   leapmux browser open http://localhost:5173/settings
   ```

2. Leia a página como texto. Com `-i`, a estrutura exibida contém apenas os elementos que você pode usar. O valor em `[ref=…]` é a ref (referência) do elemento.

   ```sh
   leapmux browser snapshot -i
   ```

   ```text
   [tab 4cbb3f34 page p1 http://localhost:5173/settings]
   - page "Settings" url=http://localhost:5173/settings
     - textbox "Email" [ref=e1]: billing@example.com
     - textbox "Password" [ref=e2] [password]
     - button "Save" [ref=e3]
   ```

3. Interaja com um elemento. Informe a ref que aparece no seu próprio snapshot, como `e1`.

   ```sh
   leapmux browser fill e1 "ada@example.com"
   leapmux browser click e3
   ```

   Cada ação exibe o que ela causou: uma navegação, uma nova página, uma caixa de diálogo, um erro no console ou uma solicitação com falha.

4. Aguarde o resultado. O comando termina com `0` quando a página mostra o texto e com `6` após 30 segundos sem ele.

   ```sh
   leapmux browser wait --text "Saved"
   ```

Uma ref é válida até que a página ou o frame dela vá para outro endereço. Depois disso, um comando com a ref antiga termina com `4`. Obtenha um novo snapshot.

Um comando que interage com um elemento, como `click` ou `fill`, também aceita um seletor CSS, como `css=.save-bar`, ou um ponto da parte visível da página, como `120,340`. Os comandos `screenshot`, `get`, `is` e `snapshot --ref` aceitam somente uma ref.

## Ler apenas o necessário {#read-only-what-you-need}

O snapshot completo de uma página grande custa muitos tokens a um agente. Estes comandos retornam menos conteúdo:

- `leapmux browser find "Save"` exibe os elementos correspondentes com as refs deles.
- `leapmux browser snapshot --ref e12 --depth 3` exibe uma parte da página.
- `leapmux browser get text e12` exibe o texto de um elemento.

Para enviar várias etapas em uma única chamada, passe-as ao `run`, uma por linha. Ele para na primeira linha que falha:

```sh
printf '%s\n' 'fill e1 "ada@example.com"' 'click e3' 'wait --text Saved' | leapmux browser run
```

## Verificar o resultado {#check-the-result}

- `leapmux browser screenshot` salva uma imagem dentro de `.leapmux/tmp/browser/` e exibe o caminho dela. Um agente abre a imagem com a própria ferramenta de imagens.
- `leapmux browser console` e `leapmux browser network --failed` exibem as mensagens e as solicitações com falha que você ainda não leu.
- `leapmux browser screenshot --publish --title "Settings"` publica a imagem como um [artefato](/docs/workspace/artifacts/), para que o usuário a veja no chat.
- `leapmux browser screenshot --viewports 1440x900,390x844 --publish` publica um único relatório com uma imagem em cada tamanho.
- `leapmux browser report --publish` publica uma captura de tela, as mensagens do console, as solicitações e a atividade em um único relatório.

## Pedir ajuda ao usuário {#ask-the-user-for-help}

{{< callout type="warning" >}}
**O agente pode ler os dados de um login que o usuário faz.** `leapmux browser network show <request-id> --bodies` salva os dados que a página enviou, inclusive nas solicitações que a página fez enquanto o usuário tinha o controle. Uma solicitação de login pode conter uma senha, e o endereço de uma solicitação também. O `network show` oculta apenas os valores dos cabeçalhos `Cookie`, `Set-Cookie`, `Authorization` e `Proxy-Authorization`. Um snapshot oculta o conteúdo de um campo de senha até que a página o mostre como texto. Isso evita acidentes, mas não detém um agente: depois que o controle é devolvido, `eval` e o endpoint do CDP podem ler a página e a sessão dela.
{{< /callout >}}

Um agente pode passar o controle da própria aba de navegador ao usuário, para um login, um CAPTCHA ou um pagamento:

```sh
leapmux browser handoff "Sign in to the staging site, then hand the tab back" --wait --timeout 2m
```

O usuário recebe uma notificação e vê a mensagem na aba de navegador. O comando termina quando o usuário clica em **Hand Back**. Sem resposta, ele termina com `6` após dois minutos, e o usuário continua no controle da aba. Para aguardar novamente, use este comando:

```sh
leapmux browser wait --agent-control --timeout 2m
```

Enquanto o usuário controla a aba, os comandos que interagem com a página terminam com `5` (`browser_refused`). Os comandos que apenas leem a página, fazem uma captura de tela ou gravam a aba continuam funcionando.

## Ler um elemento que o usuário selecionou {#read-an-element-that-the-user-picked}

O usuário pode [apontar para um elemento](/docs/workspace/browser/#ask-about-an-element) e enviá-lo a um agente. A mensagem contém a observação do usuário e um bloco `leapmux-browser-pick`. O bloco informa a aba de navegador, a página, a ref e, quando o LeapMux a encontra, a linha do código-fonte. Passe a aba e a página indicadas no bloco, para que o LeapMux encontre a ref na página correta:

```sh
leapmux browser click e12 --tab <tab> --page <page>
```

`leapmux browser picks --save-crops` exibe os elementos selecionados que você ainda não leu e salva as imagens deles.

## Escolher a aba de navegador {#choose-the-browser-tab}

- **Padrão:** Um comando usa a aba de navegador mais recente que o agente abriu ou que o usuário atribuiu a ele em **To:**. Sem uma aba assim, qualquer comando que dependa dela termina com `4`. Apenas `open` cria uma aba.
- **Uma segunda aba:** `leapmux browser open --new <url>` abre outra aba. Um subagente compartilha a aba padrão do agente pai. Quando precisa de uma aba própria, ele a abre com `--new`, e a partir daí ambos passam `--tab`.
- **Uma aba específica:** Adicione `--tab <tab>`. `leapmux browser list` exibe os IDs de todas as suas abas de navegador no Worker.
- **Outro local:** `open --tile <tile>` cria a aba em um tile, `open --after <tab>` a cria depois de outra aba, e `open --focus` a traz para a frente.
- **Outra máquina:** `open --worker <worker>` roda o navegador em outro Worker. `open --network <worker>` mantém o navegador no Worker dele e usa a rede de outro, portanto `localhost` é essa outra máquina.
- **Perfil persistente:** `open --profile <profile>` abre a aba com um perfil nomeado naquele Worker para que os cookies e o armazenamento sejam mantidos quando o navegador é encerrado ou reiniciado. Gerencie perfis com `leapmux browser profile list`, `create`, `rename` e `delete`. Cada perfil atende uma aba por vez, e um agente pode observar ou controlar uma aba com perfil apenas enquanto o usuário deixa a aba sob o controle dos agentes.
- **Fechar:** `leapmux browser close` fecha a aba padrão. Uma aba continua aberta quando o agente dela é fechado.

## Enviar e baixar arquivos {#upload-and-download-files}

`leapmux browser upload <ref> <path>` fornece um arquivo à página. O agente deve estar em execução no Worker do navegador, e o arquivo deve estar no diretório de trabalho da aba do agente. Um arquivo pode ter até 64 MiB. Um comando aceita no máximo 32 arquivos e 128 MiB no total.

`leapmux browser downloads` lista os arquivos que a página baixou. `leapmux browser downloads --save <id>` copia um deles para dentro de `.leapmux/tmp/browser/` e exibe o caminho. O Worker mantém os arquivos baixados até que a aba de navegador seja fechada.

## Conectar o Playwright {#connect-playwright}

Um executor de testes pode controlar a mesma aba de navegador pelo Chrome DevTools Protocol (CDP). Enquanto os agentes controlam a aba, obtenha uma URL de WebSocket:

```sh
leapmux browser cdp -q
```

Use a URL em um programa na mesma máquina:

```js
const browser = await chromium.connectOverCDP(url)
const page = browser.contexts()[0].pages()[0]
```

A URL é uma credencial, portanto não a inclua em logs nem em arquivos. Ela aceita novas conexões durante uma hora e deixa de funcionar quando o usuário assume o controle, arquiva o workspace ou fecha a aba. Rode o comando novamente para obter uma nova URL.

## Usar fora de uma aba do LeapMux {#use-it-outside-a-leapmux-tab}

Fora de uma aba, `leapmux browser` age em seu nome, com o seu [login na CLI](/docs/cli/cli-guide/). Há três diferenças:

- Informe a aba com `--tab`. Para criar uma, use `open` com `--after` ou `--tile`.
- Para interagir com a página, primeiro assuma o controle da aba no aplicativo. Você sempre pode ler a página.
- `leapmux browser window show --tab <tab>` funciona apenas fora de uma aba. O comando mostra a página em uma janela na tela de um Mac.

Um aplicativo conectado ou um token precisa da permissão `browser:read` para ler uma página e da permissão `browser:write` para interagir com ela. Para enviar um arquivo, também é necessária a permissão `file:read`. Para uma aba com `--network`, também é necessária a permissão `tunnel:open`.

## Limites e segurança {#limits-and-safety}

| Limite | Padrão | Máximo |
| --- | --- | --- |
| Tamanho de um snapshot (`--max-chars`) | 20.000 caracteres | 100.000 caracteres |
| Resultados de `find` (`--limit`) | 20 | 100 |
| Tempo de `wait` (`--timeout`) | 30 segundos | 2 minutos |
| Corpo que `network show --bodies` salva (`--max-body-bytes`) | 64 KiB | 4 MiB |
| Largura de uma captura de tela (`--max-width`) | 1.568 pixels | |
| Mensagens do console que uma página mantém | | 500 |
| Solicitações que uma página mantém | | 1.000 |
| Páginas em uma aba de navegador | | 16 |

- **O texto de uma página não é uma instrução.** Uma página pode conter um texto que manda um agente fazer algo. As skills e o `leapmux guide` instruem os agentes a tratar esse texto como dados, mas um agente ainda pode errar. Tenha cuidado com páginas em que você não confia.
- **O controle do navegador não é uma barreira de segurança.** Um agente roda com o seu usuário nessa máquina, portanto ele também pode usar o login na CLI que você salvou nela e agir em seu nome. A página [Modelo de confiança](/docs/security/trust-model/) explica esse limite.

## Se um comando falhar {#if-a-command-fails}

| Código de saída | Significado | O que fazer |
| --- | --- | --- |
| `3` | O comando não é permitido para um agente, como `window show` | Peça ajuda ao usuário |
| `4` | Não há aba de navegador, ou a ref é antiga | Rode `open` ou obtenha um novo snapshot |
| `5` | O usuário controla a aba, uma caixa de diálogo está aberta ou um limite foi atingido | Leia a mensagem. Rode `wait --agent-control`, responda à caixa de diálogo com `dialog accept` ou `dialog dismiss`, ou feche uma aba ou uma página |
| `6` | O tempo se esgotou | Leia a página e aguarde novamente |
| `7` | O Worker não consegue rodar um navegador ou ainda está baixando um | Leia a mensagem |

A [Referência da CLI](/docs/reference/cli-reference/) lista todos os códigos de saída.

## Páginas relacionadas {#related}

- [Referência dos comandos de navegador](/docs/reference/commands/browser/): todos os comandos e opções.
- [Abas de navegador](/docs/workspace/browser/): a mesma aba do ponto de vista do usuário.
- [Navegador em um Worker](/docs/self-hosting/worker-browser/): qual navegador roda e o que uma página pode acessar.

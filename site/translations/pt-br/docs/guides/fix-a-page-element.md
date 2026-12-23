---
title: "Apontar um elemento da página para corrigi-lo"
description: "Abra seu servidor de desenvolvimento ao lado de um agente, clique no botão ou texto com erro e envie-o ao agente com uma nota, a linha do código e uma imagem."
type: docs
weight: 3
source_blob: 223f1f250e527916a09b8860d0e471bd6730ff15
---

Você vê na sua página um botão que não funciona e não sabe qual arquivo o gera. Este guia mostra como clicar no botão e enviá-lo a um agente. O agente recebe o elemento, uma imagem dele e, na maioria dos casos, o arquivo do código-fonte e a linha.

## Antes de começar {#before-you-begin}

- Um projeto web que inicie um servidor de desenvolvimento, por exemplo, com `npm run dev`.
- Um agente na pasta desse projeto. Consulte [Iniciar um agente](/docs/agents/start-an-agent/).

## Enviar o elemento ao agente {#send-the-element-to-the-agent}

1. Clique em **New Terminal** na barra de abas, abra o terminal na pasta do projeto e inicie o servidor de desenvolvimento. Anote a porta dele, por exemplo, `5173`.
2. Clique em **New Browser** na barra de abas ou pressione `⇧⌘B` / `Ctrl+Shift+B`. Digite a porta em **URL** e clique em **Open**. Sua página aparece. O navegador roda na máquina do seu agente, portanto isso também funciona com uma máquina remota.
3. Clique no ícone **Select Element** na barra de ferramentas ou pressione `⇧⌘E` / `Ctrl+Shift+E`.
4. Clique no elemento que está errado. A caixa **Element** é aberta e mostra o nome dele, a linha do código-fonte e uma imagem.
5. Escreva o que está errado, por exemplo:

   ```text
   Save does nothing after I change the billing email. Find the reason and correct it.
   ```

6. Selecione seu agente no menu **To:** e clique em **Send**. A aba do agente é aberta, e o agente começa a trabalhar. Se ele já estiver trabalhando, escolha **Queue** para enviar o elemento depois do turno ou **Steer** para adicioná-lo ao turno.

{{< screenshot src="browser-pick-popover" alt="Caixa Element sobre um botão Save. Ela mostra o nome do botão, a linha do código-fonte src/SaveBar.tsx:8, uma imagem do botão, uma observação, o menu To e o botão Send." caption="O agente recebe o elemento, a linha do código-fonte, a imagem e a sua observação." >}}

## Verificar a correção {#check-the-correction}

1. Volte à aba de navegador. A maioria dos servidores de desenvolvimento recarrega a página depois que um arquivo é alterado. Se o seu não fizer isso, clique em **Reload**.
2. Teste o elemento novamente. Se ele ainda estiver errado, selecione-o mais uma vez e diga ao agente o que você vê agora.
3. Para permitir que o próprio agente teste a página, clique em **Hand Back**. A linha acima da página passa a mostrar **Agents control this browser** (os agentes controlam este navegador). Peça ao agente que clique no elemento e informe o resultado.

## Deixar o agente fazer tudo {#let-the-agent-do-all-of-it}

Um agente com as [Agent Skills](/docs/cli/agent-skills/) pode abrir a página, encontrar o problema e verificar a própria correção. Envie esta mensagem a ele:

```text
/leapmux Start the dev server, and open it in a browser tab of LeapMux. Change the billing email and click Save. Find out why nothing happens, correct it, and check the page again.
```

## Pela linha de comando {#from-the-command-line}

Rode estes comandos em uma aba de terminal do LeapMux. Substitua `5173` pela sua porta. O primeiro comando abre a página em uma nova aba de navegador:

```sh
leapmux browser open http://localhost:5173 --focus
```

Selecione um elemento nessa aba, como nas etapas 3 e 4. Se a linha acima da página informar que os agentes a controlam, o LeapMux assume o controle para a seleção. Depois, volte à aba de terminal. Este comando exibe o que você selecionou e salva a imagem em um arquivo:

```sh
leapmux browser picks --all --save-crops
```

A página [Permitir que um agente use o navegador](/docs/cli/agent-browser/) lista os comandos que clicam e digitam em uma página e a verificam.

## Quando a linha do código-fonte aparece {#when-the-source-line-appears}

O LeapMux obtém o arquivo do código-fonte e a linha a partir da versão de desenvolvimento da página:

- **React e Svelte:** Nenhuma preparação é necessária.
- **Vue:** O LeapMux mostra o arquivo. Para obter também a linha, adicione `vite-plugin-vue-inspector`.
- **Solid:** Adicione `solid-devtools`.
- **Qualquer outra página:** Coloque um atributo como `data-source-loc="src/SaveBar.tsx:8"` no elemento ou em um elemento que o contenha.

O arquivo deve estar na pasta da aba de navegador, e não em `node_modules`. O sinal `≈` antes do arquivo significa que a linha pode estar desatualizada.

## Se algo der errado {#if-something-goes-wrong}

- **A caixa não mostra a linha do código-fonte:** A página não é uma versão de desenvolvimento, ou o framework dela [precisa de um plugin](#when-the-source-line-appears). Mesmo assim, o agente pode encontrar o elemento pelo nome e pelo HTML dele.
- **A página não abre:** Verifique se o servidor de desenvolvimento roda na mesma máquina que o navegador. Deixe **URL** vazio e clique em **Open** para ver os servidores dessa máquina.
- **A página ignora os seus cliques:** Um agente a controla. Clique em **Take Control**.

## Próximos passos {#next-steps}

- [Revisar uma alteração e enviar comentários](/docs/guides/review-a-change/): leia a correção antes de fazer commit dela.
- [Abas de navegador](/docs/workspace/browser/): faça login, teste um layout para celular e grave uma aba.

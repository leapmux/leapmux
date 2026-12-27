---
title: "Usar a linha de comando"
description: "Obtenha o comando leapmux, faça login e controle agentes, terminais e arquivos em um shell. Escolha um destino, leia a saída e saiba o que um comando recusa."
type: docs
weight: 1
source_blob: 0096dd35f17d705d463101d0f29fc4d5becf8c2f
---

O comando `leapmux` faz em um shell o mesmo que você faz no aplicativo: ele inicia agentes, envia mensagens, abre terminais e mostra o que cada um deles faz. `lmx` é um nome curto para ele.

## Obter o comando {#get-the-command}

| Onde você quer usá-lo | O que você faz |
| --- | --- |
| Em uma aba no LeapMux | Nada. O comando já está disponível, com o login feito. |
| No seu próprio terminal, com o LeapMux Desktop no macOS | Abra **Preferences → Developer Tools** e ative **Terminal**. Consulte [Configurar as ferramentas de desenvolvedor](/docs/cli/developer-tools/). |
| No seu próprio terminal, com o LeapMux Desktop no Windows ou instalado pelo pacote `.deb` | Nada. O instalador adicionou o comando. |
| Em qualquer outro computador | [Instale o comando `leapmux`](/docs/getting-started/installation/). |

Para verificar se o seu shell encontra o comando, rode `leapmux --version`.

O `.AppImage` do LeapMux Desktop não contém o comando, portanto as abas dele também não o têm. A página [Instalar o LeapMux](/docs/getting-started/installation/) mostra o que fazer.

## Fazer login {#sign-in}

Você não precisa fazer login quando usa uma aba no LeapMux ou quando o LeapMux roda no mesmo computador: no LeapMux Desktop no modo Solo ou com `leapmux up`.

Para um Hub em outra máquina, faça login uma vez. Substitua o endereço pelo endereço do seu Hub:

```sh
leapmux auth login --hub https://hub.example.com
```

O navegador é aberto e pede que você aprove o comando. Em uma máquina sem navegador, adicione `--device-code`. Nesse caso, o comando exibe um endereço e um código, que você pode abrir em outro dispositivo.

- **Quanto tempo dura:** O login é renovado automaticamente quando você o usa. Ele expira após {{< duration refresh-token >}} sem uso e, em qualquer caso, após no máximo {{< duration absolute-cap >}}.
- **O que ele permite:** Tudo o que você pode fazer, exceto a administração do Hub e a configuração das ferramentas de desenvolvedor. Para permitir menos, liste as permissões, por exemplo, `--scope "file:read git:read"`. A página [Autorização de aplicativos](/docs/self-hosting/app-authorization/) explica todas elas.
- **Um login por Hub:** Um novo login no mesmo Hub encerra o anterior. Para manter os dois, defina a variável `LEAPMUX_CONTROL_CONFIG_DIR` com uma nova pasta em cada comando que usa o segundo.
- **Vários Hubs:** `leapmux auth list` mostra os seus logins, `leapmux auth use <url>` seleciona o Hub padrão, e `leapmux auth logout` encerra um login.

Para um job que roda sem você, use um token. A página [Rodar agentes a partir da CI](/docs/guides/run-in-ci/) mostra como.

## Rodar os primeiros comandos {#run-your-first-commands}

Estes comandos iniciam um agente, dão uma tarefa a ele e o fecham. Rode-os em uma aba no LeapMux ou no seu próprio terminal, no computador que roda o LeapMux. Comece na pasta de um projeto:

1. Mostre os seus workspaces com as abas deles:

   ```sh
   leapmux tree
   ```

   ```text
   Workspaces
   └─ workspace 9f3kQ2aB  "Shop"
      └─ tile 5c2e0b91
         ├─ 87a19d5f  agent  claude-code  idle  [main]  "Fix the login"
         └─ 4cbb3f34  terminal  ready  [main]  "Dev server"
   ```

   Os oito caracteres antes de uma aba são o início do ID dela.

2. Inicie um agente com um título:

   ```sh
   leapmux agent open --provider claude --title tests
   ```

   O agente é aberto como uma aba no aplicativo. No seu próprio terminal, adicione `--workspace <title>` se você tiver [mais de um workspace](#where-a-new-tab-opens).

3. Envie uma mensagem a ele e aguarde a resposta:

   ```sh
   leapmux agent send tests "Which test command does this project use?" --wait
   ```

   O comando exibe a última resposta do agente. Se o agente precisar primeiro da sua aprovação, o comando termina com o código de saída 6. Responda ao agente no aplicativo ou com [`leapmux agent approve`](/docs/reference/commands/agents/#leapmux-agent-approve).

4. Feche o agente. `--worktree keep` mantém seus arquivos e seu branch como estão:

   ```sh
   leapmux agent close tests --worktree keep
   ```

`leapmux <command> --help` explica cada comando com exemplos, e a [Referência de comandos](/docs/reference/commands/) contém o mesmo texto.

## Escolher um destino {#choose-a-target}

Um argumento como `<agent>`, `<terminal>`, `<workspace>` ou `<worker>` aceita uma destas formas:

| Forma | Exemplo | O que seleciona |
| --- | --- | --- |
| ID ou o início de um ID | `87a1` | O objeto com esse ID. Use pelo menos 4 caracteres. |
| Título ou nome | `tests` | A aba, o workspace ou o Worker com esse título ou nome. Não há distinção entre maiúsculas e minúsculas. |
| `id:`, `title:` ou `name:` | `name:build-box` | Somente um ID, o título exato de uma aba ou de um workspace ou o nome exato de um Worker. Use esta forma em um script. |
| `ssh:<host>` | `ssh:gpu-box` | Uma máquina [por SSH](/docs/cli/remote-commands/#use-a-machine-over-ssh) |
| `self` | `self` | Em uma aba: a própria aba ou o tile, o workspace ou o Worker dela |
| `parent`, `children` | `children` | Na aba de um agente: o agente que o iniciou ou os agentes que ele iniciou |

Quando um título corresponde a várias abas, o comando não altera nada e lista essas abas. Use o ID ou adicione `--workspace <workspace>`.

### Onde uma nova aba é aberta {#where-a-new-tab-opens}

Em uma aba, um novo agente ou terminal é aberto ao lado dela, na mesma máquina e na mesma pasta. No seu próprio terminal, informe ao comando onde abri-lo:

```sh
leapmux agent open --provider claude --workspace Shop --worker name:build-box --dir '~/src/shop'
```

- Você pode omitir `--worker` quando apenas um dos seus Workers está online, e `--workspace` quando você tem apenas um workspace.
- Você pode omitir `--dir` quando usa o LeapMux deste computador e não informa `--worker`. Nesse caso, a aba é aberta na pasta atual do seu shell.
- Coloque entre aspas um caminho que começa com `~`. Sem as aspas, o seu shell substitui `~` pela sua pasta pessoal local, que é a pasta errada em outra máquina.
- O aplicativo muda para a nova aba quando você mesmo digita o comando. Um comando de um script ou de um agente abre a aba em segundo plano. `--focus` e `--no-focus` alteram esse comportamento.

Para não repetir as mesmas opções em cada comando, salve-as com `leapmux context use --worker build-box --workspace Shop`. `leapmux context show` exibe os valores salvos, e `leapmux context clear` os remove. Em vez desses valores, um comando em uma aba usa o workspace e a máquina da aba.

## Ler a saída {#read-the-output}

| Opção | Saída |
| --- | --- |
| Nenhuma | Tabelas e texto para leitura por pessoas |
| `-q` | Apenas os IDs, um por linha |
| `--json` | Uma linha `{"data": …}` ou, após uma falha, `{"error": …}` |
| `--format ndjson` | JSON sem o `data` externo, um objeto por linha |
| `--format tsv` | Colunas separadas por tabulações |

Com `--json`, tanto o resultado quanto o erro vão para a saída padrão. Este exemplo exibe os títulos de todos os agentes que estão trabalhando neste momento:

```sh
leapmux agent list --json | jq -r '.data.agents[] | select(.state == "working") | .title'
```

Um script também pode usar o código de saída. A página [Referência da CLI](/docs/reference/cli-reference/#exit-codes) lista cada código e o que fazer.

## O que um comando recusa {#what-a-command-refuses}

Cinco verificações protegem o seu trabalho de um comando errado. A mensagem de erro informa qual opção adicionar ou qual comando rodar primeiro:

| O comando faria o seguinte | Código de saída | Para fazer mesmo assim |
| --- | --- | --- |
| Fechar a aba, o tile, a janela ou o workspace em que ele roda | 5 | `--allow-self` |
| Fechar ou reiniciar uma aba que está trabalhando | 5 | `--allow-busy` |
| Fechar uma aba fixada, sozinha ou junto com a aba pai, o tile ou a janela dela | 1 | Rode primeiro `leapmux tab unpin <tab>` |
| Fechar a última aba de uma worktree ou de um branch com alterações que não existem em nenhum outro lugar | 2 | `--worktree keep`, `push` ou `discard` |
| Excluir commits que não existem em nenhum outro lugar ou uma worktree com alterações sem commit | 5, ou 2 para `--worktree discard` | `--force` |

- `keep` mantém os arquivos e o branch como estão. `push` primeiro faz push do último commit do branch. Ele não faz commit das suas alterações, que permanecem nos arquivos. `discard` exclui a worktree e o branch dela. A página [Fechar e excluir worktrees](/docs/workspace/close-and-delete-worktrees/) explica essa escolha.
- `git branch delete`, `worktree remove` e `--worktree discard` exibem o ID do commit que o branch excluído tinha e o comando que restaura o branch.
- Quando você fecha uma aba, as abas filhas dela também são fechadas, inclusive em outras máquinas. Um comando que também fecha abas filhas aceita somente `--worktree keep`.

Em uma aba, um comando que apenas lê usa a própria aba quando você não informa um destino. Um comando que altera um agente, um terminal, uma aba, um tile ou um workspace sempre precisa de um destino.

## Se algo der errado {#if-something-goes-wrong}

Rode `leapmux doctor`. Ele verifica os serviços locais, o Hub, o seu login e os seus Workers.

- **“no Hub selected”:** O comando não sabe qual Hub usar. Passe `--hub <url>` ou faça login. A seção [Ordem de resolução do Hub](/docs/reference/cli-reference/#hub-resolution-order) lista os locais em que ele procura. Em uma aba, [alguns comandos](/docs/cli/inside-a-tab/#what-a-tab-cannot-do) precisam do seu próprio login.
- **O comando não mostra o LeapMux do seu próprio computador:** Depois que você faz login em um Hub, o comando usa esse Hub. Para usar o seu próprio computador, rode o comando em uma aba nele ou faça logout do Hub com `leapmux auth logout`.
- **O comando recusa a chave de um Worker:** [Verifique a chave](/docs/machines/workers/#when-the-key-of-a-machine-changed) antes de aceitá-la.
- **Uma mensagem que começa com `-` falha como uma opção desconhecida:** Coloque `--` antes dela, como em `leapmux agent send tests -- "-v is the verbose flag"`.

## Páginas relacionadas {#related}

- [Configurar as ferramentas de desenvolvedor](/docs/cli/developer-tools/): instale o comando, o preenchimento automático e as skills em cada máquina.
- [Aguardar agentes, terminais e eventos](/docs/cli/waits-and-events/): o próximo passo para um script.
- [Acessar um serviço em outra máquina](/docs/machines/tunnels/): abra uma porta de outra máquina com `leapmux tunnel`.
- [Referência da CLI](/docs/reference/cli-reference/): nomes curtos, códigos de saída, variáveis e arquivos.

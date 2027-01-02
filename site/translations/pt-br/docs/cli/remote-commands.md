---
title: "Rodar comandos em outra máquina"
description: "Rode um programa em outra máquina e receba a saída e o código de saída, copie arquivos nos dois sentidos e use uma máquina que você acessa só por SSH."
type: docs
weight: 4
source_blob: 9ded74e9a036227c91f47bb690b9e73f801eca9f
---

Você pode rodar um programa em cada uma das suas máquinas a partir de um único shell. Os comandos desta página não precisam de nenhuma porta aberta nem de login na outra máquina, porque usam a mesma conexão criptografada que o aplicativo. Uma máquina que roda agentes para você é chamada de Worker.

Os exemplos usam um Worker com o nome `build-box`. `leapmux worker list` exibe os nomes dos seus Workers.

## Rodar um programa {#run-a-program}

```sh
leapmux worker exec name:build-box --dir /srv/app -- npm test
```

Você vê a saída enquanto o programa roda. Quando o programa termina, `leapmux worker exec` termina com o mesmo código de saída, portanto um script falha quando os testes falham.

- Coloque todas as opções do `leapmux` antes de `--`. Tudo o que vem depois é o programa com os argumentos dele. Você pode omitir o nome do Worker para usar o Worker padrão.
- `--dir` recebe um caminho completo no Worker, ou um caminho que começa com `~/` entre aspas para que o Worker o expanda (`--dir '~/app'`). Sem essa opção, o programa é iniciado na sua pasta pessoal nessa máquina.
- `--timeout 20m` encerra o programa após 20 minutos, e o comando termina com 6. Sem essa opção, não há limite. O maior valor é de 24 horas.
- `--env NAME=value` define uma variável, e `--stdin` envia a sua entrada padrão ao programa.

O LeapMux inicia o programa diretamente, sem um shell. Para usar `&&`, um pipe ou `*`, passe `--shell` (ou `--shell=<shell>`) com uma única string de comando depois de `--`. Quando o Worker não encontrar um programa como o `npm`, inicie diretamente um shell de login como `bash -lc` para que ele leia o perfil da sua conta:

```sh
leapmux worker exec name:build-box --dir '~/app' --shell -- 'npm ci && npm test'
leapmux worker exec name:build-box --dir /srv/app -- bash -lc 'npm ci && npm test'
```

O seu próprio shell processa `<` e `>` fora das aspas. Este comando envia o arquivo local `data` ao Worker e grava o resultado em `data.gz` no seu computador:

```sh
leapmux worker exec name:build-box --stdin -- gzip -c < data > data.gz
```

O programa não tem um terminal, portanto não pode fazer perguntas a você. Para um programa que precisa de um terminal, abra um shell com `leapmux worker shell name:build-box` ou uma [aba de terminal](/docs/workspace/terminals/).

### Distinguir uma falha do programa de uma falha da conexão {#tell-a-failed-program-from-a-failed-connection}

Um programa pode terminar com o mesmo número que o `leapmux` usa para os próprios erros. Por exemplo, 7 também significa que o Worker não está disponível. Quando um script precisar saber a diferença, salve um relatório:

```sh
leapmux worker exec name:build-box --status-file ./build-status.json -- make build
```

O arquivo não pode existir antes. Após a execução, ele contém `data` com o código de saída do programa ou `error` com o motivo pelo qual o LeapMux não conseguiu rodá-lo.

Com `--json`, o comando exibe registros. A saída do programa está em base64, e `.data.exit_code` do último registro contém o código de saída. Nesse caso, o próprio comando termina com 1 para todo programa que falhou.

## Copiar arquivos {#copy-files}

A origem vem primeiro e, em seguida, o destino exato. O caminho no Worker deve ser um caminho completo:

```sh
leapmux file put --worker name:build-box ./fixture.bin /srv/test/fixture.bin
leapmux file get --worker name:build-box /srv/test/result.bin ./result.bin
```

| Opção | O que faz |
| --- | --- |
| `-r` | Copia uma pasta. O destino não pode existir. |
| `--mkdir` | Cria as pastas que faltam acima do destino |
| `--overwrite` | Substitui um arquivo existente. Sem essa opção, o comando termina com 5. |
| `--dry-run` | Verifica os dois caminhos e não copia nada. Lê a origem completa para descobrir o tamanho dela. |

- Uma cópia pode ter no máximo 2 GiB e 100.000 arquivos e pastas. As duas máquinas precisam de espaço livre para uma cópia temporária.
- O LeapMux não copia links simbólicos. Uma pasta que contém um deles faz o comando falhar.
- Use `-` no lugar do caminho local para ler da entrada padrão ou gravar na saída padrão.
- Uma cópia que leva mais de alguns segundos mostra o progresso na saída de erro padrão. Passe `-q` para ocultá-lo.

Para copiar código-fonte, `git push` e `git fetch` costumam ser mais simples.

## Usar uma máquina por SSH {#use-a-machine-over-ssh}

Se você consegue acessar uma máquina com `ssh`, pode usá-la nos mesmos comandos, mesmo que o LeapMux nunca tenha rodado nela. Substitua `gpu-box` por um host da sua configuração de SSH ou por `user@host`:

```sh
leapmux worker exec --ssh gpu-box -- nvidia-smi
leapmux file list /srv/app --ssh gpu-box
```

No primeiro uso, o LeapMux copia o próprio programa para a máquina. A página [Adicionar uma máquina por SSH](/docs/machines/ssh-hosts/) explica quais sistemas funcionam.

- Um comando que aceita `--worker` também aceita `--worker ssh:gpu-box`.
- Para usar a máquina em todos os comandos, defina `LEAPMUX_SSH=gpu-box` ou rode `leapmux context use --ssh gpu-box`. Um `--worker` no comando tem precedência.
- Em um script, o SSH não pode perguntar a você sobre uma chave de host desconhecida. Verifique a chave e salve-a uma vez: `leapmux ssh trust gpu-box`. Com `--yes`, o comando não pergunta.
- Se o seu Hub exige login, o LeapMux pode pedir que você [comprove a sua identidade](/docs/security/authentication/#why-leapmux-asks-for-your-password-again) na primeira conexão de uma máquina. Um script não pode fornecer essa comprovação; portanto, conecte a máquina uma vez antes de rodar o script.

### Onde a conexão SSH começa {#where-the-ssh-connection-starts}

| A sua situação | O que roda o `ssh` |
| --- | --- |
| Um dos seus Workers pode rodar o `ssh`, por exemplo, o seu próprio computador no modo Solo | Esse Worker. Se houver vários, selecione um com `--via-worker`. |
| Você usa um Hub, mas nenhum Worker desse tipo está online | O computador em que você digita o comando, até que o comando termine |
| Você não usa nenhum Hub | O computador em que você digita o comando, até que o comando termine |
| Você está em uma aba no LeapMux | O comando não inicia nenhuma conexão. Ele pode usar apenas as máquinas que já estão conectadas. |

Quando o `ssh` roda no computador em que você digita o comando, cada comando se conecta novamente. Para manter a máquina conectada, rode `leapmux ssh bridge gpu-box` em outra janela de terminal. Se a própria máquina conseguir acessar o Hub, `leapmux ssh connect gpu-box` a conecta sem uma janela aberta.

### Sem um Hub {#without-a-hub}

Quando você nunca fez login em um Hub e o LeapMux não está em execução no seu computador, `--ssh` funciona mesmo assim. O comando inicia um LeapMux temporário e privado para essa única execução. No final, ele exclui tudo o que colocou na outra máquina, exceto o programa do LeapMux.

Estes comandos funcionam nesse caso:

- `worker exec`, `worker shell`, `worker ping` e `worker info`
- `file list`, `read`, `search`, `put` e `get`
- `git` e `worktree`, exceto os snapshots e as verificações deles
- `tunnel`, `usage`, `terminal shells` e `skill list`
- `agent open --wait`, `terminal open --wait`, `agent providers` e `agent sessions`

Outros comandos, como `tree`, `workspace`, `tab` ou `agent open` sem `--wait`, precisam de um LeapMux que continue em execução. Inicie-o antes com `leapmux up`.

## Se algo der errado {#if-something-goes-wrong}

- **A conexão é encerrada durante o `worker exec`:** O Worker encerra o programa imediatamente, e não é possível saber se o programa foi concluído. Examine a máquina antes de rodar novamente um comando que altera algo.
- **Um programa continua em execução depois do fim do comando ou de `Ctrl+C`:** O LeapMux encerra o programa e os programas que esse programa iniciou. No macOS e no Linux, um programa que se desvincula por conta própria, como um serviço em segundo plano, pode permanecer. Não inicie serviços dessa forma.
- **Uma cópia termina sem um resultado:** Examine o destino antes de repetir o comando.
- **`--ssh` falha porque o seu Hub não responde:** Depois de um login, o comando sempre usa esse Hub. Para trabalhar [sem um Hub](#without-a-hub) em um único comando, defina `LEAPMUX_CONTROL_CONFIG_DIR` com uma pasta nova e vazia.
- **O SSH não conhece a chave da máquina, ou a chave mudou:** Consulte [Adicionar uma máquina por SSH](/docs/machines/ssh-hosts/).

## Páginas relacionadas {#related}

- [Verificar o trabalho paralelo antes do merge](/docs/guides/verify-parallel-work/): rode os seus testes em uma alteração combinada em outra máquina.
- [Acessar um serviço em outra máquina](/docs/machines/tunnels/): use uma porta de uma máquina remota.
- [`leapmux worker exec`](/docs/reference/commands/workers-and-events/#leapmux-worker-exec) e [`leapmux file put`](/docs/reference/commands/git-and-files/#leapmux-file-put): todas as opções.

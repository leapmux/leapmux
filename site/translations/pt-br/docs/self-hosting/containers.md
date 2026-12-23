---
title: "Rodar em um contêiner"
description: "Rode um Hub ou Worker do LeapMux com Docker ou Compose: crie primeiro o administrador, adicione um agente à imagem, mantenha os dados e defina o usuário."
type: docs
weight: 4
source_blob: 595d65fc3909a202a95414c720f42279ea031bb9
---

Esta página mostra como rodar [um Hub, um Worker ou ambos](/docs/self-hosting/run-modes/) em um contêiner. As imagens são públicas, para x64 e ARM64: `{{< container-image >}}`.

Leia primeiro estas informações:

- **As imagens não contêm nenhum agente de programação.** Um contêiner com um Worker precisa de [uma imagem própria](#add-a-coding-agent) que adicione um agente.
- **A primeira pessoa que abre um novo Hub se torna o administrador dele.** Por isso, as etapas abaixo criam o administrador antes de iniciar o Hub.
- **O volume contém tudo o que precisa ser mantido:** o banco de dados, as chaves e os logins dos seus agentes. Sem ele, um novo contêiner começa vazio.

## Rodar um Hub {#run-a-hub}

{{< tabs >}}
{{< tab name="Docker" selected=true >}}
1. Crie o administrador. Substitua `alice`. O comando solicita uma senha e exibe `Created administrator "alice"`:

   ```bash
   docker run --rm -it -v leapmux-hub:/home/leapmux \
     {{< container-image >}} \
     leapmux recover create-admin alice
   ```

2. Inicie o Hub com o mesmo volume:

   ```bash
   docker run -d --name leapmux-hub --restart unless-stopped --stop-timeout 180 \
     -p 127.0.0.1:4327:4327 \
     -e LEAPMUX_MODE=hub \
     -v leapmux-hub:/home/leapmux \
     {{< container-image >}}
   ```
{{< /tab >}}

{{< tab name="Compose" >}}
1. Crie o arquivo `compose.yaml`:

   ```yaml
   services:
     hub:
       image: {{< container-image >}}
       restart: unless-stopped
       stop_grace_period: 3m
       environment:
         LEAPMUX_MODE: hub
       ports:
         - "127.0.0.1:4327:4327"
       volumes:
         - leapmux-hub:/home/leapmux

   volumes:
     leapmux-hub:
   ```

2. Crie o administrador. Substitua `alice`. O comando solicita uma senha:

   ```bash
   docker compose run --rm hub leapmux recover create-admin alice
   ```

3. Inicie o Hub:

   ```bash
   docker compose up -d
   ```
{{< /tab >}}
{{< /tabs >}}

Em seguida, abra `http://localhost:4327` na mesma máquina e faça login. O endereço `127.0.0.1` nas opções mantém a porta fechada para outras máquinas. Para acessar o Hub a partir delas, coloque [um proxy reverso](/docs/self-hosting/reverse-proxy/) com HTTPS à frente dele e mantenha `127.0.0.1`. Nesse caso, o Hub vê o proxy em [um endereço da rede do Docker](/docs/self-hosting/reverse-proxy/#other-setups), e você precisa confiar nesse endereço.

A opção `--stop-timeout 180` dá ao LeapMux três minutos para salvar os dados. Por padrão, o Docker encerra um contêiner à força após 10 segundos.

## Adicionar um agente de programação {#add-a-coding-agent}

Um Worker inicia os agentes que encontra no próprio contêiner. Nas imagens oficiais, o launcher mostra, portanto, “No agents available” (nenhum agente disponível). Crie uma imagem que adicione o seu agente. Este `Dockerfile` adiciona o Codex:

```dockerfile
FROM {{< container-image >}}
USER root
RUN apk add --no-cache nodejs npm && npm install -g @openai/codex
USER 1000:1000
```

```bash
docker build -t my-leapmux .
```

- Adicione da mesma forma os compiladores e as ferramentas dos seus projetos.
- Instale os programas em diretórios do sistema, como o `npm install -g` faz aqui. O volume é montado sobre o diretório pessoal, portanto uma nova imagem não pode atualizar um programa instalado nele.
- Mantenha a última linha. Assim, o LeapMux e os seus agentes não rodam como `root`.
- Um agente que não é compatível com o Alpine Linux precisa de `{{< container-image ubuntu >}}` e `apt-get`.

## Rodar um Hub e um Worker juntos {#run-a-hub-and-a-worker-together}

O modo `dev` roda os dois em um único contêiner, com contas e login. Use a imagem `my-leapmux` da seção anterior.

1. Crie o administrador. Neste modo, o Hub mantém os próprios dados em `dev/hub`:

   ```bash
   docker run --rm -it -v leapmux-dev:/home/leapmux my-leapmux \
     leapmux recover create-admin alice \
     --data-dir /home/leapmux/.local/share/leapmux/dev/hub
   ```

2. Inicie o contêiner:

   ```bash
   docker run -d --name leapmux-dev --restart unless-stopped --stop-timeout 180 \
     -p 127.0.0.1:4327:4327 \
     -e LEAPMUX_MODE=dev \
     -v leapmux-dev:/home/leapmux \
     my-leapmux
   ```

3. Abra `http://localhost:4327` e faça login. Abra uma aba de terminal e, nela, faça login no seu agente, por exemplo com `codex login --device-auth`. O volume mantém esse login.

No modo `dev`, qualquer pessoa que consiga abrir o endereço pode criar uma conta. Para impedir isso, desative **Open sign-up** em **Preferences → Administration → Sign-Up & Access**.

Não use o modo `solo` em um contêiner. Ele escuta em `127.0.0.1` dentro do contêiner, portanto a porta publicada não responde.

## Rodar um Worker {#run-a-worker}

Um Worker se conecta ao seu Hub, portanto o contêiner dele não publica nenhuma porta.

1. No LeapMux, clique em **+** na seção **Workers**. Mantenha a caixa de diálogo aberta, porque ela contém a chave de registro.
2. Registre o Worker em um contêiner temporário. Copie da caixa de diálogo o endereço e a chave:

   ```bash
   docker run --rm -v leapmux-worker:/home/leapmux my-leapmux \
     leapmux daemon worker register --hub https://hub.example.com \
     --registration-key <key> --name docker-1
   ```

3. Inicie o Worker com o mesmo volume:

   ```bash
   docker run -d --name leapmux-worker --restart unless-stopped --stop-timeout 180 \
     -e LEAPMUX_MODE=worker \
     -v leapmux-worker:/home/leapmux \
     my-leapmux
   ```

O Worker aparece na seção **Workers** com um ponto verde.

## Escolher uma imagem {#choose-an-image}

| Imagem | Conteúdo |
| --- | --- |
| `{{< container-image >}}` | Alpine Linux com Git, Bash e Zsh |
| `{{< container-image ubuntu >}}` | Ubuntu com as mesmas ferramentas |
| `{{< container-image browser >}}` | Alpine Linux com um navegador, cerca de 1 GB maior |
| `{{< container-image ubuntu-browser >}}` | Ubuntu com um navegador, cerca de 1 GB maior |

- **Para abas de navegador,** use uma imagem com navegador no Worker. Ela roda o navegador sem o sandbox, porque um contêiner comum não pode usá-lo. Por isso, uma página maliciosa pode agir como a conta `leapmux` no contêiner. Consulte [Navegador em um Worker](/docs/self-hosting/worker-browser/).
- **`dev`** é a compilação mais recente do branch de desenvolvimento. Ela muda com frequência.
- **As versões estáveis** também recebem as tags `latest`, `<version>` e `<major>`. Para outra imagem da tabela, acrescente o sufixo dela, por exemplo, `latest-ubuntu`. Em produção, use a tag `<version>`, para que uma atualização ocorra somente quando você decidir. Antes da primeira versão estável, existe somente `dev`.

## Configurar o contêiner {#configure-the-container}

A variável `LEAPMUX_MODE` é obrigatória. O valor dela é `hub`, `worker` ou `dev`. Todas as outras opções e todos os outros arquivos são iguais aos de um host. Defina uma opção de uma destas formas:

- **Como variável:** Por exemplo, `-e LEAPMUX_HUB_LOG_LEVEL=debug`. O prefixo é `LEAPMUX_HUB_` para `hub` e `dev`, e `LEAPMUX_WORKER_` para `worker`. Uma variável não pode definir uma opção de `storage`.
- **No arquivo de configuração:** Por exemplo, `/home/leapmux/.config/leapmux/hub/hub.yaml` no volume. Use o arquivo para o endereço de um banco de dados externo.

Para usar um arquivo de configuração do host, adicione esta opção ao `docker run`:

```bash
-v "$PWD/hub.yaml:/home/leapmux/.config/leapmux/hub/hub.yaml:ro"
```

{{< callout type="warning" >}}
Com um banco de dados externo, adicione `--config /home/leapmux/.config/leapmux/hub/hub.yaml` ao `create-admin` e forneça a esse contêiner o mesmo arquivo de configuração. Sem o arquivo, o comando cria a conta em um arquivo SQLite. Nesse caso, o Hub não tem administrador, e a primeira pessoa que o abrir se tornará administrador.
{{< /callout >}}

Mantenha o volume mesmo com um banco de dados externo, porque ele contém o arquivo `encryption.key`. Se você preferir vários volumes, monte um em cada um destes caminhos:

| Caminho | O que contém |
| --- | --- |
| `/home/leapmux/.local/share/leapmux` | Bancos de dados, chaves de criptografia e a identidade de um Worker |
| `/home/leapmux/.local/state/leapmux` | Logs, registros de Worker não concluídos e as chaves de outros Workers |
| `/home/leapmux/.config/leapmux` | Arquivos de configuração |
| `/home/leapmux/.cache/leapmux` | Downloads que o LeapMux pode repetir |

O login de um agente fica fora desses caminhos, por exemplo, em `/home/leapmux/.codex`. Para um Worker, um único volume em `/home/leapmux` é mais simples.

## Trabalhar com um contêiner em execução {#work-with-a-running-container}

```bash
docker logs -f leapmux-hub
docker exec leapmux-hub leapmux daemon hub status
docker stop leapmux-hub
docker start leapmux-hub
```

Pare, inicie e reinicie o LeapMux com o Docker. Os comandos `leapmux daemon <mode> start`, `restart` e `enable` instalam um serviço do sistema operacional, e um contêiner não tem nenhum.

Você pode reiniciar um Worker no aplicativo com **Restart Worker…**. Isso não instala uma nova imagem. A página [Atualizar, fazer backup e remover](/docs/self-hosting/upgrade-backup-remove/) mostra a atualização e o backup de um contêiner.

Um programa como o Kubernetes pode verificar `/livez` e `/readyz` na porta 4327. Consulte [Endpoints de verificação de integridade](/docs/self-hosting/configuration-reference/#health-endpoints). Defina `terminationGracePeriodSeconds: 180` para os mesmos três minutos.

## Escolher o usuário do contêiner {#choose-the-user-of-the-container}

O LeapMux roda com a conta `leapmux`, que tem o UID 1000 e o GID 1000. Com volumes nomeados, você não precisa fazer nada.

Isso é importante quando você monta um diretório do host, como o do seu código-fonte. Nesse caso, os agentes precisam gravar arquivos que pertencem a você. Você tem duas opções:

- **O seu diretório pertence ao UID 1000:** Monte-o. Esse é o UID da primeira conta na maioria das máquinas Linux. `id -u` exibe o seu UID.
- **O seu diretório pertence a outro UID:** Inicie o contêiner como `root` e informe os seus IDs ao LeapMux. O LeapMux muda para esses IDs antes de iniciar:

  ```bash
  docker run -d --name leapmux-dev --restart unless-stopped --stop-timeout 180 \
    --user root -e LEAPMUX_UID="$(id -u)" -e LEAPMUX_GID="$(id -g)" \
    -p 127.0.0.1:4327:4327 \
    -e LEAPMUX_MODE=dev \
    -v leapmux-dev:/home/leapmux \
    -v "$HOME/src:/home/leapmux/src" \
    my-leapmux
  ```

Com a segunda opção, siga estas regras:

- **Use as mesmas opções para todos os contêineres que usam o volume,** inclusive para `create-admin` e `register`.
- **Comece com um volume novo.** O LeapMux vincula os dados ao UID que os criou e os recusa quando roda com outro UID.
- **Adicione `--user leapmux` ao `docker exec`,** porque o `docker exec` roda como `root` neste contêiner.
- **Não use um sistema de arquivos raiz somente leitura.** O LeapMux grava os novos IDs em `/etc/passwd` e `/etc/group`.
- **Escolha um UID que não seja usado pela imagem.** Por exemplo, 65534 pertence a `nobody`.

Não use `--user 1001:1001` nem outro UID isoladamente. A imagem não tem uma conta para ele; por isso, o LeapMux não encontra um diretório pessoal, e o contêiner é encerrado.

{{< callout type="warning" >}}
Com `--user root` e sem `LEAPMUX_UID` e `LEAPMUX_GID`, o LeapMux e todos os agentes rodam como `root` no contêiner. Eles podem alterar todos os arquivos de um diretório montado. Se um agente realmente precisar disso, monte o volume em `/root`, porque, nesse caso, o LeapMux mantém os próprios arquivos nesse diretório.
{{< /callout >}}

## Restringir o contêiner {#restrict-the-container}

Algumas plataformas removem privilégios de um contêiner. Nesse caso, o LeapMux precisa de mais opções. Se várias linhas se aplicarem, combine-as:

| Você usa | Defina também |
| --- | --- |
| `--cap-drop ALL` | `--security-opt no-new-privileges`. No Kubernetes, é `allowPrivilegeEscalation: false`. |
| `--read-only` | `--tmpfs /run:exec,uid=1000,gid=1000` e `--tmpfs /tmp` |
| `--cap-drop ALL`, junto com `LEAPMUX_UID` ou `LEAPMUX_GID` | `--cap-add` para `CHOWN`, `SETUID` e `SETGID`. As imagens Ubuntu também precisam de `DAC_READ_SEARCH`. |
| `--cap-drop ALL`, com o LeapMux rodando como `root` | `--cap-add CHOWN` |

As imagens indicam o usuário como um número, portanto o Kubernetes aceita `runAsNonRoot: true` sem `runAsUser`.

Se a sua própria imagem inicia o LeapMux por meio de um script, não use `#!/command/with-contenv` nele. Essa linha redefine `HOME` para `/root`, e, com isso, o LeapMux não consegue gravar os próprios arquivos.

## Se algo der errado {#if-something-goes-wrong}

Rode primeiro `docker logs <container>`. A página [Resolver problemas de serviços e contêineres](/docs/troubleshooting/services-and-containers/) explica as mensagens.

## Páginas relacionadas {#related}

- [Lista de verificação para produção](/docs/self-hosting/production-checklist/): o que um Hub para uma equipe precisa ter.
- [Gerenciar Workers](/docs/self-hosting/managing-workers/): registro a partir de um script e os arquivos de um Worker.
- [Configuração](/docs/self-hosting/configuration/): opções, endereços e bancos de dados.

---
title: "Atualizar, fazer backup e remover"
description: "Faça backup de um Hub do LeapMux e dos Workers dele, restaure-os, instale uma nova versão na ordem certa, volte à antiga e remova uma instância por completo."
type: docs
weight: 12
source_blob: 26b3275ae658f611a57df798ec4ff713f0c7e036
---

Esta página mostra como salvar os dados de um Hub, como instalar uma nova versão e como remover o LeapMux de um servidor. Para o LeapMux no seu próprio computador, consulte as seções [Atualizar](/docs/getting-started/installation/#update) e [Remover](/docs/getting-started/installation/#remove) da página de instalação.

Os exemplos usam um Hub que roda como [um serviço](/docs/self-hosting/services/), com os diretórios padrão e SQLite. Faça login com a conta que roda o Hub, e não como `root`. Para o Docker, consulte [a seção sobre contêineres](#containers).

Se essa conta não puder usar `sudo`, como ocorre depois do guia [Hospedar um Hub no seu servidor](/docs/guides/host-a-hub/), rode cada comando `sudo` desta página com outra conta. Com essa outra conta, rode também `sudo reboot` em vez de `leapmux daemon hub start` e `leapmux daemon hub restart`. Com isso, o Hub [é iniciado com o servidor](/docs/self-hosting/services/#everyday-commands).

## Fazer backup de um Hub {#back-up-a-hub}

Um backup de um Hub tem duas partes, e uma é inútil sem a outra:

- **O banco de dados** contém as contas, os workspaces e as configurações.
- **`encryption.key`** é a chave que descriptografa o banco de dados. O Hub não inicia sem ela.

Você pode fazer o backup enquanto o Hub está em execução. O programa de linha de comando do SQLite grava uma cópia completa de um banco de dados em uso. Instale-o primeiro, por exemplo com `sudo apt install sqlite3`.

```bash
umask 077
mkdir -p ~/leapmux-backup
sqlite3 ~/.local/share/leapmux/hub/hub.db ".backup $HOME/leapmux-backup/hub.db"
cp ~/.local/share/leapmux/hub/encryption.key ~/leapmux-backup/
```

Criptografe o diretório e mantenha-o em outra máquina. Quem tiver os dois arquivos poderá ler tudo o que o Hub criptografa.

{{< callout type="warning" >}}
Não copie `hub.db` com `cp` enquanto o Hub está em execução. [O SQLite ainda pode ter alterações em outros arquivos](https://www.sqlite.org/howtocorrupt.html), e a cópia pode ficar corrompida. Use o comando acima ou pare o Hub primeiro.
{{< /callout >}}

- **PostgreSQL ou MySQL:** Use a ferramenta do banco de dados, como `pg_dump` ou `mysqldump`, e copie `encryption.key` ao mesmo tempo.
- **Outro diretório de dados ou `encryption_key_path`:** Use os caminhos do seu arquivo de configuração. `leapmux recover db path --config <file>` exibe o caminho do banco de dados SQLite.
- **O arquivo de configuração:** Copie também `~/.config/leapmux/hub/hub.yaml`, se você tiver um.
- **`leapmux up` e o modo `dev`:** Os arquivos estão em `~/.local/share/leapmux/solo/hub/` e `~/.local/share/leapmux/dev/hub/`.

## Fazer backup de um Worker {#back-up-a-worker}

O Hub não tem as conversas dos seus agentes. Elas estão em cada Worker, em `~/.local/share/leapmux/worker/`:

| Arquivo | Sem um backup |
| --- | --- |
| `credentials.json` | Você precisa [registrar a máquina novamente](/docs/machines/outbound-worker/), e ela se torna um novo Worker |
| `worker.db` | As conversas, a saída dos terminais e os hosts SSH salvos são perdidos. Quando a conta não tem outra máquina, os títulos dos workspaces e a memória compartilhada dela também são perdidos. |

```bash
umask 077
mkdir -p ~/leapmux-backup
sqlite3 ~/.local/share/leapmux/worker/worker.db ".backup $HOME/leapmux-backup/worker.db"
cp ~/.local/share/leapmux/worker/credentials.json ~/leapmux-backup/
```

Proteja os dois arquivos. Quem tem `credentials.json` pode se passar por este Worker, e `worker.db` não é criptografado. Os seus repositórios e os logins dos seus agentes não estão neste backup.

No macOS, você pode excluir `LeapMux Computer Use.app` do backup de um Worker. Ao iniciar o aplicativo auxiliar, o Worker o copia do LeapMux Desktop. A exclusão do diretório de dados remove a cópia e mantém as [permissões do macOS](/docs/workspace/computer-setup/#permissions-for-macos).

Alguns Workers mantêm esses arquivos em outro diretório:

- **`leapmux up` e o modo `dev`:** `~/.local/share/leapmux/solo/worker/` e `~/.local/share/leapmux/dev/worker/`
- **Uma máquina à qual o LeapMux se conecta por SSH:** `~/.local/share/leapmux/ssh-worker/hubs/<id>/` nessa máquina

## Restaurar um Hub {#restore-a-hub}

Você pode restaurar no mesmo servidor ou em um novo. Em um novo servidor, primeiro [instale o LeapMux e escreva o arquivo de configuração](/docs/guides/host-a-hub/). Não crie um administrador e não inicie o Hub.

1. No mesmo servidor, pare o Hub e mova os arquivos antigos para outro local. Isso também remove `hub.db-wal` e `hub.db-shm`, que pertencem ao banco de dados antigo:

   ```bash
   leapmux daemon hub stop
   mkdir -p ~/hub-before-restore
   mv ~/.local/share/leapmux/hub/hub.db* ~/.local/share/leapmux/hub/encryption.key ~/hub-before-restore/
   ```

2. Copie os dois arquivos de um mesmo backup para o diretório de dados:

   ```bash
   install -d -m 0700 ~/.local/share/leapmux/hub
   install -m 0600 ~/leapmux-backup/hub.db ~/leapmux-backup/encryption.key \
     ~/.local/share/leapmux/hub/
   ```

3. Inicie o Hub:

   ```bash
   leapmux daemon hub start --startup=boot
   ```

4. Faça login. Quando o Hub tem o mesmo endereço de antes, os Workers dele voltam a se conectar automaticamente em alguns minutos.

O backup de um Hub não contém os títulos dos workspaces nem a [memória compartilhada](/docs/workspace/shared-memory/). Os Workers têm esses dados. Depois da restauração, eles atualizam uns aos outros por meio do Hub, e você não precisa fazer nada. Quando duas máquinas alteraram a mesma entrada antes disso, vale a alteração mais recente. Um workspace que alguém criou depois do backup deixa de existir. As entradas dele permanecem na memória compartilhada, onde você pode movê-las ou excluí-las.

Copie somente esses arquivos, e não um diretório de dados inteiro de outra conta. O diretório `lifecycle/` pertence à conta que o criou, e outra conta não pode usá-lo.

- **PostgreSQL ou MySQL:** Carregue o seu dump com a ferramenta do banco de dados e restaure `encryption.key`.
- **Um Worker que você registrou depois do backup:** O Hub restaurado não o conhece e o recusa com `HTTP 401`. [Remova o registro antigo dele e registre-o novamente](/docs/troubleshooting/workers-and-network/#http-401-or-http-403).
- **`another Hub is already running`:** O backup foi feito há menos de 30 segundos. Aguarde e inicie o Hub novamente.

Para restaurar um Worker, pare-o, mova os arquivos `worker.db*` antigos para outro local, copie `credentials.json` e `worker.db` para o diretório de dados dele e inicie-o. Nunca use o mesmo `credentials.json` em duas máquinas. Outra máquina da mesma conta atualiza os títulos e a memória compartilhada; por isso, mantenha uma online. Sem outra máquina, vale o estado do backup.

## Atualizar {#upgrade}

{{< callout type="warning" >}}
Primeiro, faça backup do Hub e dos Workers e guarde o programa antigo. Enquanto o LeapMux estiver em pré-lançamento, uma nova versão pode alterar a estrutura do banco de dados sem converter os dados existentes. Nesse caso, o programa antigo e o backup são a única maneira de voltar.
{{< /callout >}}

O LeapMux não garante que versões diferentes funcionem juntas. Atualize primeiro o Hub e, em seguida, todos os Workers dele, sem uma pausa longa. Uma reinicialização do Hub não encerra os seus agentes. Uma reinicialização de um Worker encerra os agentes e os shells nessa máquina. Depois disso, os agentes são iniciados novamente, mas um turno que a reinicialização interrompeu não continua.

Siga estas etapas no servidor do Hub e, depois, em cada Worker, com `worker` em vez de `hub`:

1. Faça o backup, como mostrado acima.
2. Guarde uma cópia do programa antigo:

   ```bash
   cp "$(command -v leapmux)" ~/leapmux-old
   ```

3. Instale a nova versão da mesma forma que antes. Com o script de instalação e o diretório `/usr/local/bin`:

   ```bash
   curl -fsSL https://leapmux.dev/install.sh \
     | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
   ```

4. Reinicie o serviço. O LeapMux atualiza o próprio banco de dados durante a inicialização:

   ```bash
   leapmux daemon hub restart
   ```

   Se a conta não puder usar `sudo`, rode `sudo reboot` com outra conta.

5. No caso do Hub, verifique as versões. `cli` é o programa nesta máquina, e `hub` é o Hub em execução:

   ```bash
   leapmux version --hub https://hub.example.com
   ```

Em seguida, recarregue as janelas abertas do navegador. Na seção **Workers**, uma marca indica cada máquina cuja versão é diferente da versão do Hub.

### Quando o programa tem um novo caminho {#when-the-program-has-a-new-path}

O serviço se lembra do caminho completo do programa. Com o script de instalação e com o Homebrew, esse caminho não muda, e uma reinicialização é suficiente. O caminho muda quando você extrai a nova versão em outro diretório.

`start`, `restart` e `leapmux up` comparam o programa salvo com o que você roda:

- **O programa salvo não existe mais:** O LeapMux informa isso, mostra o serviço alterado e pede confirmação. Digite `y`. A partir daí, o serviço roda o programa que você usou para este comando. Uma inicialização no login ou com o sistema não pode fazer essa alteração, portanto rode `restart` logo após a atualização.
- **O programa salvo ainda existe:** O serviço o mantém, para que uma versão de teste nunca assuma o seu serviço. O LeapMux exibe os dois caminhos e o comando que faz a troca.

Para trocar, pare o serviço e rode `enable` e `start` com o novo programa. Por exemplo, com a nova versão em `/opt/leapmux-new`:

```bash
leapmux daemon hub stop
/opt/leapmux-new/leapmux daemon hub enable
/opt/leapmux-new/leapmux daemon hub start
```

### Outras máquinas {#other-machines}

- **Máquinas por SSH:** Abra o menu da máquina na seção **Workers**. Consulte [Suas máquinas (Workers)](/docs/machines/workers/).
- **LeapMux Desktop:** Instale a nova versão do aplicativo. Consulte [Instalar o LeapMux](/docs/getting-started/installation/).

## Voltar à versão antiga {#go-back-to-the-old-version}

Quando a nova versão não funcionar, restaure o programa antigo e o backup:

1. Pare o serviço com `leapmux daemon hub stop`.
2. Coloque o programa antigo de volta:

   ```bash
   sudo install -m 0755 ~/leapmux-old /usr/local/bin/leapmux
   ```

   Se você usar uma conta diferente da conta do Hub, escreva o caminho completo da cópia, por exemplo `/home/leapmux/leapmux-old`.

3. [Restaure o backup](#restore-a-hub), porque o programa antigo pode falhar com um banco de dados que uma versão mais recente já alterou. Você perde todas as alterações feitas desde o backup.

Não conte com a possibilidade de baixar a versão antiga novamente: somente os três pré-lançamentos mais recentes continuam disponíveis.

## Contêineres {#containers}

Você precisa de um novo contêiner para uma nova versão. Uma reinicialização, inclusive pelo aplicativo, mantém a imagem antiga. Os nomes são os da página [Rodar em um contêiner](/docs/self-hosting/containers/).

Faça backup do Hub. O Docker pode copiar arquivos de um contêiner parado. No caso de um Worker, escreva `worker` em vez de `hub` no caminho e no nome:

```bash
docker stop leapmux-hub
docker cp leapmux-hub:/home/leapmux/.local/share/leapmux/hub ./hub-backup
docker start leapmux-hub
```

Atualize com o mesmo volume:

```bash
docker tag {{< container-image >}} leapmux-old
docker pull {{< container-image >}}
docker stop leapmux-hub
docker rm leapmux-hub
```

O primeiro comando mantém a imagem antiga com o nome `leapmux-old`, para que você possa voltar a ela.

Em seguida, rode novamente o comando `docker run` do Hub, com as mesmas opções. Com o Compose, rode `docker compose pull` e `docker compose up -d`. Para [uma imagem própria](/docs/self-hosting/containers/#add-a-coding-agent), rode `docker build --pull -t my-leapmux .` em vez de `docker pull`.

Para restaurar, copie os dois arquivos para um novo volume, aqui `leapmux-restored`. Em seguida, inicie o Hub com esse volume:

```bash
docker run --rm --user root \
  -v leapmux-restored:/home/leapmux -v "$PWD/hub-backup:/backup:ro" \
  {{< container-image >}} sh -c '
    install -d -o 1000 -g 1000 -m 0700 /home/leapmux/.local/share/leapmux/hub
    install -o 1000 -g 1000 -m 0600 /backup/hub.db /backup/encryption.key \
      /home/leapmux/.local/share/leapmux/hub/'
```

## Remover o LeapMux de um servidor {#remove-leapmux-from-a-server}

{{< callout type="warning" >}}
A etapa 4 exclui as contas, os workspaces, as chaves e as conversas desta instância. Sem um backup, não é possível desfazer essa ação.
{{< /callout >}}

1. Anote o caminho depois de `Full log:`. Você precisará dele na etapa 4:

   ```bash
   leapmux daemon hub status
   ```

2. Pare o LeapMux:

   ```bash
   leapmux daemon hub stop
   ```

   No caso de um Worker, use `worker` em vez de `hub` em cada comando. Depois de pará-lo, remova-o também do Hub dele com `leapmux daemon worker deregister`.

3. Remova o serviço:

   ```bash
   leapmux daemon hub disable
   ```

   Um serviço que é iniciado com o computador precisa de `sudo` nesta etapa. Se a conta não tiver essa permissão, primeiro rode `sudo usermod -aG sudo leapmux` com outra conta. Em seguida, faça login novamente com a conta do Hub, porque uma sessão de login mantém as permissões antigas.

4. Exclua o diretório de dados e o diretório de estado. Por padrão, eles são `~/.local/share/leapmux/<mode>` e `~/.local/state/leapmux/<mode>`. Se você escolheu outro diretório de dados, o diretório de estado é o que está acima de `logs/` no caminho da etapa 1.
5. Quando nenhuma outra instância os utilizar, exclua os arquivos de configuração em `~/.config/leapmux`, os downloads em `~/.cache/leapmux` e o programa: `sudo rm -f /usr/local/bin/leapmux /usr/local/bin/lmx /usr/local/bin/leapmux-computer-use`.

No caso de um contêiner, rode `docker rm -f leapmux-hub` e, em seguida, `docker volume rm leapmux-hub` para excluir os dados.

## Páginas relacionadas {#related}

- [Criptografia e dados](/docs/security/encryption-and-data/): o que há em cada arquivo e como alterar a chave.
- [Resolver problemas de serviços e contêineres](/docs/troubleshooting/services-and-containers/): o LeapMux não inicia após uma atualização.
- [Recuperar o acesso](/docs/self-hosting/recover/): ninguém consegue fazer login.

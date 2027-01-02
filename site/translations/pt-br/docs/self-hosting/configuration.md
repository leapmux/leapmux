---
title: "Configuração"
description: "Defina as opções de um Hub ou Worker do LeapMux, saiba qual valor prevalece e escolha endereços de escuta, proxies confiáveis, banco de dados e limites."
type: docs
weight: 5
source_blob: 8ca55e31618f440387447d85ec989b11df88478f
---

Este guia mostra onde definir uma opção de um Hub ou de um Worker e qual valor prevalece quando você a define duas vezes. Depois, ele ajuda você a escolher os endereços, o banco de dados e os limites de um Hub. A página [Referência de configuração](/docs/self-hosting/configuration-reference/) lista todas as opções.

Se você usa o LeapMux em um único computador, não precisa configurar nada.

## Dois lugares para as opções {#two-places-for-options}

| | Opções de inicialização | Configurações do Hub |
| --- | --- | --- |
| Exemplos | Endereços de escuta, diretório de dados, banco de dados, todas as opções de um Worker | Endereço público, cadastro, e-mail, proxies confiáveis, limites |
| Onde ficam | No arquivo de configuração, em variáveis de ambiente e em opções de linha de comando | No banco de dados do Hub |
| Como alterar | Edite o arquivo e reinicie | **Preferences → Administration** ou `leapmux admin settings` |
| Quando uma alteração entra em vigor | Após a reinicialização | Imediatamente, com [duas exceções](/docs/self-hosting/configuration-reference/#hub-settings) |

## Definir uma opção de inicialização {#set-a-startup-option}

1. Crie ou abra o arquivo de configuração do modo. O modo é `hub`, `worker`, `solo` ou `dev`:

   ```text
   ~/.config/leapmux/<mode>/<mode>.yaml
   ```

2. Adicione a opção, por exemplo, em `~/.config/leapmux/hub/hub.yaml`:

   ```yaml
   log_level: debug
   ```

3. Reinicie o LeapMux. Nos modos `worker`, `solo` e `dev`, uma reinicialização encerra os agentes e os shells em execução; portanto, verifique antes se nada importante está em execução.

   ```bash
   leapmux daemon hub restart
   ```

4. Verifique o resultado. A linha `Readiness` mostra `ready`.

   ```bash
   leapmux daemon hub status
   ```

O LeapMux não exibe nenhuma mensagem sobre uma chave que não conhece. Se uma opção não surtir efeito, verifique primeiro a grafia dela.

No Windows, o arquivo é `%APPDATA%\leapmux\<mode>\<mode>.yaml`. A página [Referência da CLI](/docs/reference/cli-reference/) lista o local de cada arquivo.

### Usar outro arquivo ou outro diretório de dados {#use-another-file-or-another-data-directory}

Informe `--config <path>` para usar um arquivo em outro local. O diretório de dados não acompanha o arquivo. Defina-o com `data_dir` no arquivo ou com `--data-dir`.

O diretório de dados identifica a instância. Informe o mesmo `--config` ou `--data-dir` em todos os comandos posteriores, como `status`, `logs` e `restart`. Além disso, rode esses comandos com a mesma conta do sistema operacional. Com `sudo`, o diretório padrão é o de `root`; por isso, o comando encontra outra instância ou nenhuma.

O `leapmux recover` usa um arquivo de configuração somente quando você o informa com `--config`. Se o seu arquivo altera o diretório de dados, o banco de dados ou o local do arquivo de chaves, informe `--config`, mesmo que se trate do arquivo padrão. A seção [Selecionar o Hub](/docs/self-hosting/recover/#select-the-hub) explica o motivo.

## Qual valor prevalece {#which-value-wins}

Se você definir uma opção em vários lugares, o LeapMux usará o primeiro destes valores:

1. A opção de linha de comando, como `--log-level debug`
2. A variável de ambiente, como `LEAPMUX_HUB_LOG_LEVEL=debug`
3. O arquivo de configuração
4. O padrão

Duas regras surpreendem muitos administradores:

- **Um serviço em segundo plano se lembra das opções de linha de comando.** Quando você informa uma opção a `leapmux daemon hub start` ou `restart`, o LeapMux a salva. A partir daí, essa opção prevalece sobre o arquivo de configuração em todas as inicializações posteriores. Para um serviço, prefira o arquivo de configuração. A página [Rodar como serviço](/docs/self-hosting/services/) mostra como alterar as opções salvas.
- **Um serviço em segundo plano não vê as variáveis do seu shell.** Forneça um arquivo com `--environment-file`. Consulte [Rodar como serviço](/docs/self-hosting/services/).

## Exemplo: um Hub com PostgreSQL {#example-a-hub-with-postgresql}

Este Hub aceita conexões somente da própria máquina, porque há um [proxy reverso](/docs/self-hosting/reverse-proxy/) com HTTPS à frente dele. Rode os comandos com a conta que roda o Hub.

1. Crie o arquivo de configuração e permita que somente esta conta o leia, porque ele conterá uma senha:

   ```bash
   mkdir -p ~/.config/leapmux/hub
   touch ~/.config/leapmux/hub/hub.yaml
   chmod 600 ~/.config/leapmux/hub/hub.yaml
   ```

2. Abra o arquivo em um editor e adicione estas linhas. Substitua a senha e o host do banco de dados. Se a senha tiver um caractere especial, escreva-o como em uma URL, por exemplo, `%40` para `@`.

   ```yaml
   listen:
     - "127.0.0.1:4327"
   storage:
     type: postgres
     postgres:
       dsn: "postgres://leapmux:<password>@db.internal:5432/leapmux?sslmode=require"
   ```

3. Crie o administrador. Sem `--config`, este comando cria a conta em um novo banco de dados SQLite, e não no PostgreSQL:

   ```bash
   leapmux recover create-admin alice --config ~/.config/leapmux/hub/hub.yaml
   ```

4. Inicie o Hub. Ele lê o arquivo padrão sem precisar de uma opção:

   ```bash
   leapmux daemon hub start --startup=boot
   ```

O Hub continua mantendo o arquivo de chaves, `encryption.key`, no diretório de dados desta máquina. [Faça backup dele](/docs/self-hosting/upgrade-backup-remove/) junto com o banco de dados.

A página [Lista de verificação para produção](/docs/self-hosting/production-checklist/) apresenta as outras etapas para uma equipe. Para o Docker, consulte [Rodar em um contêiner](/docs/self-hosting/containers/).

## Exemplo: um Worker em uma máquina pequena {#example-a-worker-on-a-small-machine}

```yaml
# ~/.config/leapmux/worker/worker.yaml
agent_startup_concurrency: 1
browser_enabled: false
```

Após uma reinicialização, este Worker inicia os agentes dele um após o outro, para que eles não esgotem a memória ao mesmo tempo. Ele não abre abas de navegador. O endereço do Hub não está neste arquivo, porque [o registro](/docs/machines/outbound-worker/) o salva.

## Endereços de escuta {#listen-addresses}

`listen` é a lista dos endereços em que o Hub escuta. Uma entrada é um endereço TCP ou um socket local para programas na mesma máquina.

```yaml
listen:
  - "127.0.0.1:4327"
  - "unix:/home/leapmux/hub.sock"
```

| Modo | Endereço padrão | Quem precisa fazer login |
| --- | --- | --- |
| `hub`, `dev` | `:4327`, ou seja, todas as redes da máquina | Todas as pessoas |
| `solo` | `127.0.0.1:4327`, ou seja, somente este computador | Todas as pessoas que usam um navegador, depois que você define uma senha |

- **A sua lista substitui o padrão.** Com `listen: ["127.0.0.1:8080"]`, o Hub não escuta na porta 4327.
- **O Hub sempre tem um socket local.** Se a sua lista não contém nenhum, o LeapMux adiciona o socket padrão. Uma lista somente com um socket desativa o TCP.
- **O socket local do modo `solo` não exige login,** mas somente a conta do sistema operacional que roda o LeapMux pode usá-lo. Nos modos `hub` e `dev`, um programa também precisa fazer login nesse socket.
- **Quando você escolhe outro socket,** o comando `leapmux` não o encontra sozinho. Informe `--hub unix:/home/leapmux/hub.sock`. O diretório do socket precisa existir. No Windows, um socket é um pipe nomeado: `npipe:<name>`.
- **Se o LeapMux exibir “the default local socket of the Hub … is … bytes”,** o caminho do socket é longo demais para o sistema. Defina a variável `LEAPMUX_RUNTIME_DIR` com um diretório de caminho mais curto.

Para ver os endereços em uso, rode `leapmux admin network status`.

No modo `solo`, você pode adicionar endereços no aplicativo sem reiniciar. Consulte [Usar um celular ou outro computador](/docs/machines/phone-and-other-devices/).

## Proxies reversos confiáveis {#trusted-reverse-proxies}

Atrás de um proxy reverso, todas as conexões vêm do proxy. O proxy informa ao Hub o endereço real do usuário em um cabeçalho. Qualquer cliente pode enviar um cabeçalho desse tipo; por isso, o Hub o ignora até que você indique em quais proxies confiar.

Se o seu proxy definir o cabeçalho `Forwarded`, e não `X-Forwarded-For`, [selecione esse cabeçalho](#how-the-hub-reads-the-headers) antes de adicionar o proxy. Caso contrário, o Hub lê um `X-Forwarded-For` definido pelo cliente, e um cliente pode escolher o próprio endereço.

Adicione o endereço do proxy em **Preferences → Administration → Network Access → Trusted reverse proxies** ou com um comando:

```bash
leapmux admin settings set trusted_proxy_ranges '["127.0.0.1", "::1"]'
```

Com isso, o Hub usa o endereço real nos limites de taxa e na lista de sessões. Ele também sabe que o usuário se conectou por HTTPS e define cookies seguros. Nesse momento, todas as pessoas cujo login ainda não tem um cookie seguro precisam fazer login novamente. Por isso, defina primeiro o endereço público, conforme [a ordem indicada na página do proxy](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies).

Você pode escrever uma entrada em um destes formatos:

| Formato | Exemplo |
| --- | --- |
| Um endereço | `192.0.2.10`, `2001:db8::10` |
| Uma rede | `192.168.0.0/24`, `2001:db8::/64` |
| Um intervalo | `192.168.0.1-192.168.0.100` ou, na forma curta, `192.168.0.1-100` |
| Um provedor | `cloudflare`, `cloudfront` |

A lista tem no máximo 32 entradas, e duas entradas não podem se sobrepor.

{{< callout type="warning" >}}
`cloudflare` e `cloudfront` fazem o Hub confiar em todos os clientes desse provedor, não apenas na sua conta. Permita conexões com o seu servidor somente a partir da sua própria distribuição ou ative no provedor as solicitações autenticadas à origem.
{{< /callout >}}

Os intervalos de endereços dos dois provedores fazem parte do LeapMux. O LeapMux não baixa novos intervalos; portanto, adicione você mesmo um endereço que esteja faltando.

### Como o Hub lê os cabeçalhos {#how-the-hub-reads-the-headers}

- O Hub lê somente o cabeçalho que `trusted_proxy_header` seleciona. O padrão é `X-Forwarded-For` junto com `X-Forwarded-Proto`, que a maioria dos proxies define.
- Se o seu proxy definir `Forwarded` em vez desses cabeçalhos, selecione esse cabeçalho em **Preferences → Administration → Network Access → Header of the trusted proxies** ou com `leapmux admin settings set trusted_proxy_header forwarded`. Faça isso antes de adicionar o endereço do proxy. O seu proxy precisa substituir esse cabeçalho. Caso contrário, um cliente pode escolher o próprio endereço.
- O Hub lê a lista de endereços da direita para a esquerda e usa o primeiro endereço em que você não confia.
- Se o cabeçalho estiver malformado ou se você confiar em todos os endereços dele, o Hub não saberá o endereço do usuário. Ele nunca tenta usar o outro cabeçalho.

## Escolher um banco de dados {#choose-a-database}

`storage.type` seleciona o banco de dados do Hub. O LeapMux cria e atualiza as tabelas quando o Hub é iniciado. Nenhum comando transfere os dados de um tipo para outro, portanto escolha antes de convidar pessoas.

| `storage.type` | Quando escolher |
| --- | --- |
| `sqlite` (padrão) | Você roda o Hub em um único servidor. O SQLite não precisa de nenhum outro programa. |
| `postgres` | Você quer um banco de dados externo, por exemplo, com backups gerenciados. Esta é a melhor opção para uma equipe. |
| `mysql` | A sua equipe já opera o MySQL. |
| `cockroachdb`, `yugabytedb`, `tidb` | A sua equipe já opera esse banco de dados. O TiDB exige [uma preparação adicional](/docs/self-hosting/configuration-reference/#mysql-and-tidb). |

A página [Referência de configuração](/docs/self-hosting/configuration-reference/#storage-backends) mostra o formato do endereço de cada banco de dados.

{{< callout type="warning" >}}
**Rode somente um Hub para cada banco de dados.** Um segundo Hub se recusa a iniciar, mesmo com PostgreSQL. Um banco de dados externo oferece backups melhores, mas não permite um segundo Hub para suportar mais carga.
{{< /callout >}}

[Após uma falha inesperada](/docs/self-hosting/services/#after-a-crash), aguarde 30 segundos antes de iniciar o Hub novamente. Os modos `solo` e `dev` aguardam automaticamente.

## Limites por usuário {#limits-for-each-user}

A configuração `limits` protege o Hub contra o uso excessivo por um único usuário. A maioria das equipes nunca atinge os valores padrão.

- **`max_connections_per_user`** é `32`. Uma janela aberta do aplicativo web usa duas conexões, seja qual for o número de Workers. O padrão é, portanto, suficiente para 16 janelas. Os túneis e os comandos `leapmux` em execução também contam. Uma janela que mostra uma aba de navegador ou uma aba de Computer abre mais uma conexão para o vídeo. O Hub conta essas conexões separadamente, com o mesmo limite. Quando um usuário atinge um limite, o Hub recusa a próxima conexão desse tipo e mantém as que estão abertas.
- **`max_workers_per_user`** é `64`. Uma máquina à qual o LeapMux se conecta por SSH também conta. Um usuário que atingiu o limite não pode adicionar outra máquina.

Este comando permite 64 conexões. `0` desativa um limite.

```bash
leapmux admin settings set limits '{"max_connections_per_user": 64}'
```

O Hub também limita a memória que as conexões lentas podem usar. Ele escolhe a quantidade automaticamente, e a seção [Memória para conexões lentas](/docs/self-hosting/configuration-reference/#memory-for-slow-connections) explica quando alterá-la.

## Páginas relacionadas {#related}

- [Referência de configuração](/docs/self-hosting/configuration-reference/): todas as chaves, opções e configurações.
- [Proxy reverso](/docs/self-hosting/reverse-proxy/): HTTPS à frente do Hub, com arquivos testados.
- [Rodar como serviço](/docs/self-hosting/services/): inicie, pare e altere um serviço em segundo plano.
- [Modelo de confiança](/docs/security/trust-model/): o que o Hub pode ver.

---
title: "Referência de configuração"
description: "Todas as chaves, opções e variáveis de ambiente do Hub e do Worker, configurações do Hub e os limites delas, endpoints de verificação de integridade e métricas."
type: docs
weight: 14
llms_full: false
source_blob: 4e336c32b5f5b659c239b4d653d3dfdcd0e3b7eb
---

Esta página lista todas as opções de configuração do Hub e do Worker do LeapMux, com o valor padrão e os limites de cada uma. A página [Configuração](/docs/self-hosting/configuration/) explica onde definir uma opção e qual valor prevalece.

Um script pode ler as mesmas tabelas em JSON em [`/config-reference.json`](/config-reference.json).

{{< table-filter placeholder="Filtrar por chave, opção da CLI ou métrica..." >}}

## Como ler as tabelas {#how-to-read-the-tables}

- **Chave de configuração:** a chave no arquivo de configuração YAML. Uma chave com ponto é aninhada: `storage.type` é a chave `type` dentro de `storage`.
- **Opção da CLI:** a opção de [`leapmux daemon <mode> start`](/docs/reference/commands/daemon/).
- **Variável de ambiente:** a chave em letras maiúsculas, com um prefixo. Para `hub`, `solo` e `dev`, o prefixo é `LEAPMUX_HUB_`; portanto, `log_level` corresponde a `LEAPMUX_HUB_LOG_LEVEL`. Para um Worker, o prefixo é `LEAPMUX_WORKER_`. Uma chave com ponto não tem variável de ambiente. `LEAPMUX_HUB_LISTEN` aceita vários endereços separados por vírgulas.

### Durações {#durations}

Uma chave como `agent_startup_timeout` recebe um número com uma unidade: `30s`, `1h30m` ou `2d12h`. As unidades são `ns`, `us`, `ms`, `s`, `m`, `h`, `d` e `w`. Um número sem unidade é interpretado como segundos.

As configurações armazenadas no banco de dados do Hub, como `timeouts`, recebem apenas um número de segundos, sem unidade.

## Configuração do Hub {#hub-configuration}

Os modos `hub`, `solo` e `dev` leem estas opções.

### Opções do servidor {#server-options}

| Chave de configuração | Opção da CLI | Padrão | Significado |
| --- | --- | --- | --- |
| `listen` | `--listen` (pode ser repetida) | `:4327`, ou `127.0.0.1:4327` em `solo` | Os endereços em que o Hub aguarda conexões. Consulte [Endereços de escuta](/docs/self-hosting/configuration/#listen-addresses). |
| `data_dir` | `--data-dir` | `~/.local/share/leapmux/<mode>` | O diretório do banco de dados, das chaves e dos arquivos de bloqueio. |
| `encryption_key_path` | `--encryption-key-path` (somente `hub`) | `{data_dir}/encryption.key` | O arquivo com as chaves de criptografia e o pepper dos tokens. Use um caminho absoluto. |
| `log_level` | `--log-level` | `info` | `debug`, `info`, `warn` ou `error`. |
| `dev_frontend` | `--dev-frontend` | *(vazio)* | A URL de um servidor de desenvolvimento do Frontend. Somente para o desenvolvimento do próprio LeapMux. |

- **Caminhos relativos:** Um `data_dir` relativo parte do diretório do arquivo de configuração. O LeapMux usa `encryption_key_path` e `storage.sqlite.path` exatamente como você os escreve. Ele não substitui `~` nesses valores; portanto, escreva sempre um caminho absoluto.
- **`solo` e `dev`:** O Hub usa `<data_dir>/hub/`, e o Worker dele usa `<data_dir>/worker/`. Assim, o banco de dados é `<data_dir>/hub/hub.db`, e o arquivo de chaves é `<data_dir>/hub/encryption.key`.
- **`encryption_key_path` em `solo` e `dev`:** Defina esse valor no arquivo de configuração ou com `LEAPMUX_HUB_ENCRYPTION_KEY_PATH`.

### O Worker de `solo` e `dev` {#the-worker-of-solo-and-dev}

Em `solo` e `dev`, o Hub roda um Worker no mesmo processo. Esse Worker não tem um arquivo de configuração próprio. As opções dele ficam em `solo.yaml` ou `dev.yaml`, são informadas na linha de comando de `leapmux daemon solo start` ou têm o prefixo `LEAPMUX_HUB_`.

A coluna “Em solo e dev” das [tabelas do Worker](#worker-configuration) mostra quais opções esse Worker aceita. O modo `hub` não roda nenhum Worker. Ele recusa essas opções na linha de comando e ignora essas chaves em `hub.yaml`.

### Configurações do Hub {#hub-settings}

Estas configurações ficam no banco de dados do Hub. Altere-as em **Preferences → Administration** ou com [`leapmux admin settings`](/docs/self-hosting/admin-cli/):

```bash
leapmux admin settings set session_duration_seconds 86400
leapmux admin settings set limits '{"max_connections_per_user": 64}'
```

Uma configuração com campos recebe um documento JSON. Cada campo que você omite mantém o valor atual.

Toda alteração é aplicada imediatamente, exceto uma alteração de `max_message_size_bytes` ou de `queue_budget`. Essas duas são aplicadas após uma reinicialização do Hub. O comando `leapmux` chama os dois grupos de `hot` e `restart`.

| Chave da configuração | Valor | Padrão | Regras |
| --- | --- | --- | --- |
| `public_url` | String | *(vazio)* | O endereço que as pessoas abrem, como `https://hub.example.com`. Somente esquema, host e porta, sem caminho nem barra no final. |
| `secure_cookies` | Booleano | `false` | Usa cookies `__Host-`, que um navegador aceita somente por HTTPS. |
| `trusted_proxy_ranges` | Lista de strings | `[]` | No máximo 32 entradas. Consulte [Proxies reversos confiáveis](/docs/self-hosting/configuration/#trusted-reverse-proxies). |
| `extra_listen_addresses` | `{"addresses": [...]}` | *(vazio)* | Somente em `solo`. No máximo 8 endereços com porta, como `192.168.1.20:4327`, ou `*:4327` para todas as interfaces. Nomes de host não são aceitos. |
| `signup_enabled` | Booleano | `false`, mas `true` em `dev` | Permite que qualquer pessoa com acesso ao Hub crie uma conta. |
| `session_duration_seconds` | Inteiro | `604800` (7 dias) | Um login expira após esse tempo sem uso. De `300` a `315360000` (10 anos). |
| `open_app_registration` | Booleano | `false` | Permite que qualquer cliente registre um aplicativo OAuth. Consulte [Autorização de aplicativos](/docs/self-hosting/app-authorization/). |

- **Quando você ativa `secure_cookies`:** Todas as pessoas que já haviam feito login precisam fazer login novamente, exceto um usuário cujo proxy confiável já informava `https`. Quando você desativa essa configuração, todos continuam com o login ativo.
- **Quando você adiciona uma entrada a `trusted_proxy_ranges`:** Enquanto `secure_cookies` for `false`, todas as pessoas que usam o LeapMux por meio desse proxy precisam fazer login novamente, se o proxy informar `https`. Quando você remove uma entrada, todos continuam com o login ativo.
- **Sem `public_url`:** O Hub monta os links a partir do primeiro endereço TCP em `listen`. Para `:4327`, `0.0.0.0:4327` e `[::]:4327`, o host é `localhost`. O esquema é `https` quando `secure_cookies` é `true` ou quando um proxy confiável informa `https` para a solicitação.
- **Em `solo`:** As configurações `signup_enabled`, `smtp`, `mail_limits`, `captcha.*`, `rate_limit.elevation` e `rate_limit.email_change` não existem, porque há uma única conta e não há envio de e-mails.

### Configurações de e-mail {#email-settings}

| Chave da configuração | Campo | Padrão | Regras |
| --- | --- | --- | --- |
| `smtp` | `host` | *(vazio)* | O nome do servidor de e-mail. |
| `smtp` | `port` | `587` | De `1` a `65535`. |
| `smtp` | `from_address` | *(vazio)* | O remetente de todos os e-mails. |
| `smtp` | `username` | *(vazio)* | |
| `smtp` | `password` | *(vazio)* | Um segredo. |
| `smtp` | `tls_mode` | `starttls` | `starttls`, `implicit` (porta 465) ou `none`. |
| `mail_limits` | `failure_cooldown_seconds` | `10` | De `0` a `60`. Após uma falha no envio de um e-mail, a conta aguarda esse tempo até o próximo. |
| `mail_limits` | `recipient_max` | `10` | De `0` a `1000` e-mails para um mesmo endereço no intervalo. `0` significa sem limite. |
| `mail_limits` | `recipient_window_seconds` | `3600` | De `60` a `86400`. |

- **O envio de e-mails está ativado quando tanto `host` quanto `from_address` têm um valor.** A partir desse momento, todo usuário que não é administrador precisa verificar um endereço de e-mail. Isso inclui os usuários que se cadastraram antes.
- **Defina a senha com `set-secret`:** `leapmux admin settings set-secret smtp '{"password": "<password>"}'`. O Hub criptografa os segredos, e nenhum comando volta a mostrá-los.
- **`tls_mode: none` com um nome de usuário** funciona somente para um servidor de e-mail em `localhost`. Para qualquer outro servidor, o Hub recusa essa combinação, porque a senha passaria pela rede sem criptografia.
- **`recipient_max`** conta `alice+a@example.com` e `alice+b@example.com` como um único endereço.

### Limites e tempos limite {#limits-and-timeouts}

| Chave da configuração | Campo | Padrão | Regras |
| --- | --- | --- | --- |
| `timeouts` | `api_seconds` | `10` | De `1` a `86400`. O tempo máximo de uma solicitação à API. |
| `timeouts` | `agent_startup_seconds` | `300` | De `1` a `86400`. O tempo máximo de inicialização de um agente. |
| `limits` | `max_connections_per_user` | `32` | `0` para não ter limite, ou no mínimo `4`. |
| `limits` | `max_workers_per_user` | `64` | `0` para não ter limite. |
| `max_message_size_bytes` | | `16777216` (16 MiB) | De `65519` a `67108864` (64 MiB). Aplicado após uma reinicialização. |
| `queue_budget` | `relay_bytes` | `0` | `0` para o valor automático, ou de 4 MiB a 8 GiB. Aplicado após uma reinicialização. |
| `queue_budget` | `worker_bytes` | `0` | `0` para o valor automático, ou de 4 MiB a 8 GiB. Aplicado após uma reinicialização. |
| `queue_budget` | `userevents_bytes` | `0` | `0` para o valor automático, ou de aproximadamente 32 MiB a 8 GiB. Aplicado após uma reinicialização. |

`agent_startup_seconds` se aplica somente ao Worker de `solo` e `dev`, a partir da próxima inicialização desse Worker. Um Worker independente usa a própria opção `agent_startup_timeout`.

A seção [Limites por usuário](/docs/self-hosting/configuration/#limits-for-each-user) explica o que é uma conexão.

### Memória para conexões lentas {#memory-for-slow-connections}

O Hub mantém os dados na memória enquanto um cliente os lê lentamente. A configuração `queue_budget` reserva uma quantidade própria para cada tipo de conexão, para que um tipo não bloqueie outro. Com o valor `0`, a quantidade é uma parcela da memória que o Hub pode usar:

| Campo | Conexões | Parcela com `0` | Quando a memória está cheia |
| --- | --- | --- | --- |
| `relay_bytes` | Aplicativo web e aplicativo para desktop | 12,5% | O Hub fecha o canal com mais dados em espera. O cliente o abre novamente. |
| `worker_bytes` | Workers | 6,25% | O Hub fecha o canal com mais dados em espera. O cliente o abre novamente. |
| `userevents_bytes` | Atualizações em tempo real de workspaces e abas | 6,25% | O Hub fecha a conexão que não consegue receber a atualização. O cliente se conecta novamente e recebe o estado completo. |

Cada parcela é de no máximo 8 GiB. Como memória disponível, o Hub considera a variável `GOMEMLIMIT`; na falta dela, o limite do contêiner; e, na falta deste, a memória da máquina. Ele registra as quantidades no log a cada inicialização.

Altere um valor somente quando uma [métrica](#outbound-queue-pool-metrics) indicar um motivo:

- **`leapmux_sendq_pool_overcommits_total` aumenta continuamente:** Há conexões demais para a memória. Aumente o valor desse pool.
- **`leapmux_sendq_lane_sheds_total` aumenta continuamente:** Um programa produz saída mais rápido do que um cliente consegue ler, por exemplo, um terminal que imprime um arquivo grande. Mais memória não resolve o problema por muito tempo.

```bash
leapmux admin settings set queue_budget '{"relay_bytes": 1073741824}'
leapmux daemon hub restart
```

Uma conta com um número muito grande de workspaces e abas pode ter um estado grande demais para ser enviado. O limite é de 16 MiB, e nenhuma configuração o altera. Nesse caso, o Hub recusa a conexão. Feche abas e exclua workspaces dessa conta.

### Limites de taxa {#rate-limits}

Altere um limite de taxa com `leapmux admin rate-limit set <operation>`, por exemplo, `leapmux admin rate-limit set elevation --max-attempts 5 --window 900`.

| Chave da configuração | O que é contado | Contagem por | Padrão |
| --- | --- | --- | --- |
| `rate_limit.login_anonymous` | Logins com senha incorreta | Endereço do cliente | 10 em 15 minutos |
| `rate_limit.elevation` | Tentativas malsucedidas de confirmar a identidade antes de uma alteração sensível | Usuário | 5 em 15 minutos |
| `rate_limit.email_change` | Solicitações que enviam um e-mail para um novo endereço | Usuário | 6 em 15 minutos |
| `rate_limit.oauth_anonymous` | Solicitações sem login aos endpoints OAuth | Endereço do cliente | 600 em 10 minutos |
| `rate_limit.solo_password_setup` | Tentativas de definir a primeira senha (somente em `solo`) | Endereço do cliente | 10 em 15 minutos |

Cada uma dessas configurações tem os campos `enabled` (`true` ou `false`), `max_attempts` (de `1` a `1000`) e `window_seconds` (de `60` a `86400`). Uma senha correta zera a contagem de `rate_limit.login_anonymous`.

Atrás de um proxy, todos os usuários têm o endereço do proxy até que você defina `trusted_proxy_ranges`. Até lá, eles compartilham um único limite.

### Configurações de captcha {#captcha-settings}

Um captcha protege o login, o cadastro e a recuperação de contas contra scripts. Altere-o com [`leapmux admin captcha`](/docs/self-hosting/admin-cli/) ou em **Preferences → Administration**.

| Chave da configuração | Campo | Padrão | Regras |
| --- | --- | --- | --- |
| `captcha.enabled` | | `true` | |
| `captcha.selected` | | `altcha` | `altcha`, `recaptcha_v3` ou `turnstile`. |
| `captcha.altcha` | `algorithm` | `PBKDF2/SHA-256` | `PBKDF2/SHA-256`, `PBKDF2/SHA-384`, `PBKDF2/SHA-512`, `SHA-256`, `SHA-384`, `SHA-512`, `SCRYPT` ou `ARGON2ID`. |
| `captcha.altcha` | `cost` | `10000` | No máximo `1000000`. Os limites dependem do algoritmo. |
| `captcha.altcha` | `memory_cost` | `0` | Somente para `SCRYPT` e `ARGON2ID`. |
| `captcha.altcha` | `parallelism` | `0` | No máximo `8`. Somente para `SCRYPT` e `ARGON2ID`. |
| `captcha.altcha` | `challenge_expiry_seconds` | `1200` | De `60` a `86400`. |
| `captcha.altcha` | `hmac_key` | *(vazio)* | Um segredo. O próprio Hub cria essa chave e assina cada captcha com ela; portanto, não a defina. |
| `captcha.recaptcha_v3` | `site_key` | *(vazio)* | |
| `captcha.recaptcha_v3` | `secret_key` | *(vazio)* | Um segredo. |
| `captcha.recaptcha_v3` | `min_score` | `0.5` | Maior que `0` e no máximo `1`. |
| `captcha.turnstile` | `site_key` | *(vazio)* | |
| `captcha.turnstile` | `secret_key` | *(vazio)* | Um segredo. |

- **ALTCHA** faz parte do LeapMux e não acessa nenhum outro servidor. Ele precisa de uma página com HTTPS. Por isso, o Hub o usa somente quando `public_url` é um endereço HTTPS que outras máquinas conseguem acessar, ou quando `public_url` está vazio e `secure_cookies` é `true`. Em todos os outros casos, o Hub aceita um login sem captcha e registra um aviso no log.
- **reCAPTCHA v3 e Turnstile** precisam de uma chave do site e de um segredo para que você possa selecioná-los. O Hub consulta o Google ou a Cloudflare a cada tentativa, antes de aplicar o limite de taxa. Portanto, um script com muitas tentativas pode esgotar a sua cota nesses serviços.

## Configuração do Worker {#worker-configuration}

As três primeiras colunas se aplicam a um Worker independente (`leapmux daemon worker`). A coluna “Em solo e dev” informa se o [Worker de `solo` e `dev`](#the-worker-of-solo-and-dev) aceita a mesma opção ou o que usar no lugar dela.

O endereço do Hub não é uma opção. `leapmux daemon worker register` o salva. Consulte [Endereços para `--hub`](/docs/self-hosting/managing-workers/#addresses-for---hub).

### Opções do Worker {#worker-options}

| Chave de configuração | Opção da CLI | Padrão | Em solo e dev | Significado |
| --- | --- | --- | --- | --- |
| `name` | `--name` | O nome de host | Não | O nome na lista **Workers**, até que o Worker tenha um nome salvo. |
| `data_dir` | `--data-dir` | `~/.local/share/leapmux/worker` | Opção do servidor | O diretório das credenciais, do banco de dados e dos arquivos de bloqueio. |
| `log_level` | `--log-level` | `info` | Opção do servidor | `debug`, `info`, `warn` ou `error`. |
| `use_login_shell` | `--use-login-shell` | `true` | Sim | Inicia cada agente no seu shell de login, para que ele receba o ambiente desse shell. |
| `ssh_enabled` | `--ssh-enabled` | `true` | Sempre ativada | Permite que os usuários se conectem a outras máquinas [por SSH, por meio deste Worker](/docs/self-hosting/managing-workers/#control-ssh-connections). |
| `encryption_mode` | `--encryption-mode` | `post-quantum` | Sim | O modo da [criptografia de ponta a ponta](/docs/security/cryptography/). Há um único modo. |

`register --name` e uma renomeação no aplicativo salvam um nome. A partir daí, o Worker ignora `name`, `--name` e `LEAPMUX_WORKER_NAME`.

### Opções do navegador {#browser-options}

Estas opções controlam o navegador das abas de navegador. A página [Navegador em um Worker](/docs/self-hosting/worker-browser/) as explica.

| Chave de configuração | Opção da CLI | Padrão | Em solo e dev | Significado |
| --- | --- | --- | --- | --- |
| `browser_enabled` | `--browser-enabled` | `true` | Sim | Permite abas de navegador neste Worker. |
| `browser_executable` | `--browser-executable` | *(vazio)* | Sim | O navegador que o Worker deve rodar. Sem um valor, o Worker roda a própria cópia do Chrome for Testing. |
| `browser_download` | `--browser-download` | `true` | Sim | Baixa o Chrome for Testing quando o Worker ainda não tem uma cópia dele. |
| `browser_idle_timeout` | `--browser-idle-timeout` | `15m` | Sim, mas não `0` | Encerra o navegador quando ninguém usa uma aba de navegador durante esse tempo. `0` significa o valor padrão. |
| `browser_max_sessions` | `--browser-max-sessions` | `16` | Sim | O número máximo de abas de navegador. Uma aba é contada desde o primeiro uso após uma inicialização do Worker até ser fechada, mesmo quando o navegador dela foi encerrado. `0` significa 16. |
| `browser_no_sandbox` | `--browser-no-sandbox` | `false` | Sim | Roda o navegador sem o sandbox. Nesse caso, uma página maliciosa pode rodar comandos com a conta do Worker. |
| `browser_window` | `--browser-window` | `auto` | Sim | Oferece uma janela para cada página na tela de um Mac: `auto`, `on` ou `off`. `auto` significa `on` em `solo` e `dev`, e `off` para um Worker independente. |

### Opções de tempo limite e de limites {#timeout-and-limit-options}

| Chave de configuração | Opção da CLI | Padrão | Em solo e dev | Significado |
| --- | --- | --- | --- | --- |
| `agent_startup_timeout` | `--agent-startup-timeout` | `5m` | Configuração `timeouts` do Hub | O tempo máximo de inicialização de um agente. `0` significa o valor padrão. |
| `api_timeout` | `--api-timeout` | `10s` | Configuração `timeouts` do Hub | O tempo máximo de espera pela resposta de um agente a uma solicitação. `0` significa o valor padrão. |
| `agent_startup_concurrency` | `--agent-startup-concurrency` | `0` | Sim | Quantos agentes são iniciados ao mesmo tempo após uma reinicialização do Worker. `0` significa 4, ou o número de CPUs quando ele é menor. |
| `max_message_size` | `--max-message-size` | `0` | Configuração `max_message_size_bytes` do Hub | O tamanho máximo de uma mensagem, em bytes, de `65519` a `67108864`. `0` significa 16 MiB. Vale o menor valor entre o do Hub e o do Worker. |
| `max_incomplete_chunked` | `--max-incomplete-chunked` | `0` | Sim | Quantas mensagens grandes um canal pode receber em partes ao mesmo tempo. `0` significa 4. O Hub envia somente uma por vez; portanto, você não precisa alterar esse valor. |

### Opções de SQLite do Worker {#worker-sqlite-options}

Um Worker mantém as conversas e a saída dos terminais em `<data_dir>/worker.db`. Em `solo` e `dev`, tanto o Hub quanto o Worker dele usam as opções `storage.sqlite.*`.

| Chave de configuração | Opção da CLI | Padrão | Em solo e dev | Significado |
| --- | --- | --- | --- | --- |
| `db_max_conns` | `--db-max-conns` | `4` | `storage.sqlite.max_conns` | O número máximo de conexões abertas com o banco de dados. |
| `db_cache_size` | `--db-cache-size` | `0` | `storage.sqlite.cache_size` | O cache de páginas do SQLite. Um valor positivo é um número de páginas. Um valor negativo é expresso em KiB; portanto, `-65536` equivale a 64 MiB. `0` significa o valor padrão do SQLite. |
| `db_mmap_size` | `--db-mmap-size` | `0` | `storage.sqlite.mmap_size` | A E/S mapeada em memória do SQLite, em bytes. `0` a desativa. |

## Backends de armazenamento {#storage-backends}

Estas opções selecionam e ajustam o banco de dados do Hub. A seção [Escolher um banco de dados](/docs/self-hosting/configuration/#choose-a-database) compara os backends.

- **Em `hub`:** Cada chave tem uma opção da CLI. Substitua cada ponto e cada sublinhado por um hífen: `storage.postgres.max_conns` é `--storage-postgres-max-conns`.
- **Em `solo` e `dev`:** Existem somente `--storage-sqlite-max-conns`, `--storage-sqlite-cache-size` e `--storage-sqlite-mmap-size`. Defina todas as outras chaves no arquivo de configuração.
- **Variáveis de ambiente:** Nenhuma. O LeapMux ignora uma variável como `LEAPMUX_HUB_STORAGE_TYPE`.

### Backend {#backend}

| Chave de configuração | Opção da CLI | Padrão | Significado |
| --- | --- | --- | --- |
| `storage.type` | `--storage-type` | `sqlite` | `sqlite`, `postgres`, `mysql`, `cockroachdb`, `yugabytedb` ou `tidb`. |

### SQLite (padrão) {#sqlite-default}

| Chave de configuração | Opção da CLI | Padrão | Significado |
| --- | --- | --- | --- |
| `storage.sqlite.path` | `--storage-sqlite-path` | `{data_dir}/hub.db` | O arquivo do banco de dados. Use um caminho absoluto. |
| `storage.sqlite.max_conns` | `--storage-sqlite-max-conns` | `4` | O número máximo de conexões abertas. |
| `storage.sqlite.cache_size` | `--storage-sqlite-cache-size` | `0` | O cache de páginas. Um valor positivo é um número de páginas, e um valor negativo é expresso em KiB. `0` significa o valor padrão do SQLite, aproximadamente 2 MiB. |
| `storage.sqlite.mmap_size` | `--storage-sqlite-mmap-size` | `0` | A E/S mapeada em memória, em bytes. `0` a desativa. |

Enquanto o Hub está em execução, os arquivos `hub.db-wal` e `hub.db-shm`, ao lado do banco de dados, fazem parte dele. Consulte [Atualizar, fazer backup e remover](/docs/self-hosting/upgrade-backup-remove/) antes de copiar um banco de dados.

### PostgreSQL, CockroachDB e YugabyteDB {#postgresql-cockroachdb-and-yugabytedb}

Nas chaves e nas opções da CLI, `<name>` é `postgres`, `cockroachdb` ou `yugabytedb`.

| Chave de configuração (`storage.<name>.*`) | Padrão | Significado |
| --- | --- | --- |
| `dsn` | *(obrigatório)* | O endereço do banco de dados, como `postgres://user:pass@host:5432/db?sslmode=require`. |
| `max_conns` | `25` | O número máximo de conexões abertas. |
| `min_conns` | `5` | O número de conexões que permanecem abertas sem uso. |
| `conn_max_lifetime` | `1h` | A duração máxima de uma conexão. |
| `max_conn_idle_time` | `5m` | O tempo máximo que uma conexão permanece aberta sem uso. |
| `health_check_period` | `30s` | O tempo entre duas verificações das conexões. |

Para as três durações, `0` significa o valor padrão do driver do banco de dados.

### MySQL e TiDB {#mysql-and-tidb}

Nas chaves e nas opções da CLI, `<name>` é `mysql` ou `tidb`.

| Chave de configuração (`storage.<name>.*`) | Padrão | Significado |
| --- | --- | --- |
| `dsn` | *(obrigatório)* | O endereço do banco de dados, como `leapmux:secret@tcp(db.internal:3306)/leapmux?tls=true`. |
| `max_conns` | `25` | O número máximo de conexões abertas. |
| `max_idle_conns` | `5` | O número máximo de conexões que permanecem abertas sem uso. |
| `conn_max_lifetime` | `1h` | A duração máxima de uma conexão. |
| `conn_max_idle_time` | `5m` | O tempo máximo que uma conexão permanece aberta sem uso. |

Para as duas durações, `0` significa o valor padrão do driver do banco de dados. O próprio LeapMux define `parseTime` e o fuso horário UTC; portanto, não os inclua no endereço.

**TiDB** ignora as restrições `CHECK` e as chaves estrangeiras até que as variáveis globais `tidb_enable_check_constraint` e `tidb_enable_foreign_key` estejam definidas como `ON`. O Hub ativa as duas quando se conecta, o que exige o privilégio `SYSTEM_VARIABLES_ADMIN`. Sem esse privilégio, o Hub é iniciado, mas registra o erro `TiDB does not enforce part of the schema` no log. Nesse caso, defina você mesmo as duas variáveis no servidor.

## Endpoints de verificação de integridade {#health-endpoints}

O Hub responde, sem exigir login, a solicitações `GET` e `HEAD` para estes caminhos.

| Caminho | Resposta | Uso |
| --- | --- | --- |
| `/livez` | `200` enquanto o processo está em execução, inclusive durante a inicialização e o desligamento. | Sonda de atividade (liveness probe) |
| `/readyz` | `200` quando o Hub pode atender os usuários. `503` durante a inicialização, durante o desligamento e quando o banco de dados não responde em até 2 segundos. | Sonda de prontidão (readiness probe), balanceador de carga ou verificação de disponibilidade |
| `/version` | A versão e o build do Hub, em JSON. | Verificação após uma atualização |

Os [exemplos de proxy](/docs/self-hosting/reverse-proxy/) também expõem esses caminhos à internet. Esses caminhos mostram somente o estado e a versão do Hub.

## Métricas do Prometheus {#prometheus-metrics}

O Hub publica as próprias métricas em `/metrics`. Esse caminho não exige login, e não é possível desativá-lo. Leia as métricas na máquina do Hub, em `http://127.0.0.1:4327/metrics`, e bloqueie esse caminho no seu [proxy reverso](/docs/self-hosting/reverse-proxy/). Um Worker independente não publica métricas.

### Métricas de HTTP e RPC {#http-and-rpc-metrics}

| Métrica | Tipo | Rótulos | Significado |
| --- | --- | --- | --- |
| `leapmux_http_requests_total` | Contador | `method`, `path`, `status` | Total de solicitações HTTP atendidas. |
| `leapmux_http_request_duration_seconds` | Histograma | `method`, `path` | A duração de uma solicitação HTTP. |
| `leapmux_rpc_requests_total` | Contador | `service`, `method`, `code` | Total de chamadas à API atendidas. |
| `leapmux_rpc_request_duration_seconds` | Histograma | `service`, `method` | A duração de uma chamada à API. |

O rótulo `path` contém o caminho real somente para chamadas à API (`/leapmux.v1.…`), `/metrics`, `/livez` e `/readyz`. Para qualquer outro caminho, como `/ws/channel` ou um arquivo do aplicativo web, o valor é `/static`.

### Métricas de atividade do runtime e de WebSocket {#runtime-and-websocket-activity-metrics}

| Métrica | Tipo | Rótulos | Significado |
| --- | --- | --- | --- |
| `leapmux_active_workers` | Gauge | — | Workers conectados neste momento. |
| `leapmux_captcha_verifications_total` | Contador | `provider`, `result` | Captchas verificados. `provider` é `unknown` quando o Hub não conseguiu ler as próprias configurações. |
| `leapmux_active_agents` | Gauge | — | Sempre 0 nesta versão. |
| `leapmux_active_terminals` | Gauge | — | Sempre 0 nesta versão. |
| `leapmux_ws_connections_active` | Gauge | — | Sempre 0 nesta versão. Use `leapmux_sendq_pool_members`. |
| `leapmux_ws_messages_total` | Contador | — | Sempre 0 nesta versão. |

### Métricas de sincronização de eventos do usuário {#user-event-sync-metrics}

Cada janela aberta do aplicativo web tem uma conexão para os eventos do usuário. Por meio dela, o Hub envia primeiro um snapshot da conta e, depois, cada alteração.

| Métrica | Tipo | Rótulos | Significado |
| --- | --- | --- | --- |
| `leapmux_userevents_subscribe_total` | Contador | `mode`, `reason` | Tentativas de abrir essa conexão. |
| `leapmux_userevents_subscribe_duration_seconds` | Histograma | `mode` | O tempo necessário para montar o snapshot. |
| `leapmux_userevents_frames_dropped_total` | Contador | `phase`, `bound` | Mensagens que uma conexão não conseguiu receber. O Hub fecha essa conexão, e o cliente se conecta novamente. |

Os rótulos têm estes valores:

- **`mode` e `reason`:**
  - `initial` e `ok`: O Hub enviou o snapshot.
  - `initial` e `error`: O snapshot falhou.
  - `lightweight` e `no_state`: O cliente não pediu um snapshot.
  - `invalid` e `invalid`: O Hub recusou a tentativa antes de montar um snapshot.
- **`phase`:** `bootstrap` para o snapshot e `live` para uma alteração posterior.
- **`bound`:** o limite que barrou a mensagem:
  - `frames`: O cliente é lento demais.
  - `bytes`: A memória compartilhada estava cheia naquele momento.
  - `capacity`: A mensagem é maior do que toda a memória. Um valor válido de `userevents_bytes` evita isso.

### Métricas dos pools das filas de saída {#outbound-queue-pool-metrics}

O Hub mantém os dados das conexões lentas em três pools. O rótulo `pool` é `relay`, `worker` ou `userevents`. Consulte [Memória para conexões lentas](#memory-for-slow-connections).

| Métrica | Tipo | Rótulos | Significado |
| --- | --- | --- | --- |
| `leapmux_sendq_pool_capacity_bytes` | Gauge | `pool` | O tamanho do pool. |
| `leapmux_sendq_pool_used_bytes` | Gauge | `pool` | A memória em uso. |
| `leapmux_sendq_pool_members` | Gauge | `pool` | As conexões que usam o pool. |
| `leapmux_sendq_pool_evictions_total` | Contador | `pool` | Conexões que o Hub fechou para liberar memória. |
| `leapmux_sendq_pool_overcommits_total` | Contador | `pool` | Quantas vezes uma conexão recebeu a quantidade mínima, embora o pool estivesse cheio. Um aumento contínuo significa que o pool é pequeno demais. |
| `leapmux_sendq_lane_sheds_total` | Contador | `pool` | Canais que o Hub fechou para liberar memória, enquanto a conexão deles permaneceu aberta. O cliente abre o canal novamente. |
| `leapmux_sendq_giveups_total` | Contador | `pool`, `reason` | Conexões que o Hub fechou porque a fila delas falhou. |

`leapmux_sendq_giveups_total` tem mais dois valores de rótulo:

- **`reason`:** `stall`, `write_timeout` ou `write_error` para uma conexão lenta ou interrompida, `over_budget` para uma conexão com dados demais em espera e `pool_pressure` para um pool cheio.
- **`pool="worker_client"`:** a fila do Worker em `solo` e `dev`, que roda no processo do Hub.

### Métricas de conexões e admissões recusadas {#connection-and-admission-refusal-metrics}

| Métrica | Tipo | Rótulos | Significado |
| --- | --- | --- | --- |
| `leapmux_connections_refused_total` | Contador | `reason` | Conexões recusadas: `too_many_connections` quando o usuário atinge o limite, ou `credential` para um login que expirou ou foi revogado. |
| `leapmux_worker_admissions_refused_total` | Contador | `stage` | Workers acima de `max_workers_per_user`: `register` no registro ou `connect` na conexão. |

## Páginas relacionadas {#related}

- [Configuração](/docs/self-hosting/configuration/): qual valor prevalece e como escolher endereços, um banco de dados e limites.
- [Administrar um Hub em execução](/docs/self-hosting/admin-cli/): os comandos que alteram as configurações do Hub.
- [Referência da CLI](/docs/reference/cli-reference/): as variáveis do comando `leapmux` e a localização de todos os arquivos.

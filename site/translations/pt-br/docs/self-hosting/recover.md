---
title: "Recuperar o acesso"
description: "Crie o primeiro administrador de um Hub, redefina uma senha quando ninguém consegue fazer login e repare as chaves ou o banco de dados com leapmux recover."
type: docs
weight: 13
source_blob: b38231b9c49830d7675716970d54c93ff7bad08c
---

O `leapmux recover` repara um Hub sem exigir login. Use-o para criar o primeiro administrador ou quando nenhum administrador conseguir fazer login. Enquanto o Hub estiver em execução e um administrador conseguir fazer login, use o [`leapmux admin`](/docs/self-hosting/admin-cli/).

Os comandos abrem diretamente o banco de dados e o arquivo de chaves. Rode-os no host do Hub, com a conta do sistema operacional que roda o Hub. Qualquer pessoa que possa usar essa conta controla o Hub, portanto restrinja o acesso a ela.

## Selecionar o Hub {#select-the-hub}

Cada comando precisa encontrar o banco de dados correto. Isso depende de como o Hub roda:

| O Hub | Adicione a cada comando |
| --- | --- |
| `leapmux daemon hub` com o diretório de dados padrão e o banco de dados padrão, SQLite | Nada |
| `leapmux daemon hub` com um arquivo de configuração que define `data_dir`, `storage` ou `encryption_key_path` | `--config <file>` |
| `leapmux daemon hub` com um `--data-dir` próprio | O mesmo `--data-dir` |
| `leapmux up` ou LeapMux Desktop no modo Solo | `--data-dir ~/.local/share/leapmux/solo/hub` |
| `leapmux daemon dev` | `--data-dir ~/.local/share/leapmux/dev/hub` |

- **Sem `--config`,** um comando abre `hub.db` e `encryption.key` no diretório de dados. Ele encerra a execução quando o arquivo de configuração padrão, como `~/.config/leapmux/hub/hub.yaml`, ou uma variável `LEAPMUX_HUB_` seleciona outro banco de dados, arquivo de chaves ou diretório de dados. A mensagem contém o comando exato que você deve rodar no lugar dele. Um arquivo de configuração que define somente outras opções, como `listen`, não impede nenhum comando.
- **Com `--config`,** um comando lê o arquivo e as variáveis `LEAPMUX_HUB_`, assim como o Hub. Essa é a única forma de acessar um Hub que usa PostgreSQL, MySQL ou outro servidor de banco de dados. Nos modos Solo e dev, adicione também `--data-dir`, porque os arquivos do Hub ficam em `hub/`.

Um comando não conhece um arquivo de configuração em outro local nem as opções de armazenamento que você informou a `leapmux daemon hub start`. Informe esse arquivo com `--config` ou grave primeiro as opções em um arquivo de configuração.

{{< callout type="warning" >}}
Nos modos Solo e dev, o Hub mantém os próprios arquivos no diretório `hub/`, dentro do diretório de dados.

O diretório acima dele, sem `/hub`, é o local errado. Um comando encerra a execução nesse caso, e a mensagem contém o comando exato que você deve rodar no lugar dele.
{{< /callout >}}

## Criar o primeiro administrador {#create-the-first-administrator}

Faça isso em um novo Hub antes que outras pessoas possam acessá-lo. Caso contrário, a primeira pessoa que abrir o Hub se tornará o administrador.

```bash
leapmux recover create-admin alice
```

O comando solicita uma senha e exibe `Created administrator "alice"` com o banco de dados que contém a conta. Ele funciona antes da primeira inicialização do Hub e também enquanto o Hub está em execução. Em seguida, faça login com essa conta no navegador.

- Em um script, forneça a senha na entrada padrão com `--password-stdin`. Uma senha em `--password` fica visível para outros usuários da máquina.
- O comando se recusa a rodar quando já existe um administrador. Crie outras contas com [`leapmux admin user create`](/docs/self-hosting/admin-cli/#create-an-account).

## Redefinir uma senha {#reset-a-password}

{{< callout type="warning" >}}
Isso exclui todas as chaves de acesso da conta e encerra todas as sessões e todas as credenciais de aplicativos.
{{< /callout >}}

```bash
leapmux recover reset-password alice
```

O comando solicita a nova senha. Você não precisa parar o Hub. Um Hub em execução encerra as sessões antigas em poucos segundos.

A conta do modo Solo tem o nome `solo`:

```bash
leapmux recover reset-password solo --data-dir ~/.local/share/leapmux/solo/hub
```

## Todos os comandos {#all-commands}

| Comando | O Hub pode estar em execução | O que faz |
| --- | --- | --- |
| `create-admin <username>` | Sim | Cria o primeiro administrador. |
| `reset-password <user>` | Sim | Define uma nova senha e encerra todos os acessos da conta. |
| `encryption-key rotate` | Sim. Reinicie-o após o comando. | Adiciona uma nova versão da chave a `encryption.key`. |
| `encryption-key reencrypt` | Sim, mas somente após a reinicialização que se segue a `rotate` | Migra todos os dados para a versão mais recente da chave. |
| `encryption-key remove <version>` | Sim. Reinicie-o após o comando. | Remove uma versão antiga da chave que não protege nenhum dado. |
| `encryption-key rotate-pepper --yes` | Sim. O efeito começa na próxima reinicialização. | Invalida todas as credenciais no Hub. |
| `db path` | Sim | Exibe o caminho do arquivo SQLite. Exibe esse caminho mesmo quando o Hub usa outro banco de dados. |
| `db version` | Sim | Exibe a versão atual e a versão mais recente do esquema do banco de dados. |
| `db migrate` | Pare-o primeiro | Atualiza o esquema para a versão mais recente. O próprio Hub faz isso a cada inicialização, portanto você raramente precisa deste comando. |

As seções [Rotacionar a chave de criptografia](/docs/security/encryption-and-data/#rotate-the-encryption-key) e [Encerrar todas as credenciais de uma vez](/docs/security/encryption-and-data/#end-every-credential-at-once) contêm os procedimentos completos para os comandos de chaves. A página [`leapmux recover`](/docs/reference/commands/recover/) lista todas as opções.

{{< callout type="warning" >}}
`leapmux recover db migrate --to <version>` com uma versão mais antiga volta a esse esquema e pode excluir dados. `--to 0` exclui todas as tabelas. O comando recusa as duas ações até que você adicione `--yes`. Faça primeiro um [backup](/docs/self-hosting/upgrade-backup-remove/).
{{< /callout >}}

## Se algo der errado {#if-something-goes-wrong}

- **`... selects the ..., but this command would use the ...`:** O Hub usa um banco de dados diferente do que este comando usaria. Rode o comando que a dica mostra.
- **`encryption key file ... is missing, but the database already contains encrypted data`:** O `create-admin` nunca cria uma nova chave para um banco de dados existente. [Restaure o arquivo de chaves](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore).
- **`no encryption key file at ...`:** O comando procura no diretório errado, ou o Hub nunca foi iniciado. Verifique o diretório em [Selecionar o Hub](#select-the-hub).
- **`verify keyring`:** O arquivo de chaves não pertence a este banco de dados. Consulte [O Hub não inicia após uma restauração](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore).
- **`an administrator already exists`:** Use `reset-password` para esse administrador.

## Páginas relacionadas {#related}

- A página [Administrar um Hub em execução](/docs/self-hosting/admin-cli/) contém as tarefas do dia a dia.
- A página [Criptografia e dados](/docs/security/encryption-and-data/) explica o arquivo de chaves.
- A página [Resolver problemas de login e dados](/docs/troubleshooting/auth-and-data/) ajuda quando um login falha.

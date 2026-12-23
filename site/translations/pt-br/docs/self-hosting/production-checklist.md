---
title: "Lista de verificação para produção"
description: "Verifique um Hub do LeapMux antes que a sua equipe o use: conta, banco de dados, administrador, HTTPS, login, Workers, backups e monitoramento."
type: docs
weight: 1
source_blob: 012b5a3d01f5e59465236c749513cd6993371bc0
---

Percorra esta lista antes que outras pessoas usem o seu Hub. Cada item diz o que precisa estar pronto e traz um link para a página que o explica.

Se você ainda não tem um Hub, comece pela página [Hospedar um Hub no seu servidor](/docs/guides/host-a-hub/). Ao seguir esse guia, você conclui os itens marcados com “No guia”. A ordem das três primeiras seções é importante, porque um novo Hub sem administrador pertence à primeira pessoa que o abrir.

```mermaid
flowchart LR
    People["Navegadores, LeapMux Desktop<br/>e o comando leapmux"]
    Workers["Workers"]
    subgraph Server["O servidor do Hub"]
        Proxy["Proxy reverso<br/>portas 80 e 443"]
        Hub["Hub<br/>127.0.0.1:4327"]
        Data[("Banco de dados e<br/>encryption.key")]
        Proxy --> Hub
        Hub --> Data
    end
    People -->|"HTTPS"| Proxy
    Workers -->|"HTTPS"| Proxy
```

Todos se conectam ao proxy, inclusive os Workers. Um Worker não precisa de nenhuma porta aberta, e ninguém acessa o Hub sem passar pelo proxy.

## Preparar o servidor {#prepare-the-server}

- [ ] **Conta:** O Hub roda com uma conta própria, nunca como `root`. Ela precisa de `sudo` somente para instalar, iniciar ou reiniciar o serviço, e você removeu essa permissão depois. (No guia)
- [ ] **Banco de dados:** O SQLite é suficiente para um único servidor. Escolha o PostgreSQL se quiser backups gerenciados. O LeapMux não tem nenhum comando que transfira os dados mais tarde. Consulte [Escolher um banco de dados](/docs/self-hosting/configuration/#choose-a-database).
- [ ] **Endereço:** No arquivo de configuração, `listen` é `127.0.0.1:4327`, para que somente o proxy acesse o Hub. (No guia)
- [ ] **Segredos no disco:** Se o arquivo de configuração contém uma senha do banco de dados, as permissões dele são `0600`. O próprio LeapMux protege `encryption.key`.

## Antes que o Hub fique acessível {#before-the-hub-is-reachable}

- [ ] **Administrador:** O primeiro administrador existe. Crie-o com [`leapmux recover create-admin`](/docs/self-hosting/recover/). Se o arquivo de configuração seleciona outro banco de dados ou diretório de dados, adicione `--config <file>`. (No guia)
- [ ] **Inicialização:** O serviço usa `--startup=boot`. Reinicie o servidor uma vez e verifique com `leapmux daemon hub status` se o Hub voltou a funcionar. Consulte [Rodar como serviço](/docs/self-hosting/services/). (No guia)

## HTTPS {#https}

- [ ] **Proxy:** O Hub tem um nome de host próprio com HTTPS, e o proxy bloqueia `/metrics`. Consulte [Proxy reverso](/docs/self-hosting/reverse-proxy/). (No guia)
- [ ] **Configurações do Hub:** Você definiu **Public base URL**, **Secure cookies** e **Trusted reverse proxies**, [nesta ordem](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies). Sem a última, o Hub vê o endereço do proxy para todos os usuários; por isso, as senhas incorretas de uma pessoa podem bloquear o acesso de todas. (No guia)

## Pessoas {#people}

- [ ] **Contas:** Você decidiu como as pessoas obtêm uma conta. O cadastro está desativado por padrão. [Crie as contas você mesmo](/docs/self-hosting/admin-cli/), use [um provedor de login](/docs/self-hosting/sign-in-providers/) ou ative **Open sign-up** em **Preferences → Administration → Sign-Up & Access**.
- [ ] **Segundo administrador:** `leapmux admin user grant-admin <user>` dá acesso a uma segunda pessoa, caso a primeira não esteja disponível.
- [ ] **E-mail:** Se as pessoas precisarem recuperar uma senha perdida por conta própria, o Hub está configurado para enviar e-mails. Defina **SMTP relay** em **Preferences → Administration → Email (SMTP)**.
- [ ] **Segurança:** Você leu a [lista de verificação para administradores](/docs/security/authentication/) e [o que o Hub pode ver](/docs/security/trust-model/).
- [ ] **Workers:** Cada pessoa [registra os próprios Workers](/docs/machines/outbound-worker/), porque um Worker atende somente uma conta. Em um servidor, cada Worker usa `--startup=boot`.
- [ ] **Direitos dos agentes:** Nenhum Worker roda como `root`. A conta de cada Worker não pode usar `sudo` sem uma senha, porque, caso contrário, qualquer agente nessa máquina [pode se tornar `root`](/docs/security/trust-model/#what-an-agent-can-reach). (No guia)

## Operação {#operation}

- [ ] **Backup:** Um job copia o banco de dados e `encryption.key` juntos e armazena a cópia criptografada em outra máquina. Você restaurou uma cópia como teste. As conversas dos agentes não ficam no Hub, portanto faça backup dos Workers também. Consulte [Atualizar, fazer backup e remover](/docs/self-hosting/upgrade-backup-remove/).
- [ ] **Disponibilidade:** Um sistema de monitoramento consulta [`https://hub.example.com/readyz`](/docs/self-hosting/configuration-reference/#health-endpoints) e avisa você quando a resposta não é `200`. Você precisa disso porque [o LeapMux não reinicia um serviço após uma falha inesperada](/docs/self-hosting/services/#after-a-crash).
- [ ] **Métricas:** O Prometheus lê `http://127.0.0.1:4327/metrics` no servidor. Acompanhe primeiro estas métricas:
  - `leapmux_active_workers`: o número de Workers conectados
  - `leapmux_connections_refused_total`: conexões que o Hub recusou, por exemplo, porque um usuário atingiu o limite
  - `leapmux_sendq_pool_overcommits_total`: um aumento constante significa que [a memória para conexões lentas](/docs/self-hosting/configuration-reference/#memory-for-slow-connections) é insuficiente
- [ ] **Logs:** O Hub mantém os logs da inicialização atual e das dez anteriores e [no máximo 12 MiB para cada inicialização](/docs/self-hosting/services/#check-status-and-logs). Colete-os em outro sistema se precisar de mais.

## Testar o resultado {#test-the-result}

Rode estes comandos no seu próprio computador, com o nome do seu Hub:

```bash
curl -s https://hub.example.com/readyz
curl -s -o /dev/null -w '%{http_code}\n' https://hub.example.com/metrics
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:<worker>
```

O primeiro comando exibe `ok`. O segundo exibe `404` ou `403`. O último exibe o tempo que uma mensagem leva para ir até o Worker e voltar.

## Páginas relacionadas {#related}

- [Resolver problemas de serviços e contêineres](/docs/troubleshooting/services-and-containers/): o Hub não inicia ou não pode ser acessado.
- [Rodar em um contêiner](/docs/self-hosting/containers/): o mesmo Hub com Docker ou Compose.
- [Referência de configuração](/docs/self-hosting/configuration-reference/): todas as chaves, métricas e endpoints de verificação de integridade.

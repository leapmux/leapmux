---
title: "Modos de execução"
description: "Compare os quatro modos do comando leapmux (hub, worker, solo e dev): o que cada um roda, quem precisa fazer login e quais recursos cada um tem."
type: docs
weight: 2
source_blob: 39f1809fd9f09db756f4a5e34b53972d253604bf
---

O comando `leapmux` tem quatro modos. O modo determina quais partes do LeapMux rodam em uma máquina e quem precisa fazer login. Esta página compara os modos para quem opera um servidor.

Se você só quer saber como rodar o LeapMux para uso próprio, leia a página [Escolher um tipo de instalação](/docs/getting-started/choose-a-setup/).

## Os quatro modos {#the-four-modes}

| Modo | O que roda | Uso |
| --- | --- | --- |
| `hub` | O servidor em que as pessoas fazem login, sem agentes | Uma equipe ou as suas próprias máquinas atrás de firewalls |
| `worker` | O programa que roda agentes e terminais, conectado a um Hub | Cada máquina que contém o seu código |
| `solo` | Um Hub e um Worker em um único programa, para uma única pessoa | O seu próprio computador |
| `dev` | Um Hub e um Worker em um único programa, com contas | Um teste ou um único contêiner com tudo |

Inicie um modo com `leapmux daemon <mode> start`, por exemplo:

```bash
leapmux daemon hub start
```

`leapmux up` e `leapmux down` são formas curtas de `leapmux daemon solo start` e `leapmux daemon solo stop`. Depois de iniciado, o LeapMux roda como [um serviço em segundo plano](/docs/self-hosting/services/). [Em um contêiner](/docs/self-hosting/containers/), a variável `LEAPMUX_MODE` seleciona o modo.

{{< callout type="warning" >}}
Um novo Hub no modo `hub` ou `dev` pertence à primeira pessoa que o abrir. Por padrão, os dois modos também escutam em todas as redes da máquina. [Crie o administrador](/docs/self-hosting/recover/#create-the-first-administrator) antes de iniciar o Hub.
{{< /callout >}}

## Rede e login {#network-and-sign-in}

| | `hub` | `worker` | `solo` | `dev` |
| --- | --- | --- | --- | --- |
| Escuta em | `:4327`, todas as redes | Nada | `127.0.0.1:4327`, somente este computador | `:4327`, todas as redes |
| Login em um navegador | Uma conta | | A senha da conta `solo`, que você define na primeira visita | Uma conta |
| Login no mesmo computador, pelo socket local | Uma conta | | Nenhum | Uma conta |
| Adicionar um endereço sem reiniciar | Não | | Sim, em **Network Access** | Não |

Somente a conta do sistema operacional que roda o LeapMux pode usar o socket local do modo `solo`. O LeapMux Desktop no modo Solo usa esse socket e, por padrão, não abre nenhuma porta de rede. Para acessar uma instância `solo` a partir de outro dispositivo, consulte [Usar um celular ou outro computador](/docs/machines/phone-and-other-devices/).

## Recursos de cada modo {#features-of-each-mode}

| | `hub` | `solo` | `dev` |
| --- | --- | --- | --- |
| Worker próprio, sem registro | Não | Sim | Sim |
| [Mais Workers](/docs/machines/outbound-worker/) podem se conectar | Sim | Sim | Sim |
| Várias contas | Sim | Não | Sim |
| Novas pessoas podem se cadastrar por conta própria | Desativado por padrão | Não | Ativado por padrão |
| [Chaves de acesso](/docs/security/authentication/) e [provedores de login](/docs/self-hosting/sign-in-providers/) | Sim | Não | Sim |
| E-mail, recuperação de conta e proteção contra bots | Sim | Não | Sim |
| [Acesso para aplicativos](/docs/self-hosting/app-authorization/) | Sim | Sim | Sim |
| [PostgreSQL, MySQL e outros bancos de dados](/docs/self-hosting/configuration/) | Sim | Sim | Sim |

Para várias pessoas, use `hub` e rode os Workers em outras máquinas. No modo `dev`, os agentes rodam com a mesma conta do sistema operacional que o Hub e, portanto, podem ler o banco de dados e as chaves dele.

## Arquivos de cada modo {#files-of-each-mode}

Cada modo tem o próprio arquivo de configuração e o próprio diretório de dados:

```text
~/.config/leapmux/<mode>/<mode>.yaml
~/.local/share/leapmux/<mode>/
```

- O arquivo de configuração é opcional. A página [Configuração](/docs/self-hosting/configuration/) explica como usá-lo.
- Nos modos `solo` e `dev`, o diretório de dados contém os diretórios `hub/` e `worker/`. Mantenha os dois juntos ao copiar ou mover os dados.
- Um diretório de dados pertence a um único modo. Não é possível iniciar o modo `hub` com os dados do modo `solo`, e nenhum comando converte os dados.

A página [Referência da CLI](/docs/reference/cli-reference/) lista todos os caminhos, inclusive os do Windows.

## Páginas relacionadas {#related}

- [Hospedar um Hub no seu servidor](/docs/guides/host-a-hub/): configure o modo `hub` e dois Workers do início ao fim.
- [Rodar como serviço](/docs/self-hosting/services/): inicialização, status, logs e configurações de um modo.
- [Referência de configuração](/docs/self-hosting/configuration-reference/): todas as opções de cada modo.
- [`leapmux daemon`](/docs/reference/commands/daemon/): todos os comandos e opções de cada modo.

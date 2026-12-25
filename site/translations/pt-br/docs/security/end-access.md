---
title: "Encerrar o acesso"
description: "O que fazer após o roubo de um dispositivo com LeapMux e como encerrar o acesso de um aplicativo, navegador, Worker ou usuário, ou todas as credenciais do Hub."
type: docs
weight: 3
source_blob: c05e3682102ea7f7275a107e4d330d3371b82084
---

Esta página mostra o que fazer quando um dispositivo é roubado e como encerrar qualquer outro acesso à sua conta ou a um Hub.

## Um dispositivo foi roubado {#a-device-was-stolen}

Execute estas etapas em outro dispositivo, nesta ordem. Se o dispositivo roubado usava o LeapMux somente no modo Solo, o Hub também estava nele, e apenas a etapa 5 ajuda.

1. **Remova a chave de acesso do dispositivo.** Abra **Preferences → Account**. Em **Passkeys**, clique em **Remove** ao lado da chave de acesso. Faça isso primeiro, porque uma chave de acesso continua funcionando depois de uma alteração da senha. Se for a sua única chave de acesso e você não tiver uma senha, o LeapMux pedirá uma nova senha aqui.
2. **Cancele o registro do Worker do dispositivo,** se ele rodava um. Na seção **Workers** da barra lateral, abra o menu da máquina e escolha **Deregister…**. Sem esta etapa, alguém com os arquivos do dispositivo ainda pode obter credenciais que agem em seu nome. Se você tiver outro Worker, o aplicativo cria uma [nova chave dos títulos](/docs/self-hosting/managing-workers/#remove-a-worker) depois desta etapa; por isso, o dispositivo não consegue ler os títulos que você escrever para os seus workspaces a partir desse momento. Sem outro Worker, a chave antiga dos títulos continua em uso até você adicionar um. Depois que o aplicativo criar a nova chave, baixe a sua Recovery Key novamente, como explica a seção [Salvar a sua Recovery Key](/docs/preferences/account/#save-your-recovery-key).
3. **Altere a sua senha.** Em **Password**, digite uma nova senha e clique em **Change Password**. Isso encerra todas as outras sessões, todas as credenciais de aplicativos e todos os tokens de serviço, inclusive os que o ladrão criou nesse meio-tempo.
4. **Verifique a sua conta.** Confirme que o endereço de e-mail, as chaves de acesso e as contas vinculadas são seus, que **Sessions** mostra somente a sessão com o rótulo **This session** e que você conhece todas as máquinas em **Workers**.
5. **Encerre o acesso que o LeapMux não controla.** O dispositivo também continha o login dos seus agentes de programação, chaves SSH e tokens do Git. Revogue cada um deles no respectivo provedor e remova a chave SSH do dispositivo das suas outras máquinas.

**Se você não conseguir fazer login,** ou se o LeapMux não aceitar nenhuma comprovação da sua identidade, [recupere a sua conta](/docs/preferences/account/) com o link **Can't sign in?** na página de login. O link existe somente quando o Hub pode enviar e-mails. Uma recuperação realiza as etapas 1 e 3 juntas. Execute a etapa 2 depois dela.

**Um administrador** também pode executar as etapas de 1 a 3 para você:

```bash
leapmux admin worker list --user alice
leapmux admin worker deregister <worker>
leapmux admin user reset-password alice
```

`reset-password` pede uma nova senha, exclui todas as chaves de acesso e encerra todas as sessões, credenciais de aplicativos, tokens de serviço e tokens de delegação do usuário. `admin worker deregister` não pode substituir a [chave dos títulos](/docs/self-hosting/managing-workers/#remove-a-worker) do usuário. Se o usuário tiver outro Worker, o aplicativo substitui a chave na próxima vez que o usuário abrir o aplicativo.

O disco de um Worker roubado contém conversas e saída de terminais sem criptografia. Use a criptografia de disco do sistema operacional em todos os Workers.

## Encerrar um tipo específico de acesso {#end-one-kind-of-access}

| O que você quer encerrar | No aplicativo | Com um comando |
| --- | --- | --- |
| Um aplicativo em um único computador ou um token de serviço | **Preferences → Apps → Revoke** | Para o comando `leapmux`: `leapmux auth logout` nesse computador |
| Um aplicativo em todos os lugares | **Preferences → Apps → Disconnect** | |
| Um dos seus navegadores ou o LeapMux Desktop em um único computador | **Preferences → Account → Sessions → Sign Out** | `leapmux auth revoke-session <session>` |
| Todos os seus outros navegadores e aplicativos para desktop | **Preferences → Account → Sessions → Sign Out All Others** | |
| Todos os seus navegadores e aplicativos, exceto o que você está usando agora | **Preferences → Account → Change Password** | `leapmux auth change-password` |
| Um Worker | **Deregister…** no menu da máquina | `leapmux worker deregister <worker>` |
| Um navegador de outro usuário | | `leapmux admin session revoke <session>` |
| Todos os navegadores e aplicativos de um usuário | | `leapmux admin session revoke-user <user>` |
| Todos os navegadores, aplicativos e chaves de acesso de um usuário | | `leapmux admin user reset-password <user>` |
| Todas as credenciais no Hub | | [Rotacione o pepper](/docs/security/encryption-and-data/#end-every-credential-at-once) |

O encerramento é imediato. O Hub também fecha todas as conexões abertas dessa credencial, portanto um aplicativo não pode continuar lendo por um canal que já tinha aberto. Uma alteração feita com `leapmux recover` chega a um Hub em execução em poucos segundos.

- **Uma nova senha** não remove as suas chaves de acesso. Ela também não encerra o acesso de um Worker, que tem uma credencial própria.
- **A remoção de uma chave de acesso** não encerra um login já feito com ela. Encerre esse login em **Sessions**.
- **O encerramento de uma sessão** não remove a senha nem a chave de acesso com a qual ela foi criada. Quem tem uma delas pode fazer login novamente, portanto isso não basta depois de um roubo.

## Páginas relacionadas {#related}

- A página [Login e elevação](/docs/security/authentication/) explica cada credencial e quanto tempo ela dura por si só.
- A página [Conta e aplicativos conectados](/docs/preferences/account/) mostra onde ficam, no aplicativo, as chaves de acesso, a senha e os aplicativos conectados.
- A página [Administrar um Hub em execução](/docs/self-hosting/admin-cli/) apresenta os comandos para usuários e tokens.

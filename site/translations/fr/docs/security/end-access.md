---
title: "Mettre fin à un accès"
description: "Que faire si un appareil avec LeapMux est volé, et comment mettre fin à un accès : application, navigateur, Worker, utilisateur, ou tous les accès du Hub."
type: docs
weight: 3
source_blob: e8f88c8fec1344b6b7e496a4ac219f2c1677a4d6
---

Cette page indique ce qu’il faut faire en cas de vol d’un appareil, et comment mettre fin à tout autre accès à votre compte ou à un Hub.

## Un appareil a été volé {#a-device-was-stolen}

Effectuez ces étapes sur un autre appareil, dans cet ordre. Si l’appareil n’utilisait LeapMux qu’en mode Solo, son Hub se trouvait aussi sur l’appareil, et seule l’étape 6 est utile.

1. **Supprimez la clé d’accès de l’appareil.** Ouvrez **Preferences → Account**. Sous **Passkeys**, cliquez sur **Remove** à côté de la clé d’accès. Commencez par cette étape, car une clé d’accès fonctionne toujours après une modification du mot de passe. S’il s’agit de votre seule clé d’accès et que vous n’avez pas de mot de passe, LeapMux vous demande ici un nouveau mot de passe.
2. **Annulez l’enregistrement du Worker de l’appareil,** s’il en exécutait un. Dans la section **Workers** de la barre latérale, ouvrez le menu de la machine et choisissez **Deregister…**. Sans cette étape, une personne qui détient les fichiers de l’appareil peut toujours obtenir des identifiants qui agissent en votre nom. Une fois l’enregistrement annulé, l’appareil ne reçoit plus aucune modification des titres de vos espaces de travail ni de la [mémoire partagée](/docs/workspace/shared-memory/). Il conserve la copie qu’il possède. S’il s’agissait de votre seule machine, [vous perdez les titres et la mémoire](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles) : l’application vous demande donc une confirmation supplémentaire.
3. **Modifiez votre mot de passe.** Sous **Password**, saisissez un nouveau mot de passe, puis cliquez sur **Change Password**. Cette action met fin à toutes les autres sessions et invalide tous les identifiants d’application et tous les jetons de service, y compris ceux que le voleur a créés entre-temps.
4. **Vérifiez votre compte.** Assurez-vous que l’adresse e-mail, les clés d’accès et les comptes associés sont bien les vôtres, que **Sessions** n’affiche que la session portant la mention **This session**, et que vous connaissez chaque machine sous **Workers**.
5. **Vérifiez vos automatisations sur chaque Worker.** Passez en revue les automatisations de chaque machine, et mettez en pause ou supprimez celles que vous ne reconnaissez pas. Une automatisation continue de s’exécuter sur son Worker après que vous avez mis fin à l’accès d’une application ou d’un appareil.
6. **Mettez fin aux accès que LeapMux ne contrôle pas.** L’appareil contenait aussi les identifiants de vos agents de programmation, des clés SSH et des jetons Git. Révoquez chacun de ces éléments auprès de son fournisseur, et supprimez de vos autres machines la clé SSH de l’appareil.

**Si vous ne pouvez pas vous connecter,** ou si LeapMux n’accepte aucune preuve de votre identité, [récupérez votre compte](/docs/preferences/account/) avec le lien **Can't sign in?** de la page d’authentification. Ce lien n’existe que lorsque le Hub peut envoyer des e-mails. Une récupération effectue à la fois les étapes 1 et 3. Effectuez ensuite l’étape 2.

**Un administrateur** peut aussi effectuer les étapes 1 à 3 à votre place :

```bash
leapmux admin worker list --user alice
leapmux admin worker deregister <worker>
leapmux admin user reset-password alice
```

`reset-password` demande un nouveau mot de passe, supprime toutes les clés d’accès, met fin à toutes les sessions et invalide tous les identifiants d’application, jetons de service et jetons de délégation de l’utilisateur. Ajoutez `--remove-only-copy` à `admin worker deregister` lorsque l’appareil était la seule machine de l’utilisateur. L’utilisateur n’a alors plus ni titres d’espaces de travail ni mémoire partagée dans LeapMux.

Le disque d’un Worker volé contient en clair les conversations, la sortie des terminaux, les titres de tous vos espaces de travail et la mémoire partagée. Utilisez le chiffrement de disque du système d’exploitation sur chaque Worker.

## Mettre fin à un type d’accès précis {#end-one-kind-of-access}

| Accès auquel mettre fin | Dans l’application | Avec une commande |
| --- | --- | --- |
| Une application sur un ordinateur, ou un jeton de service | **Preferences → Apps → Revoke** | Pour la commande `leapmux` : `leapmux auth logout` sur cet ordinateur |
| Une application partout | **Preferences → Apps → Disconnect** | |
| L’un de vos navigateurs, ou LeapMux Desktop sur un ordinateur | **Preferences → Account → Sessions → Sign Out** | `leapmux auth revoke-session <session>` |
| Tous vos autres navigateurs et applications de bureau | **Preferences → Account → Sessions → Sign Out All Others** | |
| Tous vos navigateurs et toutes vos applications, sauf celui ou celle que vous utilisez actuellement | **Preferences → Account → Change Password** | `leapmux auth change-password` |
| Un Worker | **Deregister…** dans le menu de la machine | `leapmux worker deregister <worker>` |
| Un navigateur d’un autre utilisateur | | `leapmux admin session revoke <session>` |
| Tous les navigateurs et toutes les applications d’un utilisateur | | `leapmux admin session revoke-user <user>` |
| Tous les navigateurs, toutes les applications et toutes les clés d’accès d’un utilisateur | | `leapmux admin user reset-password <user>` |
| Tous les identifiants du Hub | | [Renouveler le pepper](/docs/security/encryption-and-data/#end-every-credential-at-once) |

L’effet est immédiat. Le Hub ferme aussi chaque connexion ouverte avec ces identifiants : une application ne peut donc pas continuer à lire par un canal qu’elle a ouvert auparavant. Une modification effectuée par `leapmux recover` est prise en compte par un Hub en cours d’exécution en quelques secondes.

- **Un nouveau mot de passe** ne supprime pas vos clés d’accès. Il ne met pas fin non plus à l’accès d’un Worker, car celui-ci possède ses propres identifiants.
- **La suppression d’une clé d’accès** ne met pas fin à une session que cette clé a déjà ouverte. Mettez-y fin sous **Sessions**.
- **La fin d’une session** ne supprime ni le mot de passe ni la clé d’accès qui a ouvert cette session. Une personne qui détient l’un d’eux peut se connecter de nouveau : cette mesure ne suffit donc pas après un vol.

## Pages associées {#related}

- La page [Authentification et élévation de privilèges](/docs/security/authentication/) explique chaque type d’identifiants et sa durée de validité.
- La page [Compte et applications connectées](/docs/preferences/account/) présente, dans l’application, les clés d’accès, le mot de passe et les applications connectées.
- La page [Administrer un Hub en cours d’exécution](/docs/self-hosting/admin-cli/) contient les commandes relatives aux utilisateurs et aux jetons.

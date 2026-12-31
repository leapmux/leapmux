---
title: "Authentification et élévation de privilèges"
description: "Qui peut se connecter à un Hub LeapMux, pourquoi il redemande votre mot de passe, quels identifiants peuvent agir en votre nom et leur durée de validité."
type: docs
weight: 2
source_blob: 15b66a04c1edbcd1b31623d9c00368a50625f69c
---

Cette page répond à trois questions : qui peut se connecter, pourquoi LeapMux vous redemande parfois votre mot de passe, et ce qui peut agir en votre nom, et pendant combien de temps.

Un appareil a été volé ? Consultez la page [Mettre fin à un accès](/docs/security/end-access/).

## Qui peut se connecter {#who-can-sign-in}

| Mode d’exécution de LeapMux | Qui a accès |
| --- | --- |
| Mode Solo | Un seul compte, nommé `solo`. Les programmes de votre compte du système d’exploitation n’ont pas besoin de s’authentifier. Un navigateur web a besoin du mot de passe. Consultez la section [Mode Solo](/docs/security/trust-model/#solo-mode). |
| Un Hub pour plusieurs personnes | Toutes les personnes qui ont un compte. |

Sur un nouveau Hub, le premier visiteur crée le premier compte, et ce compte est celui de l’administrateur. [Créez donc l’administrateur](/docs/self-hosting/recover/#create-the-first-administrator) avant que d’autres personnes puissent accéder au Hub. Ensuite, les inscriptions sont fermées. Un administrateur [crée chaque compte](/docs/self-hosting/admin-cli/#create-an-account) ou ouvre les inscriptions à tous.

Une personne se connecte par l’un des moyens suivants :

- **Un mot de passe :** de 8 à 128 caractères ASCII imprimables.
- **Une clé d’accès :** elle fonctionne dans un navigateur web, à l’adresse indiquée dans `public_url`. Cette adresse nécessite un nom de domaine et HTTPS. Un Hub sans `public_url` n’accepte les clés d’accès qu’à l’adresse `http://localhost`. Les clés d’accès ne fonctionnent ni dans LeapMux Desktop ni en mode Solo.
- **Un fournisseur d’identité,** comme GitHub ou le compte de votre entreprise. Un administrateur [ajoute le fournisseur](/docs/self-hosting/sign-in-providers/).

Lorsque le Hub peut envoyer des e-mails, un nouvel utilisateur doit confirmer son adresse e-mail avant que son compte fonctionne. Les administrateurs en sont dispensés.

Une session prend fin lorsque personne ne l’utilise pendant 7 jours. Le paramètre `session_duration_seconds` modifie cette durée.

## Pourquoi LeapMux redemande votre mot de passe {#why-leapmux-asks-for-your-password-again}

LeapMux vous demande de prouver de nouveau votre identité avant une action sensible, même si vous êtes déjà connecté. C’est l’**élévation de privilèges**. Elle limite ce qu’une autre personne peut faire avec votre navigateur ouvert ou avec une copie de votre cookie de session. Sans preuve d’identité, cette personne ne peut ni modifier votre mot de passe ni administrer le Hub, mais elle peut toujours utiliser vos agents, vos terminaux et vos fichiers.

Une preuve est valable pendant **{{< duration elevation-window >}}**. Chaque action sensible prolonge cette durée, mais jamais au-delà de {{< duration elevation-cap >}} après la preuve. Une authentification par mot de passe ou par clé d’accès tient lieu de preuve pendant {{< duration fresh-authentication-window >}}.

{{< screenshot src="preferences-admin" alt="La page Network Access sous Administration dans Preferences. En haut, un bandeau indique que la session est vérifiée jusqu’à une heure donnée et comporte un bouton End Now." caption="Cliquez sur End Now lorsque vous quittez un ordinateur partagé." >}}

### Actions qui exigent une élévation {#what-needs-elevation}

- Modifier ou définir un mot de passe, modifier l’adresse e-mail et dissocier un fournisseur d’identité
- Ajouter, renommer et supprimer une clé d’accès
- Autoriser une application à utiliser votre compte
- Enregistrer un Worker : approuver son code, créer une clé d’enregistrement, connecter une machine SSH pour la première fois ou activer **Run local Worker on this device**
- Enregistrer une application, la modifier, s’en porter garant et choisir si elle peut demander une élévation
- Administrer le Hub, y compris en simple lecture

Certaines actions ne font que retirer un accès. Elles n’exigent aucune élévation, car vous devez pouvoir les effectuer rapidement : **Revoke**, **Disconnect** et **Retire** pour une application, **Sign Out** pour une session, **Deny** pour le code d’un nouveau Worker, et **Deregister…** pour un Worker.

### Comment prouver votre identité {#how-you-prove-your-identity}

| Votre compte comporte | Preuve d’identité à fournir |
| --- | --- |
| Un mot de passe | Le mot de passe |
| Une clé d’accès | La clé d’accès |
| Uniquement un fournisseur d’identité associé | Une nouvelle authentification auprès de ce fournisseur |
| Aucun de ces éléments | Vous ne pouvez pas prouver votre identité. Dans les {{< duration fresh-authentication-window >}} qui suivent une authentification, vous pouvez ajouter un premier mot de passe ou une première clé d’accès si votre adresse e-mail est vérifiée. |

En mode Distributed, LeapMux Desktop ouvre votre navigateur web à cette fin.

Un fournisseur d’identité constitue une preuve faible. Il montre seulement que votre navigateur y est toujours connecté. Il est par exemple impossible de demander à GitHub d’exiger de nouveau le mot de passe. Ajoutez un mot de passe ou une clé d’accès pour obtenir une véritable seconde vérification.

### L’élévation en ligne de commande {#elevation-on-the-command-line}

Une commande ne demande jamais votre mot de passe dans le terminal. Lorsqu’elle a besoin d’une élévation, elle ouvre votre navigateur, ou elle affiche une adresse et un code court que vous saisissez dans n’importe quel navigateur. Une fois que vous y avez confirmé votre identité, la commande se poursuit.

- **Des identifiants ne peuvent pas se confirmer eux-mêmes.** Seul un navigateur connecté à votre compte peut confirmer. Une personne qui vole le fichier d’identifiants ne peut donc pas obtenir une nouvelle élévation, mais elle peut utiliser une élévation encore valable.
- **Un script n’a personne pour confirmer.** Une commande qui a besoin d’une élévation échoue immédiatement lorsqu’elle s’exécute sans terminal. Concevez vos tâches de sorte qu’elles n’exigent aucune élévation.
- **Un onglet de LeapMux n’obtient jamais d’élévation.** Aucune élévation n’est possible avec les identifiants d’un agent ou d’un terminal.

Six commandes d’administration n’acceptent qu’une session de navigateur ou une authentification effectuée avec `leapmux auth login`, car elles créent des comptes ou permettent d’en prendre le contrôle :

- `admin user create`, `reset-password`, `grant-admin` et `revoke-admin`
- `admin user update` avec `--email` ou `--email-verified`
- `admin api-token issue`, car un jeton émis pour un compte agit au nom de son propriétaire

Pour ces commandes, le Hub refuse les jetons de service et les autres applications, même avec une élévation.

## Ce qui peut agir en votre nom, et pendant combien de temps {#what-can-act-as-you-and-for-how-long}

| Identifiants | Détenteur | Portée | Durée de validité |
| --- | --- | --- | --- |
| Session | Votre navigateur ou LeapMux Desktop. [**Sessions**](/docs/preferences/account/#sign-out-another-device) affiche chacune d’elles. | Tout ce que contient votre compte | 7 jours sans utilisation |
| Identifiants d’application | La commande `leapmux` après une authentification, ou une [application connectée](/docs/preferences/account/#connected-apps) | Les [autorisations](/docs/self-hosting/app-authorization/) que vous avez accordées | {{< duration refresh-token digits >}} sans utilisation, et au plus {{< duration absolute-cap digits >}} |
| Jeton de service | Un script. Un administrateur [émet ce jeton](/docs/self-hosting/admin-cli/#issue-a-token-for-a-script) | Les autorisations que l’administrateur a choisies | La durée indiquée dans `--ttl`, au plus {{< duration absolute-cap digits >}}. Si le mot de passe du compte change, le jeton perd sa validité plus tôt. |
| Jeton de délégation | Un Worker, pour la commande `leapmux` dans ses onglets d’agent et de terminal | [Tous les Workers et tous les espaces de travail du propriétaire](/docs/security/trust-model/#what-an-agent-can-reach), sans l’administration | {{< duration access-token digits >}}. Le Worker le renouvelle tant que l’un de ces onglets est ouvert. |
| Identifiants de Worker | Un Worker, dans `credentials.json` | La connexion de ce Worker, et de nouveaux jetons de délégation pour son propriétaire | Jusqu’à l’annulation de l’enregistrement du Worker |

Les identifiants d’application comportent deux secrets. Le jeton d’accès fonctionne pendant {{< duration access-token >}}. Le jeton d’actualisation permet d’en obtenir un nouveau. Si quelqu’un utilise un ancien jeton d’actualisation plus de 60 secondes après son remplacement, le Hub y voit un vol et invalide ces identifiants.

Certains secrets n’ont qu’une courte durée de vie :

- **Le code d’autorisation** d’une application fonctionne pendant {{< duration authorization-code-ttl >}}.
- **Un code d’appareil** fonctionne pendant {{< duration device-code-ttl >}}.
- **Le code d’un nouveau Worker** fonctionne pendant {{< duration registration-code-ttl >}}. Il ne donne aucun accès tant que vous ne l’avez pas approuvé.
- **La clé d’enregistrement** d’un Worker fonctionne pendant {{< duration registration-key-ttl >}}.

### Ce qu’une application ne peut jamais faire {#what-an-app-can-never-do}

Une application obtient une partie de vos propres droits. Elle n’obtient jamais un droit que vous n’avez pas. Aucune autorisation relative à votre compte ne permet à une application d’effectuer les actions suivantes :

- Ajouter ou supprimer une clé d’accès
- Modifier votre adresse e-mail
- Dissocier un fournisseur d’identité
- Mettre fin à l’accès d’une autre application
- Voir vos sessions ou mettre fin à l’une d’elles. La commande `leapmux` fait exception : après `leapmux auth login`, elle peut faire les deux.

Une application dotée d’une autorisation `admin:` agit pour un administrateur : elle peut donc en faire davantage sur le Hub. Elle peut, par exemple, mettre hors service d’autres applications, supprimer des comptes ou retirer un fournisseur d’identité.

Votre mot de passe ne figure pas dans cette liste. Une application dotée de l’autorisation `account:write` peut le modifier si son enregistrement permet l’élévation et si vous confirmez dans le navigateur. Lorsque vous mettez fin à l’accès de l’application, le nouveau mot de passe reste en place. N’accordez à la fois `account:write` et l’élévation qu’à une application à laquelle vous confieriez l’ensemble de votre compte.

Les autorisations `memory:write` et `automation:write` exigent la même prudence. Une application qui dispose de `memory:write` peut écrire les [instructions](/docs/workspace/shared-memory/) que vos agents suivent sur toutes les machines, et une application qui dispose de `automation:write` peut planifier des [automatisations](/docs/automations/) qui exécutent des commandes et démarrent des agents même après la déconnexion de l’application.

Les points de terminaison de réception des webhooks d’automatisation n’acceptent que des jetons Bearer OAuth dotés de `automation:fire` (pour les points de terminaison Doorbell) ou de `automation:deposit` (pour les points de terminaison Sealed Mailbox) et refusent toujours les cookies de session de navigateur. La gestion des abonnements Web Push et des canaux de messagerie sur un Worker exige une session directe du propriétaire disposant de `worker:admin` ; les agents dans les onglets ne peuvent ni créer, ni modifier, ni supprimer de canaux de notification.

Lorsque le Hub peut envoyer des e-mails et que votre adresse est vérifiée, il vous écrit chaque fois qu’une application obtient des identifiants pour votre compte, et chaque fois qu’un Worker est enregistré. Un Worker conserve son accès lorsque vous modifiez votre mot de passe : [annulez donc l’enregistrement](/docs/machines/workers/#remove-a-machine) d’un Worker que vous ne connaissez pas.

## Protection contre les attaques par force brute {#protection-against-guessing}

- **Limitation de débit :** le Hub limite les mots de passe erronés, les captchas refusés par reCAPTCHA v3 ou Turnstile, les échecs de preuve d’identité, les modifications de l’adresse e-mail, les codes erronés saisis pour un nouveau Worker et les requêtes sans authentification. Certaines limites s’appliquent par adresse IP. En IPv6, une limite compte chaque réseau /64 comme une seule adresse. Derrière un proxy inverse, définissez `trusted_proxy_ranges`. Sinon, le Hub voit une seule adresse pour tous les utilisateurs, et les mots de passe erronés d’une seule personne peuvent bloquer l’accès de tous.
- **Noms d’utilisateur et adresses e-mail :** une authentification refusée prend le même temps, que le nom d’utilisateur existe ou non. Lorsque le Hub peut envoyer des e-mails, une inscription avec une adresse déjà associée à un compte obtient la même réponse qu’avec une nouvelle adresse, et le Hub écrit au propriétaire de l’adresse. Une inscription indique toutefois si un nom d’utilisateur est déjà pris.
- **Clés d’accès :** une authentification par clé d’accès ne demande aucun nom d’utilisateur : un tiers ne peut donc pas s’en servir pour découvrir quels comptes possèdent une clé d’accès. Le Hub refuse avec le même message une clé d’accès inconnue, une clé d’accès supprimée et la clé d’accès d’un compte supprimé. Son journal en indique la raison.
- **Captcha :** un captcha protège l’authentification, l’inscription et la récupération de compte. Le captcha intégré nécessite HTTPS : définissez donc `public_url` sur l’adresse HTTPS. Sans ce paramètre, le Hub accepte une authentification sans captcha et écrit un avertissement dans son journal.

La page [Référence de configuration](/docs/self-hosting/configuration-reference/#rate-limits) indique les valeurs et les règles exactes.

## Liste de contrôle pour les administrateurs {#checklist-for-administrators}

1. Rendez le Hub accessible via HTTPS, et définissez `public_url`, `secure_cookies` et `trusted_proxy_ranges`. Consultez la page [Proxy inverse](/docs/self-hosting/reverse-proxy/).
2. Créez l’administrateur avant que d’autres personnes puissent accéder au Hub.
3. Sauvegardez ensemble la base de données et `encryption.key`, et conservez la copie sous forme chiffrée. Consultez la page [Mise à niveau, sauvegarde et désinstallation](/docs/self-hosting/upgrade-backup-remove/).
4. N’enregistrez pas d’identifiants dotés d’autorisations `admin:` sous un compte du système d’exploitation qui exécute aussi des agents.
5. Traitez une clé d’enregistrement et le fichier `credentials.json` d’un Worker comme des mots de passe.
6. Exécutez chaque Worker avec un compte qui n’est pas `root` et qui ne peut pas utiliser `sudo` sans mot de passe. Consultez la section [Ce à quoi un agent peut accéder](/docs/security/trust-model/#what-an-agent-can-reach).
7. Montrez à vos utilisateurs comment [vérifier une clé de Worker modifiée](/docs/machines/workers/).
8. Au départ d’une personne, exécutez `leapmux admin user delete <user>`. Cette commande invalide tous les identifiants de l’utilisateur, annule l’enregistrement de tous ses Workers et supprime ses espaces de travail.

## Pages associées {#related}

- La page [Mettre fin à un accès](/docs/security/end-access/) montre comment mettre fin à chaque type d’accès et ce qu’il faut faire après un vol.
- La page [Compte et applications connectées](/docs/preferences/account/) présente chaque étape dans l’application : clés d’accès, récupération et autorisations des applications.
- La page [Modèle de confiance](/docs/security/trust-model/) indique ce que le Hub peut voir et ce que le chiffrement ne protège pas.
- La page [Administrer un Hub en cours d’exécution](/docs/self-hosting/admin-cli/) contient les commandes relatives aux comptes et aux jetons.

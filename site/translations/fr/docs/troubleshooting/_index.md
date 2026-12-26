---
title: "Dépannage"
description: "Repérez ce que vous voyez à l’écran, vérifiez sans rien modifier et trouvez la solution. Découvrez où lire les journaux et comment signaler un problème."
type: docs
weight: 10
sidebar:
  open: false
source_blob: 4a317fad0aa19db18c8896a0ec578f22e352d60f
---

Repérez dans l’un des tableaux ce que vous voyez à l’écran, puis effectuez la vérification indiquée à côté. Cliquez ensuite sur le symptôme pour ouvrir sa solution. Aucune vérification ne modifie votre installation.

## Problèmes les plus fréquents {#the-most-frequent-problems}

Ces vérifications ne nécessitent aucune commande `leapmux`.

| Ce que vous voyez | À vérifier d’abord |
| --- | --- |
| [Le lanceur affiche « No agents available », ou votre agent n’y figure pas](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) | Ouvrez un onglet de terminal dans LeapMux et démarrez-y votre agent, par exemple avec `claude`. |
| [Vos agents se sont arrêtés lorsque vous avez fermé la fenêtre](/docs/troubleshooting/desktop-app/#my-agents-stopped-when-i-closed-the-window) | Le paramètre **Menu bar icon** (macOS) ou **Tray icon** est-il activé dans **Preferences → Desktop** ? |
| [Un agent ne fait rien après l’envoi d’un message](/docs/troubleshooting/agents-and-terminals/#my-message-waits-and-the-agent-does-nothing) | Regardez au-dessus du composer, la zone de saisie de la discussion. L’agent vous demande-t-il quelque chose, ou la file d’attente est-elle en pause ? |
| [Une machine est signalée par un point rouge dans la section **Workers**](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline) | La machine est-elle allumée, sortie de veille et connectée au réseau ? |
| [LeapMux Desktop ne se connecte pas](/docs/troubleshooting/desktop-app/) | Lisez le message situé sous le bouton **Connect**. |

## Trouver la bonne page {#find-the-right-page}

```mermaid
flowchart TD
  Open{"LeapMux s’ouvre-t-il ?"}
  Open -- "Non, l’application de bureau ne s’ouvre pas" --> Desktop["LeapMux Desktop"]
  Open -- "Non, la page web ne s’ouvre pas" --> Services["Services et conteneurs"]
  Open -- "Je ne peux pas me connecter à mon compte" --> Auth["Authentification et données"]
  Open -- Oui --> Machine{"La machine est-elle connectée ?"}
  Machine -- Non --> Network["Machines et réseau"]
  Machine -- Oui --> What{"Qu’est-ce qui ne fonctionne pas ?"}
  What -- "Un agent ou un terminal" --> Agents["Agents et terminaux"]
  What -- "Un artefact ou son aperçu" --> Artifacts["Artefacts"]

  click Desktop "/docs/troubleshooting/desktop-app/"
  click Services "/docs/troubleshooting/services-and-containers/"
  click Auth "/docs/troubleshooting/auth-and-data/"
  click Network "/docs/troubleshooting/workers-and-network/"
  click Agents "/docs/troubleshooting/agents-and-terminals/"
  click Artifacts "/docs/troubleshooting/artifacts/"
```

Un point vert dans la section **Workers** de la barre latérale gauche signifie que la machine est connectée.

## Savoir quelle machine vérifier {#know-which-machine-to-check}

LeapMux comprend trois composants, qui peuvent s’exécuter sur trois ordinateurs différents. Une vérification n’est utile que sur le bon ordinateur.

| Composant | Rôle | Emplacement |
| --- | --- | --- |
| L’application | Affiche vos onglets | L’ordinateur ou le téléphone que vous avez devant vous |
| Le Worker | Exécute vos agents et vos terminaux | La machine qui contient votre code |
| Le Hub | Relie l’application aux Workers et conserve votre compte | Un serveur |

Avec LeapMux Desktop en mode Solo, ou avec `leapmux up`, les trois composants s’exécutent sur un seul ordinateur.

Si vous disposez de la [commande `leapmux`](/docs/cli/cli-guide/), commencez par exécuter `leapmux doctor` sur l’ordinateur que vous avez devant vous. Ce diagnostic vérifie le Hub, votre authentification, les clés de vos machines et chaque machine connectée. Les onglets de terminal de LeapMux disposent déjà de la commande, sauf dans la version `.AppImage` de LeapMux Desktop.

`leapmux doctor` peut afficher « no local daemon running » (aucun service en arrière-plan local en cours d’exécution). C’est normal lorsque vous utilisez LeapMux Desktop, ou lorsque votre Hub s’exécute sur un autre ordinateur.

## LeapMux Desktop {#leapmux-desktop}

Effectuez ces vérifications sur l’ordinateur qui exécute l’application. La page [Résoudre les problèmes de LeapMux Desktop](/docs/troubleshooting/desktop-app/) contient toutes les solutions.

| Ce que vous voyez | À vérifier d’abord |
| --- | --- |
| [L’application ne s’ouvre pas](/docs/troubleshooting/desktop-app/#leapmux-desktop-does-not-open) | Sous macOS et Linux, lancez l’application depuis un terminal et lisez sa sortie. |
| [Vous ne pouvez pas cliquer sur **Connect**, et l’application demande l’accès complet au disque](/docs/troubleshooting/desktop-app/#the-start-screen-asks-for-full-disk-access-macos) | Ouvrez Réglages Système → Confidentialité et sécurité → Accès complet au disque (System Settings → Privacy & Security → Full Disk Access). LeapMux Desktop est-il activé ? |
| [« the data directory is in use by another instance »](/docs/troubleshooting/desktop-app/#the-start-screen-says-the-data-directory-is-in-use-by-another-instance) | `leapmux daemon solo status` |
| [« cannot reach Hub »](/docs/troubleshooting/desktop-app/#the-start-screen-says-cannot-reach-hub) | Ouvrez la même adresse dans un navigateur web. |
| [L’application s’ouvre avec le mauvais Hub](/docs/troubleshooting/desktop-app/#the-app-opens-in-the-wrong-mode-or-with-the-wrong-hub) | Sur la page d’authentification, lisez l’adresse qui suit « Hub: ». |
| [Aucune icône dans la zone de notification sous Linux](/docs/troubleshooting/desktop-app/#the-tray-icon-does-not-appear-on-linux) | Lisez le message situé sous **Tray icon** dans **Preferences → Desktop**. |
| [Votre propre terminal ne trouve pas `leapmux`](/docs/troubleshooting/desktop-app/#a-terminal-says-that-leapmux-is-not-found) | Sous macOS, regardez la colonne **Terminal** dans **Preferences → Developer Tools**. L’interrupteur de cet ordinateur est-il activé ? |

## Agents et terminaux {#agents-and-terminals}

La page [Résoudre les problèmes d’agents et de terminaux](/docs/troubleshooting/agents-and-terminals/) contient toutes les solutions.

| Ce que vous voyez | À vérifier d’abord | Où |
| --- | --- | --- |
| [Un agent ne figure pas dans le lanceur](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) | `leapmux agent providers --worker name:<worker>` | Tout ordinateur connecté à votre compte |
| [Un agent ne démarre pas](/docs/troubleshooting/agents-and-terminals/#the-agent-fails-to-start) | Démarrez le même agent dans un onglet de terminal et lisez le message d’erreur. | La machine de l’agent |
| [Le premier message envoyé à ZCode échoue](/docs/troubleshooting/agents-and-terminals/#the-first-message-to-zcode-fails) | Ouvrez l’application de bureau ZCode. Y êtes-vous connecté à votre compte ? | La machine de l’agent |
| [Une commande ou une clé d’API fonctionne dans votre terminal, mais pas dans un agent](/docs/troubleshooting/agents-and-terminals/#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent) | Exécutez la commande dans un nouvel onglet de terminal de LeapMux. | La machine de l’agent |
| [Un onglet a disparu](/docs/workspace/tabs/#a-tab-is-gone) | Ouvrez le menu de la flèche de la barre d’onglets. Pouvez-vous cliquer sur **Reopen Closed Tab** ? | L’application |
| [Un terminal n’accepte aucune saisie et affiche « Press Enter to restart »](/docs/troubleshooting/agents-and-terminals/#a-terminal-takes-no-input-and-shows-press-enter-to-restart) | Le shell s’est terminé. Lisez les lignes situées au-dessus du message. | L’application |
| [Votre shell ne figure pas dans le lanceur](/docs/troubleshooting/agents-and-terminals/#my-shell-does-not-appear-in-the-launcher) | `leapmux terminal shells --worker name:<worker>` | Tout ordinateur connecté à votre compte |
| [`leapmux` affiche « no Hub selected »](/docs/troubleshooting/agents-and-terminals/#leapmux-says-no-hub-selected) | `leapmux whoami` | L’onglet ou le terminal où l’erreur apparaît |
| [« This Worker cannot run a browser »](/docs/self-hosting/worker-browser/) | Lisez la raison indiquée sous ce message dans l’onglet. | L’application |

## Machines et réseau {#machines-and-network}

La page [Résoudre les problèmes de machines et de réseau](/docs/troubleshooting/workers-and-network/) contient toutes les solutions.

Lorsqu’une machine est hors ligne, effectuez ces vérifications dans l’ordre indiqué. Remplacez `https://hub.example.com` par l’adresse de votre Hub.

1. Sur n’importe quel ordinateur connecté à votre compte, `leapmux worker list` indique quelles machines le Hub voit.
2. Sur la machine, `leapmux daemon worker status` indique si le Worker est en cours d’exécution et s’il est enregistré.
3. Sur la machine, `leapmux daemon worker logs -n 100` indique pourquoi le Worker ne peut pas se connecter.
4. Sur la machine, `curl -sI https://hub.example.com/` indique si le Hub répond.

Si vous avez ajouté la machine via SSH, exécutez `leapmux ssh list` sur un ordinateur connecté à votre compte au lieu d’effectuer les deuxième et troisième vérifications. Consultez ensuite la section [Une machine ne se connecte pas via SSH](/docs/troubleshooting/workers-and-network/#a-machine-does-not-connect-over-ssh).

| Ce que vous voyez | À vérifier d’abord | Où |
| --- | --- | --- |
| [Le Hub refuse une clé d’enregistrement](/docs/machines/outbound-worker/#when-registration-fails) | `leapmux admin worker reg-key list` | L’ordinateur d’un administrateur |
| [« Worker public key changed »](/docs/troubleshooting/workers-and-network/#leapmux-says-worker-public-key-changed) | `leapmux worker pins list` | L’ordinateur qui affiche le message |
| [« SSH host key changed »](/docs/machines/ssh-hosts/#ssh-host-key-changed) | `ssh-keygen -l -F <host>` affiche l’ancienne clé. | L’ordinateur qui ouvre la connexion SSH |
| [« Connection interrupted » pour une machine](/docs/troubleshooting/workers-and-network/#a-machine-is-online-but-says-connection-interrupted) | Cet ordinateur s’est-il mis en veille, ou a-t-il changé de réseau ? | L’application |
| [HTTP 401 ou 403 dans le journal d’une machine](/docs/troubleshooting/workers-and-network/#http-401-or-http-403) | `leapmux daemon worker status` | La machine |
| [La page se charge, mais les terminaux restent vides](/docs/troubleshooting/workers-and-network/#the-page-loads-but-terminals-do-not-connect) | `leapmux daemon hub logs -n 100` | Le serveur |
| [Vous devez sans cesse vous reconnecter à votre compte derrière un proxy](/docs/troubleshooting/workers-and-network/#i-must-sign-in-again-and-again-behind-a-proxy) | `leapmux admin settings get public_url` | L’ordinateur d’un administrateur |
| [Toutes les sessions affichent l’adresse de votre proxy](/docs/troubleshooting/workers-and-network/#all-sessions-show-the-address-of-the-proxy) | Consultez les proxys de confiance dans **Preferences → Administration → Network Access**. | L’application, en tant qu’administrateur |

## Authentification et données {#sign-in-and-data}

La page [Résoudre les problèmes d’authentification et de données](/docs/troubleshooting/auth-and-data/) contient toutes les solutions.

| Ce que vous voyez | À vérifier d’abord | Où |
| --- | --- | --- |
| [Le Hub refuse votre mot de passe](/docs/troubleshooting/auth-and-data/#the-hub-refuses-my-password) | `leapmux admin user get <user>` | L’ordinateur d’un administrateur |
| [LeapMux vous demande de créer le premier administrateur](/docs/troubleshooting/auth-and-data/#leapmux-asks-me-to-create-the-first-administrator) | Le Hub est-il nouveau ? Si ce n’est pas le cas, il a démarré avec un répertoire de données vide. | Le serveur |
| [La page d’authentification ne comporte pas de lien **Sign Up**](/docs/troubleshooting/auth-and-data/#i-cannot-create-an-account) | `leapmux admin settings get signup_enabled` | L’ordinateur d’un administrateur |
| [Vous ne pouvez pas utiliser de clé d’accès](/docs/troubleshooting/auth-and-data/#the-passkey-option-is-missing-or-disabled) | L’adresse du Hub utilise-t-elle HTTPS, et comporte-t-elle un nom au lieu d’une adresse IP ? | L’application |
| [Votre navigateur ne propose pas votre clé d’accès](/docs/troubleshooting/auth-and-data/#my-browser-does-not-offer-my-passkey) | La clé d’accès se trouve-t-elle sur cet appareil ou sur un autre ? | Le navigateur |
| [L’authentification auprès d’un fournisseur d’identité échoue, ou son bouton est absent](/docs/troubleshooting/auth-and-data/#a-sign-in-with-github-google-or-another-provider-fails) | `leapmux admin idp list` | L’ordinateur d’un administrateur |
| [Une commande ou une application signale `permission_denied`](/docs/troubleshooting/auth-and-data/#an-app-or-a-command-has-no-permission) | `leapmux auth status` | L’ordinateur qui exécute la commande |
| [Une application signale `invalid_grant`](/docs/troubleshooting/auth-and-data/#an-app-lost-its-access-invalid_grant) | `leapmux auth credentials` | Tout ordinateur connecté à votre compte |
| [Vos espaces de travail ont disparu après un redémarrage](/docs/troubleshooting/auth-and-data/#my-workspaces-and-accounts-are-gone-after-a-restart) | `leapmux daemon hub status`, ou `docker inspect <container>` pour les volumes | Le serveur |
| [Le Hub ne démarre pas après la restauration d’une sauvegarde](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore) | `leapmux daemon hub logs -n 100` | Le serveur |
| [Le stockage local du navigateur ou de l’application est corrompu](/docs/troubleshooting/auth-and-data/#local-browser-or-app-storage-is-corrupted) | Ouvrez **Menu → Troubleshooting…** et réinitialisez le stockage local. | L’application |

## Services et conteneurs {#services-and-containers}

Effectuez ces vérifications sur l’ordinateur où s’exécute le service ou le conteneur. `<mode>` correspond à `solo`, `hub`, `worker` ou `dev`. La page [Résoudre les problèmes de services et de conteneurs](/docs/troubleshooting/services-and-containers/) contient toutes les solutions.

| Ce que vous voyez | À vérifier d’abord |
| --- | --- |
| [« Startup wait expired »](/docs/troubleshooting/services-and-containers/#startup-wait-expired) | `leapmux daemon <mode> status` |
| [« Shutdown could not be confirmed. »](/docs/troubleshooting/services-and-containers/#shutdown-could-not-be-confirmed) | `leapmux daemon <mode> status` |
| [LeapMux ne s’exécute pas après un redémarrage de l’ordinateur ou un plantage](/docs/troubleshooting/services-and-containers/#leapmux-does-not-run-after-a-reboot-or-a-crash) | `leapmux daemon <mode> status` |
| [Le service ne démarre pas après la modification de votre mot de passe Windows](/docs/troubleshooting/services-and-containers/#windows-refuses-the-password) | `leapmux daemon <mode> status` |
| [« the data directory … belongs to … »](/docs/troubleshooting/services-and-containers/#the-data-directory--belongs-to-) | `leapmux daemon <mode> status --data-dir <path>` |
| [Le port 4327 est déjà utilisé](/docs/troubleshooting/services-and-containers/#address-already-in-use) | `sudo lsof -nP -iTCP:4327` sous macOS et Linux, ou `netstat -ano` sous Windows |
| [Un autre ordinateur ou un téléphone ne peut pas ouvrir LeapMux](/docs/troubleshooting/services-and-containers/#another-computer-cannot-open-leapmux) | `leapmux daemon <mode> status` affiche l’adresse. Une adresse contenant `127.0.0.1` ne fonctionne que sur le même ordinateur. |
| [Un conteneur s’arrête immédiatement ou ne peut pas écrire ses données](/docs/troubleshooting/services-and-containers/#a-container-stops-immediately) | `docker logs <container>` |

## Artefacts {#artifacts}

La page [Résoudre les problèmes d’artefacts](/docs/troubleshooting/artifacts/) contient toutes les solutions.

| Ce que vous voyez | À vérifier d’abord | Où |
| --- | --- | --- |
| [Un agent ne peut pas publier d’artefact](/docs/troubleshooting/artifacts/#an-agent-or-a-terminal-cannot-publish-an-artifact) | `leapmux whoami` | Un onglet de terminal sur la même machine |
| [Un tableau CSV ou TSV affiche une erreur](/docs/troubleshooting/artifacts/#a-table-shows-an-error-instead-of-rows) | Lisez le numéro d’enregistrement (record) indiqué dans le message. | L’application |
| [« Cannot open the artifact link »](/docs/troubleshooting/artifacts/#a-revision-link-does-not-open) | Êtes-vous connecté avec le compte qui a créé le lien ? | L’application |
| [Un aperçu HTML reste statique](/docs/troubleshooting/artifacts/#an-html-preview-stays-static-or-does-not-run) | Lisez le message situé au-dessus de l’aperçu. | L’application |

## Demander à un agent de trouver la cause {#ask-an-agent-to-find-the-cause}

Dans LeapMux, un agent peut effectuer ces vérifications pour vous. Ouvrez un agent sur la machine qui présente le problème et envoyez ce prompt. Décrivez le problème à la dernière ligne.

{{< copy-prompt label="Demandez à votre agent de programmation de diagnostiquer LeapMux" >}}
Lisez https://leapmux.dev/docs/troubleshooting/index.md et déterminez pourquoi LeapMux ne fonctionne pas comme prévu. N’exécutez que des commandes en lecture seule et ne modifiez rien. Indiquez-moi la cause, les éléments qui la démontrent et la solution. Le problème est le suivant :
{{< /copy-prompt >}}

## Trouver les journaux {#find-the-logs}

| Élément exécuté | Consultation du journal |
| --- | --- |
| LeapMux Desktop | Cliquez sur le bouton **Menu** (☰), choisissez **About LeapMux Desktop…**, puis cliquez sur **Open Log Folder**. [Si l’application ne s’ouvre pas](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is), ouvrez le dossier vous-même. |
| `leapmux up` | `leapmux daemon solo logs` |
| Un Worker | `leapmux daemon worker logs` |
| Un Hub | `leapmux daemon hub logs` |
| Un conteneur | `docker logs <container>` |

Exécutez la commande sur l’ordinateur où s’exécute cet élément. Ajoutez `-n 500` pour obtenir plus de lignes, ou `-f` pour afficher les nouvelles lignes au fur et à mesure. Les fichiers de `leapmux up`, d’un Worker et d’un Hub se trouvent dans `~/.local/state/leapmux/<mode>/logs/`, et sous Windows dans `%LOCALAPPDATA%\leapmux\state\<mode>\logs`.

Si le journal d’un service en arrière-plan n’explique pas le problème, configurez LeapMux pour qu’il écrive plus de détails. Le journal d’un Worker contient alors aussi le texte de vos discussions et le contenu de fichiers : ne le publiez donc pas. Dans ces étapes, `<mode>` correspond à `solo`, `hub` ou `worker` :

1. Laissez les agents et les terminaux de cet ordinateur terminer leur travail, car le redémarrage de l’étape 3 les arrête. Le redémarrage d’un Hub n’arrête aucun agent.
2. Ajoutez la ligne `log_level: debug` au [fichier de configuration](/docs/self-hosting/configuration/#set-a-startup-option) `~/.config/leapmux/<mode>/<mode>.yaml`. Si le fichier n’existe pas, créez-le.
3. Exécutez `leapmux daemon <mode> restart`.
4. Refaites les mêmes opérations, puis relisez le journal.
5. Supprimez la ligne et redémarrez de nouveau. Sinon, LeapMux continue d’écrire des journaux de débogage.

## Signaler un problème {#report-a-problem}

[Ouvrez une issue sur GitHub](https://github.com/leapmux/leapmux/issues) avec les informations suivantes :

1. Ce que vous avez fait, ce que vous attendiez et ce qui s’est produit à la place. Copiez le message exact.
2. La version. Exécutez `leapmux version`, ou cliquez sur le bouton **Menu** (☰) et choisissez **About LeapMux Desktop…**, ou **About…** dans un navigateur web.
3. Votre système d’exploitation et la façon dont vous exécutez LeapMux : LeapMux Desktop, `leapmux up`, un conteneur ou votre propre Hub.
4. La partie du journal qui correspond au moment du problème.

Supprimez d’abord les mots de passe, les jetons et les chemins privés, car tout le monde peut lire une issue.

---
title: "Fonctionnement de LeapMux"
description: "Les trois composants de LeapMux, les termes de la documentation (Hub, Worker, Frontend, espace de travail, tuile, onglet, checkout) et où vont vos données."
type: docs
weight: 4
source_blob: b312247284aacc4755245e3857f878c6bb6e7236
---

Cette page présente les composants de LeapMux et les termes employés dans le reste de la documentation. Vous n’en avez pas besoin pour commencer : sur un seul ordinateur, LeapMux se charge d’exécuter tous les composants.

## Les trois composants {#the-three-parts}

Chaque installation de LeapMux comprend les trois mêmes composants :

- **Frontend :** l’application que vous voyez à l’écran. Il s’agit de LeapMux Desktop ou d’une page de votre navigateur web.
- **Worker :** le programme qui exécute vos agents et vos terminaux. Il fonctionne sur l’ordinateur où se trouve votre code. Une même installation peut comporter plusieurs Workers, un par ordinateur.
- **Hub :** le serveur situé entre les deux. Il vous authentifie, mémorise vos espaces de travail et leur disposition, et transmet les messages entre le Frontend et les Workers.

```mermaid
flowchart LR
  FE["Frontend (application de bureau ou navigateur)"]
  Hub["Hub (authentification, dispositions, relais)"]
  W1["Worker sur votre ordinateur portable (agents, terminaux, fichiers)"]
  W2["Worker sur un serveur (agents, terminaux, fichiers)"]

  FE <--> Hub
  Hub <--> W1
  Hub <--> W2
```

L’emplacement des composants dépend de votre installation :

- **Mode Solo :** le Hub et un Worker s’exécutent ensemble sur un seul ordinateur. LeapMux Desktop fonctionne ainsi lorsque vous sélectionnez **Solo**, tout comme `leapmux up`. Ce mode comporte un seul compte, destiné à une seule personne.
- **Mode Distributed :** le Hub s’exécute sur un serveur, et chaque ordinateur qui contient du code exécute son propre Worker. Plusieurs personnes peuvent utiliser le même Hub.

Vous pouvez aussi ajouter d’autres ordinateurs à une installation en mode Solo. La page [Choisir un type d’installation](/docs/getting-started/choose-a-setup/) vous aide à faire votre choix.

## Contenu de la fenêtre {#what-you-see-in-the-window}

La fenêtre comporte trois colonnes :

- **Barre latérale gauche :** les sections **Workspaces**, **Archived**, **Workers** et **Usage**.
- **Zone centrale :** les onglets d’un espace de travail, répartis dans des tuiles.
- **Barre latérale droite :** les sections **Files**, **Artifacts**, **Goals & To-dos** et **Background tasks** de l’onglet que vous utilisez.

Quatre termes décrivent l’organisation de votre travail :

| Terme | Définition | Ce qui y met fin |
| --- | --- | --- |
| Espace de travail (workspace) | Un ensemble d’onglets consacré à un même travail, avec sa propre disposition. Les onglets peuvent utiliser n’importe quel dossier, sur n’importe quelle machine. | Son archivage ou sa suppression. |
| Tuile (tile) | Une partie de la zone centrale, avec sa propre barre d’onglets. Divisez une tuile pour voir plusieurs onglets à la fois. | Sa fermeture. Ses onglets peuvent être déplacés vers une autre tuile. |
| Onglet | Un agent, un terminal, une page web, un fichier, une image ou un artefact (artifact). Le tableau de bord d’utilisation et la liste des artefacts sont aussi des onglets. | Sa fermeture. |
| Checkout | Un dossier qui contient une copie de travail d’un dépôt : votre propre dossier ou un worktree Git. Chaque agent travaille dans un seul checkout. | La suppression du dossier. La fermeture d’un onglet ne le supprime pas, sauf si vous choisissez de supprimer le worktree. |

Deux autres termes désignent des éléments de la fenêtre. Le **lanceur** (launcher) est le formulaire qui permet d’ouvrir un onglet. Le **composer** est la zone de saisie des messages, située sous une discussion.

Les agents, les terminaux et les fichiers appartiennent chacun à un seul Worker, que vous sélectionnez à l’ouverture de l’onglet. Vous ne pouvez les utiliser que lorsque ce Worker est en cours d’exécution et connecté.

Un espace de travail appartient à un seul compte. Les autres utilisateurs du même Hub ne peuvent pas l’ouvrir, et aucun paramètre ne permet de le partager.

## Emplacement de vos données {#where-your-data-lives}

- **Sur le Worker :** vos dépôts, vos conversations avec les agents, la sortie de vos terminaux et vos artefacts. Chaque Worker contient aussi les titres de tous vos espaces de travail et la [mémoire partagée](/docs/workspace/shared-memory/) de vos agents.
- **Sur le Hub :** les comptes, les dispositions et les préférences.
- **Dans votre navigateur ou dans l’application de bureau :** une copie des messages que vous avez consultés et les derniers titres de vos espaces de travail, afin qu’ils s’affichent rapidement.

Lorsque vous utilisez LeapMux sur un seul ordinateur, toutes ces données y restent. La page [Chiffrement et données](/docs/security/encryption-and-data/) répertorie chaque fichier et décrit comment LeapMux le protège.

## Ce que le chiffrement protège {#what-encryption-protects}

Le Frontend et le Worker chiffrent tout ce qu’ils s’envoient. Le Hub transmet les messages chiffrés : un Hub qui se contente d’observer ne peut donc lire ni vos discussions, ni vos terminaux, ni vos fichiers. Il transmet aussi d’un Worker aux autres les titres de vos espaces de travail et votre mémoire partagée, sans pouvoir les lire. Il voit tout de même des noms et des horodatages, comme votre nom d’utilisateur et l’heure de chaque message. Le Hub vérifie aussi votre identité : le chiffrement ne vous protège donc pas contre un Hub contrôlé par un attaquant. La page [Modèle de confiance](/docs/security/trust-model/) indique les limites exactes.

## Ce qui est conservé après un redémarrage {#what-survives-a-restart}

Après un redémarrage de LeapMux, vous retrouvez vos espaces de travail, vos onglets et vos conversations, et vous continuez en envoyant un nouveau message. LeapMux ne relance pas le tour que le redémarrage a interrompu. Un terminal affiche son dernier écran, mais le programme qui s’y exécutait est arrêté. Appuyez sur Entrée dans ce terminal pour démarrer un nouveau shell. La page [Ce qui s’arrête et ce qui continue](/docs/machines/keep-agents-running/) traite tous les autres cas, comme la mise en veille et la fermeture de session.

## Étapes suivantes {#next-steps}

- [Choisir un type d’installation](/docs/getting-started/choose-a-setup/) : décidez où s’exécutent le Hub et les Workers.
- [Démarrer un agent](/docs/agents/start-an-agent/) : découvrez toutes les options du formulaire de création d’un agent.
- [Worktrees et branches](/docs/workspace/worktrees-and-branches/) : attribuez à chaque agent son propre checkout et poussez son travail.
- [Glossaire](/docs/reference/glossary/) : consultez la définition des autres termes.

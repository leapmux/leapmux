---
title: "Matrice des fonctionnalités des agents"
description: "Comparez les agents de programmation de LeapMux : les fonctionnalités disponibles ou non avec chacun, et la commande que LeapMux recherche pour le détecter."
type: docs
weight: 3
llms_full: false
source_blob: 105dbbc500b5620ce576660348150ee8dfc22b0e
---

Cette page indique quelles fonctionnalités de LeapMux sont disponibles avec chaque agent de programmation. LeapMux exécute {{< agent-provider-count >}} agents de programmation. Chacun dispose d’une discussion et affiche ses appels d’outils pendant qu’il travaille.

{{< agent-logos >}}

Pour ne voir qu’un seul agent, ouvrez sa page, par exemple [Claude Code](/agents/claude-code/) ou [Codex](/agents/codex/). Chaque page décrit les étapes d’installation, le mode d’autorisation d’un nouvel agent et les limites de cet agent. La page [Agents pris en charge](/agents/) les répertorie tous.

## Lire la matrice {#how-to-read-the-matrix}

- Dans chaque cellule, un symbole indique si la fonctionnalité est disponible. La légende située au-dessus du premier tableau explique les symboles.
- Cliquez sur le nom d’une fonctionnalité pour lire sa définition sous les tableaux.
- Cliquez sur un `†` pour lire une remarque sur cet agent, ou sur cette fonctionnalité de l’agent.

Les responsables de LeapMux indiquent la prise en charge dans chaque cellule, et un test automatisé de bout en bout la confirme. Une remarque précise la version de l’agent lorsqu’une limite est propre à cette version.

## Matrice des fonctionnalités {#feature-matrix}

{{< matrix >}}

## Commandes recherchées par LeapMux {#commands-that-leapmux-looks-for}

LeapMux affiche un agent dans le launcher lorsque la machine qui exécute vos agents possède l’une de ces commandes. Chaque agent renvoie à sa page.

{{< agent-commands >}}

LeapMux recherche la commande au moyen de votre shell de connexion : une commande définie dans le profil de votre shell est donc prise en compte. Si un agent n’apparaît pas, consultez la page [Résoudre les problèmes d’agents et de terminaux](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher).

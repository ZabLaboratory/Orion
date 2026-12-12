# Autorité de switch en live — décision tranchée

> **Statut — décision tranchée le 2026-12-08, dernière vérification 2026-12-08.**
> Groupe Pulsar + Orion + Prism. Document canonique porté par **Orion** ;
> parties prenantes : Pulsar, Prism, Solar. À porter en ADR inter-repos.
> Copies de référence : Pulsar `docs/architecture/switch-authority.md`,
> Prism `docs/architecture/switch-authority.md` (résumés + lien ici).

## La question

Deux contrats coexistent sans document tranchant : `pulsar.scene-switch.v1`
(Pulsar) et `orion.scene-control.v1` (Orion). Qui commande le switch en
live, Orion ou Pulsar ?

## Décision

**Orion décide. Pulsar exécute. Prism transmet. Personne d'autre ne
commande.**

| Rôle | Propriétaire | Ce qu'il fait | Ce qu'il ne fait pas |
|---|---|---|---|
| **Décideur** | **Orion** | Admet la capsule signée, exécute Blue, publie le desired Program/Preview (`orion.scene-control.v1`, `take-on-air` / `prepare-preview` via `scene-intent`). | Ne touche ni à l'encodage ni au RTMP ; ne commit pas de frame. |
| **Exécutant** | **Pulsar** | Exécute le Take à la frontière de frame (`pulsar.scene-switch.v1` : Prepare → Take → Abort). Seul auteur de `TakeCommitted` et du `role_map`. | Ne décide pas quelle scène passe à l'antenne, ni quand. |
| **Transmetteur** | **Prism** | Transmet l'intention de l'opérateur à Orion (`scene-intent` via ZabGate). Affiche l'état (Program/PVW, `TakeCommitted`). | Ne commande jamais un Take Pulsar directement ; ne court-circuite jamais Orion. |
| **Préparateur** | **Solar / Retina** (Vision PC) | Prépare le rendu de la scène (frame cachée, acquittement). | Ne décide pas, ne commit pas. |

**Continuum (ajout 2026-12-12, émetteur mergé le 2026-12-11) :**
Continuum ne commande rien non plus — il **journalise et rejoue** les
décisions d'Orion (`intent` avant exécution, `abort` si superseded).
Inerte sans `ORION_CONTINUUM_SOCKET` ; activation production non
faite. Voir `../contracts/continuum-emitter.md`.

## Chaîne d'un switch, dans l'ordre

1. Opérateur (Prism) → `scene-intent` à Orion : `prepare-preview` puis
   `take-on-air`.
2. Orion admet (capsule signée, digests, bail de commit par voie), exécute
   Blue, publie le desired Program/Preview.
3. Solar prépare le frame caché, acquitte dans `orion/state`.
4. Pulsar exécute le Take à la frontière de frame, publie `TakeCommitted`
   avec son identité de frame.
5. Sans `TakeCommitted`, le switch n'a pas eu lieu — même si une UI
   l'affiche.

## Pourquoi cette répartition (et pas l'inverse)

- Seul Orion connaît l'admission (capsule signée, Blue validé, digests) :
  confier la décision à Pulsar serait décider sans savoir ce qui est admis.
- Seul Pulsar connaît la frontière de frame : confier l'exécution à Orion
  serait committer sans savoir où est la frame.
- Prism est une surface opérateur, pas une autorité : un Take commandé
  depuis l'UI sans passer par Orion contournerait l'admission, Blue et les
  digests.

## Conséquences normatives

1. **Interdiction :** aucun chemin Prism → Pulsar Take direct. Toute
   commande de Take passe par `scene-intent` Orion. Un test fail-closed
   doit l'attester (recherche de l'appel direct + refus).
2. **Correction #398 (Orion, P0) :** la signature `MirrorFor` doit prendre
   le flux en paramètre (`prepare-preview` → `previewWire`,
   `take` → `antenneWire`) et rendre l'erreur inexprimable. En défense en
   profondeur, Solar décide et documente son comportement sur un `target`
   inattendu (filtrer ou refuser).
3. **Contrats distincts, noms distincts :** `orion.scene-control.v1` =
   décision ; `pulsar.scene-switch.v1` = exécution ;
   `orion.lane-commit.v1` = coordination côté Orion. Ne pas les confondre,
   ne pas les fusionner.
4. **Urgence :** tant que #398 est ouverte, le bouton « prévisualiser dans
   Solar » de Prism alimente un chemin dont on ne sait pas s'il atteint
   l'antenne en production : documenter le risque (fait dans les README
   reworkés) et envisager sa désactivation en production avant le prochain
   direct.
5. **Preuve :** un test de bout en bout (Orion → Solar → Pulsar) qui échoue
   si un `prepare-preview` produit un delta sur le fil de l'antenne, et
   qui échoue si un Take est émis sans `scene-intent` admis.

## Ce que cette décision ne tranche pas

- Le mode de boot réel de la production (`dual`/`lsdp` vs `bespoke`) —
  fait à établir pour requalifier #398 (voir `../WORK-ITEMS.md` ORI-P0-2).
- La convergence LSDP/1 vs LSDP-TCP/2.0 — hors périmètre de ce groupe.
- Solar vs Retina (qui rend quoi, côté PC) — hors périmètre de ce groupe.

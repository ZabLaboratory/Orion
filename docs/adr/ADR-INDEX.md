# Orion — index ADR


## Principe

Les ADR sont des **traces historiques** : elles conservent leurs décisions
et leurs dates. On ne les réécrit pas pour faire paraître les anciens jalons
actuels. Quand une décision change, on ajoute une ADR ou un amendement daté.
Le présent document est un index, pas une réécriture.

**Avertissement lu dans le repo :** les ADR et runbooks anciens sont des
traces historiques, pas la vérité des routes — `internal/api/public.go`
fait foi. Ne pas se fier à une ADR pour une route sans vérifier le code.

## ADR connues (18 fichiers dans `docs/adr/`, inventaire vérifié 2026-12-09)

| ADR | Sujet | Statut au 2026-12-08 |
|---|---|---|
| [001 — multi-blueprint push envelope](001-multi-blueprint-push-envelope.md) | Enveloppe de push multi-blueprint | Historique |
| [002 — scene lifecycle canvas-orion](002-scene-lifecycle-canvas-orion.md) | Cycle de vie des scènes Canvas ↔ Orion | Historique |
| [003 — full Blue execution engine and scene validation gate](003-full-blue-execution-engine-and-scene-validation-gate.md) | Moteur d'exécution Blue complet + gate de validation | Historique |
| [006 — exec activation R9 lift](006-exec-activation-r9-lift.md) | Levée d'activation d'exécution R9 | Historique |
| [007 — DB atomics, dataflow, descriptor builders](007-db-atomics-dataflow-descriptor-builders.md) | Atomiques DB, dataflow, builders de descripteurs — wire LSDP/1.1 via lumencast-go | Ouvert — issue #24 |
| [008 — active scene only execution](008-active-scene-only-execution.md) | Exécution de la scène active uniquement | Historique |
| [009 — stream-level Blue rules](009-stream-level-blue-rules.md) | Règles Blue au niveau stream | Historique |
| [010 — HTTP request executor hardening](010-http-request-executor-hardening.md) | Durcissement de l'exécuteur de requêtes HTTP | Historique |
| [011 — animation play keyframe lowering](011-animation-play-keyframe-lowering.md) | Abaissement keyframe d'animation play | Historique |
| [012 — source read reclassified compute](012-source-read-compute.md) | Lecture source reclassée en compute | Historique |
| [013 — platform event exec entrypoint](013-platform-event-exec-entrypoint.md) | Point d'entrée d'exécution des événements plateforme | Historique |
| [014 — blueprint reference compile expansion](014-blueprint-reference-compile-expansion.md) | Expansion de compilation des références blueprint | Historique |
| [015 — service-scoped simulate endpoint](015-service-scoped-simulate-endpoint.md) | Endpoint de simulation scopé service | Historique |
| [016 — embedded-local execution profile](016-embedded-local-execution-profile.md) | Profil d'exécution embedded-local | En vigueur (migration Prism #740) |
| [017 — blueprint direct full-graph compile](017-blueprint-direct-full-graph-compile.md) | Compilation full-graph directe des blueprints | Historique |
| [018 — CI Postgres substrat runner Zab](018-ci-postgres-substrat-runner-zab.md) | Runner CI Postgres substrat Zab | Clearance Bastion en attente — issue #318 |
| [019 — LSDP/2.0 decision sink](019-lsdp2-decision-sink.md) | Publication des décisions de scène vers le serveur LSDP/2.0 (Orion décide) | Acceptée 2026-12-08 |
| [020 — LSDP/2.0 freeze adoption](020-lsdp2-freeze-adoption.md) | Adoption du gel LSDP/2.0 (LSML 1.2, wire `lsdp/2.0-tcp`, retraite 1.1, slots `__cam.slots.*` sur le fil 2.0) | Proposée 2026-12-09 — merge bloqué (D-9, D-6/D-7/D-10/D-16, #399) ; tension D-15 re-tranchée par décision Mathias 2026-12-10 (`lsdp/2.0-tcp` TCP, `lsdp.v2-ws` WS) |
| [020 — LSDP/2.0 freeze adoption](020-lsdp2-freeze-adoption.md) | Adoption du gel LSDP/2.0 + LSML 1.2 : renommage wire D-15, validateur 1.2, gate x-zab.capture, retraite 1.1, best-effort, slots, #398/#399 | Proposée 2026-12-09 — merge bloqué sur confirmation Mathias (D-6/D-7/D-9/D-10/D-16 ; D-15 re-tranchée 2026-12-10) |

**Trous de numérotation : ADR 004 et ADR 005 absentes** (la numérotation
saute de 003 à 006 sans explication dans le repo). L'admission coordonnée
Blue/contrats/Solar et le transfert d'autorité Prism sont reconnus hors
périmètre (voir README « Limites honnêtes »).

## Décisions proposées (nouvelles ADR à rédiger, voir WORK-ITEMS.md)

1. **Autorité de switch en live** — Orion décide, Pulsar exécute
   (voir `../architecture/switch-authority.md`). ADR inter-repos, portée par Orion.
2. **Correction #398** — signature `MirrorFor` avec flux en paramètre ;
   comportement Solar sur `target` inattendu.
3. **Correction #399** — durée de vie du certificat workload vs rotation
   sans redémarrage (clearance Bastion obligatoire).
4. **Dépendances vendues** — `third_party/lumencast-go` : procédure de
   resync, version épinglée, test d'attrape-drift.
5. **Transfert d'autorité Prism** — aujourd'hui hors périmètre ; cadrer ou
   fermer explicitement.

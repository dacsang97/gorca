# Changelog

## [0.41.0](https://github.com/dacsang97/gorca/compare/v0.40.0...v0.41.0) (2027-01-01)


### Features

* **chat:** keep chats going through a full disk and warn before it fills up ([#441](https://github.com/dacsang97/gorca/issues/441)) ([28bb92d](https://github.com/dacsang97/gorca/commit/28bb92de425b66262be4b57c9296e80279657730))


### Bug Fixes

* **bots:** keep mobile chat tabs closed ([#444](https://github.com/dacsang97/gorca/issues/444)) ([f980aec](https://github.com/dacsang97/gorca/commit/f980aec70e3ab953bdca2387eab427f593c7f8fe))
* **chat:** end turns a full disk or a timed-out bot run left working ([#440](https://github.com/dacsang97/gorca/issues/440)) ([923de60](https://github.com/dacsang97/gorca/commit/923de60ddba06e0aabe40d812be37e4a1d5e9f27))

## [0.40.0](https://github.com/dacsang97/gorca/compare/v0.39.1...v0.40.0) (2026-12-31)


### Features

* **automations:** connect bots and workspaces with run history and safe retries ([#438](https://github.com/dacsang97/gorca/issues/438)) ([abea4bd](https://github.com/dacsang97/gorca/commit/abea4bd0a76b17e9123c34ecf2748a0166f44a48))

## [0.39.1](https://github.com/dacsang97/gorca/compare/v0.39.0...v0.39.1) (2026-12-30)


### Bug Fixes

* **chat:** fit the composer to the pane and preserve edited drafts ([#432](https://github.com/dacsang97/gorca/issues/432)) ([1588eb8](https://github.com/dacsang97/gorca/commit/1588eb810076f45b402fdd546b015b5eef30b76f))

## [0.39.0](https://github.com/dacsang97/gorca/compare/v0.38.0...v0.39.0) (2026-12-30)


### Features

* **desktop:** triage folded bots and restore closed workspace tabs ([#429](https://github.com/dacsang97/gorca/issues/429)) ([96be514](https://github.com/dacsang97/gorca/commit/96be51466448c0527cdbcc9ef473f7cc5c73f13e))


### Performance Improvements

* **desktop:** upgrade MyGo to beta.19 and reduce reactive UI work ([#427](https://github.com/dacsang97/gorca/issues/427)) ([055e03f](https://github.com/dacsang97/gorca/commit/055e03fc6a1b19f744764f8cc5812a8c0bba7b8a))

## [0.38.0](https://github.com/dacsang97/gorca/compare/v0.37.0...v0.38.0) (2026-12-30)


### Features

* **bots:** keep delegated work and owner decisions connected across devices ([#424](https://github.com/dacsang97/gorca/issues/424)) ([7614668](https://github.com/dacsang97/gorca/commit/7614668a506ac11e699e513a79bd9018121b81fa)), refs [#423](https://github.com/dacsang97/gorca/issues/423)


### Bug Fixes

* **cli:** explain where to manage pairing for a selected server ([#422](https://github.com/dacsang97/gorca/issues/422)) ([402e299](https://github.com/dacsang97/gorca/commit/402e2998c246d92534fb64e462db0507a36176f2))

## [0.37.0](https://github.com/dacsang97/gorca/compare/v0.36.0...v0.37.0) (2026-12-30)


### Features

* open projects and workspaces on any connected machine ([#419](https://github.com/dacsang97/gorca/issues/419)) ([d4d13e8](https://github.com/dacsang97/gorca/commit/d4d13e8a2e480c58607fb662c1a24110bdc2326d))

## [0.36.0](https://github.com/dacsang97/gorca/compare/v0.35.1...v0.36.0) (2026-12-29)


### Features

* **bots:** add a Bots settings page and clean up finished bot workspaces ([#418](https://github.com/dacsang97/gorca/issues/418)) ([8af9f1c](https://github.com/dacsang97/gorca/commit/8af9f1cb8624f268a68527a2154fe14d758dd9e2))
* connect SSH hosts and pair devices the way Orca does ([#415](https://github.com/dacsang97/gorca/issues/415)) ([c56d64b](https://github.com/dacsang97/gorca/commit/c56d64bc394a8e4b66ff7dc75dfd02a78d0d799f))

## [0.35.1](https://github.com/dacsang97/gorca/compare/v0.35.0...v0.35.1) (2026-12-29)


### Bug Fixes

* **deps:** bump github.com/egoist/mygo from 1.0.0-beta.16 to 1.0.0-beta.18 ([#413](https://github.com/dacsang97/gorca/issues/413)) ([cf985c4](https://github.com/dacsang97/gorca/commit/cf985c4dcee58513a4c3dc21e1a5033b8080bd3b))

## [0.35.0](https://github.com/dacsang97/gorca/compare/v0.34.3...v0.35.0) (2026-12-29)


### Features

* **bots:** folders, export and import, and workers on paired servers ([#411](https://github.com/dacsang97/gorca/issues/411)) ([387d91a](https://github.com/dacsang97/gorca/commit/387d91a9d993ae48bc5906298a9940de72a0e92d))


### Bug Fixes

* **cli:** reject malformed stdin text before dispatch ([#410](https://github.com/dacsang97/gorca/issues/410)) ([d828c63](https://github.com/dacsang97/gorca/commit/d828c63dba41d63d3f9a856cc45b184bee3ae516))

## [0.34.3](https://github.com/dacsang97/gorca/compare/v0.34.2...v0.34.3) (2026-12-28)


### Bug Fixes

* **bots:** match item status icons to Orca's weight and colors ([#406](https://github.com/dacsang97/gorca/issues/406)) ([9ba7059](https://github.com/dacsang97/gorca/commit/9ba70591585126c43317d93b69e5ef07f2adeb29))
* **bots:** show finished workers as idle after a follow-up ([#404](https://github.com/dacsang97/gorca/issues/404)) ([aaf84b0](https://github.com/dacsang97/gorca/commit/aaf84b04901fa742ba57bb86e1cee5a6fc20b884)), refs [#403](https://github.com/dacsang97/gorca/issues/403)
* **deps:** bump github.com/egoist/mygo from 1.0.0-beta.14 to 1.0.0-beta.16 ([#390](https://github.com/dacsang97/gorca/issues/390)) ([8dae8bd](https://github.com/dacsang97/gorca/commit/8dae8bdc4155675455afc763e0f6ae44e166d7ea))

## [0.34.2](https://github.com/dacsang97/gorca/compare/v0.34.1...v0.34.2) (2026-12-28)


### Bug Fixes

* **automations:** allow the full one-year deadline ([#402](https://github.com/dacsang97/gorca/issues/402)) ([2f60afd](https://github.com/dacsang97/gorca/commit/2f60afdfd968a34d688f353b1c364774090be0f0)), refs [#401](https://github.com/dacsang97/gorca/issues/401)
* **automations:** honor timezone for offset-free deadlines ([#395](https://github.com/dacsang97/gorca/issues/395)) ([e839c04](https://github.com/dacsang97/gorca/commit/e839c049c13f26dc079c1ef48a7fff09c3540085))
* **chat:** open and download file links from the bot's machine ([#393](https://github.com/dacsang97/gorca/issues/393)) ([06490a4](https://github.com/dacsang97/gorca/commit/06490a426ac9a7c5b0f9148a6c2eb170414e7382))
* **cli:** keep unknown help topics concise ([#400](https://github.com/dacsang97/gorca/issues/400)) ([425483e](https://github.com/dacsang97/gorca/commit/425483e8636b106a50692a3205c5f9d2f8471466))
* **cli:** return failure for unknown root flags ([#397](https://github.com/dacsang97/gorca/issues/397)) ([3a8e5de](https://github.com/dacsang97/gorca/commit/3a8e5de2677ec9843d1715426795b34023c4568c))
* **deps:** bump github.com/pierrec/lz4/v4 from 4.1.35 to 4.2.0 ([#391](https://github.com/dacsang97/gorca/issues/391)) ([781e267](https://github.com/dacsang97/gorca/commit/781e267d160d92561ed93a1af1c15fdbe96f81f7))
* **deps:** bump the go-patches group with 3 updates ([#389](https://github.com/dacsang97/gorca/issues/389)) ([1a0f357](https://github.com/dacsang97/gorca/commit/1a0f357a5964ed46168faa987735fd0a2eb53290))

## [0.34.1](https://github.com/dacsang97/gorca/compare/v0.34.0...v0.34.1) (2026-12-27)


### Bug Fixes

* **bots:** keep folder lookups off background pollers ([#379](https://github.com/dacsang97/gorca/issues/379)) ([03a617f](https://github.com/dacsang97/gorca/commit/03a617f461fb5b7d15d618d6d7bf857e48707fc1))
* **desktop:** prevent frozen startup and windowless processes on exit ([#382](https://github.com/dacsang97/gorca/issues/382)) ([977279d](https://github.com/dacsang97/gorca/commit/977279db75f4c54e1e2f26c724d505c3db75e584)), refs [#381](https://github.com/dacsang97/gorca/issues/381)
* **sidebar:** align section headers and bot rows ([#385](https://github.com/dacsang97/gorca/issues/385)) ([4332742](https://github.com/dacsang97/gorca/commit/43327423fff00accde37c4bcc9549c796c1bb6d2))

## [0.34.0](https://github.com/dacsang97/gorca/compare/v0.33.0...v0.34.0) (2026-12-26)


### Features

* **files:** preview and save BOM-marked UTF-16 files ([#372](https://github.com/dacsang97/gorca/issues/372)) ([009fa6a](https://github.com/dacsang97/gorca/commit/009fa6a6be8f1ccbdd826297b088c2d271339605)), refs [#370](https://github.com/dacsang97/gorca/issues/370)


### Bug Fixes

* **chat:** group bot activity and make the composer queue collapsible ([#378](https://github.com/dacsang97/gorca/issues/378)) ([1011157](https://github.com/dacsang97/gorca/commit/101115702d7883dad5d2b6861aa18dc9bd3d4882))
* **cli:** reject blank watch-pr prompts ([#374](https://github.com/dacsang97/gorca/issues/374)) ([3277fa5](https://github.com/dacsang97/gorca/commit/3277fa5d3f7fe0ea8c1e6f1abb5908498b6d9579))
* **runtime:** update Orcad while agents are working ([#375](https://github.com/dacsang97/gorca/issues/375)) ([024b1fd](https://github.com/dacsang97/gorca/commit/024b1fd02c317a9db5ee009bd711a4181cd3fb83))

## [0.33.0](https://github.com/dacsang97/gorca/compare/v0.32.1...v0.33.0) (2026-12-26)


### Features

* **bots:** align item detail UX, quick replies, and activity follow with Orca ([#368](https://github.com/dacsang97/gorca/issues/368)) ([6fb938b](https://github.com/dacsang97/gorca/commit/6fb938b1f6663cf66b22fdb97b1504a18970d0e5))
* **terminal:** show which client controls terminal sizing ([#371](https://github.com/dacsang97/gorca/issues/371)) ([1b5285d](https://github.com/dacsang97/gorca/commit/1b5285d96954750f883a4aecb2f2b11cac36d8ab)), refs [#355](https://github.com/dacsang97/gorca/issues/355)


### Bug Fixes

* **bots:** open item links from chats, items and gorca:// links ([#367](https://github.com/dacsang97/gorca/issues/367)) ([e327c20](https://github.com/dacsang97/gorca/commit/e327c2053105457895e7f2e3658183d38e44a739))
* **bots:** post group room prompt completions to the UI thread ([#366](https://github.com/dacsang97/gorca/issues/366)) ([6397db6](https://github.com/dacsang97/gorca/commit/6397db6d6dceea0839f62a9a9f3b58ea03be032c))

## [0.32.1](https://github.com/dacsang97/gorca/compare/v0.32.0...v0.32.1) (2026-12-26)


### Bug Fixes

* **bots:** route worker threads, polish items UI, and align mobile bot RPCs ([#364](https://github.com/dacsang97/gorca/issues/364)) ([71161f4](https://github.com/dacsang97/gorca/commit/71161f442beb84833898ae416fd77c04d0418851))

## [0.32.0](https://github.com/dacsang97/gorca/compare/v0.31.0...v0.32.0) (2026-12-26)


### Features

* **bots:** match Orca paired-desktop permission changes and polish alerts ([#360](https://github.com/dacsang97/gorca/issues/360)) ([eace8e6](https://github.com/dacsang97/gorca/commit/eace8e6a94b62247ef8829b160dd8cc1d79988c2))


### Bug Fixes

* **cli:** reject diffs for nonexistent files ([#359](https://github.com/dacsang97/gorca/issues/359)) ([07ee5a9](https://github.com/dacsang97/gorca/commit/07ee5a98302398445d83f1655ea3eb9cc9f73c63))

## [0.31.0](https://github.com/dacsang97/gorca/compare/v0.30.1...v0.31.0) (2026-12-26)


### Features

* **bots:** align Orca wire mail, structured bot workers, and bot workspaces 1:1 ([#356](https://github.com/dacsang97/gorca/issues/356)) ([a90081d](https://github.com/dacsang97/gorca/commit/a90081d4abee17ab3c8c2926512e7efd29f9c314))

## [0.30.1](https://github.com/dacsang97/gorca/compare/v0.30.0...v0.30.1) (2026-12-25)


### Bug Fixes

* **bots:** stop Agent and model settings from crashing the app ([#353](https://github.com/dacsang97/gorca/issues/353)) ([3bc4934](https://github.com/dacsang97/gorca/commit/3bc49348a66f5779f4d40fc92469fdd3a97bcbcd))

## [0.30.0](https://github.com/dacsang97/gorca/compare/v0.29.2...v0.30.0) (2026-12-25)


### Features

* **bots:** achieve 1:1 Orca parity for bot launch, permissions, mail, groups, and tools ([#352](https://github.com/dacsang97/gorca/issues/352)) ([ce2fc73](https://github.com/dacsang97/gorca/commit/ce2fc73fd49b980d60a75da3ef3249b71d387a4f))


### Bug Fixes

* **ui:** restore remote bot chats and sidebar navigation ([#350](https://github.com/dacsang97/gorca/issues/350)) ([8b0c297](https://github.com/dacsang97/gorca/commit/8b0c297f0afe386c3989cc83a45c703ce6c18d56)), refs [#349](https://github.com/dacsang97/gorca/issues/349)

## [0.29.2](https://github.com/dacsang97/gorca/compare/v0.29.1...v0.29.2) (2026-12-25)


### Bug Fixes

* **agenthooks:** preserve async Claude prompt hooks when version is unknown ([#345](https://github.com/dacsang97/gorca/issues/345)) ([dd54d9f](https://github.com/dacsang97/gorca/commit/dd54d9f14fdc8e8430c04dbaafe65672ea09c526))
* **orcad:** prevent RPC storms and WebSocket read-loop stalls under heavy I/O ([#343](https://github.com/dacsang97/gorca/issues/343)) ([da27427](https://github.com/dacsang97/gorca/commit/da27427ed3dec59a8d1f3111358494f381034d4d))
* **workbench:** project split panes on sidebar agent jumps ([#348](https://github.com/dacsang97/gorca/issues/348)) ([781fff4](https://github.com/dacsang97/gorca/commit/781fff4b524deb4cc503941a9d30e6eab470b961)), refs [#347](https://github.com/dacsang97/gorca/issues/347)

## [0.29.1](https://github.com/dacsang97/gorca/compare/v0.29.0...v0.29.1) (2026-12-25)


### Bug Fixes

* **git:** report unreadable working files in diffs ([#337](https://github.com/dacsang97/gorca/issues/337)) ([a66e104](https://github.com/dacsang97/gorca/commit/a66e104230b9fb2f746d6caa9145943383a05a63))
* **sidebar:** keep a thread's title when another machine opens ([#339](https://github.com/dacsang97/gorca/issues/339)) ([5971980](https://github.com/dacsang97/gorca/commit/59719804c72177a3e65e975a98963cd52bf15e91))
* **terminal:** identify prefixed Pi and OMP state titles ([#341](https://github.com/dacsang97/gorca/issues/341)) ([1b0ac1b](https://github.com/dacsang97/gorca/commit/1b0ac1b868fdf2e3a2dfaba9c5aaf858a9179c02))

## [0.29.0](https://github.com/dacsang97/gorca/compare/v0.28.0...v0.29.0) (2026-12-24)


### Features

* **sidebar:** show Threads under Projects by status, with New thread and a display menu ([#334](https://github.com/dacsang97/gorca/issues/334)) ([8d80806](https://github.com/dacsang97/gorca/commit/8d808066fb2bca31a6c3303e666a67802ce27e3c))


### Bug Fixes

* **bots:** retire finished runsIn=new automation chats and reconcile skipped webhook calls ([#333](https://github.com/dacsang97/gorca/issues/333)) ([4dbfcc3](https://github.com/dacsang97/gorca/commit/4dbfcc301f1ce652859f922b5ecadaa4f343afa2))

## [0.28.0](https://github.com/dacsang97/gorca/compare/v0.27.1...v0.28.0) (2026-12-24)


### Features

* **bots:** Look around off by default on every path, honest about agents, and on omp behind a live proof ([#322](https://github.com/dacsang97/gorca/issues/322)) ([1b25d24](https://github.com/dacsang97/gorca/commit/1b25d24be485f712e70a86afad603a9c8c7a70fb))


### Bug Fixes

* **workbench:** keep a split made from an agent tab ([#330](https://github.com/dacsang97/gorca/issues/330)) ([fddc1cf](https://github.com/dacsang97/gorca/commit/fddc1cf3053bbfb8ac53468fd31e8dd5a20540e1))

## [0.27.1](https://github.com/dacsang97/gorca/compare/v0.27.0...v0.27.1) (2026-12-24)


### Bug Fixes

* **bots:** list every machine's bots and make Activity an inbox ([#327](https://github.com/dacsang97/gorca/issues/327)) ([bb25d5e](https://github.com/dacsang97/gorca/commit/bb25d5eb58baed5611895ba3d339ff9cf85adf3a))
* **bots:** wrap long answer options on the item page ([#326](https://github.com/dacsang97/gorca/issues/326)) ([08e619b](https://github.com/dacsang97/gorca/commit/08e619b578a0d05aacb035de66ce176491a7f335))

## [0.27.0](https://github.com/dacsang97/gorca/compare/v0.26.1...v0.27.0) (2026-12-24)


### Features

* **bots:** align preamble, on-demand guides, and webhook call files with Orca ([#319](https://github.com/dacsang97/gorca/issues/319)) ([856c531](https://github.com/dacsang97/gorca/commit/856c53171c3228eef1784216ee51d6c51a59d74e))
* **bots:** apply Full access live without a second confirmation and show who needs you ([#325](https://github.com/dacsang97/gorca/issues/325)) ([35af7cb](https://github.com/dacsang97/gorca/commit/35af7cbd5cf10546f1607ebb926db2d81432cdc7))
* **bots:** record non-reactive automation results as passive Home Chat notes ([#321](https://github.com/dacsang97/gorca/issues/321)) ([887fec7](https://github.com/dacsang97/gorca/commit/887fec76eb7dc38c96b47a46a5535466e381767c))
* **bots:** send images in group chats and show thumbnails ([#315](https://github.com/dacsang97/gorca/issues/315)) ([0e35af8](https://github.com/dacsang97/gorca/commit/0e35af8f4e304543d3f7107d10adca1298d8a1db))
* **ui:** surface webhook triggers in Automations and enrich Bot Webhooks settings ([#317](https://github.com/dacsang97/gorca/issues/317)) ([abe8d8b](https://github.com/dacsang97/gorca/commit/abe8d8b7bd579abc6073927565dd917e7f8fa8ac))


### Bug Fixes

* **bots:** keep Look around's GitHub access on github.com ([#310](https://github.com/dacsang97/gorca/issues/310)) ([714812c](https://github.com/dacsang97/gorca/commit/714812cdabfe85d54adf1737c6ceb9328313502d))
* **cloud:** retry webhook sync after a failed initial sync ([#312](https://github.com/dacsang97/gorca/issues/312)) ([c721c7d](https://github.com/dacsang97/gorca/commit/c721c7d33d2fcce5a8daef5863a73523f2d7a8d6))
* **gh:** order OSC 11 before CPR sentinel and resolve gh from login shell PATH ([#314](https://github.com/dacsang97/gorca/issues/314)) ([a19fe41](https://github.com/dacsang97/gorca/commit/a19fe417d9758b4624bfe36a7f9a76515d6572d1))

## [0.26.1](https://github.com/dacsang97/gorca/compare/v0.26.0...v0.26.1) (2026-12-24)


### Bug Fixes

* **bots:** aggregate and route bots across connected machines ([#309](https://github.com/dacsang97/gorca/issues/309)) ([e8ea2b0](https://github.com/dacsang97/gorca/commit/e8ea2b004e1f738ef5a911fe80aecfa7254ec782))
* **orcad:** recognise the desktop after an update restart ([#307](https://github.com/dacsang97/gorca/issues/307)) ([dc7f780](https://github.com/dacsang97/gorca/commit/dc7f780dc53e819c7c93963702daf4d23426f097))
* **worktrees:** treat non-branch HEAD refs as detached ([#306](https://github.com/dacsang97/gorca/issues/306)) ([9c277dd](https://github.com/dacsang97/gorca/commit/9c277ddf598ac75ddce03590cc3f4c36ece94fbf)), refs [#305](https://github.com/dacsang97/gorca/issues/305)

## [0.26.0](https://github.com/dacsang97/gorca/compare/v0.25.0...v0.26.0) (2026-12-24)


### Features

* **orcadserver:** opt-in .worktreeinclude copy on worktree creation ([#300](https://github.com/dacsang97/gorca/issues/300)) ([69e6308](https://github.com/dacsang97/gorca/commit/69e63081c3038cb25d2e70450bca57db3917e366))
* support Linux (Ubuntu) for the desktop, tests and packaging ([#302](https://github.com/dacsang97/gorca/issues/302)) ([3b67766](https://github.com/dacsang97/gorca/commit/3b67766e218d3dc60bcc8ce8408e5339960519ad))


### Bug Fixes

* **bots:** reattach restored bot chats, guard bot home removal, and repoll on machine switch ([#301](https://github.com/dacsang97/gorca/issues/301)) ([68774e1](https://github.com/dacsang97/gorca/commit/68774e12eb859b5f38e70fb16a41e163f6276c5c))
* **bots:** streamline Cloud-only webhook connector UX and error feedback ([#304](https://github.com/dacsang97/gorca/issues/304)) ([1f61a51](https://github.com/dacsang97/gorca/commit/1f61a51d3c7c9bf328acf1195f794a5fc25d5c95))

## [0.25.0](https://github.com/dacsang97/gorca/compare/v0.24.1...v0.25.0) (2026-12-24)


### Features

* **ui:** add read-only worker terminal peek overlay ([#287](https://github.com/dacsang97/gorca/issues/287)) ([9fe9346](https://github.com/dacsang97/gorca/commit/9fe93460dde1de35686cf654f655e09b78ff2106))


### Bug Fixes

* **automations:** preserve fixed local schedules across DST ([#293](https://github.com/dacsang97/gorca/issues/293)) ([9d9be06](https://github.com/dacsang97/gorca/commit/9d9be061c6cfc45ee42e248d328c1ed9dbcd3e75)), refs [#292](https://github.com/dacsang97/gorca/issues/292)
* **bots:** keep managed skill copies working after a profile is copied ([#297](https://github.com/dacsang97/gorca/issues/297)) ([f103c04](https://github.com/dacsang97/gorca/commit/f103c04f6a3ae5c19eb0bbc2d5a7c4449af6b25c))
* **bots:** make omp bot permissions match what is shown ([#299](https://github.com/dacsang97/gorca/issues/299)) ([8fb14ec](https://github.com/dacsang97/gorca/commit/8fb14ece13c56d96b0fe631c9b137651d22e7abc))
* **bots:** return Orca lineage shape for mobile and show remote bots on desktop ([#291](https://github.com/dacsang97/gorca/issues/291)) ([f41fed7](https://github.com/dacsang97/gorca/commit/f41fed7d8bd41d019a7be5b90af7d5374f4a141d))
* **git:** classify text-only PDFs as binary in diffs ([#295](https://github.com/dacsang97/gorca/issues/295)) ([5564ecd](https://github.com/dacsang97/gorca/commit/5564ecdf0ed7ed4abcdffae2b659567602b0b2d4))


### Performance Improvements

* **ptyhost:** add scrollback compression benchmark suite ([#288](https://github.com/dacsang97/gorca/issues/288)) ([45f1928](https://github.com/dacsang97/gorca/commit/45f192889c504202f982d763c37048b25c01955f))

## [0.24.1](https://github.com/dacsang97/gorca/compare/v0.24.0...v0.24.1) (2026-12-23)


### Bug Fixes

* **tabs:** preserve split panel focus and clear stale tab titles ([#284](https://github.com/dacsang97/gorca/issues/284)) ([0d42582](https://github.com/dacsang97/gorca/commit/0d425822dc05950a9cd8507cef1284908c9cd09a))

## [0.24.0](https://github.com/dacsang97/gorca/compare/v0.23.0...v0.24.0) (2026-12-23)


### Features

* **chat:** collapse settled turns and add right-click context menu ([#280](https://github.com/dacsang97/gorca/issues/280)) ([ce8e614](https://github.com/dacsang97/gorca/commit/ce8e614da79a8e2f0c3ca1056a66ce8916e1a029))


### Bug Fixes

* **agenthooks:** prevent version probes from installing tools ([#270](https://github.com/dacsang97/gorca/issues/270)) ([7660361](https://github.com/dacsang97/gorca/commit/7660361fa352990f14cd962efd59f85416eb2bda))
* **cli:** print browser eval values directly ([#271](https://github.com/dacsang97/gorca/issues/271)) ([fa417d7](https://github.com/dacsang97/gorca/commit/fa417d79445b8ea6f6d35bc531c7a4c5ee06026b))
* **diagnostics:** redact complete private key blocks ([#269](https://github.com/dacsang97/gorca/issues/269)) ([4cda4ff](https://github.com/dacsang97/gorca/commit/4cda4ff4352c91ae467f0574dde05fd6d41c12a3))
* **files:** preserve execute bits on remote imports ([#265](https://github.com/dacsang97/gorca/issues/265)) ([82165e0](https://github.com/dacsang97/gorca/commit/82165e0e1cf155a3c597e5a4b569ab5abccab6a6))
* **git:** prefer the same-name branch when switching to a remote ([#266](https://github.com/dacsang97/gorca/issues/266)) ([65cdd41](https://github.com/dacsang97/gorca/commit/65cdd41260e5a2fec34dd775133044c54911fe21))

## [0.23.0](https://github.com/dacsang97/gorca/compare/v0.22.4...v0.23.0) (2026-12-23)


### Features

* **bots:** Orca parity v2 (sidebar, panels, mascot, templates, Discord, group chat) ([#246](https://github.com/dacsang97/gorca/issues/246)) ([f806afb](https://github.com/dacsang97/gorca/commit/f806afb1e621426b5b156e698a11ee358ff52e8e))


### Bug Fixes

* **agents:** stop listing Claude web-fetch helpers as sessions ([#267](https://github.com/dacsang97/gorca/issues/267)) ([346a4f8](https://github.com/dacsang97/gorca/commit/346a4f8b98d168c46ede2be274649b341b695d17))
* **automations:** preserve literal backslashes in quoted filters ([#264](https://github.com/dacsang97/gorca/issues/264)) ([8fe62f6](https://github.com/dacsang97/gorca/commit/8fe62f6959727b1af3dd3f2008d4add75ac3b2ab))

## [0.22.4](https://github.com/dacsang97/gorca/compare/v0.22.3...v0.22.4) (2026-12-22)


### Bug Fixes

* **cli:** keep the selected host in cleanup timeout hints ([#261](https://github.com/dacsang97/gorca/issues/261)) ([42a6b22](https://github.com/dacsang97/gorca/commit/42a6b2237f375bfb7d5160c65ede23f4e2565ea5))
* **ptyhost:** drop stale terminal replies after TUI exit ([#262](https://github.com/dacsang97/gorca/issues/262)) ([1f6ee32](https://github.com/dacsang97/gorca/commit/1f6ee325e8ab1dc18618a9872c5108cd6e3f731b))
* **worktrees:** preserve the requested branch for remote-only bases ([#258](https://github.com/dacsang97/gorca/issues/258)) ([cda8f8a](https://github.com/dacsang97/gorca/commit/cda8f8a43176a134c89da6eb485c294e814d9273))

## [0.22.3](https://github.com/dacsang97/gorca/compare/v0.22.2...v0.22.3) (2026-12-22)


### Bug Fixes

* **ui:** follow dark theme in code editor and center spinner ([#259](https://github.com/dacsang97/gorca/issues/259)) ([261fcef](https://github.com/dacsang97/gorca/commit/261fcefb060eb1b3125e58800780288c083b9433))

## [0.22.2](https://github.com/dacsang97/gorca/compare/v0.22.1...v0.22.2) (2026-12-22)


### Bug Fixes

* **git:** preserve nested worktrees when discarding changes ([#254](https://github.com/dacsang97/gorca/issues/254)) ([c60172c](https://github.com/dacsang97/gorca/commit/c60172c56a71ed09f03c7e7c5b819463645fcafe))
* **orcad:** retry runtime image publication on Windows ([#248](https://github.com/dacsang97/gorca/issues/248)) ([882540b](https://github.com/dacsang97/gorca/commit/882540bd6c837e3179d38fa0916fcadbb5a7f977))
* **runtime:** preserve automation outcomes and back off model catalog retries ([#249](https://github.com/dacsang97/gorca/issues/249)) ([bc63a60](https://github.com/dacsang97/gorca/commit/bc63a609ff613f1ae3a97e42d2db5c8b515ed081))


### Performance Improvements

* **ui:** keep views between frames and redraw only what changed ([#255](https://github.com/dacsang97/gorca/issues/255)) ([e00f56c](https://github.com/dacsang97/gorca/commit/e00f56ce417316142b0aa167a41c1fb23da18ab2))

## [0.22.1](https://github.com/dacsang97/gorca/compare/v0.22.0...v0.22.1) (2026-12-22)


### Performance Improvements

* speed up the terminal engine and stop file watcher rescans ([#250](https://github.com/dacsang97/gorca/issues/250)) ([42acdfe](https://github.com/dacsang97/gorca/commit/42acdfe2f1ee23b254761defc774a6fe00dd7cee))

## [0.22.0](https://github.com/dacsang97/gorca/compare/v0.21.1...v0.22.0) (2026-12-22)


### Features

* **bots:** match Orca bot chats, permissions and reply fork ([#243](https://github.com/dacsang97/gorca/issues/243)) ([9ac2e6f](https://github.com/dacsang97/gorca/commit/9ac2e6f5e5737065f5d6f2f5d117c4191b571efa))


### Bug Fixes

* **bots:** ignore linked handles when routing group chat ([#240](https://github.com/dacsang97/gorca/issues/240)) ([b167fa3](https://github.com/dacsang97/gorca/commit/b167fa3291ba6ad7e36dcd1fa8488eb0d1e57422))
* support advanced file search and preserve scheduled slash commands ([#242](https://github.com/dacsang97/gorca/issues/242)) ([3774394](https://github.com/dacsang97/gorca/commit/3774394f574deaa1174c991047afe4688c53eddb))
* **terminal:** keep the primary diagnostic location ([#244](https://github.com/dacsang97/gorca/issues/244)) ([4f384af](https://github.com/dacsang97/gorca/commit/4f384afec5117ec69a7517f410f7a6ac4023662d))

## [0.21.1](https://github.com/dacsang97/gorca/compare/v0.21.0...v0.21.1) (2026-12-21)


### Bug Fixes

* **cli:** show the saved platform for paired servers ([#237](https://github.com/dacsang97/gorca/issues/237)) ([0003ab6](https://github.com/dacsang97/gorca/commit/0003ab6ba476d4c57f0047ddef7fe619e83ba923))
* **ui:** Bots seam height and orca canvas backgrounds ([#239](https://github.com/dacsang97/gorca/issues/239)) ([c4e9ab1](https://github.com/dacsang97/gorca/commit/c4e9ab13fdec751bf35a877922716dba04e632e8))

## [0.21.0](https://github.com/dacsang97/gorca/compare/v0.20.0...v0.21.0) (2026-12-21)


### Features

* **bots:** onboard new bots and resize the Bots and Projects lists ([#235](https://github.com/dacsang97/gorca/issues/235)) ([d5070cd](https://github.com/dacsang97/gorca/commit/d5070cdd7df4fa2f2994bebfb8a1aea58ba4cb29))


### Bug Fixes

* **git:** list the main checkout when Git metadata lives elsewhere ([#234](https://github.com/dacsang97/gorca/issues/234)) ([9ee75de](https://github.com/dacsang97/gorca/commit/9ee75deac6c0da7b03fbab44217dfbb8d84b82ff))

## [0.20.0](https://github.com/dacsang97/gorca/compare/v0.19.0...v0.20.0) (2026-12-21)


### Features

* **bots:** generate avatars and detect Codex via Vite Plus ([#232](https://github.com/dacsang97/gorca/issues/232)) ([78c5e84](https://github.com/dacsang97/gorca/commit/78c5e841d0ed07578b0e07061fa934eba841a428))
* improve Chat and Bots and fix mobile previews and input ([#231](https://github.com/dacsang97/gorca/issues/231)) ([9416781](https://github.com/dacsang97/gorca/commit/94167817be4858647089996895e72ef6d0f3efca))


### Bug Fixes

* **git:** publish branches to the sole configured remote ([#230](https://github.com/dacsang97/gorca/issues/230)) ([490f075](https://github.com/dacsang97/gorca/commit/490f0750a9ffba6de295cdd139100d31a692e294))

## [0.19.0](https://github.com/dacsang97/gorca/compare/v0.18.1...v0.19.0) (2026-12-20)


### ⚠ BREAKING CHANGES

* **bots:** a device paired before this (a runtime credential) is no longer the owner's app for owner-only actions; pair it again from the GOrca app. On a computer with GOrca, pairing from a terminal (orca pairing) is refused: pair from the GOrca app.
* **bots:** a device paired before this (a runtime credential) is no longer the owner's app for owner-only actions; pair it again from the GOrca app. On a computer with GOrca, pairing from a terminal (orca pairing) is refused: pair from the GOrca app.

### Features

* **bots:** bots parity with Orca ([#185](https://github.com/dacsang97/gorca/issues/185)) ([01713cc](https://github.com/dacsang97/gorca/commit/01713cc96148b0adc9174c9c86a33e0b3aed79cb))
* **bots:** Orca parity UI, real bots RPCs, Discord/GitHub/webhook connectors ([#197](https://github.com/dacsang97/gorca/issues/197)) ([aa4ec18](https://github.com/dacsang97/gorca/commit/aa4ec18b71788c88c166aa739b217b46ca832cf7))


### Bug Fixes

* **agents:** recognize OpenCode 2 terminals and discover Codex models ([#226](https://github.com/dacsang97/gorca/issues/226)) ([5adc69b](https://github.com/dacsang97/gorca/commit/5adc69b5ce675f94575c230617b96ddd6e5468d8))
* **deps:** bump golang.org/x/crypto from 0.61.0 to 0.62.0 ([#225](https://github.com/dacsang97/gorca/issues/225)) ([0bde111](https://github.com/dacsang97/gorca/commit/0bde11132191c2ea86afedf2e2e5cb795efb51f1))
* **deps:** bump golang.org/x/net from 0.64.0 to 0.65.0 ([#224](https://github.com/dacsang97/gorca/issues/224)) ([4c89066](https://github.com/dacsang97/gorca/commit/4c89066dad8ed180308e143371704fd569eca372))
* **deps:** bump tailscale.com ([#223](https://github.com/dacsang97/gorca/issues/223)) ([d959997](https://github.com/dacsang97/gorca/commit/d959997d29b46e9590efd5f57ed744968428b8ce))
* **orcad:** keep terminal input responsive during PTY inventory ([#228](https://github.com/dacsang97/gorca/issues/228)) ([59bbbde](https://github.com/dacsang97/gorca/commit/59bbbde5009145c3cb50ae22bedec51bb4cc836a))
* preserve paused cherry-picks, open Nim locations, and guard Run Now ([#229](https://github.com/dacsang97/gorca/issues/229)) ([0d9bc4f](https://github.com/dacsang97/gorca/commit/0d9bc4f7a7ee9f4e45524b87768208972c600121))

## [0.18.1](https://github.com/dacsang97/gorca/compare/v0.18.0...v0.18.1) (2026-12-20)


### Bug Fixes

* **chat:** preserve relay exit diagnostics after a failed write ([#220](https://github.com/dacsang97/gorca/issues/220)) ([42e2ac2](https://github.com/dacsang97/gorca/commit/42e2ac2c72f9593c2195ed12fd1780ccfae5d369))

## [0.18.0](https://github.com/dacsang97/gorca/compare/v0.17.0...v0.18.0) (2026-12-20)


### Features

* **chat:** standard agent chat with in-place agent switch, New Tab launcher and Settings Agents ([#207](https://github.com/dacsang97/gorca/issues/207)) ([c8043c9](https://github.com/dacsang97/gorca/commit/c8043c9e7d9f99530a33253441f71329b0c59d88))
* group projects, move agents to Activity and isolate GOrca runtimes ([#206](https://github.com/dacsang97/gorca/issues/206)) ([5618a8f](https://github.com/dacsang97/gorca/commit/5618a8fe49c1d05faba21f8d3d68087c01982b8f))
* **sidebar:** add local Resource Manager ([#203](https://github.com/dacsang97/gorca/issues/203)) ([fbed7e9](https://github.com/dacsang97/gorca/commit/fbed7e9d472c76b13c86c6fb5593ed87f4020b08))
* **sidebar:** browse and reopen agent threads ([#219](https://github.com/dacsang97/gorca/issues/219)) ([89116b4](https://github.com/dacsang97/gorca/commit/89116b4dedc282bd085a45e41c8be489979c437e))
* **terminal:** preview web link destinations ([#218](https://github.com/dacsang97/gorca/issues/218)) ([a16f14c](https://github.com/dacsang97/gorca/commit/a16f14c4f587534ca06e253ea35d97f16b9e15f7))
* **ui:** align Orca controls and move Settings into the workspace ([#216](https://github.com/dacsang97/gorca/issues/216)) ([a4cdf08](https://github.com/dacsang97/gorca/commit/a4cdf08379a44d565eb688d64b33b80ca4e6c433))


### Bug Fixes

* **automations:** list repeated runs by their latest occurrence ([#213](https://github.com/dacsang97/gorca/issues/213)) ([3960e83](https://github.com/dacsang97/gorca/commit/3960e8372db1212373cbc57098888565e7ecffde))
* **automations:** open file links from run output ([#209](https://github.com/dacsang97/gorca/issues/209)) ([3e85400](https://github.com/dacsang97/gorca/commit/3e854008ee5835fc1b96b1f6bd77e48561b672b4))
* **git:** show the original file in staged rename diffs ([#214](https://github.com/dacsang97/gorca/issues/214)) ([7718055](https://github.com/dacsang97/gorca/commit/771805501571dc0bcc11c3f96936f58ea172a99d))
* resolve terminal test links and surface Claude turn failures ([#212](https://github.com/dacsang97/gorca/issues/212)) ([beaea36](https://github.com/dacsang97/gorca/commit/beaea3613887c145a720d18c4bb9ab18deb579a7))
* **runtime:** explain held mail and approve changed setup commands ([#217](https://github.com/dacsang97/gorca/issues/217)) ([53a7fb6](https://github.com/dacsang97/gorca/commit/53a7fb6f5b34482875aa359cd18459a99108e61b))
* **terminal:** default macOS zsh to UTF-8 when no locale is set ([#211](https://github.com/dacsang97/gorca/issues/211)) ([dfde5e6](https://github.com/dacsang97/gorca/commit/dfde5e69c9d0e186b18f1830f38461443dfc0e8b))
* **terminal:** drop late mouse motion and fit context menu labels ([#210](https://github.com/dacsang97/gorca/issues/210)) ([cb4d7f3](https://github.com/dacsang97/gorca/commit/cb4d7f3445b752ef8ad829f08c7e661976e96f1d))
* **terminal:** open Qt Test and Windows Script Host diagnostic locations ([#215](https://github.com/dacsang97/gorca/issues/215)) ([4942f2a](https://github.com/dacsang97/gorca/commit/4942f2a91df5fe146da94644d04e26cd93e8cde0))
* **terminal:** recover after Windows reuses a stale PTY worker PID ([#208](https://github.com/dacsang97/gorca/issues/208)) ([89a6932](https://github.com/dacsang97/gorca/commit/89a69325ae7e5bb3e7228445da6ea255a82e8ace))
* **terminal:** strip charset resets from plain-text snapshots ([#205](https://github.com/dacsang97/gorca/issues/205)) ([f1680ca](https://github.com/dacsang97/gorca/commit/f1680cae131d88e626fdb9c159b680149bba4fb8))

## [0.17.0](https://github.com/dacsang97/gorca/compare/v0.16.3...v0.17.0) (2026-12-19)


### Features

* **workbench:** add pane headers and drag-to-reorder ([#201](https://github.com/dacsang97/gorca/issues/201)) ([23e9cb8](https://github.com/dacsang97/gorca/commit/23e9cb8e1fef7fa5f452f10918bbfba970bc6456))


### Bug Fixes

* honor worker wait instructions and CodeBuddy skill paths ([#200](https://github.com/dacsang97/gorca/issues/200)) ([ee8f404](https://github.com/dacsang97/gorca/commit/ee8f4044ad3656196377e3fe153d4ddc2d563d0e))

## [0.16.3](https://github.com/dacsang97/gorca/compare/v0.16.2...v0.16.3) (2026-12-19)


### Bug Fixes

* **pairing:** save remote server before exchanging its ticket ([#196](https://github.com/dacsang97/gorca/issues/196)) ([ea1b098](https://github.com/dacsang97/gorca/commit/ea1b098a8afa38c63681324243ecc097b3a97efa))
* **terminal:** preserve input order across WebSocket reconnects ([#198](https://github.com/dacsang97/gorca/issues/198)) ([04efce4](https://github.com/dacsang97/gorca/commit/04efce452da51b8b59a7cc452b0f848f048ce272))

## [0.16.2](https://github.com/dacsang97/gorca/compare/v0.16.1...v0.16.2) (2026-12-18)


### Bug Fixes

* **browser:** restore swipe scrolling from Orca Mobile ([#191](https://github.com/dacsang97/gorca/issues/191)) ([9a7e19a](https://github.com/dacsang97/gorca/commit/9a7e19a914d0c36e916b5d1a1ec6a59e22192760))
* **files:** refresh the sidebar from Orcad watch events ([#193](https://github.com/dacsang97/gorca/issues/193)) ([3fdb495](https://github.com/dacsang97/gorca/commit/3fdb495653eebe00cb113a8d32a94754c114ec26))
* **pairing:** distinguish Tailscale from other CGNAT adapters ([#187](https://github.com/dacsang97/gorca/issues/187)) ([5d9bd97](https://github.com/dacsang97/gorca/commit/5d9bd97800614f1055054c6b7268ed33eca5bf63))
* preserve remote Git ignore results and order recent sessions ([#195](https://github.com/dacsang97/gorca/issues/195)) ([5edf2cc](https://github.com/dacsang97/gorca/commit/5edf2cc4221d7b7ca30553786b576619ec6dbb10))
* **runtime:** recover the local workspace after helper restart ([#192](https://github.com/dacsang97/gorca/issues/192)) ([1e5f18f](https://github.com/dacsang97/gorca/commit/1e5f18fe26c55df9533f96b69a2b2ff2a13833b2))
* **runtime:** reuse saved terminal panes and honor OMP config ([#189](https://github.com/dacsang97/gorca/issues/189)) ([dfecf9a](https://github.com/dacsang97/gorca/commit/dfecf9a621d9a27a7d4cf398d9e23246e9923265))
* **runtime:** upgrade Orcad without restarting terminals and stabilize sleep/wake CI ([#194](https://github.com/dacsang97/gorca/issues/194)) ([bf86c29](https://github.com/dacsang97/gorca/commit/bf86c295eb9bcd97cb508cd2ca1d9da3aa32e80e))
* **terminal:** reject network paths in local file URIs ([#188](https://github.com/dacsang97/gorca/issues/188)) ([8805d4e](https://github.com/dacsang97/gorca/commit/8805d4e0b59b3ae54c75d10cc5527b10840151f6))
* **worktree:** notify paired clients of externally changed listings ([#186](https://github.com/dacsang97/gorca/issues/186)) ([6ea6d5f](https://github.com/dacsang97/gorca/commit/6ea6d5f214556a4f55b6e741e71a7b5453d30c10))

## [0.16.1](https://github.com/dacsang97/gorca/compare/v0.16.0...v0.16.1) (2026-12-17)


### Bug Fixes

* **browser:** keep mobile WebViews out of desktop chrome ([#170](https://github.com/dacsang97/gorca/issues/170)) ([0114793](https://github.com/dacsang97/gorca/commit/0114793e9381e78bd877b075a51da0b31c373b7f))
* **terminal:** bind Alt arrows in Zsh ([#168](https://github.com/dacsang97/gorca/issues/168)) ([15d6fdb](https://github.com/dacsang97/gorca/commit/15d6fdbf41a4cf702113cf33b12183abdb5abf6f))
* **worktree:** preserve Unicode names and report folder Git status ([#167](https://github.com/dacsang97/gorca/issues/167)) ([e776519](https://github.com/dacsang97/gorca/commit/e77651943f4dcfe1bcb1340b8a0e4377bfe59194))

## [0.16.0](https://github.com/dacsang97/gorca/compare/v0.15.7...v0.16.0) (2026-12-13)


### Features

* **browser:** open remote localhost links in a forwarded Browser tab and bring the Browser tab to Orca parity ([#165](https://github.com/dacsang97/gorca/issues/165)) ([78bc86f](https://github.com/dacsang97/gorca/commit/78bc86fd9015896f96992654a6cb784afb1fd510))
* **sidebar:** close an agent from its row in the Agents list ([#155](https://github.com/dacsang97/gorca/issues/155)) ([4ff6691](https://github.com/dacsang97/gorca/commit/4ff669147b20a80e7124422b4a981773a8bf38ff))


### Bug Fixes

* **agents:** detect Windows terminal agents from processes and log paired-connection lag ([#166](https://github.com/dacsang97/gorca/issues/166)) ([60ce851](https://github.com/dacsang97/gorca/commit/60ce8513b925e5ef1247c0bb9898699a1b12f3f2))
* **deps:** bump golang.org/x/crypto from 0.59.0 to 0.61.0 ([#160](https://github.com/dacsang97/gorca/issues/160)) ([d02f150](https://github.com/dacsang97/gorca/commit/d02f150a6828cb9008259d2869ad469b34a59f3a))
* **deps:** bump golang.org/x/image from 0.46.0 to 0.49.0 ([#159](https://github.com/dacsang97/gorca/issues/159)) ([4ec2f25](https://github.com/dacsang97/gorca/commit/4ec2f25a7966924a727a7b4a619848fded9fbfc7))
* **deps:** bump golang.org/x/sys from 0.50.0 to 0.51.0 ([#158](https://github.com/dacsang97/gorca/issues/158)) ([4d5a070](https://github.com/dacsang97/gorca/commit/4d5a070d0378b84849cabc6c25ff21cc9f17f5e4))
* **deps:** bump golang.org/x/text from 0.44.0 to 0.45.0 ([#161](https://github.com/dacsang97/gorca/issues/161)) ([1fbe8a7](https://github.com/dacsang97/gorca/commit/1fbe8a7b080d9d2dfa8924fb123deac577e3ef4d))
* **deps:** bump the go-patches group across 1 directory with 3 updates ([#157](https://github.com/dacsang97/gorca/issues/157)) ([7b87083](https://github.com/dacsang97/gorca/commit/7b87083a369f3c686bfa1e9a17ecf4ab6166460f))
* **orcad:** queue a terminal's resize boundary ahead of its redraw ([#154](https://github.com/dacsang97/gorca/issues/154)) ([5a48c7a](https://github.com/dacsang97/gorca/commit/5a48c7a68d936d79dbe61479c377feb3ccc2de66))
* **rpc:** keep WebSocket heartbeats from blocking terminal commands ([#164](https://github.com/dacsang97/gorca/issues/164)) ([e78a081](https://github.com/dacsang97/gorca/commit/e78a081500d74f28e08e9a173e30e30914c2e91c))
* **runtime:** port Orca watcher, terminal, and CLI corrections ([#163](https://github.com/dacsang97/gorca/issues/163)) ([39c9745](https://github.com/dacsang97/gorca/commit/39c9745ad684432bddf0d5eaecb556120d66ddb7))

## [0.15.7](https://github.com/dacsang97/gorca/compare/v0.15.6...v0.15.7) (2026-12-13)


### Bug Fixes

* **desktop:** switch between split and single terminal tabs without reattaching ([#153](https://github.com/dacsang97/gorca/issues/153)) ([2bb910e](https://github.com/dacsang97/gorca/commit/2bb910ead720641dfb5ac5b4a376e9e14c184661))
* **files:** preserve literal backslashes in POSIX workspace paths ([#150](https://github.com/dacsang97/gorca/issues/150)) ([da7dab7](https://github.com/dacsang97/gorca/commit/da7dab7844c0e011f720250e3248f8a66fa9adea))
* **orcad:** follow host chat default for mobile launches and complete model rows ([#152](https://github.com/dacsang97/gorca/issues/152)) ([7026dac](https://github.com/dacsang97/gorca/commit/7026dac8aa7a7e69c44b7331f071450393e5f9de))

## [0.15.6](https://github.com/dacsang97/gorca/compare/v0.15.5...v0.15.6) (2026-12-13)


### Bug Fixes

* **automations,agent:** match Unicode workspace names and reject Claude resets ([#141](https://github.com/dacsang97/gorca/issues/141)) ([bb6d044](https://github.com/dacsang97/gorca/commit/bb6d044c206a88e761c280c2bee277c50e1875cc))
* **cli, git:** report no-op tab closes and diff literal paths ([#146](https://github.com/dacsang97/gorca/issues/146)) ([b2db5e3](https://github.com/dacsang97/gorca/commit/b2db5e30e47e3f4af4e523a5591583e74e31a706))
* **orcad:** serve Orca AgentSessionHistoryPage wire contract for mobile chats ([#148](https://github.com/dacsang97/gorca/issues/148)) ([ac8be24](https://github.com/dacsang97/gorca/commit/ac8be24e6177558b880311b51cc9d19116463d0b))
* **terminal:** prevent Git Bash from flashing on empty Backspace ([#147](https://github.com/dacsang97/gorca/issues/147)) ([47f9b61](https://github.com/dacsang97/gorca/commit/47f9b618ea6a86b6a4e439d08e8e2117b291edf4))

## [0.15.5](https://github.com/dacsang97/gorca/compare/v0.15.4...v0.15.5) (2026-12-12)


### Bug Fixes

* **windows:** activate bundled ConPTY when restarting from a staged runtime image ([#143](https://github.com/dacsang97/gorca/issues/143)) ([23a4849](https://github.com/dacsang97/gorca/commit/23a48492a94c0887f8a887e289f27059cb877e29))

## [0.15.4](https://github.com/dacsang97/gorca/compare/v0.15.3...v0.15.4) (2026-12-12)


### Bug Fixes

* **windows:** bundle modern ConPTY, fix local shell menu, paste and remote viewport fit ([#140](https://github.com/dacsang97/gorca/issues/140)) ([24e0b9a](https://github.com/dacsang97/gorca/commit/24e0b9a851d365f0b3f98aece56989d80fe68504))

## [0.15.3](https://github.com/dacsang97/gorca/compare/v0.15.2...v0.15.3) (2026-12-12)


### Bug Fixes

* **git:** preserve untracked content during discard ([#137](https://github.com/dacsang97/gorca/issues/137)) ([92567be](https://github.com/dacsang97/gorca/commit/92567befb42884fa54acd420f51f3c465992e045))
* **runtime:** unblock Windows startup after updates ([#136](https://github.com/dacsang97/gorca/issues/136)) ([06195a0](https://github.com/dacsang97/gorca/commit/06195a025f89ccac443133ae56303286ba2881b7))
* **terminal:** speed up agent switching and isolate keyboard input ([#138](https://github.com/dacsang97/gorca/issues/138)) ([212dce2](https://github.com/dacsang97/gorca/commit/212dce292a876002a28d579951639f7e04ca2dc5))

## [0.15.2](https://github.com/dacsang97/gorca/compare/v0.15.1...v0.15.2) (2026-12-12)


### Bug Fixes

* keep terminal titles, automation schedules and UTF-8 edits intact ([#133](https://github.com/dacsang97/gorca/issues/133)) ([753d964](https://github.com/dacsang97/gorca/commit/753d9644c86b3c31383f8d4071a3c2351fffea80))


### Performance Improvements

* **terminal:** smooth switching and compress retained output ([#134](https://github.com/dacsang97/gorca/issues/134)) ([803fc70](https://github.com/dacsang97/gorca/commit/803fc70ba0415846339bb2c408e9e593236680fa))

## [0.15.1](https://github.com/dacsang97/gorca/compare/v0.15.0...v0.15.1) (2026-12-12)


### Bug Fixes

* **updates:** check for desktop releases hourly and offer restart once installed ([#131](https://github.com/dacsang97/gorca/issues/131)) ([b5e4b2f](https://github.com/dacsang97/gorca/commit/b5e4b2ffeb39cbefb1b33691ccf2d1c94b27507c))

## [0.15.0](https://github.com/dacsang97/gorca/compare/v0.14.4...v0.15.0) (2026-12-12)


### Features

* **terminal:** add Windows shell detection and +New Tab terminal selector ([#130](https://github.com/dacsang97/gorca/issues/130)) ([a98186a](https://github.com/dacsang97/gorca/commit/a98186ae4ee32371c6351ce5940d3dfc31b1dbaf))


### Bug Fixes

* **cli:** reject blank selectors and file inputs ([#128](https://github.com/dacsang97/gorca/issues/128)) ([dc8b596](https://github.com/dacsang97/gorca/commit/dc8b596ea80b239834047ef9503c97cec94afb98))
* **ptyhost:** keep grapheme clusters and ghostty widths in snapshots ([#125](https://github.com/dacsang97/gorca/issues/125)) ([8124188](https://github.com/dacsang97/gorca/commit/8124188ffa5782b89e298118406c9bf50b11e186))
* reject blank CLI arguments and match Unicode filenames ([#124](https://github.com/dacsang97/gorca/issues/124)) ([961a1f1](https://github.com/dacsang97/gorca/commit/961a1f1a7f74e21b534bc29224ae17af406d8aca))
* **terminal:** handle cursor probes, file links, and agent handoffs ([#127](https://github.com/dacsang97/gorca/issues/127)) ([8d63565](https://github.com/dacsang97/gorca/commit/8d6356557c4bb3829a17824844a4581d06230445))
* **terminal:** restore Codex scroll and focus modes; offer a stale terminal host restart ([#129](https://github.com/dacsang97/gorca/issues/129)) ([5d32b38](https://github.com/dacsang97/gorca/commit/5d32b380d2a74a5fb9814b85cd5e4d59f105f140))

## [0.14.4](https://github.com/dacsang97/gorca/compare/v0.14.3...v0.14.4) (2026-12-11)


### Bug Fixes

* **automations:** keep resumed terminals open ([#123](https://github.com/dacsang97/gorca/issues/123)) ([2023c3e](https://github.com/dacsang97/gorca/commit/2023c3e8ea96bd2fb568b28f049bd30af0b1f872))
* **cli:** reject blank Jira, Linear, and emulator selectors ([#120](https://github.com/dacsang97/gorca/issues/120)) ([5f16c26](https://github.com/dacsang97/gorca/commit/5f16c26dffbcbf078ebf65a58a5d871f656e878d))
* **ptyhost:** preserve content below cursor when resize shrinks grid ([#121](https://github.com/dacsang97/gorca/issues/121)) ([2abe21f](https://github.com/dacsang97/gorca/commit/2abe21fe4816d37d0b01615a561bd56a7b1f136e))

## [0.14.3](https://github.com/dacsang97/gorca/compare/v0.14.2...v0.14.3) (2026-12-11)


### Bug Fixes

* **cli:** reject empty terminal text and browser tab index ([#119](https://github.com/dacsang97/gorca/issues/119)) ([e37b32e](https://github.com/dacsang97/gorca/commit/e37b32e1522804566eae1b0181aca1a468553387))
* **pairing:** cap device labels without splitting emoji ([#118](https://github.com/dacsang97/gorca/issues/118)) ([937f4a2](https://github.com/dacsang97/gorca/commit/937f4a27586a7fdbdadf9803721404773b119ea3))
* **terminal:** honor server resize boundaries and dedupe projected tabs ([#117](https://github.com/dacsang97/gorca/issues/117)) ([fd310c9](https://github.com/dacsang97/gorca/commit/fd310c9640510afa9acfacd1410c39ddd1274b40))
* **terminal:** preserve mouse modes in snapshots ([#115](https://github.com/dacsang97/gorca/issues/115)) ([6a8371b](https://github.com/dacsang97/gorca/commit/6a8371b166b43a45d2607dcc5be3f668022d99e2))

## [0.14.2](https://github.com/dacsang97/gorca/compare/v0.14.1...v0.14.2) (2026-12-10)


### Bug Fixes

* **cli:** reject empty automation routing flags on create ([#111](https://github.com/dacsang97/gorca/issues/111)) ([e0e8fe7](https://github.com/dacsang97/gorca/commit/e0e8fe7ae6d6899db90eb1926bdd91574d896349))
* **git:** use literal paths for source-control file actions ([#114](https://github.com/dacsang97/gorca/issues/114)) ([9fe1fc0](https://github.com/dacsang97/gorca/commit/9fe1fc0c31baf324c48a53e00de57e2b4181cd47))
* **terminal:** preserve bracketed paste in snapshots ([#112](https://github.com/dacsang97/gorca/issues/112)) ([e256059](https://github.com/dacsang97/gorca/commit/e25605929e3c691a51e94440b79a61ac22450666))

## [0.14.1](https://github.com/dacsang97/gorca/compare/v0.14.0...v0.14.1) (2026-12-10)


### Bug Fixes

* **agents:** update Antigravity chat titles and preserve hook bindings across restarts ([#109](https://github.com/dacsang97/gorca/issues/109)) ([801ca49](https://github.com/dacsang97/gorca/commit/801ca4931028f59333f8f4eb588a8805a6f0985c))
* **sidebar:** hide worktree removal for unreachable machines ([#107](https://github.com/dacsang97/gorca/issues/107)) ([c0e4b89](https://github.com/dacsang97/gorca/commit/c0e4b89e870f06652e3c4327ff27b2249ad0fc17))
* **terminal:** refit paired splits and suppress duplicate OSC 11 replies ([#110](https://github.com/dacsang97/gorca/issues/110)) ([e9a55d0](https://github.com/dacsang97/gorca/commit/e9a55d0d9c6bd0c3a635a83da4092f8b028e931a))

## [0.14.0](https://github.com/dacsang97/gorca/compare/v0.13.3...v0.14.0) (2026-12-10)


### Features

* **webshell:** consume Orca Web Shell releases from dacsang97/gorca-helpers ([#104](https://github.com/dacsang97/gorca/issues/104)) ([558dac9](https://github.com/dacsang97/gorca/commit/558dac95a656eb9761e16409f099844789020e3f))


### Bug Fixes

* **automations:** report PTY runs by the agent's real final state ([#102](https://github.com/dacsang97/gorca/issues/102)) ([fa3ef4c](https://github.com/dacsang97/gorca/commit/fa3ef4c32e3a168be8c4e624a8f3789cbc680278))
* **cli:** reject invalid browser mouse buttons ([#106](https://github.com/dacsang97/gorca/issues/106)) ([4e77e4d](https://github.com/dacsang97/gorca/commit/4e77e4d9c1aeb67594aac7eb84a0efac3f40737f))
* **files:** increase delete timeout and use os.Root.RemoveAll for large directories ([#105](https://github.com/dacsang97/gorca/issues/105)) ([3c1a040](https://github.com/dacsang97/gorca/commit/3c1a040e10e2a1e35d5f224fbcac718b31ab5b34))

## [0.13.3](https://github.com/dacsang97/gorca/compare/v0.13.2...v0.13.3) (2026-12-10)


### Bug Fixes

* **webshell:** allow Web Shell-only receipts without legacy Rust helpers ([#100](https://github.com/dacsang97/gorca/issues/100)) ([b3b0a79](https://github.com/dacsang97/gorca/commit/b3b0a7993cf406be3f8def791573904a5cd84240))

## [0.13.2](https://github.com/dacsang97/gorca/compare/v0.13.1...v0.13.2) (2026-12-10)


### Bug Fixes

* **release:** pass target platform to verify-packaged-bundle on Linux Windows builds ([#98](https://github.com/dacsang97/gorca/issues/98)) ([8b00cb3](https://github.com/dacsang97/gorca/commit/8b00cb3ecfb9e1313f6551b9fc311a826e47b4c6))

## [0.13.1](https://github.com/dacsang97/gorca/compare/v0.13.0...v0.13.1) (2026-12-10)


### Bug Fixes

* **macos:** remove empty fullscreen toolbar ([#93](https://github.com/dacsang97/gorca/issues/93)) ([44d3be3](https://github.com/dacsang97/gorca/commit/44d3be328581887d52c1ef48d9d70182a448591b))
* **updates:** recognize pending native PTY host and prevent System Status truncation ([#95](https://github.com/dacsang97/gorca/issues/95)) ([8c07323](https://github.com/dacsang97/gorca/commit/8c07323f2ae7ed4f9d40f9b1950fe268acb48396))


### Performance Improvements

* **ci:** split GOMODCACHE from GOCACHE, package Windows on ubuntu-latest, and remove legacy release bridge ([#96](https://github.com/dacsang97/gorca/issues/96)) ([9483957](https://github.com/dacsang97/gorca/commit/9483957921d06eef9afd5c2947be8d967f19213f))

## [0.13.0](https://github.com/dacsang97/gorca/compare/v0.12.0...v0.13.0) (2026-12-10)


### Features

* **runtime,ui:** smooth orcad updates, redesigned updates UI, and pure-Go PTY/watcher backends ([#94](https://github.com/dacsang97/gorca/issues/94)) ([d83e17c](https://github.com/dacsang97/gorca/commit/d83e17c80ac7ad65d79a71d182590860cfbc0784))


### Bug Fixes

* **automations:** round the panel corner without a rail divider ([#90](https://github.com/dacsang97/gorca/issues/90)) ([9012203](https://github.com/dacsang97/gorca/commit/9012203618632e2eda0c11560738973ac39ab610))


### Performance Improvements

* **ui:** optimize per-frame shell/sidebar hot paths and split app_view.go ([#91](https://github.com/dacsang97/gorca/issues/91)) ([5a9dc05](https://github.com/dacsang97/gorca/commit/5a9dc050f2db8740f8be32496af13f09e5ee83fe))

## [0.12.0](https://github.com/dacsang97/gorca/compare/v0.11.1...v0.12.0) (2026-12-10)


### Features

* add scheduled workspace automations and 40px left app rail ([#86](https://github.com/dacsang97/gorca/issues/86)) ([82e2787](https://github.com/dacsang97/gorca/commit/82e2787b1ee7f878739880771d4a077bd8c0e5fe))
* **machines:** rename saved remote machines ([#88](https://github.com/dacsang97/gorca/issues/88)) ([79c9898](https://github.com/dacsang97/gorca/commit/79c98989ec7284be3d649aeffc23245fd4f14fb8))


### Bug Fixes

* **agents:** refresh live terminal status without focus ([#85](https://github.com/dacsang97/gorca/issues/85)) ([5a6cc7d](https://github.com/dacsang97/gorca/commit/5a6cc7d4844561e1767ab3b15a0436526dac58bb))

## [0.11.1](https://github.com/dacsang97/gorca/compare/v0.11.0...v0.11.1) (2026-12-09)


### Bug Fixes

* **orcad:** unblock runtime helper restarts; replace developer MCP with gorca-debug skill ([#84](https://github.com/dacsang97/gorca/issues/84)) ([4a31199](https://github.com/dacsang97/gorca/commit/4a3119927e35e232ee8579e8a9acb9c670e80e26))
* **release:** bind asset name before testing it in the bridge check ([#82](https://github.com/dacsang97/gorca/issues/82)) ([c355652](https://github.com/dacsang97/gorca/commit/c355652ef76b83acd472496ce5592f7d2e5fe14b))

## [0.11.0](https://github.com/dacsang97/gorca/compare/v0.10.0...v0.11.0) (2026-12-09)


### Features

* **release:** serve desktop updates from GitHub Releases instead of R2 ([#81](https://github.com/dacsang97/gorca/issues/81)) ([cb45f17](https://github.com/dacsang97/gorca/commit/cb45f17c2a4fb642fb2f073c7b9264e8ed901e17))
* **ui:** add pane corner quick actions ([#80](https://github.com/dacsang97/gorca/issues/80)) ([80115c9](https://github.com/dacsang97/gorca/commit/80115c98fc1db848079c73d3277b9ae6603d18e7))


### Bug Fixes

* finish worktree removals and send host-only settings to the owner socket ([#79](https://github.com/dacsang97/gorca/issues/79)) ([564682e](https://github.com/dacsang97/gorca/commit/564682e4b86a862d5404664289da24e0d338298b))
* **macosperm:** report the runtime's own grants and keep guide off keyboard focus ([#77](https://github.com/dacsang97/gorca/issues/77)) ([b18b650](https://github.com/dacsang97/gorca/commit/b18b650379ada36051d2469f08eca185c557bd6d))

## [0.10.0](https://github.com/dacsang97/gorca/compare/v0.9.0...v0.10.0) (2026-12-09)


### Features

* open agent file links and view images/Markdown in editor tabs ([#73](https://github.com/dacsang97/gorca/issues/73)) ([e80c673](https://github.com/dacsang97/gorca/commit/e80c673602c3a9b09de4fb1ad240a8e49c4ea646))
* **settings:** Developer Mode with a local MCP debug server ([#75](https://github.com/dacsang97/gorca/issues/75)) ([f9a6bfb](https://github.com/dacsang97/gorca/commit/f9a6bfb916f23dcf7eba18b76ace87dc04934958))


### Bug Fixes

* **agents:** detect Antigravity on the host ([#74](https://github.com/dacsang97/gorca/issues/74)) ([a0c1ada](https://github.com/dacsang97/gorca/commit/a0c1ada56ce55e25a179359ee1a0d4808a7dc237))

## [0.9.0](https://github.com/dacsang97/gorca/compare/v0.8.0...v0.9.0) (2026-12-09)


### Features

* Orchestrator integration and CLI worktree sync ([#72](https://github.com/dacsang97/gorca/issues/72)) ([a778658](https://github.com/dacsang97/gorca/commit/a778658fa1f832983d9bbcdb50b14d55f8ef50b4))
* **sidebar:** rename worktrees and folder workspaces ([#70](https://github.com/dacsang97/gorca/issues/70)) ([a592530](https://github.com/dacsang97/gorca/commit/a5925301297a79185d0433e418db353a69fa6dfc))
* **ui:** show update notices in the bottom right corner ([#69](https://github.com/dacsang97/gorca/issues/69)) ([b4dbb5f](https://github.com/dacsang97/gorca/commit/b4dbb5fcb8097d3c31e4a800177d735399a6a483))


### Bug Fixes

* **orcad:** refuse a Gorca profile as the Orca cutover source ([#67](https://github.com/dacsang97/gorca/issues/67)) ([a5f489a](https://github.com/dacsang97/gorca/commit/a5f489a820b6b85c86c436f60b6e5989a78e66cb))

## [0.8.0](https://github.com/dacsang97/gorca/compare/v0.7.0...v0.8.0) (2026-12-09)


### Features

* **orcad,cli,mobile:** optimize runtime/CLI and add Mobile file & browser screencast parity ([#66](https://github.com/dacsang97/gorca/issues/66)) ([0761fc1](https://github.com/dacsang97/gorca/commit/0761fc1eb06547edd1f1989dc55717dbad6769d4))


### Bug Fixes

* **ptyhost:** reflow primary VT buffer across resize ([#63](https://github.com/dacsang97/gorca/issues/63)) ([2d0c3a8](https://github.com/dacsang97/gorca/commit/2d0c3a84ce15477b82b60907a59e14c704eeb0fc))
* **ui:** keep machine actions and app preferences off the active machine ([#65](https://github.com/dacsang97/gorca/issues/65)) ([f945517](https://github.com/dacsang97/gorca/commit/f94551792b48ff7efdd1dfc2712148dcf8a36e47))

## [0.7.0](https://github.com/dacsang97/gorca/compare/v0.6.0...v0.7.0) (2026-12-08)


### Features

* **workbench:** separate workspace tabs from sidebars ([#58](https://github.com/dacsang97/gorca/issues/58)) ([d9ca262](https://github.com/dacsang97/gorca/commit/d9ca262d1fe5554a0344947c7b84b0ca929dd72c))


### Bug Fixes

* restore terminal line kill and mobile agent launches ([#61](https://github.com/dacsang97/gorca/issues/61)) ([d9466fa](https://github.com/dacsang97/gorca/commit/d9466fa79161889ab2a2d9ea88d598c75382a2c7))
* **terminal:** restore truecolor for agy in GOrca panes ([#62](https://github.com/dacsang97/gorca/issues/62)) ([f3933b9](https://github.com/dacsang97/gorca/commit/f3933b947c0d2b97df68008f3163d5a90aeb3bdf))

## [0.6.0](https://github.com/dacsang97/gorca/compare/v0.5.0...v0.6.0) (2026-12-08)


### Features

* project color & remove menus, Antigravity hooks; fix orcad hang, agent detection and remove-machine dialog ([#54](https://github.com/dacsang97/gorca/issues/54)) ([0b7d832](https://github.com/dacsang97/gorca/commit/0b7d8329bf414d89c28c8a6187d5d060143253d0))


### Bug Fixes

* **terminal:** replay alt-screen snapshots from older PTY hosts without blanking ([#55](https://github.com/dacsang97/gorca/issues/55)) ([672976d](https://github.com/dacsang97/gorca/commit/672976d467ad71b089ea3f5ab74349c66154a7cc))

## [0.5.0](https://github.com/dacsang97/gorca/compare/v0.4.3...v0.5.0) (2026-12-07)


### Features

* **desktop:** add context menus and fix terminal replay ([#51](https://github.com/dacsang97/gorca/issues/51)) ([1f60a90](https://github.com/dacsang97/gorca/commit/1f60a908ceb9c9edc3e90c01cabffa7b3cfe532c))


### Bug Fixes

* **mobile:** harden interrupted terminal input handling ([#53](https://github.com/dacsang97/gorca/issues/53)) ([b46955c](https://github.com/dacsang97/gorca/commit/b46955c998ea6eda3b41cd7288de8cf84961a1f5))

## [0.4.3](https://github.com/dacsang97/gorca/compare/v0.4.2...v0.4.3) (2026-12-07)


### Bug Fixes

* respawn orphaned terminal tabs and keep locally opened file tabs ([#48](https://github.com/dacsang97/gorca/issues/48)) ([e65a967](https://github.com/dacsang97/gorca/commit/e65a9671fe171d47a7129edffbb0ff55bacf41b1))
* **terminal:** open macOS terminals with the account login shell ([#49](https://github.com/dacsang97/gorca/issues/49)) ([b02d1a3](https://github.com/dacsang97/gorca/commit/b02d1a3ed2dda4a9c0ac118d27d5abf8372c1b42))

## [0.4.2](https://github.com/dacsang97/gorca/compare/v0.4.1...v0.4.2) (2026-12-07)


### Bug Fixes

* **settings:** shrink the macOS title bar ([#45](https://github.com/dacsang97/gorca/issues/45)) ([40a9914](https://github.com/dacsang97/gorca/commit/40a9914b1d6caaa3a74c9894deb11010bccd5d26))
* support host Tailscale directly, polish pairing UI, and retire leftover Orca/orcad processes ([#47](https://github.com/dacsang97/gorca/issues/47)) ([9223862](https://github.com/dacsang97/gorca/commit/922386229a9b48b9b07753599205d9419e81df9a))

## [0.4.1](https://github.com/dacsang97/gorca/compare/v0.4.0...v0.4.1) (2026-12-07)


### Bug Fixes

* **ci:** simplify CI and stop timing flakes; idle the terminal output clock ([#42](https://github.com/dacsang97/gorca/issues/42)) ([84e9d32](https://github.com/dacsang97/gorca/commit/84e9d32eec0fe58f8433be0ae389315e5020e8e9))
* stable remote agent titles and mobile multi-host relay ([#44](https://github.com/dacsang97/gorca/issues/44)) ([cc50132](https://github.com/dacsang97/gorca/commit/cc501329fedbada3440f55f2b3d05ede8822d5bd))

## [0.4.0](https://github.com/dacsang97/gorca/compare/v0.3.3...v0.4.0) (2026-12-07)


### Features

* **sidebar:** search projects, spaces and agents with a Rex-style machine filter ([#41](https://github.com/dacsang97/gorca/issues/41)) ([e14d178](https://github.com/dacsang97/gorca/commit/e14d17868e7c412f17424314f6215c6681629082))


### Bug Fixes

* **sidebar:** load agent hook titles on startup and keep sidebar width bounded ([#39](https://github.com/dacsang97/gorca/issues/39)) ([9c4d8fb](https://github.com/dacsang97/gorca/commit/9c4d8fbc92e2527f5e1000be3b98d8359c40ea05))

## [0.3.3](https://github.com/dacsang97/gorca/compare/v0.3.2...v0.3.3) (2026-12-07)


### Bug Fixes

* **orcad:** wait for in-flight requests before refusing an update restart ([#36](https://github.com/dacsang97/gorca/issues/36)) ([0e367a0](https://github.com/dacsang97/gorca/commit/0e367a088f3e2dd0f851bca9faa79dfc157c3efa))
* **sidebar:** active agent state, stable list order, and unread done bells ([#37](https://github.com/dacsang97/gorca/issues/37)) ([00608b2](https://github.com/dacsang97/gorca/commit/00608b2289c5e3b3c50eff554d4667c1342b71e4))

## [0.3.2](https://github.com/dacsang97/gorca/compare/v0.3.1...v0.3.2) (2026-12-07)


### Bug Fixes

* **agents:** live agent list, tab status and spinner-free titles ([#35](https://github.com/dacsang97/gorca/issues/35)) ([040e976](https://github.com/dacsang97/gorca/commit/040e97667ff0f75bca77be67676ddbb468d4a703))
* **mobile:** deliver agent notifications from Gorca ([#33](https://github.com/dacsang97/gorca/issues/33)) ([e7bc99c](https://github.com/dacsang97/gorca/commit/e7bc99c77514476a5dc5deb774e2236569a3ee87))
* stable agent jumps, terminals that survive updates, mobile terminal colors and input ([#32](https://github.com/dacsang97/gorca/issues/32)) ([16145a8](https://github.com/dacsang97/gorca/commit/16145a8a7eee30da8bdd2928de605389f3ca4e9d))

## [0.3.1](https://github.com/dacsang97/gorca/compare/v0.3.0...v0.3.1) (2026-12-06)


### Bug Fixes

* **orcad:** Claude busy-title detection and pen restore in terminal snapshots ([#31](https://github.com/dacsang97/gorca/issues/31)) ([f2042b3](https://github.com/dacsang97/gorca/commit/f2042b34c1bd6aea2c37db02c27eaa9caab4ea23))
* **pairing:** use local Orcad when browsing a remote machine ([#28](https://github.com/dacsang97/gorca/issues/28)) ([d5bb018](https://github.com/dacsang97/gorca/commit/d5bb01899f81d3df143a55e1e4105b0865a72e9e))
* **sidebar:** list running agents above finished ones ([#30](https://github.com/dacsang97/gorca/issues/30)) ([74a6a4c](https://github.com/dacsang97/gorca/commit/74a6a4cdea3a181f43176d24b88de2cb7753984a))

## [0.3.0](https://github.com/dacsang97/gorca/compare/v0.2.1...v0.3.0) (2026-12-06)


### Features

* **onboarding:** take over Orca with its pairings, no import prompt ([#22](https://github.com/dacsang97/gorca/issues/22)) ([4cf895a](https://github.com/dacsang97/gorca/commit/4cf895a53ad3442945371b3753c1d9b8d9d6e996))


### Bug Fixes

* **runtime:** re-pair the desktop when Orcad rejects it after taking over Orca ([#25](https://github.com/dacsang97/gorca/issues/25)) ([e1e469f](https://github.com/dacsang97/gorca/commit/e1e469f8d8d27f527527f9e3532e1de5c7d3ac7f))
* **sidebar:** trailing machine filter check mark; ci: faster cached builds ([#26](https://github.com/dacsang97/gorca/issues/26)) ([8113dc5](https://github.com/dacsang97/gorca/commit/8113dc5b41ca736124c3ee518d8bfc8b35af9127))
* **terminal:** synchronize paired panes and restore native input ([#20](https://github.com/dacsang97/gorca/issues/20)) ([7a222dc](https://github.com/dacsang97/gorca/commit/7a222dc6227301e92f9b463ea51a2c352e0ffb9c))
* **updater:** preserve active agents during desktop updates ([#24](https://github.com/dacsang97/gorca/issues/24)) ([b94950b](https://github.com/dacsang97/gorca/commit/b94950b989f1bec29c60b319726b18a83fc5b78a))


### Performance Improvements

* end-to-end terminal, UI, storage, watcher, RPC, and binary optimizations ([#23](https://github.com/dacsang97/gorca/issues/23)) ([40d34c5](https://github.com/dacsang97/gorca/commit/40d34c5950c959e4fc13d7e0b9957a50de612154))

## [0.2.1](https://github.com/dacsang97/gorca/compare/v0.2.0...v0.2.1) (2026-12-06)


### Bug Fixes

* recover first-run Orca import and expose app updates ([#18](https://github.com/dacsang97/gorca/issues/18)) ([fd290bd](https://github.com/dacsang97/gorca/commit/fd290bdefa82ed5c2541db0e15c1e5fd8354f619))

## [0.2.0](https://github.com/dacsang97/gorca/compare/v0.1.0...v0.2.0) (2026-12-06)


### Features

* add terminal pane view and theme palette ([15b3f0c](https://github.com/dacsang97/gorca/commit/15b3f0cc22b27c20b9e1f0b9c6b4f54ec9fd9e98))
* **agenthooks:** add opt-in managed agent hooks for local CLIs ([#7](https://github.com/dacsang97/gorca/issues/7)) ([5013463](https://github.com/dacsang97/gorca/commit/5013463319bdd0494a62d5b8a87ff3cd37c7f004))
* **gorca:** refine workspace, terminal panes and agent sidebar ([#5](https://github.com/dacsang97/gorca/issues/5)) ([66cd60e](https://github.com/dacsang97/gorca/commit/66cd60e587ffdb94ea2d2f1fd5ada08da848bef4))
* **orcad,orca:** replace Node runtime with pure-Go orcad, CLI, profile cutover, and CI ([#3](https://github.com/dacsang97/gorca/issues/3)) ([f2d4600](https://github.com/dacsang97/gorca/commit/f2d4600efd2a43d028d2024aa4d3f782b7320df9))
* **release:** add signed GOrca desktop updates ([#14](https://github.com/dacsang97/gorca/issues/14)) ([f5dab6b](https://github.com/dacsang97/gorca/commit/f5dab6bfc353fb5a7cd048bda84767263b6a5694))
* **runtime:** embed Tailscale and manage downloadable Orca helpers ([#10](https://github.com/dacsang97/gorca/issues/10)) ([c38d2b8](https://github.com/dacsang97/gorca/commit/c38d2b8169d0573f2e881e5f9f92cf3cda64bf76))
* **settings:** open Settings in a native window ([#4](https://github.com/dacsang97/gorca/issues/4)) ([3b93fe2](https://github.com/dacsang97/gorca/commit/3b93fe227be740d507392dd20dab303828a96e9d))
* synchronize paired workspaces and terminal panes ([#12](https://github.com/dacsang97/gorca/issues/12)) ([401dae2](https://github.com/dacsang97/gorca/commit/401dae2813acf5167367b466352c0d19d6645653))
* **ui,orcarpc:** Herdr-style Sheet-on-Chrome UI and full Orca RPC contract fixes ([#1](https://github.com/dacsang97/gorca/issues/1)) ([515ad04](https://github.com/dacsang97/gorca/commit/515ad047713bf0bf9c3c8e7a368eb81d36b57148))
* **ui:** build GOrca design system and unify surfaces ([#11](https://github.com/dacsang97/gorca/issues/11)) ([6fae839](https://github.com/dacsang97/gorca/commit/6fae83989d534cf117393f530342285764c410e2))


### Bug Fixes

* **agenthooks:** avoid cmd.exe block parenthesis break in Windows fake CLI test ([#8](https://github.com/dacsang97/gorca/issues/8)) ([30c8b28](https://github.com/dacsang97/gorca/commit/30c8b28f65b6bb5f9bac49f9f2a866ef6c210bf1))
* close split tabs and recover detached dev runtimes ([#9](https://github.com/dacsang97/gorca/issues/9)) ([e5583b3](https://github.com/dacsang97/gorca/commit/e5583b3789e6194b08cfe29a48022cbf4c2b515b))
* **deps:** bump golang.org/x/net from 0.62.0 to 0.63.0 ([#15](https://github.com/dacsang97/gorca/issues/15)) ([7782547](https://github.com/dacsang97/gorca/commit/778254705b93edbb2fe8ee1b368cd4111a150647))
* improve Orca remote Markdown and terminal compatibility ([#13](https://github.com/dacsang97/gorca/issues/13)) ([34b10f4](https://github.com/dacsang97/gorca/commit/34b10f45bea568b7b12a8da2ef9e735e2ed8cf30))

# Changelog

## [0.9.0](https://github.com/blairham/plugin-registry/compare/v0.8.0...v0.9.0) (2026-12-29)


### Added

* **index:** -identity sets the identity the current index is verified against ([#60](https://github.com/blairham/plugin-registry/issues/60)) ([b81b027](https://github.com/blairham/plugin-registry/commit/b81b02792d626b64c53f8d31bf08c949a3e0f795))

## [0.8.0](https://github.com/blairham/plugin-registry/compare/v0.7.0...v0.8.0) (2026-12-28)


### Added

* **catalog:** index the stack engine plugins and deprecate kind-compose/source/fragments ([#58](https://github.com/blairham/plugin-registry/issues/58)) ([ba37958](https://github.com/blairham/plugin-registry/commit/ba379585896ac234e9f0a93e0208914c435fd3ce))

## [0.7.0](https://github.com/blairham/plugin-registry/compare/v0.6.1...v0.7.0) (2026-12-28)


### Added

* deprecate the fragment API in favor of stack-fragments ([#53](https://github.com/blairham/plugin-registry/issues/53)) ([c1cd5af](https://github.com/blairham/plugin-registry/commit/c1cd5afd6d83e5d49f737246c15f5172a2e6a9ab)), closes [#52](https://github.com/blairham/plugin-registry/issues/52)

## [0.6.1](https://github.com/blairham/plugin-registry/compare/v0.6.0...v0.6.1) (2026-12-28)


### Fixed

* **release:** sign checksums.txt, and add the standard community files ([#48](https://github.com/blairham/plugin-registry/issues/48)) ([989d268](https://github.com/blairham/plugin-registry/commit/989d26844b9f0a89f8b9169c24ee74b220c8cdc1)), closes [#47](https://github.com/blairham/plugin-registry/issues/47)

## [0.6.0](https://github.com/blairham/plugin-registry/compare/v0.5.0...v0.6.0) (2026-12-28)


### Added

* accept a plugin signed at its module's tag ([#42](https://github.com/blairham/plugin-registry/issues/42)) ([ec7c10b](https://github.com/blairham/plugin-registry/commit/ec7c10ba9e66f14574b944d338ffca6d6c8fa75f))

## [0.5.0](https://github.com/blairham/plugin-registry/compare/v0.4.3...v0.5.0) (2026-12-27)


### Added

* host-neutral plugin addresses and protocol families ([#37](https://github.com/blairham/plugin-registry/issues/37)) ([0efafd4](https://github.com/blairham/plugin-registry/commit/0efafd4eb21cd51cdd86338f3e0fbd231798cf43))
* **launch:** one shared plugin host ([#38](https://github.com/blairham/plugin-registry/issues/38)) ([f4154fc](https://github.com/blairham/plugin-registry/commit/f4154fc1995c38b9e262882375507bd50cb4f60f))
* one plugin store and dev file shared by every host ([#39](https://github.com/blairham/plugin-registry/issues/39)) ([bdaae12](https://github.com/blairham/plugin-registry/commit/bdaae12bf074e21cdd5d7e2ea2a9b2c8669c39b7))

## [0.4.3](https://github.com/blairham/plugin-registry/compare/v0.4.2...v0.4.3) (2026-12-27)


### Fixed

* **source:** send GITHUB_TOKEN only to ghcr.io ([#32](https://github.com/blairham/plugin-registry/issues/32)) ([7d90356](https://github.com/blairham/plugin-registry/commit/7d9035674cf3dcc7d0e0002ddea60522b36b671b))

## [0.4.2](https://github.com/blairham/plugin-registry/compare/v0.4.1...v0.4.2) (2026-12-22)


### Fixed

* **artifact:** tag by pushing the manifest, and retry a registry 404 ([#25](https://github.com/blairham/plugin-registry/issues/25)) ([9ead217](https://github.com/blairham/plugin-registry/commit/9ead217717802279a05815660e9e2b9577487fa5)), closes [#24](https://github.com/blairham/plugin-registry/issues/24)

## [0.4.1](https://github.com/blairham/plugin-registry/compare/v0.4.0...v0.4.1) (2026-12-21)


### Fixed

* **resolve:** a new version from the same workflow is no signer change ([#22](https://github.com/blairham/plugin-registry/issues/22)) ([4d08ad2](https://github.com/blairham/plugin-registry/commit/4d08ad29a8ad53aaa22075fe0bddcf287c8b37ff))

## [0.4.0](https://github.com/blairham/plugin-registry/compare/v0.3.0...v0.4.0) (2026-12-21)


### Added

* a fragment may be signed at its own tag, by publish-fragment.yml ([#19](https://github.com/blairham/plugin-registry/issues/19)) ([d67256d](https://github.com/blairham/plugin-registry/commit/d67256d44cca7ac0a59cb7c310a1e48a9d1d30a5))

## [0.3.0](https://github.com/blairham/plugin-registry/compare/v0.2.0...v0.3.0) (2026-12-20)


### Added

* fragment artifacts, their lock section and transitive resolution ([#14](https://github.com/blairham/plugin-registry/issues/14)) ([ea42750](https://github.com/blairham/plugin-registry/commit/ea42750970a989aaff624d64a8c66a7f6847d576))
* init and update pin a host's fragments ([#17](https://github.com/blairham/plugin-registry/issues/17)) ([7ffe2ea](https://github.com/blairham/plugin-registry/commit/7ffe2ead904154d778d6197505fa2d2b90100563)), closes [#16](https://github.com/blairham/plugin-registry/issues/16)

## [0.2.0](https://github.com/blairham/plugin-registry/compare/v0.1.0...v0.2.0) (2026-12-19)


### Added

* cache prune keeps the blobs a host's records still run ([#12](https://github.com/blairham/plugin-registry/issues/12)) ([b2b704a](https://github.com/blairham/plugin-registry/commit/b2b704af582a1b4802e5419bfe53a49345703ffd))

## [0.1.0](https://github.com/blairham/plugin-registry/compare/v0.0.0...v0.1.0) (2026-12-18)


### ⚠ BREAKING CHANGES

* cache.DefaultDir takes the host's name, and a host's plugins move out of ~/Library/Caches/blairham/plugins (or ~/.cache/blairham/plugins); the old directory is no longer read and can be deleted.

### Added

* keep each host's plugins in its own data directory, by name ([#8](https://github.com/blairham/plugin-registry/issues/8)) ([7d23393](https://github.com/blairham/plugin-registry/commit/7d233935d56f79a0a6b5f0bd5e08b451a5ecec7d))

## 0.0.0 (2026-12-18)


### Added

* release plugin-registry and build the plugin index ([#4](https://github.com/blairham/plugin-registry/issues/4)) ([36f8d1e](https://github.com/blairham/plugin-registry/commit/36f8d1e9cfe3ffc2496659aeeab1b5f5aad8a237))
* resolve, verify, pin and cache plugins from OCI registries ([#2](https://github.com/blairham/plugin-registry/issues/2)) ([21d5d9c](https://github.com/blairham/plugin-registry/commit/21d5d9cba944a650e7b4678cca2bbf3a3ea957f7))

## Changelog

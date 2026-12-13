# Changelog

## [0.2.1](https://github.com/krak3n/foundation/compare/config/yaml/v0.2.0...config/yaml/v0.2.1) (2026-12-13)


### Dependencies

* update foundation to v0.6.0 ([896c429](https://github.com/krak3n/foundation/commit/896c4294a250aab86be860fcee6a277a57559041))

## [0.2.0](https://github.com/krak3n/foundation/compare/config/yaml/v0.1.4...config/yaml/v0.2.0) (2026-12-12)


### ⚠ BREAKING CHANGES

* **yaml:** the yaml FileProvider and DirProvider no longer have RestartSources and RestartAsked. Their RestartTrigger replaces both, and yaml.WithRestartOnChange is new. Existing programs that give config.WithRestartOnChange to yaml.File keep working, because the option is the same one.

### Features

* **yaml:** give the yaml provider a restart trigger ([ecb7d58](https://github.com/krak3n/foundation/commit/ecb7d58445ce81c1df3f72600c31f793179296cf))


### Dependencies

* update foundation to v0.5.0 ([708963c](https://github.com/krak3n/foundation/commit/708963cf4e868987d311149d4ffb286d6972652f))

## [0.1.4](https://github.com/krak3n/foundation/compare/config/yaml/v0.1.3...config/yaml/v0.1.4) (2026-12-11)


### Dependencies

* update foundation to v0.4.0 ([578cd56](https://github.com/krak3n/foundation/commit/578cd56fb5b48ea600489446898d7c873863e5aa))

## [0.1.3](https://github.com/krak3n/foundation/compare/config/yaml/v0.1.2...config/yaml/v0.1.3) (2026-12-09)


### Dependencies

* update foundation to v0.3.0 ([0cba095](https://github.com/krak3n/foundation/commit/0cba095acd8b4264a33fb46c069c6b88248ae9a8))

## [0.1.2](https://github.com/krak3n/foundation/compare/config/yaml/v0.1.1...config/yaml/v0.1.2) (2026-12-05)


### Dependencies

* update foundation to v0.2.0 ([10d267f](https://github.com/krak3n/foundation/commit/10d267feb813baa94b5f9458bdc326036883ffe0))

## [0.1.1](https://github.com/krak3n/foundation/compare/config/yaml/v0.1.0...config/yaml/v0.1.1) (2026-11-24)


### Bug Fixes

* **yaml:** retract v0.1.0, it requires a core that did not exist ([4eae70d](https://github.com/krak3n/foundation/commit/4eae70deabd2b0f84aee46b083f2a8d5498aa611))

## 0.1.0 (2026-11-24)


### Features

* **yaml:** add the YAML provider as its own module ([1663ead](https://github.com/krak3n/foundation/commit/1663eadc14880c4cb5ca03cc99a5d9feb0f77b45))

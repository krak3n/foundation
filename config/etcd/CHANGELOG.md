# Changelog

## [0.4.2](https://github.com/krak3n/foundation/compare/config/etcd/v0.4.1...config/etcd/v0.4.2) (2026-12-13)


### Dependencies

* update foundation to v0.6.0 ([896c429](https://github.com/krak3n/foundation/commit/896c4294a250aab86be860fcee6a277a57559041))

## [0.4.1](https://github.com/krak3n/foundation/compare/config/etcd/v0.4.0...config/etcd/v0.4.1) (2026-12-12)


### Dependencies

* update foundation to v0.5.0 ([708963c](https://github.com/krak3n/foundation/commit/708963cf4e868987d311149d4ffb286d6972652f))

## [0.4.0](https://github.com/krak3n/foundation/compare/config/etcd/v0.3.1...config/etcd/v0.4.0) (2026-12-11)


### ⚠ BREAKING CHANGES

* **etcd:** Provider.Trigger is removed. Ask with WithRestartOnChange and give the provider to Config.Add or Config.Set, or call RestartTrigger with a path and give the result to f.Watch.

### Features

* **etcd:** take away the watch that a program starts by hand ([b70f959](https://github.com/krak3n/foundation/commit/b70f959c6a2ef64ba2a619244143803e730f7099))

## [0.3.1](https://github.com/krak3n/foundation/compare/config/etcd/v0.3.0...config/etcd/v0.3.1) (2026-12-11)


### Dependencies

* update foundation to v0.4.0 ([578cd56](https://github.com/krak3n/foundation/commit/578cd56fb5b48ea600489446898d7c873863e5aa))

## [0.3.0](https://github.com/krak3n/foundation/compare/config/etcd/v0.2.0...config/etcd/v0.3.0) (2026-12-09)


### ⚠ BREAKING CHANGES

* **etcd:** the first argument of New is now the f of the root function. Make the provider in the root function, pass it f, add it with f.Config().Add, drop the deferred Close, and replace a trigger started by hand with WithRestartOnChange.

### Features

* **etcd:** make the provider close itself and restart the program ([f1d8bcb](https://github.com/krak3n/foundation/commit/f1d8bcb5e9fb51969e1d393ef4e564a2f9cc4ea3))


### Dependencies

* update foundation to v0.3.0 ([0cba095](https://github.com/krak3n/foundation/commit/0cba095acd8b4264a33fb46c069c6b88248ae9a8))

## [0.2.0](https://github.com/krak3n/foundation/compare/config/etcd/v0.1.1...config/etcd/v0.2.0) (2026-12-08)


### ⚠ BREAKING CHANGES

* **etcd:** the client is no longer the first argument of New. Replace New(client, prefix) with New(prefix, WithClient(client)), or let the provider make the client and say how with the new options.

### Features

* **etcd:** let dial read its tls and password files ([b6a1194](https://github.com/krak3n/foundation/commit/b6a1194bcb044cd835b92ab8f84b632d07b1d974))
* **etcd:** make the provider build its own client ([d37c317](https://github.com/krak3n/foundation/commit/d37c3171a15e75fee40f7c003bc1d673b674e521))

## [0.1.1](https://github.com/krak3n/foundation/compare/config/etcd/v0.1.0...config/etcd/v0.1.1) (2026-12-05)


### Dependencies

* update foundation to v0.2.0 ([10d267f](https://github.com/krak3n/foundation/commit/10d267feb813baa94b5f9458bdc326036883ffe0))

## 0.1.0 (2026-12-05)


### Features

* **etcd:** add Check, so strict mode finds a misspelt key in etcd ([c4da99a](https://github.com/krak3n/foundation/commit/c4da99aebd0f479999220240e531b39394aa57f7))
* **etcd:** add Dial, a constructor for a client that is safe to use ([4cfc51a](https://github.com/krak3n/foundation/commit/4cfc51af6358e4e4009f86f587cb3acdfded5d8c))
* **etcd:** add Provider.Trigger, a watch that restarts on a change ([4b2256e](https://github.com/krak3n/foundation/commit/4b2256ef6a5948bd2716131a49ffcac3d59abe34))
* **etcd:** add the etcd provider, which reads the remote layer ([768bdf6](https://github.com/krak3n/foundation/commit/768bdf63ec64170037f3df67cc4bd5e7250e2a2a))
* **etcd:** add WithLogger and WithSlogLogger options to Dial ([3c91487](https://github.com/krak3n/foundation/commit/3c91487cba507a42440d51269296404c3cd9f63b))


### Bug Fixes

* **etcd:** check every linked folder and survive a broken log handler ([6089468](https://github.com/krak3n/foundation/commit/6089468bb264c2088daf4fc8f511825ee7f38a66))
* **etcd:** find a restored cluster and come back sooner after an outage ([6b68a94](https://github.com/krak3n/foundation/commit/6b68a944d47a84aef362a9ad8fc89f13f26849cb))
* **etcd:** harden the watch after review ([4b2256e](https://github.com/krak3n/foundation/commit/4b2256ef6a5948bd2716131a49ffcac3d59abe34))
* **etcd:** keep the login and the network path private in Dial ([c44f550](https://github.com/krak3n/foundation/commit/c44f550bf808215bc21572e9b2b50d037016042c))
* **etcd:** refuse a wrapped client and name keys without the prefix ([ee32e37](https://github.com/krak3n/foundation/commit/ee32e372997795d78a73791cbd88b7dd24255267))
* **etcd:** wait at most 10 s before a lost watch is tried again ([993da7e](https://github.com/krak3n/foundation/commit/993da7ea7d8e0dff24c6b411466594016a8ac4b6))

# Changelog

## [0.7.0](https://github.com/krak3n/foundation/compare/v0.6.0...v0.7.0) (2027-01-01)


### ⚠ BREAKING CHANGES

* health.HandlerOptionFunc is removed. No code outside the package could make a useful one; use the options of the package.
* health.Handler panics if an endpoint is given a path that ends in a slash, or has a wildcard, a host, a method or an escape in it. Some of these were accepted before. Use a plain path such as /alive.
* **http:** a probe path with a % in it, from code or from configuration, now stops the HTTP server from starting. Write the path without the escape.

### Features

* let the health server move its endpoints ([855348b](https://github.com/krak3n/foundation/commit/855348b77e6f8aa5528fdfee0b9855c89ced8b5d))
* take away HandlerOptionFunc from health ([e9ca50c](https://github.com/krak3n/foundation/commit/e9ca50c7d6c31e392ec4c9fda862132fbc6bc673))


### Bug Fixes

* **http:** refuse an escape in the probe path ([7cde6fc](https://github.com/krak3n/foundation/commit/7cde6fc9dfbeaecd5ca8ac08149ff3b450a67733))
* log a failing marshaler once, not per request ([98da104](https://github.com/krak3n/foundation/commit/98da10459b61ba74e888025d518d6cee36e28d65))

## [0.6.0](https://github.com/krak3n/foundation/compare/v0.5.0...v0.6.0) (2026-12-12)


### ⚠ BREAKING CHANGES

* **config:** config.Restartable, config.RestartAsker and config.Source are removed. A provider that names them no longer compiles. Move it to a RestartTrigger method that takes the path and returns a watch.Trigger, and upgrade config/yaml to v0.2.0 or later before this release, as earlier versions of that module use the removed types.

### Features

* **config:** take away the older way of asking for a watch ([7c863f8](https://github.com/krak3n/foundation/commit/7c863f8114f80a409fb028d3f9e3033b3f4fd516))

## [0.5.0](https://github.com/krak3n/foundation/compare/v0.4.0...v0.5.0) (2026-12-11)


### ⚠ BREAKING CHANGES

* **config:** the json FileProvider and DirProvider no longer have RestartSources and RestartAsked. Their RestartTrigger replaces both, and json.WithRestartOnChange is new. The log line watching configuration is written once for each source that is watched, with a name attribute, and no longer once with sources and names.

### Features

* **config:** give the json provider a restart trigger ([b1f0956](https://github.com/krak3n/foundation/commit/b1f09569dd8bd4ca39ee2e3f2c2cf9cbeab5e0e8))

## [0.4.0](https://github.com/krak3n/foundation/compare/v0.3.0...v0.4.0) (2026-12-09)


### ⚠ BREAKING CHANGES

* these are removed, and a program that used one no longer builds. Use the Config of the root function instead.
    - F.Load becomes Config.Load, called as f.Config().Load.
    - WithConfigProviders becomes Config.Set.
    - WithStrictConfig becomes Config.Strict.
    - WithStrictIgnore becomes Config.Strict with the patterns. It also turns
      strict mode on, so a program that named patterns without strict mode must
      now choose.
    - WithDocumentConfig, WithRemoteConfig and WithEnvironmentConfig become
      Config.Add.
    - SetDocumentConfig, SetRemoteConfig, SetEnvironmentConfig and
      SetCommandConfig become Config.Set, which keeps the flags of WithArgs on top.
    - WithCommandConfig is removed. The command line is always the flags of
      WithArgs.

### Features

* remove the options that choose configuration in Run ([47ca39f](https://github.com/krak3n/foundation/commit/47ca39ff76b471c5f3392c0e80b4f07363f24ab7))

## [0.3.0](https://github.com/krak3n/foundation/compare/v0.2.0...v0.3.0) (2026-12-08)


### Features

* **config:** let the root function choose its providers ([9af9b7e](https://github.com/krak3n/foundation/commit/9af9b7e35278b2e269e64b92fc7b58c1a79ee914))
* **etcd:** let dial read its tls and password files ([b6a1194](https://github.com/krak3n/foundation/commit/b6a1194bcb044cd835b92ab8f84b632d07b1d974))

## [0.2.0](https://github.com/krak3n/foundation/compare/v0.1.0...v0.2.0) (2026-12-05)


### Features

* **etcd:** add Check, so strict mode finds a misspelt key in etcd ([c4da99a](https://github.com/krak3n/foundation/commit/c4da99aebd0f479999220240e531b39394aa57f7))
* **etcd:** add Dial, a constructor for a client that is safe to use ([4cfc51a](https://github.com/krak3n/foundation/commit/4cfc51af6358e4e4009f86f587cb3acdfded5d8c))
* **etcd:** add Provider.Trigger, a watch that restarts on a change ([4b2256e](https://github.com/krak3n/foundation/commit/4b2256ef6a5948bd2716131a49ffcac3d59abe34))
* **etcd:** add the etcd provider, which reads the remote layer ([768bdf6](https://github.com/krak3n/foundation/commit/768bdf63ec64170037f3df67cc4bd5e7250e2a2a))
* **etcd:** add WithLogger and WithSlogLogger options to Dial ([3c91487](https://github.com/krak3n/foundation/commit/3c91487cba507a42440d51269296404c3cd9f63b))


### Bug Fixes

* **config:** report an unexported embedded field instead of panicking ([5002347](https://github.com/krak3n/foundation/commit/5002347f4aef694db988f7c17132dedd15884cf0))
* **etcd:** check every linked folder and survive a broken log handler ([6089468](https://github.com/krak3n/foundation/commit/6089468bb264c2088daf4fc8f511825ee7f38a66))
* **etcd:** find a restored cluster and come back sooner after an outage ([6b68a94](https://github.com/krak3n/foundation/commit/6b68a944d47a84aef362a9ad8fc89f13f26849cb))
* **etcd:** harden the watch after review ([4b2256e](https://github.com/krak3n/foundation/commit/4b2256ef6a5948bd2716131a49ffcac3d59abe34))
* **etcd:** keep the login and the network path private in Dial ([c44f550](https://github.com/krak3n/foundation/commit/c44f550bf808215bc21572e9b2b50d037016042c))
* **etcd:** refuse a wrapped client and name keys without the prefix ([ee32e37](https://github.com/krak3n/foundation/commit/ee32e372997795d78a73791cbd88b7dd24255267))
* **etcd:** wait at most 10 s before a lost watch is tried again ([993da7e](https://github.com/krak3n/foundation/commit/993da7ea7d8e0dff24c6b411466594016a8ac4b6))

## 0.1.0 (2026-11-24)


### Features

* add the run tree, configuration loading and restart ([ddeac10](https://github.com/krak3n/foundation/commit/ddeac10728ff00e3ef9255d0a6f667e07b346bf8))
* **config:** add the env, json and flags providers ([43483a2](https://github.com/krak3n/foundation/commit/43483a2e434ecf6046d7c08490de372a37841c6e))
* **config:** add the provider contract, field rules and file options ([a6d0dcc](https://github.com/krak3n/foundation/commit/a6d0dccd7d43c7709ab9079162392ca150206da0))
* **http:** add the HTTP and health servers ([3144774](https://github.com/krak3n/foundation/commit/3144774f0a0d3c39f3bcb47e517aa23ffd285121))
* **internal:** add safetext, nilcheck, exit and the config helpers ([218a033](https://github.com/krak3n/foundation/commit/218a0336c6d6effb9234a0ea36c21c75cc53f1e4))
* **interrupt:** handle shutdown and restart signals ([29688f2](https://github.com/krak3n/foundation/commit/29688f222f764fd85a25400483507388a43508b6))
* **watch:** add triggers for files, directories and manual events ([2dfb389](https://github.com/krak3n/foundation/commit/2dfb38980d390269b75b6124a2589b24e16b7b92))

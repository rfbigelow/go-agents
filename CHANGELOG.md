# Changelog

## [0.9.0](https://github.com/rfbigelow/go-agents/compare/v0.8.0...v0.9.0) (2026-12-28)


### ⚠ BREAKING CHANGES

* let tools return images, documents and search results (S2.4, S2.5) ([#43](https://github.com/rfbigelow/go-agents/issues/43))

### Features

* derive tool input schemas from Go structs (S2.4, S2.5) ([#45](https://github.com/rfbigelow/go-agents/issues/45)) ([3f9db92](https://github.com/rfbigelow/go-agents/commit/3f9db9225b14842e4541e19d0f484e5d2d02141d))
* let tools return images, documents and search results (S2.4, S2.5) ([#43](https://github.com/rfbigelow/go-agents/issues/43)) ([50ba87f](https://github.com/rfbigelow/go-agents/commit/50ba87f533128f630328dcaf256f34e9ecd26aae))

## [0.8.0](https://github.com/rfbigelow/go-agents/compare/v0.7.0...v0.8.0) (2026-12-26)


### Features

* continue after a failed run (S2.2, S2.6, S2.15, S2.22) ([#35](https://github.com/rfbigelow/go-agents/issues/35)) ([4179949](https://github.com/rfbigelow/go-agents/commit/4179949aae612efab14710d4762cd7d870f5d849))


### Bug Fixes

* keep refused turns out of history (S2.2, S2.6, S2.11) ([#39](https://github.com/rfbigelow/go-agents/issues/39)) ([66e1926](https://github.com/rfbigelow/go-agents/commit/66e19262ae1e2b52fb9d225ebc93bf874997aa95))
* reject incomplete compaction summaries (S2.19, S2.21) ([#41](https://github.com/rfbigelow/go-agents/issues/41)) ([ee63dce](https://github.com/rfbigelow/go-agents/commit/ee63dceb35bee255e876e2d31c8d6daaba697fb5))
* return the session handle when a sub-agent call fails (S2.11) ([#37](https://github.com/rfbigelow/go-agents/issues/37)) ([2fe8152](https://github.com/rfbigelow/go-agents/commit/2fe81529da7fe4c95942623bc8ca218923ea026b))

## [0.7.0](https://github.com/rfbigelow/go-agents/compare/v0.6.1...v0.7.0) (2026-12-26)


### ⚠ BREAKING CHANGES

* return a result from Run (S2.2, S2.11) ([#32](https://github.com/rfbigelow/go-agents/issues/32))

### Features

* return a result from Run (S2.2, S2.11) ([#32](https://github.com/rfbigelow/go-agents/issues/32)) ([ff51005](https://github.com/rfbigelow/go-agents/commit/ff51005bb3d8fe31b76f980e78eec66243f3d220))

## [0.6.1](https://github.com/rfbigelow/go-agents/compare/v0.6.0...v0.6.1) (2026-12-26)


### Bug Fixes

* don't commit tool calls that were not run (S2.2, S2.6) ([#30](https://github.com/rfbigelow/go-agents/issues/30)) ([0d7bb61](https://github.com/rfbigelow/go-agents/commit/0d7bb615c160c9d6471f6e57825f628fb2ddf2d4))

## [0.6.0](https://github.com/rfbigelow/go-agents/compare/v0.5.0...v0.6.0) (2026-12-25)


### Features

* update Anthropic Go SDK to v2.27.0 (S2.7) ([#20](https://github.com/rfbigelow/go-agents/issues/20)) ([01373ed](https://github.com/rfbigelow/go-agents/commit/01373eded36d5bf8c312c10c8ce4df74d50ea78e))


### Bug Fixes

* remove stale thinking blocks when compacting (S2.18) ([#22](https://github.com/rfbigelow/go-agents/issues/22)) ([3dfb476](https://github.com/rfbigelow/go-agents/commit/3dfb476db6eae14d99fdb5139a0c958f92e2a81d))

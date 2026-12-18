# Changelog

## [0.1.5](https://github.com/grafana/alloy/compare/syntax/v0.1.4...syntax/v0.1.5) (2026-12-18)


### Bug Fixes 🐛

* **stdlib:** Return string from base64_decode ([#6791](https://github.com/grafana/alloy/issues/6791)) ([85c9bcf](https://github.com/grafana/alloy/commit/85c9bcf26a1aae01eec775b3c56bac10cd549553))
* **syntax:** Keep whitespace inside string literals when formatting ([#7947](https://github.com/grafana/alloy/issues/7947)) ([097a554](https://github.com/grafana/alloy/commit/097a55475a022b0a23447e448f4bc916581d5e9f))

## [0.1.4](https://github.com/grafana/alloy/compare/syntax/v0.1.3...syntax/v0.1.4) (2026-12-14)


### Bug Fixes 🐛

* Bump go version to v1.27.5 ([#7929](https://github.com/grafana/alloy/issues/7929)) ([6f4efb5](https://github.com/grafana/alloy/commit/6f4efb5032f33bd70a25f83d713fecf02a6dd627))
* **stdlib:** Fix array.combine_maps passthrough dropping or duplicating items ([#7624](https://github.com/grafana/alloy/issues/7624)) ([6b76a2b](https://github.com/grafana/alloy/commit/6b76a2ba926e4de540b938c044e3ba964849e070))
* **syntax:** Parse number literals with leading 0s as decimals instead of octal ([#7814](https://github.com/grafana/alloy/issues/7814)) ([79dba87](https://github.com/grafana/alloy/commit/79dba87dab12750dbec376b63253b7dfd262de14))

## [0.1.3](https://github.com/grafana/alloy/compare/syntax/v0.1.2...syntax/v0.1.3) (2026-11-12)


### Bug Fixes 🐛

* Update go version to 1.27.3 ([#7469](https://github.com/grafana/alloy/issues/7469)) ([8d0105f](https://github.com/grafana/alloy/commit/8d0105fa06819a84d210c47a1163f4ac6cad5576))

## [0.1.2](https://github.com/grafana/alloy/compare/syntax/v0.1.1...syntax/v0.1.2) (2026-08-21)


### Bug Fixes 🐛

* Bump go version to v1.26.6 ([#6897](https://github.com/grafana/alloy/issues/6897)) ([27b94ac](https://github.com/grafana/alloy/commit/27b94acb3037aa0fb5e53103f45bf859a8e3722f))
* **validation:** Typecheck attribute object ([#6802](https://github.com/grafana/alloy/issues/6802)) ([33d3313](https://github.com/grafana/alloy/commit/33d3313a804f7fc4dc126b6f1f6cdf107114763a))

## [0.1.1](https://github.com/grafana/alloy/compare/syntax/v0.1.0...syntax/v0.1.1) (2026-07-09)


### Bug Fixes 🐛

* **deps:** Update high-confidence go dependencies ([#6558](https://github.com/grafana/alloy/issues/6558)) ([bd61eeb](https://github.com/grafana/alloy/commit/bd61eeb0a38344ab6c2b650e024842e0e5505a82)), closes [#6547](https://github.com/grafana/alloy/issues/6547)
* **deps:** Update some minor go dep versions ([#5896](https://github.com/grafana/alloy/issues/5896)) ([4ddd0ed](https://github.com/grafana/alloy/commit/4ddd0ed7b672515ed2f5b5a502fdce5630617a69))
* **go:** Update go to 1.25.8 ([#5844](https://github.com/grafana/alloy/issues/5844)) ([534e7db](https://github.com/grafana/alloy/commit/534e7db016849392b44be851f23cd74f3ae59dcb))
* **go:** Upgrade to Go 1.25.9 ([#6019](https://github.com/grafana/alloy/issues/6019)) ([d777ed1](https://github.com/grafana/alloy/commit/d777ed157c4d8df15c4298dbc7f7b6ab05a94975))
* **security/UNKNOWN:** Update module golang.org/x/sys to v0.44.0 [SECURITY] ([#6328](https://github.com/grafana/alloy/issues/6328)) ([cba7787](https://github.com/grafana/alloy/commit/cba7787bfae75bc9b9382cca74694cd643e39dbc))
* **syntax:** Avoid append aliasing when collecting squashed fields ([#6278](https://github.com/grafana/alloy/issues/6278)) ([adac006](https://github.com/grafana/alloy/commit/adac0065aba3b60f1999b566e49f9dead8eb9492))
* Update go to v1.26.4 ([#6418](https://github.com/grafana/alloy/issues/6418)) ([51fb7d2](https://github.com/grafana/alloy/commit/51fb7d21eb9c2c328ad60f5ed3aae0c828672cde))
* **validation:** Improve type checking of ast.LiteralExpr ([#5916](https://github.com/grafana/alloy/issues/5916)) ([d0a1177](https://github.com/grafana/alloy/commit/d0a11773cd22ffd32e7c9e06d8f23256c44f0dcf))

# Proposal: Module layout for OCB-able OTel components in the Alloy repo

* Author(s): [Kyle Eckhart](https://github.com/kgeckhart)
* Last updated: 2026-12-17
* Proposal issue: https://github.com/grafana/alloy/issues/8030

## Abstract

OTel components built in the Alloy repo should be usable in anyone's OCB distro, without Alloy's root module or its `replace` directives. This proposal decides where those components live, how they become Go modules, and how they get versioned. Database Observability (db-o11y) is the worked example. The diagrams use a made-up `example` receiver to stand in for any other component.

## Problem

There are two problems to solve:

1. **Repo layout:** where OTel components live and which Go module each belongs to.
2. **Versioning:** which version each module gets and when it's tagged.

### Goals

* A component module doesn't import Alloy's root module or need Alloy's `replace` directives. If a component needs a `replace` of its own, that's on the component, not on Alloy.
* An OCB user adds one of our components with a normal `gomod:` line.
* Adding a component module doesn't add hand-maintained version bumps to the release.

## Repo layout

### Problem

Today a new component goes into the root module, usually under `internal/`. The one OTel component Alloy ships today, `extension/alloyengine`, is also in the root module, but in a folder of its own outside `internal/`.

```mermaid
graph LR
  U[Someone's OCB build] -->|can't import internal/| C[internal/component/...]
  U -->|gomod: github.com/grafana/alloy| R[Alloy root module]
  R --- D[all of Alloy's deps]
  R --- F["Alloy's replace directives"]
  F -. OCB ignores a dependency's replaces .-> X[wrong versions / broken build]
```

An OCB user can't use a component that lives in the root module. Even if it's importable, they pull in all of Alloy's dependencies, and their build ignores the `replace` directives Alloy relies on. Building components that can be easily used by anyone through OCB requires that we break this.

A separate module for each component doesn't come free either. Every module is one more `go.mod` whose versions and `replace` directives have to stay in sync with the rest of the repo, and that cost is why `extension/alloyengine` went back into the root module.

### Option 1: One module per component

OTel components live at `components/<type>/<name>`, each its own module. Code shared between components lives at `internal/lib/<name>`, also its own module.

```mermaid
graph TD
  subgraph m1[module]
    S[components/receiver/example]
  end
  subgraph m2[module]
    P[components/receiver/dbo11ypostgres]
  end
  subgraph m3[module]
    Y[components/receiver/dbo11ymysql]
  end
  subgraph m4[module]
    L[internal/lib/database_observability]
  end
  P --> L
  Y --> L
```

Shared libraries stay private. Any `github.com/grafana/alloy/...` module can import `github.com/grafana/alloy/internal/lib/database_observability`, so the receivers and Alloy's own components can use it, but nobody outside the repo can. Libraries have to sit under the repo-root `internal/`. Go only lets code under an `internal` folder's parent import it, so something like `lib/internal/x` would block both `components/...` and Alloy's own components.

#### Pros and cons

* **Pro:** OCB users get the usual one-line `gomod:`.
* **Pro:** each component's dependencies are as small as they can be.
* **Pro:** no public Go API is promised for shared libraries. Making one public later stays easy.
* **Con:** the most modules. db-o11y alone is 4.
* **Con:** a shared library has to be tagged and released alongside the components that use it, since they require it at a version.

#### Compatibility

Nothing changes for Alloy users. Existing Alloy components stay where they are.

Moving `extension/alloyengine` changes its import path, so OCB builds that use it need to update their `import:` line.

#### Implementation

1. Fix `make generate-otel-collector-distro` so it writes local replaces into `collector/go.mod` before it runs `go mod tidy`. Today the first run after adding a module fails with `unknown revision 000000000000`.
2. Move `extension/alloyengine` to `components/extension/alloyengine`. It stays part of the root module.
3. Move the shared db-o11y code into `internal/lib/database_observability` and make it a module, with a test that it doesn't import the root module.
4. Add the db-o11y receivers under `components/receiver/`. Each is wired in like `syntax`: a root `go.mod` `replace => ./<path>`, and a `builder-config.yaml` `replaces: ../<path>`.
5. Add the release step from the versioning section, and a CI step that runs each module's tests, since the root module's `go test ./...` skips them.

Steps 1, 3 and 4 were tried on [`kgeckhart/dbo11y-layout-poc`](https://github.com/grafana/alloy/tree/kgeckhart/dbo11y-layout-poc), including an OCB build outside the repo.

### Option 2: One module per component family

```mermaid
graph TD
  subgraph m1["module: parent/dbo11y"]
    L[library]
    P[postgresreceiver]
    Y[mysqlreceiver]
    P --> L
    Y --> L
  end
  subgraph m2["module: parent/example"]
    S[examplereceiver]
  end
```

#### Pros and cons

* **Pro:** fewer modules. Module lines follow shared dependencies, and the library versions with its components for free.
* **Con:** OCB users write `gomod` + `import` + `name`, the same cost 6173 accepted for alloyengine.
* **Con:** a user who wants one component still has the whole family's dependencies in their module graph. They only download and compile what they import, but the rest still counts in version selection and can bump a dependency they share.

#### Compatibility

Nothing changes for Alloy users.

#### Implementation

Same steps as Option 1, with one module per family instead of per component.

### Option 3: Separate repo for OTel components

Host the OTel components in their own repo (one module per component or family, like Option 1 or 2) instead of in the Alloy repo.

#### Pros and cons

* **Pro:** publishing works the usual way. No nested modules, and no risk of Alloy's `replace` directives leaking in.
* **Con:** worst for bridged components, the ones Alloy runs natively *and* that ship as OTel components (db-o11y). Every change crosses two repos: a PR there, a release, then a bump here before Alloy sees it.
* **Con:** OTel-first components become a multi-step process too: update and publish there, then bump in Alloy.
* **Con:** another repo to own: CI, releases, CODEOWNERS.

This is only worth it if multi-module publishing can't be made to work in the Alloy repo.

#### Compatibility

Nothing changes for Alloy users. Alloy picks up components through normal dependency bumps.

#### Implementation

Create the repo, its CI and release process, then move the components there.

## Versioning

### Problem

Each component module is released with tags `<path>/vX.Y.Z`. The question is which version it gets and when it's tagged.

Alloy's root module and the OTel Engine reach the component modules through `replace`, so their `require` lines can keep a placeholder version and never need a bump. The one place that does need one is a component module's `require` on another module in the repo, like a receiver requiring `internal/lib/database_observability`. Outside OCB builds ignore `replace`, so that line has to name a real tag.

### Option 1: Same version as Alloy, tagged at every Alloy release

* **Pro:** nothing new to run. The modules ride the release and patch releases Alloy already does, so a component fix ships in an Alloy patch release.
* **Pro:** one version to talk about. A component's version tells you which Alloy it shipped with.
* **Con:** every module gets a new tag every release, even if it didn't change.
* **Con:** a component fix can't go out without an Alloy release.

The in-repo `require` lines get rewritten by a script (or multimod) in the release PR's existing auto-regen step, one line per component module.

This is different from when `extension/alloyengine` was published as its own module ([#5956](https://github.com/grafana/alloy/pull/5956), reverted in [#6268](https://github.com/grafana/alloy/pull/6268)). Its `go.mod` required the root module at the version being released, and release PRs failed the `check-*` workflows until someone ran `make generate-*` on the release branch by hand. Component modules never require the root module, so the lines that get rewritten only point at sibling modules that also sit behind a `replace`.

### Option 2: One shared version of their own, on their own schedule

* **Pro:** component releases are decoupled from Alloy's.
* **Con:** a second release process to run and own.
* **Con:** Alloy and its components have different version numbers, so which component version shipped in which Alloy has to be looked up.

### Option 3: Independent version per module

This is release-please's default, and how `syntax` works today.

* **Pro:** a module only gets a new version when it changes.
* **Con:** the most to manage: a release PR and changelog per module, and the in-repo `require` lines bump at different times.
* **Con:** nothing ties a component's version to the Alloy it shipped with.

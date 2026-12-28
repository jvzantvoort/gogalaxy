# Contributing

Thank you for helping. For anything larger than a small fix, please open an
[issue](https://github.com/jvzantvoort/gogalaxy/issues) first, so that we can agree
on the approach before you spend time on it. Report vulnerabilities in private,
see [SECURITY.md](SECURITY.md).

## Getting started

You need Go 1.26, and [golangci-lint](https://golangci-lint.run) for `make lint`.

```sh
make build lint test     # what CI runs, roughly
make snapshot            # local dry run of a release (all platforms, nothing published)
make docker              # local container image, with podman or docker
```

Start a server with throwaway data:

```sh
./gogalaxy --data-dir /tmp/gogalaxy-test user add admin --superuser --token
./gogalaxy --data-dir /tmp/gogalaxy-test serve
```

## Pull requests

* Add tests for what you change. CI also runs them with the race detector and
  coverage: `go test -race -cover ./...`.
* Describe changes for users in `README.md`.
* Give the PR a [Conventional Commits](https://www.conventionalcommits.org/) title,
  such as `feat: ...` or `fix: ...`. It ends up in the changelog and decides the
  next version.
* By contributing you agree that your work is available under the
  [MIT license](LICENSE).

## Layout

```
cmd/                    cobra commands (serve, user, namespace, collection, role, config)
internal/config         configuration struct, defaults and viper loading
internal/model          domain types
internal/storage        storage interfaces and driver registry
internal/storage/file   file based driver
internal/auth           authenticator interface/registry (token, basic), policy, URL signer
internal/galaxy         client for the Galaxy servers that are mirrored
internal/service        business logic shared by API and CLI
internal/importer       collection and role archive inspection
internal/docs           documentation of modules, plugins and roles in a collection
internal/api            router and web pages; v3 (collections), v1 (roles), ee (execution environment stubs), httpx helpers
```

## Extending

* **Storage**: implement `storage.Store` and call `storage.Register("name", factory)`
  from an `init` function; select it with `storage.driver`. Driver specific
  settings go under `storage.options`.
* **Authentication**: implement `auth.Authenticator` and call
  `auth.Register("name", factory)`; add the name to `auth.backends`. Backend
  settings go under `auth.options.<name>`.
* **Authorization**: implement `auth.Authorizer` and pass it to `service.New`
  instead of the default owner based policy.
* **API**: add a package under `internal/api` and mount it in `api.NewHandler`.

## Storage layout

```
data/users/<username>.json
data/tokens/<sha256 of token>.json
data/namespaces/<name>.json
data/repositories/<repo>/<namespace>/<name>/collection.json
data/repositories/<repo>/<namespace>/<name>/versions/<version>.json
data/repositories/.generation          (token that changes on every collection write)
data/roles/<namespace>/<name>.json
data/roles/.index/<id>                 (role ID -> namespace/name, rebuilt on demand)
data/tasks/<id>.json                   (import records, removed after 30 days)
data/mirrors/{collection,role}/<namespace>.<name>.json
data/artifacts/{collections,roles}/<file>.tar.gz
data/backups/                          (backups and their schedule, unless backup.path is set)
```

Writes are atomic (temporary file + rename), so reads take no lock; writes
are serialised, also between the server and commands that run at the same time.
Download counts are buffered in memory and written every 10 seconds and on
shutdown.

`serve` keeps an in-memory index of collections (`storage.index`, on by
default) for browsing, search and version lookups. Every collection write,
from the server or a CLI command, changes `repositories/.generation`, and the
index rebuilds the affected repository on the next request, so changes are
visible immediately.

## Merging and releases

Squash a PR with one change. Merge a PR with several `feat:` or
`fix:` commits with a merge commit, and give it a `chore:` title: release-please
reads both the commits and the title, and would list the change twice.

GitHub Actions:

* **CI** (`.github/workflows/ci.yml`, every push and PR): `go mod tidy` check,
  golangci-lint, race tests with coverage on the go.mod and stable Go
  versions, and a GoReleaser snapshot build of all binaries and the container
  image. The RPMs are installed on Rocky Linux 10, on x86_64 and ARM. PR
  titles must follow [Conventional Commits](https://www.conventionalcommits.org/).
* **Security** (`.github/workflows/security.yml`, every push to `main`, every
  PR and weekly): govulncheck on the source and a Grype scan of the container
  image, which fails on high or critical vulnerabilities that have a fix. The
  weekly run also scans the published `latest` image; if only that scan fails,
  a new release is needed.
* **Release** (`.github/workflows/release.yml`): versions come from the
  commit messages on `main`. release-please keeps a release PR open with the
  next version and `CHANGELOG.md` (`fix:` → patch, `feat:` → minor while
  below 1.0, `feat!:` / `BREAKING CHANGE:` → major). Merging it tags
  `vX.Y.Z` and creates the GitHub release; GoReleaser then attaches archives
  for Linux, macOS, Windows and FreeBSD (amd64/arm64), checksums and SBOMs,
  and pushes `ghcr.io/jvzantvoort/gogalaxy:{X.Y.Z,X.Y,latest}`.
  Pushing a `v*` tag by hand also produces a release.
* **Signed RPMs**: packages are signed when the repository has the secret
  `RPM_SIGNING_KEY`, an armored GPG private key, and `RPM_SIGNING_PASSPHRASE` if
  the key has one. Without them the packages are not signed.
* **Dependabot** keeps Go modules, actions and the base image current.

Releases are built, and scanned by govulncheck, with the Go version of the
`toolchain` line in `go.mod`. When the scan reports standard library
vulnerabilities, update it: `go get toolchain@go1.x.y`.

<img src="internal/api/assets/galaxy-favicon.png" alt="" width="160" align="right">

# gogalaxy

A single binary Ansible Galaxy server. It speaks the galaxy_ng API, so
`ansible-galaxy collection publish/install/download` and
`ansible-galaxy role install/info/search/delete` work against it unchanged.
Everything is stored as plain files; there is no database and no Pulp.

Execution environments are not hosted: their API listings are empty and every
other EE request (including the `/v2/` container registry API) answers that
no execution environments are available.

## Quick start

Choose one:

* **RHEL 10 / Rocky Linux 10**: install the RPM, see
  [Running as a service](#running-as-a-service).
* **Podman**: see [Running in a container](#running-in-a-container).
* **Anything else** (Linux, macOS, Windows, FreeBSD): unpack the archive for your
  system from the [latest release](https://github.com/jvzantvoort/gogalaxy/releases/latest)
  and run in that directory:

```sh
./gogalaxy setup                                 # asks for an admin password
./gogalaxy serve                                 # listens on :8000
```

`setup` creates a configuration file and an administrator, and prints the
`ansible.cfg` for clients, with a token. It never changes an existing
configuration or administrator. Run by a normal user it creates
`~/.config/gogalaxy/gogalaxy.yaml` (elsewhere on macOS and Windows) and keeps the
data in `~/.local/share/gogalaxy`; see `gogalaxy setup --help` to change that.

To build from source, run `make build` (needs Go 1.26).

Add other users and their namespaces:

```sh
gogalaxy user add alice --token                # prints an API token
gogalaxy namespace create my_ns --owner alice
```

Client configuration (`ansible.cfg`):

```ini
[galaxy]
server_list = gogalaxy

[galaxy_server.gogalaxy]
url = http://localhost:8000/api/galaxy/
token = <token>
```

`url = http://localhost:8000/` works too. A repository can be targeted with
`url = http://localhost:8000/api/galaxy/content/<repository>/`.

### Tokens

A user can have several tokens, for example one per computer, so that one can
be replaced or revoked without disturbing the others:

```sh
gogalaxy user token alice --name laptop            # prints the token once
gogalaxy user token alice --list
gogalaxy user token alice --revoke --name laptop   # or --all
```

Creating a token replaces the one with the same name. Without `--name` that is
the token named `default`, which `user add --token` creates too. Users with a
password can do the same over HTTP:

```sh
curl -X POST -u alice:pw 'http://localhost:8000/api/galaxy/v3/auth/token/?name=laptop'
```

`GET` lists the names, and `DELETE` with a `name` revokes a token.

## Web pages

Open `/browse/` on the server to search the collections and roles, and to see
their versions and how to install them. The pages are read-only. They only exist
while `auth.anonymous_read` is on, because they have no login.

For every version of a collection they also show the readme and the
documentation of its modules, other plugins and roles, like `ansible-doc` does.
It is read from the archive when somebody opens the page; nothing in the
collection is executed. Options that are described in another collection or in
ansible-core are not shown, and the page then says so.

## Commands

| Command | Purpose |
|---|---|
| `setup` | create the configuration file and the first administrator |
| `serve` | run the API server |
| `status` | show whether the server, mirrors and backups work, and what is stored |
| `user add/list/set/passwd/token/delete` | manage accounts and API tokens |
| `namespace create/list/add-owner/remove-owner/delete` | manage namespaces and their owners |
| `collection import/list/delete/deprecate` | manage collections without going through the API |
| `role import/list/delete` | manage roles; `role import` accepts an archive or a role directory |
| `mirror collection/role/requirements/list/sync/remove` | mirror content from another Galaxy server |
| `maintenance backup/list/schedule/restore/check` | create, schedule and restore backups, check the data |
| `config show` | print the effective configuration |
| `version` | print version, storage drivers and auth backends |

Management commands work directly on the storage directory and can run while
the server is up.

## Configuration

See [`gogalaxy.example.yaml`](gogalaxy.example.yaml). Values come from flags,
then `GOGALAXY_*` environment variables (`storage.path` →
`GOGALAXY_STORAGE_PATH`), then the configuration file, then defaults.

`storage.path` has no default, so that a command started in the wrong place
does not begin with empty data. Without it, `./data` is still used if it holds
data of version 0.4 or older.

## Mirroring

Keep selected collections and roles up to date with galaxy.ansible.com, or
with any other server that speaks the Galaxy API:

```sh
gogalaxy mirror collection netbox.netbox --with-dependencies
gogalaxy mirror collection ansible.utils --interval 1d --versions 5
gogalaxy mirror role geerlingguy.docker --source https://galaxy.example.com
gogalaxy mirror requirements requirements.yml --with-dependencies
gogalaxy mirror list
gogalaxy mirror sync                       # check everything now
gogalaxy mirror remove collection netbox.netbox
```

`mirror collection` and `mirror role` import the latest versions right away;
after that `gogalaxy serve` checks the source every week and imports new
versions. Repeat the command with other flags to change a mirror. The defaults
(source, interval and the last 3 versions) are set in the `mirror` section of
the configuration.

* `mirror requirements` adds a mirror for every collection and role in the file.
  Entries with a version (range) follow the highest version in that range, others
  the latest versions. Existing mirrors are extended, never reduced: to forget a
  range, remove the mirror and add it again. Git repositories, URLs and files
  are skipped.
* Pre-releases are only mirrored when there are no stable versions.
* Versions are never removed, neither when they drop out of the last 3 nor by
  `mirror remove`. Use `collection delete` or `role delete`.
* A failed check is retried after an hour; `mirror list` shows the error.
* `--with-dependencies` also mirrors what the content depends on, and the
  dependencies of that, from the same source. For collections that is, for each
  mirrored version, the highest version of every dependency that is allowed;
  for roles the version that is asked for or else the latest. Dependencies are
  looked up again at every check. Roles at a Git URL are skipped.
* The source is accessed without credentials. The proxy environment variables
  (`HTTPS_PROXY`, `NO_PROXY`) are honoured. Roles on galaxy.ansible.com are
  downloaded from github.com.
* Checksums of collections are verified. The roles API does not provide any.

## Backups

```sh
gogalaxy maintenance backup                          # the server can keep running
gogalaxy maintenance backup --output /mnt/nas/galaxy.tar.gz
gogalaxy maintenance schedule --interval 1d --keep 7
gogalaxy maintenance schedule                        # show the schedule and last result
gogalaxy maintenance schedule --disable
gogalaxy maintenance list
```

Scheduled backups are made by `gogalaxy serve`, the first one right away. Only
the newest `--keep` scheduled backups are kept; backups made by hand are never
removed. A failed backup is retried after an hour.

A backup holds everything in the storage directory (users, tokens, namespaces,
collections, roles, mirrors), but **not the configuration file**. It contains
password and token hashes, so keep it private.

Backups go to the `backups` directory in `storage.path` unless `backup.path` is
set. That does not protect against losing the disk: set `backup.path` to
another disk or copy the files elsewhere. The systemd unit can only write to
`/var/lib/gogalaxy`; for another directory, owned by `gogalaxy`, run
`sudo systemctl edit gogalaxy` and add:

```ini
[Service]
ReadWritePaths=/srv/gogalaxy-backups
```

To restore, stop the server first. The backup is verified before anything is
replaced, and the current data is saved as a `pre-restore` backup, which you
can restore to undo it. This needs free space for both.

```sh
cd /
sudo systemctl stop gogalaxy
sudo -u gogalaxy gogalaxy maintenance restore gogalaxy-20260101T020000Z-scheduled.tar.gz
sudo systemctl start gogalaxy
```

All data, including users and tokens, goes back to the time of the backup.

`gogalaxy maintenance check` looks for users, namespaces and roles that share
an ID, which versions up to 0.4.0 could cause when commands ran while the
server was writing. The server repairs this at startup; `check --repair` does
it by hand.

## Running in a container

With `podman-compose` (in EPEL):

```sh
curl -LO https://raw.githubusercontent.com/jvzantvoort/gogalaxy/main/compose.yaml
podman-compose up -d
podman-compose exec gogalaxy gogalaxy setup      # first administrator
```

Or with Podman alone:

```sh
podman run -d --name gogalaxy -p 8000:8000 -v gogalaxy-data:/data ghcr.io/jvzantvoort/gogalaxy
podman exec -it gogalaxy gogalaxy setup
```

The data is in the volume and stays there when the container is replaced, for
example to upgrade with `podman-compose pull && podman-compose up -d`. Settings
are environment variables, see [Configuration](#configuration). Run other
commands in the same way as `setup`.

[Backups](#backups) are made in the volume. Copy them to the current directory,
and restore one while the server is stopped:

```sh
podman-compose exec gogalaxy gogalaxy maintenance backup
podman-compose exec -T gogalaxy tar -C /data -cf - backups | tar -xf -

podman-compose stop
podman-compose run --rm gogalaxy maintenance restore <name>
podman-compose start
```

## Running as a service

### RPM

For RHEL 10 / Rocky Linux 10. Take the version from the
[latest release](https://github.com/jvzantvoort/gogalaxy/releases/latest); on
ARM, replace `x86_64` by `aarch64`:

```sh
VERSION=0.5.0
sudo dnf install https://github.com/jvzantvoort/gogalaxy/releases/download/v$VERSION/gogalaxy-$VERSION-1.x86_64.rpm
cd / && sudo -u gogalaxy gogalaxy setup   # first administrator
sudo systemctl enable --now gogalaxy      # start now and at every boot
```

Install a newer version in the same way; a running service is restarted and
your changes to the configuration are kept. Removing the package leaves the data.
`checksums.txt` in the release has the checksums of the packages.

### Installation script

For other systemd distributions. From a source checkout:

```sh
make build
sudo make install-service
cd / && sudo -u gogalaxy /usr/local/bin/gogalaxy setup   # first administrator
sudo systemctl enable --now gogalaxy
```

From an unpacked Linux release archive, run `sudo ./packaging/systemd/install.sh`
instead of the two `make` commands. Repeat the installation to upgrade; a
running service is restarted and the configuration is left alone.

To change to the RPM, install it and then remove the files of the script, which
would otherwise be used instead of the package. Configuration and data stay in
place:

```sh
sudo rm /etc/systemd/system/gogalaxy.service /usr/local/bin/gogalaxy /etc/sysusers.d/gogalaxy.conf
sudo systemctl daemon-reload && sudo systemctl restart gogalaxy
```

### Files and management

Both create a `gogalaxy` system user and install:

| Path | Purpose |
|---|---|
| `/usr/bin/gogalaxy` (RPM), `/usr/local/bin/gogalaxy` (script) | binary |
| `/etc/gogalaxy/gogalaxy.yaml` | configuration; restart the service after changes |
| `/var/lib/gogalaxy` | data |
| `/usr/lib/systemd/system/gogalaxy.service` (RPM), `/etc/systemd/system/gogalaxy.service` (script) | unit |

Run management commands as the `gogalaxy` user. They refuse to run as root, as
the service could not read files created by root:

```sh
cd /
sudo -u gogalaxy gogalaxy user add alice --token   # script: /usr/local/bin/gogalaxy
```

Check that everything works; the command fails when there is a problem, so it
suits monitoring too (with `--json` if you like):

```sh
sudo -u gogalaxy gogalaxy status
```

Open the firewall and follow the log:

```sh
sudo firewall-cmd --permanent --add-port=8000/tcp && sudo firewall-cmd --reload
journalctl -u gogalaxy -f
```

The service has no privileges to listen on ports below 1024. To use e.g.
`:443`, run `sudo systemctl edit gogalaxy`, add the following and restart:

```ini
[Service]
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
AmbientCapabilities=CAP_NET_BIND_SERVICE
```

The unit cannot see `/home`, so keep TLS certificates and keys elsewhere, readable
by the `gogalaxy` group (for example in `/etc/gogalaxy`).

## Permissions

* Superusers may do anything.
* Namespace owners may publish, deprecate and delete content in their namespace.
* Reading is anonymous unless `auth.anonymous_read` is `false`. ansible-galaxy
  downloads roles without credentials, so role `download_url`s are then signed
  and expire after 10 minutes (set `server.secret_key` so they survive restarts).
* Usernames, including namespace owners, are only shown to users who are logged in.
* With `content.auto_create_namespaces` any authenticated user may create a
  namespace by uploading to it.

### Failed logins

After 5 wrong passwords for a user, or 20 for different users, from one
address, the server refuses further passwords from there with status 429. The
wait starts at one second and doubles up to 5 minutes. API tokens keep working,
and so do logins from other addresses. The log shows `too many failed logins`
with the address. The counters are reset by a restart.

Behind a reverse proxy all clients seem to have the address of the proxy. List
it in `server.trusted_proxies`, so that one client cannot block the others,
and let the proxy set `X-Forwarded-For`.

## Roles

galaxy_ng imports roles from GitHub. gogalaxy instead stores uploaded archives:

```sh
./gogalaxy role import ./my_role --namespace my_ns --name my_role --version 1.0.0
# or over HTTP
curl -H "Authorization: Token $TOKEN" -F file=@my_role-1.0.0.tar.gz \
     -F namespace=my_ns -F name=my_role -F version=1.0.0 \
     http://localhost:8000/api/galaxy/v1/imports/
```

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

### Extending

* **Storage**: implement `storage.Store` and call `storage.Register("name", factory)`
  from an `init` function; select it with `storage.driver`. Driver specific
  settings go under `storage.options`.
* **Authentication**: implement `auth.Authenticator` and call
  `auth.Register("name", factory)`; add the name to `auth.backends`. Backend
  settings go under `auth.options.<name>`.
* **Authorization**: implement `auth.Authorizer` and pass it to `service.New`
  instead of the default owner based policy.
* **API**: add a package under `internal/api` and mount it in `api.NewHandler`.

## Development and releases

```sh
make build lint test     # what CI runs, roughly
make snapshot            # local dry run of a release (all platforms, nothing published)
make docker              # local container image, with podman or docker
```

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
* **Merging**: squash a PR with one change. Merge a PR with several `feat:` or
  `fix:` commits with a merge commit, and give it a `chore:` title: release-please
  reads both the commits and the title, and would list the change twice.
* **Signed RPMs**: packages are signed when the repository has the secret
  `RPM_SIGNING_KEY`, an armored GPG private key, and `RPM_SIGNING_PASSPHRASE` if
  the key has one. Without them the packages are not signed.
* **Dependabot** keeps Go modules, actions and the base image current.

Releases are built, and scanned by govulncheck, with the Go version of the
`toolchain` line in `go.mod`. When the scan reports standard library
vulnerabilities, update it: `go get toolchain@go1.x.y`.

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
visible immediately. If you modify the data directory by other means (such as
rsync), restart the server. Running two servers on
the same directory at once is not supported.

## License

[MIT](LICENSE)

The images in `internal/api/assets` show a character based on the
[Go gopher](https://go.dev/blog/gopher), designed by Renee French and licensed
under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/).

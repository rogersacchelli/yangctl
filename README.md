# yangctl

A read-only, schema-driven NETCONF explorer. It learns the YANG schema from the
device (standard or vendor modules) and caches it for offline browsing and completion.

Status: 0.0.1 in progress. `schema sync|list|tree|find` are implemented.

## Build

```sh
CGO_ENABLED=0 go build -o bin/yangctl .
go test ./...
```

## Configure

`~/.yangctl/config`:

```yaml
default-profile: fx
profiles:
  fx:
    host: 192.0.2.10
    port: 830          # default
    username: admin
    # key-file: ~/.ssh/id_ed25519
    # models: ~/yang/fx   # fallback for devices without <get-schema>
  dev:
    host: 127.0.0.1
    username: netconf
```

`~/.yangctl/credentials` (mode 0600):

```yaml
fx:
  password: secret
dev:
  password: netconf
```

Precedence: flags > `YANGCTL_*` env (`YANGCTL_PROFILE`, `YANGCTL_HOST`, `YANGCTL_PORT`,
`YANGCTL_USERNAME`, `YANGCTL_PASSWORD`, `YANGCTL_KEY_FILE`, `YANGCTL_MODELS`,
`YANGCTL_TIMEOUT`) > `./.env` > the files above. `YANGCTL_HOME` moves `~/.yangctl`.

If there is no password or key, yangctl asks for a password on the terminal.
Host keys are trusted on first use and pinned in `~/.yangctl/known_hosts`.

## schema sync

```sh
yangctl -p fx schema sync            # yang-library → get-schema → cache → index
yangctl -p fx schema sync --force    # re-download everything, rebuild the index
yangctl -p fx schema sync --models ./yang   # use local files where get-schema is missing/fails
```

1. Reads the module list from `ietf-yang-library` (RFC 8525), then legacy
   `modules-state` (RFC 7895), then the hello (YANG 1.0 modules only).
2. Downloads each module and submodule with `<get-schema>` into the shared store
   `~/.yangctl/cache/modules/name@revision.yang` (`name@<sha256>` without a revision).
   Anything already in the store is not fetched again. Imports and includes the
   device didn't list are fetched too.
3. Writes `~/.yangctl/cache/profiles/<profile>/manifest.json` and builds `index.gob`:
   the data tree with augments and deviations applied, `deviate not-supported`
   nodes removed, and choice/case flattened into prefix-free paths. The index is
   rebuilt only when the module set changes.

## Browsing the schema (offline)

These read the cache from the last sync and never contact the device.

```sh
yangctl schema list                    # modules: revision, implement/import, deviated by
yangctl schema list hardware --deviated
yangctl schema tree -d 1               # top-level nodes, grouped by module
yangctl schema tree /hardware-state/component --state
yangctl schema find serial             # paths whose node name contains "serial"
yangctl schema find 'oper-stat*' --state
yangctl schema find '/interfaces-state/*/oper-status'
```

The tree is pyang style: `rw`/`ro` for config/state, `*` lists and leaf-lists
(with `[keys]`), `!` presence containers, and `prefix:name` for nodes added by
another module's augment. Paths are prefix-free (`/hardware/component[name=X]`);
use `module:name` to pick between same-named nodes. `-o json` on all three.

Shell completion of paths comes from the same cache:
`source <(yangctl completion bash)` (or zsh/fish).

## Dev target

```sh
docker run -d --name netopeer2 -p 830:830 sysrepo/sysrepo-netopeer2   # user/pass netconf/netconf
```

## Layout

```
cmd/                 Cobra commands
internal/config      profile resolution (Viper)
internal/nc          NETCONF-over-SSH client (nemith.io/netconf)
internal/yanglib     yang-library / modules-state / hello parsing
internal/store       module store, manifest, cache paths
internal/schema      goyang → schema index (gob)
internal/schemasync  the sync pipeline
```

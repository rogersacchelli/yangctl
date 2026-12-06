# yangctl

A read-only, schema-driven NETCONF explorer. It learns the YANG schema from the
device (standard or vendor modules) and caches it for offline browsing and completion.

Status: 0.0.1 in progress. `schema sync|list|tree|find`, `get` and `get-config` are implemented.

## Build

```sh
CGO_ENABLED=0 go build -o bin/yangctl .
go test ./...
```

## Devices and credentials

Every command starts with the device: `yangctl <device> <command> ...`

`<device>` is a profile in `~/.yangctl/config` or an entry in
`~/.yangctl/credentials`. If it is in neither, it is the endpoint itself
(`host` or `host:port`) and `--username` plus `--password` (or `--key-file`)
are required. A device without a username or password is an error; yangctl
never prompts.

`~/.yangctl/config`:

```yaml
profiles:
  fx:
    host: 192.0.2.10
    port: 832          # default 830
    username: admin
    # key-file: ~/.ssh/id_ed25519
    # models: ~/yang/fx   # fallback for devices without <get-schema>
```

`~/.yangctl/credentials` (mode 0600), keyed by device name, which may be an IP:

```yaml
fx:
  password: secret
"192.0.2.20":
  username: ops
  password: secret
```

```sh
yangctl fx schema sync
yangctl 192.0.2.20 get /interfaces-state/interface
yangctl 192.0.2.30:830 --username admin --password '...' schema sync   # ad hoc
```

Precedence: flags > `YANGCTL_*` env (`YANGCTL_USERNAME`, `YANGCTL_PASSWORD`,
`YANGCTL_PORT`, `YANGCTL_KEY_FILE`, `YANGCTL_MODELS`, `YANGCTL_TIMEOUT`) >
`./.env` > the files above. `--password` is visible in shell history and `ps`;
prefer the credentials file or `YANGCTL_PASSWORD`. `YANGCTL_HOME` moves
`~/.yangctl`. The schema cache is per device name.

Host keys are trusted on first use and pinned in `~/.yangctl/known_hosts`.

## schema sync

```sh
yangctl fx schema sync            # yang-library → get-schema → cache → index
yangctl fx schema sync --force    # re-download everything, rebuild the index
yangctl fx schema sync --models ./yang   # use local files where get-schema is missing/fails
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
yangctl fx schema list                    # modules: revision, implement/import, deviated by
yangctl fx schema list hardware --deviated
yangctl fx schema tree -d 1               # top-level nodes, grouped by module
yangctl fx schema tree /hardware-state/component --state
yangctl fx schema find serial             # paths whose node name contains "serial"
yangctl fx schema find 'oper-stat*' --state
yangctl fx schema find '/interfaces-state/*/oper-status'
```

The tree is pyang style: `rw`/`ro` for config/state, `*` lists and leaf-lists
(with `[keys]`), `!` presence containers, and `prefix:name` for nodes added by
another module's augment. Paths are prefix-free (`/hardware/component[name=X]`);
use `module:name` to pick between same-named nodes. `-o json` on all three.

Shell completion of devices (from the config files) and paths (from the cache):
`source <(yangctl completion bash)` (or zsh/fish).

## Reading data

```sh
yangctl fx get /hardware-state/component                       # list → table
yangctl fx get /hardware-state/component \
    -c name,class,parent,model-name,serial-num,state/oper-state \
    --where 'parent=Slot-*' --where state/oper-state=enabled  # active boards
yangctl fx get '/hardware-state/component[name=Board-LT2]'     # one entry → tree
yangctl fx get '/hardware-state/component[class=nokia-hwi:lt]' # server-side content match
yangctl fx get-config /hardware/component -c name,class,parent
```

`get` uses `<get-data>` on `ds:operational` when the device has
`ietf-netconf-nmda`, else `<get>`; legacy `*-state` trees always use `<get>`
(`--rpc` overrides). `-o tree|table|json|xml`, `--with-defaults report-all`,
`--show-rpc` to see the exchange. `--where` filters list entries client-side
(glob; `class=lt` also matches `nokia-hwi:lt`).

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

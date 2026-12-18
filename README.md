# yangctl

A read-only, schema-driven NETCONF explorer. It learns the YANG schema from the
device (standard or vendor modules) and caches it for offline browsing and completion.

Release 0.1.1: `configure`, `schema sync|list|tree|find`, `get`, `get-config`
and the interactive `shell`.
Read only: yangctl never edits configuration.

<p align="center">
  <img src="docs/images/shell.png" width="760" alt="yangctl shell: cd into the interface list, a filtered table of the interfaces that are up, then one entry's counters as JSON">
</p>

The screenshots come from a lab router running OpenConfig models, with its
address replaced by `192.0.2.10`.

## Install

Linux and macOS (amd64/arm64), like helm's installer:

```sh
curl -fsSL https://raw.githubusercontent.com/rogersacchelli/yangctl/main/scripts/install.sh | bash
```

It downloads the latest release for your OS and CPU, checks it against the
release's `checksums.txt` and installs `yangctl` in `/usr/local/bin` (with
sudo only if needed). Options, after `bash -s --`:

```sh
… | bash -s -- --version v0.0.3              # a given release
… | bash -s -- --install-dir ~/.local/bin    # no sudo
… | bash -s -- --help
```

While the repository is private, the script and the releases need GitHub
access: log in with `gh auth login` (the script uses gh when it is logged in),
or set `GITHUB_TOKEN` to a token with read access to the repository.

```sh
gh api 'repos/rogersacchelli/yangctl/contents/scripts/install.sh' -H 'Accept: application/vnd.github.raw' | bash
```

Windows: download the `.zip` from the
[releases](https://github.com/rogersacchelli/yangctl/releases).

From source:

```sh
go install github.com/rogersacchelli/yangctl@latest
# or from a checkout:
CGO_ENABLED=0 go build -o bin/yangctl .
go test ./...
```

Release archives for Linux, macOS and Windows (amd64/arm64) are built with
GoReleaser (`goreleaser release --snapshot --clean` locally).

## Quick start

```sh
yangctl configure olt1          # asks for host, port, username, password
yangctl schema sync olt1        # learn the device's schema
yangctl get olt1 /hardware-state/component name class state/oper-state
```

## Devices and credentials

The device is the first argument after the command: `yangctl <command> <device> ...`

`<device>` is a profile in `~/.yangctl/config` or an entry in
`~/.yangctl/credentials`. If it is in neither, it is the endpoint itself
(`host` or `host:port`) and `--username` plus `--password` (or `--key-file`)
are required. A device without a username or password is an error; only
`configure` prompts.

`yangctl configure <device>` creates or edits a device: on a terminal it asks
for each value (Enter keeps the current one, the password is not echoed);
flags (`--host`, `--port`, `--username`, `--password`, `--key-file`,
`--models`) skip the questions, for scripts. It keeps other devices and
comments in both files. `yangctl configure list` shows every device as
yangctl would resolve it, with passwords shown only as set or not set.

`~/.yangctl/config`:

```yaml
profiles:
  olt1:
    host: 192.0.2.10
    port: 832          # default 830
    username: admin
    # key-file: ~/.ssh/id_ed25519
    # models: ~/yang/olt1   # fallback for devices without <get-schema>
  olt1-hub:
    host: 192.0.2.10
    port: 831
    username: admin
    netconf-base: "1.0"   # this device drops chunked (NETCONF 1.1) sessions
```

`~/.yangctl/credentials` (mode 0600), keyed by device name, which may be an IP:

```yaml
olt1:
  password: secret
"192.0.2.20":
  username: ops
  password: secret
```

```sh
yangctl schema sync olt1
yangctl get 192.0.2.20 /interfaces-state/interface
yangctl schema sync 192.0.2.30:830 --username admin --password '...'   # ad hoc
```

Precedence: flags > `YANGCTL_*` env (`YANGCTL_USERNAME`, `YANGCTL_PASSWORD`,
`YANGCTL_PORT`, `YANGCTL_KEY_FILE`, `YANGCTL_MODELS`, `YANGCTL_TIMEOUT`,
`YANGCTL_NETCONF_BASE`) >
`./.env` > the files above. `--password` is visible in shell history and `ps`;
prefer the credentials file or `YANGCTL_PASSWORD`. `YANGCTL_HOME` moves
`~/.yangctl`. The schema cache is per device name.

Host keys are trusted on first use and pinned in `~/.yangctl/known_hosts`.

## schema sync

```sh
yangctl schema sync olt1            # yang-library → get-schema → cache → index
yangctl schema sync olt1 --force    # re-download everything, rebuild the index
yangctl schema sync olt1 --models ./yang   # use local files where get-schema is missing/fails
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
yangctl schema list olt1                    # modules: revision, implement/import, deviated by
yangctl schema list olt1 hardware --deviated
yangctl schema tree olt1 -d 1               # top-level nodes, grouped by module
yangctl schema tree olt1 /hardware-state/component --state
yangctl schema find olt1 serial             # paths whose node name contains "serial"
yangctl schema find olt1 'oper-stat*' --state
yangctl schema find olt1 '/interfaces-state/*/oper-status'
```

<img src="docs/images/schema-tree.png" width="760" alt="yangctl schema tree of the interface config container, then schema find for oper-status">

The tree is pyang style: `rw`/`ro` for config/state, `*` lists and leaf-lists
(with `[keys]`), `!` presence containers, and `prefix:name` for nodes added by
another module's augment. Paths are prefix-free (`/hardware/component[name=X]`);
use `module:name` to pick between same-named nodes. `-o json` on all three.

Shell completion of devices (from the config files) and paths (from the cache):
`source <(yangctl completion bash)` (or zsh/fish). `get-config` completes
only configuration nodes; `get` offers state too:

<img src="docs/images/completion.png" width="640" alt="Tab completion: get-config offers config children of an interface, get also offers state/">

List keys complete from values seen in earlier replies: after
`yangctl get-config olt1 /interfaces/interface`, Tab after
`/interfaces/interface[` offers `name=`, then the interface names. The values
are kept per device in the cache (`values.json`, at most 1000 per key); a
list never read has nothing to offer yet.

## Reading data

```sh
yangctl get olt1 /hardware-state/component                       # list → table
yangctl get olt1 /hardware-state/component \
    -c name,class,parent,model-name,serial-num,state/oper-state \
    --where 'parent=Slot-*' --where state/oper-state=enabled  # active boards
yangctl get olt1 '/hardware-state/component[name=Board-1]'     # one entry → tree
yangctl get olt1 '/hardware-state/component[class=vnd-hwi:lt]' # server-side content match
yangctl get-config olt1 /hardware/component -c name,class,parent
yangctl get olt1 /hardware-state/component class serial-num state/oper-state  # only these leaves
```

A list with leaves after the path prints a table; one entry prints a tree:

<img src="docs/images/get-table.png" width="760" alt="yangctl get: a table of interfaces with admin status, oper status and input packets, filtered with --where">

<img src="docs/images/get-tree.png" width="460" alt="yangctl get of one interface's state as a tree, with its counters">

`get` uses `<get-data>` on `ds:operational` when the device has
`ietf-netconf-nmda`, else `<get>`; legacy `*-state` trees always use `<get>`
(`--rpc` overrides). `-o tree|table|json|xml`, `--with-defaults report-all`,
`--show-rpc` to see the exchange. `--where` filters list entries client-side
(glob; `class=lt` also matches `vnd-hwi:lt`). In tables, a set `empty` leaf
(or presence container) shows `yes`, and `-` means the entry has no value.

Leaves after the path (relative, e.g. `state/oper-state`) become selection
nodes in the subtree filter, so the device returns only those plus the list
keys; on a list they are also the table columns. `--timeout` (default 30s;
5 minutes for RPCs in `schema sync`, as some modules are megabytes) bounds
connecting and each RPC. Device errors show the error tag, message,
path, bad element and app tag.

## Interactive shell

```sh
yangctl shell olt1
```

```
olt1> cd /hardware-state/component
olt1 /hardware-state/component> get . class state/oper-state --where class=lt
olt1 /hardware-state/component> get [name=Board-1]
olt1 /hardware-state/component> set output json
olt1 /hardware-state/component> exit
```

One NETCONF session for many commands: `get`, `get-config`, `tree`, `find`
and `list` (as on the command line, without the device), plus `cd`, `pwd`,
`set` (`output`, `show-rpc`, `timeout`) and `exit` (or Ctrl-D). Paths not
starting with `/` are relative to the current one (`..` goes up,
`[key=value]` picks an entry of the current list), and `get`/`tree` default
to it. Tab completes commands, flags, paths and list key values; history is
kept in `~/.yangctl/history`. Ctrl-C clears the line, or interrupts a
running command (the session is then reopened). If the device drops the
session, the next command reconnects.

The shell does not sync. On connecting it compares the device's module set
(the yang-library `content-id`, or the module list) with the last
`schema sync`, and stops if they differ: run `yangctl schema sync olt1`
first.

## Known limitations (0.0.1)

- Read only; no notifications. One NETCONF-over-SSH endpoint per device.
- YANG `feature`/`if-feature` is ignored: nodes behind disabled features appear.
- An `augment` inside `uses` inside the body of another such augment is not
  applied (yangctl warns at sync). One level, the common case, works.
- Some deviation targets through choice/case or uses-augment nodes are not
  found (tens of warnings on real devices, mostly TLS/certificate subtrees);
  those deviations are not applied.
- On NMDA devices that keep state in a legacy `*-state` tree, `get` on the
  NMDA tree returns config only and prints a hint; the two are not merged yet.
- Shell completion of paths with `[`, `=` or `:` is tested in bash; other
  shells split words differently and may not complete them.
- An identity in a content match (`[class=vnd-hwi:lt]`) is sent without an
  `xmlns` for its prefix; ConfD accepts this, other servers may not.
- Some devices drop the session when RPCs are pipelined; `schema
  sync` is sequential by default (`--workers`).
- Some devices close the session on the first RPC when
  chunked framing (NETCONF 1.1) is negotiated. yangctl then reconnects
  advertising base:1.0 only and sends the RPC again; if that works it saves
  `netconf-base: "1.0"` in the device's profile in `~/.yangctl/config` (and
  says so on stderr), so later commands connect with 1.0 directly. Nothing is
  saved when `--netconf-base` or `YANGCTL_NETCONF_BASE` is set, or when the
  device has no profile. To set it by hand:
  `yangctl configure <device> --netconf-base 1.0`.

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
scripts/             install.sh (installer), third-party-notices.sh (release)
```

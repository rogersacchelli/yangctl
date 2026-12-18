# Changelog

## v0.1.2 — 2026-12-18

- When a device closes a chunked (NETCONF 1.1) session on its first RPC,
  yangctl reconnects with NETCONF 1.0 and sends the RPC again. If that works,
  it saves `netconf-base: "1.0"` in the device's profile (unless
  `--netconf-base` or `YANGCTL_NETCONF_BASE` is set) and says so on stderr.

## v0.1.1 — 2026-12-13

- `get-config` Tab completion, on the command line and in `yangctl shell`,
  offers only configuration: `config false` nodes, and config containers
  holding only state, are left out. `get` still completes every node.
- `get <path> <leaf>... --where <column>` works when the column is not one
  of the leaves: it printed no data, as the device returned only the leaves.
  The column is now fetched too and left out of the output. With leaves, an
  unknown `--where` column is an error.
- The README shows screenshots of the shell, schema browsing, completion and
  `get` output.

## v0.1.0 — 2026-12-06

- `yangctl shell <device>`: an interactive session that keeps one NETCONF
  session open across commands (`get`, `get-config`, `tree`, `find`,
  `list`, `cd`, `pwd`, `set`, `exit`), with relative paths, Tab completion
  of paths and key values, history, and reconnection when the device drops
  the session. It stops when the device's modules changed since the last
  `schema sync`.
- `schema sync` applies `augment` statements written inside `uses` (#11):
  their nodes were missing from the index (e.g. `cert-maps` in
  ietf-netconf-server, `next-hop-address` in IPv4/IPv6 static routes). An
  augment whose target a deviation removed no longer warns. The index is
  rebuilt on the next sync.
- A `deviate delete` of a default that doesn't match the target's now warns
  once per deviation, with its line, the target path and both values (#12).
  When both name the same identity, one with a prefix and one without, the
  default is deleted.
- Tables show `yes` for a set leaf of type `empty` (and a presence container
  named as a column) instead of `-`, and such leaves now appear in the
  default columns. `--where shutdown=yes` matches them.

## v0.0.4 — 2026-12-06

- Completion of list keys: `get` and `get-config` remember the key values in
  their replies, per device, and Tab inside `[key=` offers them.
- bash: paths with `[key=value]` complete whether typed plain, with `\[`, or
  inside quotes (before, a single match was inserted after the `=`, and a
  quoted path completed nothing).
- `scripts/install.sh`: installs the latest (or a given) release on Linux
  and macOS, checking the archive against `checksums.txt`. Works with the
  private repository through `gh` or `GITHUB_TOKEN`.

## v0.0.3 — 2026-12-06

- Release archives include `THIRD_PARTY_NOTICES.md`: the licenses (and NOTICE
  files) of Go and every module compiled into yangctl, as their licenses require.
- Examples, help text and tests use neutral names (`olt1`, `192.0.2.10`).

## v0.0.2 — 2026-12-06

- `netconf-base` device setting (`--netconf-base`, `YANGCTL_NETCONF_BASE`,
  `configure --netconf-base 1.0`): advertise only NETCONF base:1.0, for devices
  that close chunked (1.1) sessions on the first RPC.
  The error for such a session now suggests it; `configure list` shows it.
- `schema sync`: RPCs default to a 5 minute timeout (some vendor modules
  are megabytes); stops at the first lost session instead of sending every remaining
  request into it, keeps what was downloaded and saves no partial manifest or
  index. The yang-library fallbacks also stop on a lost session.
- `--show-rpc` prints the server's hello (session id and capabilities).
- Table columns and `--where` on a list (e.g. a LAG's `port`) use the entries'
  keys (`1/1/c1/1,1/3/c1/1`) instead of empty text.
- `get <list> leaf...` no longer repeats a table column when a leaf is a key,
  is given twice, or lies inside a container also asked for.

## v0.0.1 — 2026-12-05

First release. Read-only, schema-driven NETCONF explorer.

- `yangctl <command> <device>`: device profiles in `~/.yangctl/config` and
  `~/.yangctl/credentials`, or an ad-hoc endpoint with `--username`/`--password`.
- `configure` (interactive or with flags) and `configure list` (secrets masked).
- `schema sync`: module list from ietf-yang-library (fallbacks: modules-state,
  hello), `<get-schema>` download into a shared cache, `--models` fallback,
  index with augments and deviations applied (`deviate not-supported` removed).
- `schema list|tree|find`: offline schema browsing.
- `get` / `get-config`: prefix-free paths with keys and content matches, leaf
  selection, `<get-data>` on NMDA devices, tree/table/json/xml output,
  `--where`, `-c`, `--with-defaults`, `--show-rpc`.
- Readable rpc-errors (tag, message, path, bad-element, app-tag); `--timeout`
  bounds connect and every RPC.
- Shell completion for devices, commands, schema paths and leaves (offline).

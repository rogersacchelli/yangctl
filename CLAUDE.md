# yangctl — project context

Personal, for-fun project. A read-only, schema-driven NETCONF explorer written in Go.
Full spec: "NETCONF/YANG CLI — Project Description & Requirements" (Claude Doc).

## 0.0.1 decisions
- Language: Go, single static binary (`CGO_ENABLED=0`). Pure-Go deps only (no libyang/cgo).
- Name: `yangctl`.
- Read only: `get`, `get-config`, `schema sync|list|tree|find`, `configure`. No writes, no notifications.
- Target: one NETCONF-over-SSH endpoint per profile (port 830), direct to the device.
  - Real targets: vendor OLT management and line-card endpoints (see CLAUDE.local.md).
    Dev target: netopeer2 + sysrepo container.
- Schema-driven: learn the schema from the device, standard or vendor. No dependency on standard models.
  - Module list from `ietf-yang-library` (NOT the hello: YANG 1.1 modules appear only there).
  - Download with `<get-schema>` (RFC 6022, ietf-netconf-monitoring).
  - Apply deviations and augmentations; drop `deviate not-supported` nodes from tree, filters, completion.
  - Features ignored in 0.0.1.
- Cache: shared module store keyed by `name@revision` (`name@<sha256>` if no revision);
  per-profile manifest (from yang-library) + prebuilt tree index (gob), rebuilt only when manifest changes.
  `schema sync --force` re-downloads. Fallback `--models <dir>` for devices without get-schema.
- Datastores: `get` uses `<get-data>` on `ds:operational` if `ietf-netconf-nmda` is in the library, else `<get>`.
  `get-config` uses `running`. Should-have: if the NMDA tree lacks state and a legacy `-state` tree
  exists (e.g. `/hardware-state`), query both and merge.
- Paths: prefix-free schema paths with keys, e.g. `/hardware/component[name=Board-1]`; yangctl adds namespaces.
- Output: tree default, table for lists, `-o json|xml`, `--show-rpc`, `--with-defaults report-all`.
- Completion: Cobra `ValidArgsFunction` over the cached index (offline). List keys from last-seen values.
- Command form: `yangctl <command> <device> [args]` (e.g. `yangctl get olt1 /path`, `yangctl schema sync olt1`); wired in cmd/device.go. <device> = profile in `~/.yangctl/config` or entry in
  `~/.yangctl/credentials` (0600), else the endpoint (host[:port]) with `--username`/`--password` required.
  Missing device/username/password is an error for every device command (offline ones too); no prompt.
  Precedence flags > env (`YANGCTL_*`) > `.env` > files. Files read with yaml (viper splits keys on ".");
  viper layers flags/env. Cache dir is per device name.
- Vendor modules are never committed or `//go:embed`ed (some are under NDA).
  Only public IETF/BBF modules may be bundled.
- No device data in git: no vendor names or model details, lab IPs, serials, release ids, or
  inventory in code, tests, help text, docs or commit messages. Use stand-ins (device `olt1`,
  host `192.0.2.10`, identities `vnd-hwi:lt`). Device findings go in CLAUDE.local.md (untracked).

## Proposed stack
Cobra + Viper, `openconfig/goyang` (YANG parsing), `scrapligo` or `nemith/netconf` (NETCONF),
`lipgloss`/`tablewriter` (output), GoReleaser.

## goyang limitations (worked around in internal/schema)
- `Process()` returns before applying augments/deviations if any import fails or any module has an
  entry error (e.g. a vendor module using an unknown type).
  We exclude modules with unresolvable imports and retry, then run the augment/deviation phases ourselves.
- `augment` inside `uses` is ignored, and two under one `uses` fails the module. prepare.go blanks
  them (keeping line numbers) and appends each body as a grouping; usesaug.go adds its nodes
  wherever the uses is expanded (needs ParseOptions.StoreUses). Nested ones are still dropped.
- `deviate delete` of a default that doesn't match: goyang reports it once per module at 1:1;
  deviations.go replaces that with one warning per deviation (and deletes it when both name
  the same identity, prefixed or not).
- Some deviation targets aren't found (paths through choice/case or uses-augment nodes, e.g. TLS
  certificate subtrees): tens of warnings on real devices, not yet fixed.

## Status
- `schema sync|list|tree|find` implemented; tested against netopeer2 and real devices (see CLAUDE.local.md).
- Schema paths: `internal/schema/path.go` (ParsePath/Resolve), reusable for get/get-config filters.
- NETCONF lib is `nemith.io/netconf` (module path moved from github.com/nemith/netconf).
- `get` / `get-config` implemented (internal/query): path → subtree filter, get-data vs get, tree/table/json/xml,
  `-c` columns, `--where` client-side filters. get-data with no state + a legacy `-state` root prints a hint.
- `get <path> [leaf...]`: leaves become selection nodes in the filter (keys added) and table columns.
- `configure` / `configure list` (internal/config/write.go edits YAML via yaml.Node, keeps comments).
- rpc-errors formatted (internal/nc/errors.go); `--timeout` bounds each RPC (transport closed on expiry).
- Module path `github.com/rogersacchelli/yangctl`, MIT, GoReleaser snapshot OK (goreleaser in /root/sdk/bin).
- List-key completion: `get`/`get-config` record key values per device (store/values.go,
  query.KeyValues); pathCompletions completes `[key=` from them. cmd/completion.go patches
  cobra's bash script ('=' word-break strip missed the escaped single completion).
- `shell` (cmd/shell.go): one nc.Client for many commands; commands are built fresh per line
  (newGetCmd etc. are factories; binding a flag resets its variable). `activeShell` makes
  runGet/loadIndex use the shell's session and index (withClient). Startup runs
  schemasync.Check (content-id, else module list vs manifest) and refuses when out of sync.
  Line editing: github.com/chzyer/readline (pure Go, MIT).
- base:1.0 fallback: nc.Client.Call redials with base:1.0 and resends when a chunked session dies on
  its first RPC; OnBaseFallback (cmd/root.go baseFallback) saves netconf-base via config.SetNetconfBase
  unless Profile.NetconfBaseExplicit (flag/env).
- Next: merge NMDA + legacy `-state` trees, features, netopeer2 integration test.

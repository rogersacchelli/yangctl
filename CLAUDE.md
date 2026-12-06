# yangctl — project context

Personal, for-fun project. A read-only, schema-driven NETCONF explorer written in Go.
Full spec: "NETCONF/YANG CLI — Project Description & Requirements" (Claude Doc).

## 0.0.1 decisions
- Language: Go, single static binary (`CGO_ENABLED=0`). Pure-Go deps only (no libyang/cgo).
- Name: `yangctl`.
- Read only: `get`, `get-config`, `schema sync|list|tree|find`, `configure`. No writes, no notifications.
- Target: one NETCONF-over-SSH endpoint per profile (port 830), direct to the device.
  - Real target: Nokia FX NT (Lightspan, ConfD-based). Dev target: netopeer2 + sysrepo container.
  - LT boards (where ONTs/xPON live) and Altiplano controller come later.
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
- Paths: prefix-free schema paths with keys, e.g. `/hardware/component[name=Board-LT2]`; yangctl adds namespaces.
- Output: tree default, table for lists, `-o json|xml`, `--show-rpc`, `--with-defaults report-all`.
- Completion: Cobra `ValidArgsFunction` over the cached index (offline). List keys from last-seen values.
- Command form: `yangctl <command> <device> [args]` (e.g. `yangctl get fx /path`, `yangctl schema sync fx`); wired in cmd/device.go. <device> = profile in `~/.yangctl/config` or entry in
  `~/.yangctl/credentials` (0600), else the endpoint (host[:port]) with `--username`/`--password` required.
  Missing device/username/password is an error for every device command (offline ones too); no prompt.
  Precedence flags > env (`YANGCTL_*`) > `.env` > files. Files read with yaml (viper splits keys on ".");
  viper layers flags/env. Cache dir is per device name.
- Vendor modules are never committed or `//go:embed`ed (some Nokia modules are NDA).
  Only public IETF/BBF modules may be bundled.

## Proposed stack
Cobra + Viper, `openconfig/goyang` (YANG parsing), `scrapligo` or `nemith/netconf` (NETCONF),
`lipgloss`/`tablewriter` (output), GoReleaser.

## Findings on the Nokia FX NT
- Hello: base 1.0/1.1, `:xpath`, `:validate`, `:writable-running` (no `:candidate`),
  with-defaults basic-mode=explicit, yang-library 1.1 (content-id present), tail-f/ConfD.
- `ietf-interfaces` revision 2014-05-08 (state under `/interfaces-state`).
- `ietf-hardware`: `<get>` and `<get-data ds:operational>` on `/hardware` return only config leaves
  (name, class, parent, parent-rel-pos). Board classes are Nokia identities, e.g. `nokia-hwi:lt`,
  `nokia-hwi:nt` (ns http://www.nokia.com/Fixed-Networks/BBA/yang/nokia-hardware-identities).
- Inventory (config, /hardware): Board-Nta, Board-Ntb, Board-LT2 (only LT), ACU, fan pack, 2 PSUs.
  State (/hardware-state, 2026-12-05): Board-Ntb is configured but absent (no state entry, so slot NT-B empty);
  all present boards unlocked/enabled/providing-service. Slot-Lt-1/3/4 empty.
- `<get>` on /hardware-state returns full state (serial, model, state/oper-state, standby-state, Nokia augments).
  Content match on identities works: `[class=nokia-hwi:lt]`.
- Deviation `nokia-ietf-hardware-common-dev@2026-02-14` marks under `/hw:hardware-state/component`:
  physical-index, firmware-rev, software-rev, uuid, state/usage-state, state/alarm-state as not-supported.
  It does not remove serial-num/model-name/oper-state. Confirmed in the built index.
- `ont.yang` (namespace .../management-solutions/ont) is an Altiplano intent type, controller-only.
- NETCONF on port 832 here. yang-library lists 253 modules/submodules (192 implemented); all get-schema OK.
- The FX NT drops the session (EOF / closed connection) when several RPCs are pipelined: `schema sync`
  defaults to `--workers 1` (sequential sync of 253 modules takes ~13s).

## Findings on the FX IHUB (device `fx.ihub`, same host, port 831)
- Nokia SR OS (`ihub-release-version=26.286`, `sr:major-release-20`): `nokia-conf` (/configure),
  `nokia-state` (/state), `bbf-alarm-management` (/alarms). yang-library 1.1, 89 modules.
- Closes the session on the first RPC (any RPC) when base:1.1 chunked framing is negotiated; works
  with base:1.0 only → profile `netconf-base: "1.0"`. Whether SR OS or nemith's chunking is at fault: unknown.
- `nokia-state` is 2 MB and takes >30s via get-schema → sync RPC timeout default 5m. Full sync ~2m40s.
- `action-rpc@2025-06-15`: get-schema returns invalid-value (MGMT_CORE #2301); index fine without it.
- `netconf-state/capabilities` is not implemented (unknown-element).

## Findings on the LT2 board (device `fx.lt2`, same host, port 834)
- ConfD (tail-f) like the NT: base 1.0/1.1 (chunked works), yang-library 1.1, NMDA implemented, :xpath.
- 1029 modules/submodules (768 implemented); full sync ~1m15s; index 97 roots, 8209 nodes; 37 warnings,
  all known goyang limitations (uses-augments, TLS/choice deviation targets, bbf-sim:software-name).
- State in legacy trees: /hardware-state, /interfaces-state (xPON ONU presence under
  channel-termination/onus-present-on-local-channel-termination). ONU config under /onus/onu (emulated mount).
- FWLT-C, serial AA2442FS2ER (= NT's Board-LT2); 16 cages, optics in C1 and C16 (GPON + XGS combo).

## goyang limitations (worked around in internal/schema)
- `Process()` returns before applying augments/deviations if any import fails or any module has an
  entry error (e.g. FX `nokia-software-digital-signature-verification`: unknown type bbf-sim:software-name).
  We exclude modules with unresolvable imports and retry, then run the augment/deviation phases ourselves.
- `augment` inside `uses` is ignored, and two under one `uses` fails the module
  (ietf-ipv4/ipv6-unicast-routing): we drop them with a warning.
- Some deviation targets aren't found (paths through choice/case or uses-augment nodes, e.g. TLS
  certificate subtrees in nokia-debug, ipfix, syslog, licensing): ~25 warnings on the FX, not yet fixed.

## Status
- `schema sync|list|tree|find` implemented; tested against netopeer2 and the FX NT (see README).
- Schema paths: `internal/schema/path.go` (ParsePath/Resolve), reusable for get/get-config filters.
- NETCONF lib is `nemith.io/netconf` (module path moved from github.com/nemith/netconf).
- `get` / `get-config` implemented (internal/query): path → subtree filter, get-data vs get, tree/table/json/xml,
  `-c` columns, `--where` client-side filters. get-data with no state + a legacy `-state` root prints a hint.
- `get <path> [leaf...]`: leaves become selection nodes in the filter (keys added) and table columns.
- `configure` / `configure list` (internal/config/write.go edits YAML via yaml.Node, keeps comments).
- rpc-errors formatted (internal/nc/errors.go); `--timeout` bounds each RPC (transport closed on expiry).
- Module path `github.com/rogersacchelli/yangctl`, MIT, GoReleaser snapshot OK (goreleaser in /root/sdk/bin).
- Next (after 0.0.1): merge NMDA + legacy `-state` trees, list-key completion from last-seen values,
  features, netopeer2 integration test.

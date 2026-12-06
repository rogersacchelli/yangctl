# Changelog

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

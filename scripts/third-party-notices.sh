#!/bin/sh
# Writes THIRD_PARTY_NOTICES.md: the license (and NOTICE, if any) of every
# third-party module compiled into yangctl, for every release platform.
# MIT, BSD and Apache-2.0 require these notices to ship with binaries.
# Run from the repository root; GoReleaser runs it before building.
set -eu
out=${1:-THIRD_PARTY_NOTICES.md}
self=$(go list -m)

mods=$(for os in linux darwin windows; do
	GOOS=$os go list -deps -f '{{if not .Standard}}{{with .Module}}{{.Path}} {{.Version}}{{end}}{{end}}' .
done | grep -v "^$self " | sort -u)

{
	echo "# Third-party notices"
	echo
	echo "yangctl includes the following third-party modules. Their licenses follow."
	echo
	echo "- Go standard library and runtime $(go env GOVERSION)"
	echo "$mods" | while read -r path version; do echo "- $path $version"; done
	printf '\n## Go standard library and runtime %s — LICENSE\n\n```\n' "$(go env GOVERSION)"
	cat "$(go env GOROOT)/LICENSE"
	printf '\n```\n'
	echo "$mods" | while read -r path version; do
		dir=$(go list -m -f '{{.Dir}}' "$path")
		found=
		for f in "$dir"/LICENSE* "$dir"/LICENCE* "$dir"/COPYING* "$dir"/NOTICE*; do
			[ -f "$f" ] || continue
			found=1
			printf '\n## %s %s — %s\n\n```\n' "$path" "$version" "$(basename "$f")"
			cat "$f"
			printf '\n```\n'
		done
		if [ -z "$found" ]; then
			echo "no license file found for $path" >&2
			exit 1
		fi
	done
} > "$out"

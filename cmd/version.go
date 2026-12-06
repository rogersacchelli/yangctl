package cmd

import "runtime/debug"

// versionString is version and commit as set by GoReleaser (-ldflags). For
// `go install …@v0.0.1` it falls back to the module version, and for a
// local `go build` to the git commit the binary was built from.
func versionString() string {
	v, c := version, commit
	if bi, ok := debug.ReadBuildInfo(); ok {
		if v == "dev" && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			v = bi.Main.Version
		}
		if c == "none" {
			dirty := false
			for _, s := range bi.Settings {
				switch s.Key {
				case "vcs.revision":
					c = s.Value
					if len(c) > 7 {
						c = c[:7]
					}
				case "vcs.modified":
					dirty = s.Value == "true"
				}
			}
			if dirty && c != "none" {
				c += "-dirty"
			}
		}
	}
	return v + " (" + c + ")"
}

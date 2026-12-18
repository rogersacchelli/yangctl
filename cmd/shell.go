package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/chzyer/readline"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/rogersacchelli/yangctl/internal/config"
	"github.com/rogersacchelli/yangctl/internal/nc"
	"github.com/rogersacchelli/yangctl/internal/schema"
	"github.com/rogersacchelli/yangctl/internal/schemasync"
	"github.com/rogersacchelli/yangctl/internal/store"
)

var shellCmd = &cobra.Command{
	Use:   "shell",
	Short: "Interactive session: one NETCONF session for many reads",
	Long: `Opens a NETCONF session to the device and reads commands until exit or
Ctrl-D. The session stays open between commands, so they skip the SSH
handshake; if the device drops it, the next command reconnects.

Commands: get, get-config, tree, find, list (as in yangctl and
yangctl schema), and

  cd [path]          change the current path; paths not starting with / are
                     relative to it (.. goes up, [key=value] picks an entry
                     of the current list); get and tree default to it
  pwd                print the current path
  set [name value]   show or change: output (get's default -o),
                     show-rpc on|off, timeout (e.g. 1m)
  help [command]
  exit               or Ctrl-D

Tab completes commands, flags, paths and list key values. History is kept
in ~/.yangctl/history. Ctrl-C clears the line, or interrupts a running
command (the session is then reopened).

The shell does not sync the schema. On connecting, it checks that the
device's modules (the yang-library content-id, or the module list) match
the last schema sync, and stops if they don't: run yangctl schema sync first.`,
	Example: `  yangctl shell olt1`,
	Args:    cobra.NoArgs,
	RunE:    runShell,
}

func init() {
	rootCmd.AddCommand(shellCmd)
	// The shell's root has no name: trim the space it leaves in usage lines.
	cobra.AddTemplateFunc("trimSpace", strings.TrimSpace)
}

// activeShell is set while the shell runs: commands use its NETCONF
// session and schema index instead of opening their own.
var activeShell *shell

type shell struct {
	name    string
	p       *config.Profile
	ix      *schema.Index
	man     *store.Manifest
	c       *nc.Client
	cwd     string // "" is the root; else an absolute path
	output  string // default -o for get and get-config
	timeout time.Duration
	out     io.Writer
	errw    io.Writer
	quit    bool
}

func runShell(cmd *cobra.Command, _ []string) error {
	name, ix, err := loadIndex(cmd)
	if err != nil {
		return err
	}
	st, err := openStore()
	if err != nil {
		return err
	}
	man, err := st.LoadManifest(name)
	if err != nil {
		return err
	}
	sh := &shell{
		name: name, p: profile, ix: ix, man: man,
		timeout: profile.TimeoutOr(config.DefaultTimeout),
		out:     cmd.OutOrStdout(), errw: cmd.ErrOrStderr(),
	}
	// Ctrl-C ends the yangctl context; the shell keeps going and gives
	// each command its own.
	base := context.WithoutCancel(cmd.Context())
	fmt.Fprintf(sh.errw, "connecting to %s (%s)...\n", name, profile.Addr())
	if err := sh.connect(base); err != nil {
		return err
	}
	activeShell = sh
	defer func() {
		activeShell = nil
		sh.drop()
	}()
	fmt.Fprintf(sh.errw, "connected, session %d; schema from %s, %d nodes.\n", sh.c.SessionID(), man.Synced.Local().Format("2006-01-02 15:04"), ix.Count())
	fmt.Fprintln(sh.errw, "Tab completes; help lists the commands; exit or Ctrl-D quits.")

	rl, err := readline.NewEx(&readline.Config{
		Prompt:          sh.prompt(),
		HistoryFile:     historyFile(),
		AutoComplete:    sh,
		InterruptPrompt: "^C",
		EOFPrompt:       "exit",
		Stdout:          sh.out,
		Stderr:          sh.errw,
	})
	if err != nil {
		return err
	}
	defer rl.Close()
	for !sh.quit {
		rl.SetPrompt(sh.prompt())
		line, err := rl.Readline()
		if errors.Is(err, readline.ErrInterrupt) {
			continue
		}
		if err != nil { // io.EOF: Ctrl-D or end of input
			return nil
		}
		if err := sh.run(base, line); err != nil {
			var oos *schemasync.OutOfSyncError
			if errors.As(err, &oos) {
				return sh.outOfSync(err)
			}
			fmt.Fprintln(sh.errw, "Error:", err)
		}
	}
	return nil
}

func historyFile() string {
	home, err := config.Home()
	if err != nil {
		return ""
	}
	p := filepath.Join(home, "history")
	// Create it private before readline opens it.
	if f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		f.Close()
	}
	return p
}

func (sh *shell) prompt() string {
	if sh.cwd == "" {
		return sh.name + "> "
	}
	return sh.name + " " + sh.cwd + "> "
}

// connect opens the session and checks the device's modules against the
// last sync.
func (sh *shell) connect(ctx context.Context) error {
	dctx, cancel := context.WithTimeout(ctx, sh.p.TimeoutOr(config.DefaultTimeout))
	defer cancel()
	c, err := nc.Dial(dctx, sh.p)
	if err != nil {
		return err
	}
	c.Timeout = sh.timeout
	c.OnBaseFallback = baseFallback(sh.p)
	if showRPC {
		c.ShowRPC = os.Stderr
	}
	if err := schemasync.Check(ctx, c, sh.man); err != nil {
		closeClient(c)
		var oos *schemasync.OutOfSyncError
		if errors.As(err, &oos) {
			return sh.outOfSync(err)
		}
		return err
	}
	sh.c = c
	return nil
}

func (sh *shell) outOfSync(err error) error {
	return fmt.Errorf("%s: %w: run `yangctl schema sync %s`, then start the shell again", sh.name, err, sh.name)
}

// drop closes the session, if any; the next command reconnects.
func (sh *shell) drop() {
	if sh.c != nil {
		closeClient(sh.c)
		sh.c = nil
	}
}

// do runs f on the shell's session. Ctrl-C cancels f and drops the session
// (a reply may be half read). If the device dropped the session, it
// reconnects once and runs f again: commands only read, so a retry is safe.
func (sh *shell) do(ctx context.Context, f func(context.Context, *nc.Client) error) error {
	for attempt := 0; ; attempt++ {
		if sh.c == nil {
			if attempt > 0 {
				fmt.Fprintln(sh.errw, "session lost; reconnecting...")
			}
			if err := sh.connect(ctx); err != nil {
				return err
			}
		}
		c := sh.c
		done := make(chan struct{})
		go func() {
			select {
			case <-ctx.Done():
				c.Abort()
			case <-done:
			}
		}()
		err := f(ctx, c)
		close(done)
		if ctx.Err() != nil {
			sh.c = nil // aborted; nothing to close
			return errors.New("interrupted (session closed; the next command opens a new one)")
		}
		if !errors.Is(err, nc.ErrSessionLost) {
			return err
		}
		sh.c = nil
		if attempt > 0 {
			return err
		}
	}
}

// run executes one line.
func (sh *shell) run(base context.Context, line string) error {
	words, _, err := scanWords(line)
	if err != nil {
		return err
	}
	if len(words) == 0 {
		return nil
	}
	ctx, stop := signal.NotifyContext(base, os.Interrupt)
	defer stop()
	root := sh.commands()
	if c, _, err := root.Find(words[:1]); words[0] != "help" && (err != nil || c == root) {
		msg := fmt.Sprintf("unknown command %q", words[0])
		if s := root.SuggestionsFor(words[0]); len(s) > 0 {
			msg += "; did you mean " + strings.Join(s, " or ") + "?"
		}
		return errors.New(msg + " (help lists the commands)")
	}
	root.SetArgs(words)
	root.SetOut(sh.out)
	root.SetErr(sh.errw)
	return root.ExecuteContext(ctx)
}

// commands builds the shell's command tree. It is built again for every
// line, so flags start from their defaults.
func (sh *shell) commands() *cobra.Command {
	root := &cobra.Command{
		Use:           "",
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.CompletionOptions.DisableDefaultCmd = true
	tmpl := strings.NewReplacer(
		"{{.CommandPath}} [command]", "{{with trimSpace .CommandPath}}{{.}} {{end}}[command]",
		"{{.CommandPath}}", "{{trimSpace .CommandPath}}",
		"{{.UseLine}}", "{{trimSpace .UseLine}}").Replace(root.UsageTemplate())
	root.SetUsageTemplate(tmpl)

	get, getConfig := newGetCmd(), newGetConfigCmd()
	for _, c := range []*cobra.Command{get, getConfig} {
		c.Use = strings.Replace(c.Use, "<path>", "[path]", 1)
		sh.relativePath(c)
		if sh.output != "" {
			_ = c.Flags().Set("output", sh.output)
		}
	}
	tree := newSchemaTreeCmd()
	sh.relativePath(tree)
	for _, c := range []*cobra.Command{get, getConfig, tree, newSchemaFindCmd(), newSchemaListCmd()} {
		c.Example = "" // the CLI's examples name a device
		c.ValidArgsFunction = nil
		root.AddCommand(c)
	}
	root.AddCommand(
		&cobra.Command{
			Use:   "cd [path]",
			Short: "Change the current path (.. goes up; no path: the root)",
			Args:  cobra.MaximumNArgs(1),
			RunE:  func(_ *cobra.Command, args []string) error { return sh.cd(args) },
		},
		&cobra.Command{
			Use:   "pwd",
			Short: "Print the current path",
			Args:  cobra.NoArgs,
			Run:   func(cmd *cobra.Command, _ []string) { fmt.Fprintln(cmd.OutOrStdout(), nonEmpty(sh.cwd, "/")) },
		},
		&cobra.Command{
			Use:   "set [name value]",
			Short: "Show or change a setting: output, show-rpc, timeout",
			Args:  func(_ *cobra.Command, args []string) error { return checkSetArgs(args) },
			RunE:  func(cmd *cobra.Command, args []string) error { return sh.set(cmd.OutOrStdout(), args) },
		},
		&cobra.Command{
			Use:     "exit",
			Aliases: []string{"quit"},
			Short:   "Close the session and leave the shell",
			Args:    cobra.NoArgs,
			Run:     func(*cobra.Command, []string) { sh.quit = true },
		},
	)
	return root
}

// relativePath makes a command's path argument relative to the current
// path, and the current path its default.
func (sh *shell) relativePath(c *cobra.Command) {
	origArgs, origRun := c.Args, c.RunE
	c.Args = func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 && sh.cwd != "" {
			return nil
		}
		if origArgs == nil {
			return nil
		}
		return origArgs(cmd, args)
	}
	c.RunE = func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			if sh.cwd != "" {
				args = []string{sh.cwd}
			}
		} else {
			p, err := sh.abs(args[0])
			if err != nil {
				return err
			}
			args = append([]string{p}, args[1:]...)
		}
		return origRun(cmd, args)
	}
}

// abs makes p absolute against the current path, resolving . and ..
func (sh *shell) abs(p string) (string, error) {
	switch {
	case strings.HasPrefix(p, "["): // keys for the current list
		p = sh.cwd + p
	case !strings.HasPrefix(p, "/"):
		p = sh.cwd + "/" + p
	}
	segs, err := schema.ParsePath(p)
	if err != nil {
		return "", err
	}
	var out []schema.Segment
	for _, s := range segs {
		switch {
		case s.Prefix == "" && s.Name == "." && len(s.Keys) == 0:
		case s.Prefix == "" && s.Name == ".." && len(s.Keys) == 0:
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
		default:
			out = append(out, s)
		}
	}
	return formatSegments(out), nil
}

// formatSegments writes a parsed path back, keys included.
func formatSegments(segs []schema.Segment) string {
	if len(segs) == 0 {
		return "/"
	}
	var b strings.Builder
	for _, s := range segs {
		b.WriteByte('/')
		if s.Prefix != "" {
			b.WriteString(s.Prefix + ":")
		}
		b.WriteString(s.Name)
		for _, kv := range s.Keys {
			b.WriteString("[" + kv.Name + "=" + quoteKey(kv.Value) + "]")
		}
	}
	return b.String()
}

func (sh *shell) cd(args []string) error {
	if len(args) == 0 {
		sh.cwd = ""
		return nil
	}
	p, err := sh.abs(args[0])
	if err != nil {
		return err
	}
	if p == "/" {
		sh.cwd = ""
		return nil
	}
	chain, err := sh.ix.Resolve(p)
	if err != nil {
		return err
	}
	if k := chain[len(chain)-1].Kind; k != schema.Container && k != schema.List {
		return fmt.Errorf("%s is a %s; cd goes to containers and lists", p, k)
	}
	sh.cwd = p
	return nil
}

var shellSettings = []string{"output", "show-rpc", "timeout"}

func checkSetArgs(args []string) error {
	if len(args) != 0 && len(args) != 2 {
		return errors.New("usage: set, or set <name> <value> (names: " + strings.Join(shellSettings, ", ") + ")")
	}
	return nil
}

func (sh *shell) set(w io.Writer, args []string) error {
	if len(args) == 0 {
		rpc := "off"
		if showRPC {
			rpc = "on"
		}
		fmt.Fprintf(w, "output    %s\nshow-rpc  %s\ntimeout   %s\n", nonEmpty(sh.output, "auto (table for lists, else tree)"), rpc, sh.timeout)
		return nil
	}
	name, v := args[0], args[1]
	switch name {
	case "output":
		switch v {
		case "auto":
			v = ""
		case "tree", "table", "json", "xml":
		default:
			return fmt.Errorf("output %q: want auto, tree, table, json or xml", v)
		}
		sh.output = v
	case "show-rpc":
		switch v {
		case "on", "true":
			showRPC = true
		case "off", "false":
			showRPC = false
		default:
			return fmt.Errorf("show-rpc %q: want on or off", v)
		}
		if sh.c != nil {
			sh.c.ShowRPC = nil
			if showRPC {
				sh.c.ShowRPC = os.Stderr
			}
		}
	case "timeout":
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return fmt.Errorf("timeout %q: want a duration such as 30s or 2m", v)
		}
		sh.timeout = d
		if sh.c != nil {
			sh.c.Timeout = d
		}
	default:
		return fmt.Errorf("unknown setting %q (want %s)", name, strings.Join(shellSettings, ", "))
	}
	return nil
}

// scanWords splits a line into words. Spaces separate words except inside
// quotes or [...]; quotes outside [...] group and are removed, inside they
// are kept for the path parser ([name='a b']); a backslash escapes the next
// character. open reports that the last word runs to the end of the line
// (no space after it).
func scanWords(s string) (words []string, open bool, err error) {
	var cur strings.Builder
	in, depth := false, 0
	var quote byte
	keepQuote := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
				if keepQuote {
					cur.WriteByte(c)
				}
				continue
			}
			cur.WriteByte(c)
		case c == '\'' || c == '"':
			quote, keepQuote, in = c, depth > 0, true
			if keepQuote {
				cur.WriteByte(c)
			}
		case depth > 0:
			if c == '[' {
				depth++
			} else if c == ']' {
				depth--
			}
			cur.WriteByte(c)
		case c == ' ' || c == '\t':
			if in {
				words = append(words, cur.String())
				cur.Reset()
				in = false
			}
		case c == '\\' && i+1 < len(s):
			i++
			cur.WriteByte(s[i])
			in = true
		case c == '[':
			depth++
			cur.WriteByte(c)
			in = true
		default:
			cur.WriteByte(c)
			in = true
		}
	}
	if in {
		words = append(words, cur.String())
	}
	if quote != 0 {
		err = errors.New("unclosed quote")
	}
	return words, in, err
}

// Do implements readline.AutoCompleter: it returns what to append at the
// cursor for each candidate, and how many runes before the cursor they
// share (shown with each candidate).
func (sh *shell) Do(line []rune, pos int) ([][]rune, int) {
	words, open, _ := scanWords(string(line[:pos]))
	partial := ""
	if open {
		partial, words = words[len(words)-1], words[:len(words)-1]
	}
	var out [][]rune
	for _, c := range sh.complete(words, partial) {
		if strings.HasPrefix(c, partial) {
			out = append(out, []rune(c[len(partial):]))
		}
	}
	shared := partial[strings.LastIndexAny(partial, "/[=")+1:]
	return out, utf8.RuneCountInString(shared)
}

// complete returns full candidates for the word being typed (partial),
// after words.
func (sh *shell) complete(words []string, partial string) []string {
	root := sh.commands()
	if len(words) == 0 {
		var out []string
		for _, c := range root.Commands() {
			if !c.Hidden && c.Name() != "completion" {
				out = append(out, c.Name()+" ")
			}
		}
		return append(out, "help ")
	}
	if words[0] == "help" {
		if len(words) > 1 {
			return nil
		}
		return sh.complete(nil, partial)
	}
	cmd, _, err := root.Find(words[:1])
	if err != nil || cmd == root {
		return nil
	}
	args := words[1:]

	// The value of a flag?
	if n := len(args); n > 0 {
		if f := lookupFlag(cmd, args[n-1]); f != nil && f.Value.Type() != "bool" && !strings.Contains(args[n-1], "=") {
			return flagValues(cmd, f.Name)
		}
	}
	if strings.HasPrefix(partial, "-") {
		var out []string
		cmd.Flags().VisitAll(func(f *pflag.Flag) {
			out = append(out, "--"+f.Name+" ")
		})
		sort.Strings(out)
		return out
	}
	var pos []string
	for i := 0; i < len(args); i++ {
		if strings.HasPrefix(args[i], "-") {
			if f := lookupFlag(cmd, args[i]); f != nil && f.Value.Type() != "bool" && !strings.Contains(args[i], "=") {
				i++
			}
			continue
		}
		pos = append(pos, args[i])
	}

	switch cmd.Name() {
	case "get", "get-config":
		if len(pos) == 0 {
			return sh.completePath(partial, readsConfig(cmd))
		}
		return sh.completeLeaf(pos[0], partial, readsConfig(cmd))
	case "tree", "cd":
		if len(pos) == 0 {
			return sh.completePath(partial, false)
		}
	case "set":
		switch len(pos) {
		case 0:
			var out []string
			for _, s := range shellSettings {
				out = append(out, s+" ")
			}
			return out
		case 1:
			return settingValues(pos[0])
		}
	}
	return nil
}

func lookupFlag(cmd *cobra.Command, arg string) *pflag.Flag {
	name, _, _ := strings.Cut(arg, "=")
	switch {
	case strings.HasPrefix(name, "--"):
		return cmd.Flags().Lookup(name[2:])
	case strings.HasPrefix(name, "-") && len(name) == 2:
		return cmd.Flags().ShorthandLookup(name[1:])
	}
	return nil
}

func flagValues(cmd *cobra.Command, flag string) []string {
	var vals []string
	switch {
	case flag == "output" && (cmd.Name() == "get" || cmd.Name() == "get-config"):
		vals = []string{"tree", "table", "json", "xml"}
	case flag == "output":
		vals = []string{"text", "json"}
	case flag == "rpc":
		vals = []string{"auto", "get", "get-data"}
	case flag == "with-defaults":
		vals = []string{"report-all", "trim", "explicit", "report-all-tagged"}
	}
	for i := range vals {
		vals[i] += " "
	}
	return vals
}

func settingValues(name string) []string {
	var vals []string
	switch name {
	case "output":
		vals = []string{"auto", "tree", "table", "json", "xml"}
	case "show-rpc":
		vals = []string{"on", "off"}
	}
	for i := range vals {
		vals[i] += " "
	}
	return vals
}

// completePath completes a path, relative to the current one unless it
// starts with /.
func (sh *shell) completePath(partial string, configOnly bool) []string {
	if strings.HasPrefix(partial, "/") {
		return pathCompletions(sh.ix, seenValues(sh.name), partial, configOnly)
	}
	base := sh.cwd + "/"
	if strings.HasPrefix(partial, "[") { // keys of the current list
		base = sh.cwd
	}
	var out []string
	for _, c := range pathCompletions(sh.ix, seenValues(sh.name), base+partial, configOnly) {
		out = append(out, strings.TrimPrefix(c, base))
	}
	return out
}

// completeLeaf completes a leaf argument of get, relative to its path.
func (sh *shell) completeLeaf(path, partial string, configOnly bool) []string {
	p, err := sh.abs(path)
	if err != nil {
		return nil
	}
	chain, err := sh.ix.Resolve(p)
	if err != nil || len(chain) == 0 {
		return nil
	}
	base := schema.FormatPath(chain, false) + "/"
	var out []string
	for _, c := range pathCompletions(sh.ix, nil, base+partial, configOnly) {
		out = append(out, strings.TrimPrefix(c, base))
	}
	return out
}

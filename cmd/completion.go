package cmd

import (
	"bytes"
	"errors"
	"strings"

	"github.com/spf13/cobra"
)

// Fixes to the bash script cobra generates, each an exact replacement.
var bashFixes = []struct{ old, new string }{
	// cobra removes the part of the word before a '=' (bash splits words
	// there) from each completion, but for a single completion it does so
	// after escaping it, so /a/b[name=x] (escaped /a/b\[name=x\]) kept its
	// prefix and was inserted after the '='. Also strip the escaped prefix,
	// and the prefix without the backslashes the user typed (b\[name=).
	{
		`            COMPREPLY[idx]=${COMPREPLY[idx]#"$word"}
`,
		`            COMPREPLY[idx]=${COMPREPLY[idx]#"$word"}
            COMPREPLY[idx]=${COMPREPLY[idx]#"$(printf "%q" "$word")"}
            COMPREPLY[idx]=${COMPREPLY[idx]#"${word//\\/}"}
            COMPREPLY[idx]=${COMPREPLY[idx]#"$(printf "%q" "${word//\\/}")"}
`,
	},
	// Inside quotes bash does not split at '=', so there is nothing to strip.
	{
		`    if [[ "$comp" == *${char}* && "$COMP_WORDBREAKS" == *${char}* ]]; then
`,
		`    if [[ "$comp" == *${char}* && "$COMP_WORDBREAKS" == *${char}* && ${comp:0:1} != [\"\'] ]]; then
`,
	},
	// Inside an opening quote, a backslash is kept literally: don't escape
	// the single completion there.
	{
		`            COMPREPLY[0]=$(printf "%q" "${COMPREPLY[0]}")
`,
		`            [[ ${cur:0:1} == [\"\'] ]] || COMPREPLY[0]=$(printf "%q" "${COMPREPLY[0]}")
`,
	},
	// A word with an opening quote not yet closed ('/a[name=<TAB>) made
	// the eval of the request fail, so nothing completed: close the quote.
	{
		`    # Use eval to handle any environment variables and such
`,
		`    case ${lastParam:0:1} in
        "'") [[ ${lastParam:1} != *"'"* ]] && requestComp="${requestComp}'" ;;
        '"') [[ ${lastParam:1} != *'"'* ]] && requestComp="${requestComp}\"" ;;
    esac
    # Use eval to handle any environment variables and such
`,
	},
}

// fixBashCompletion wraps the generated `completion bash` command.
func fixBashCompletion(root *cobra.Command) {
	root.InitDefaultCompletionCmd()
	for _, c := range root.Commands() {
		if c.Name() != "completion" {
			continue
		}
		for _, sh := range c.Commands() {
			if sh.Name() != "bash" {
				continue
			}
			sh.RunE = func(cmd *cobra.Command, args []string) error {
				noDesc, _ := cmd.Flags().GetBool("no-descriptions")
				var b bytes.Buffer
				if err := cmd.Root().GenBashCompletionV2(&b, !noDesc); err != nil {
					return err
				}
				s, err := patchBashCompletion(b.String())
				if err != nil {
					return err
				}
				_, err = cmd.OutOrStdout().Write([]byte(s))
				return err
			}
		}
	}
}

func patchBashCompletion(s string) (string, error) {
	for _, f := range bashFixes {
		if strings.Count(s, f.old) != 1 {
			return "", errors.New("bash completion: unexpected cobra script (cannot apply yangctl's fixes)")
		}
		s = strings.Replace(s, f.old, f.new, 1)
	}
	return s, nil
}

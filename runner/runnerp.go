package runner

import (
	"flag"
	"fmt"
	"os"
	"valluvapp/core"
)

type exitCodeError struct {
	core.Err
	code int
}

func (e *exitCodeError) ExitCode() int {
	return e.code
}

func asCommandName(name string) string {
	return core.PrefixString(NAMESPACE, name)
}

func anyMissingArguments(c Command) (bool, []string) {
	missing := []string{}
	for _, rf := range c.GetRequiredFlags() {
		if IsFieldEmpty(c, rf) {
			missing = append(missing, rf)
		}
	}
	return len(missing) > 0, missing
}

func createUsageFunc(fs *flag.FlagSet) func() {
	flagSet := fs
	return func() {
		fmt.Fprintf(os.Stderr, "Usage of %s:\n", flagSet.Name())

		flagSet.VisitAll(func(f *flag.Flag) {
			defVal := f.DefValue
			if defVal == "" {
				defVal = `""`
			}
			fmt.Fprintf(os.Stderr, "\t%-12s %s (Default: %s)\n", f.Name, f.Usage, defVal)
		})
	}
}

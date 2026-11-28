package runner

import (
	"flag"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"valluvapp/core"
	"valluvapp/logging"
)

const MODULE_NAME = "runner"
const NAMESPACE = "atcommand"

type Command interface {
	VerifyArgs(ctx core.SystemContext, args []string) core.Err
	Name() string
	Description() string
	Run(ctx core.SystemContext, systemConfig core.TenantConfig, args []string) core.Err
	InitFlags() *flag.FlagSet
	GetFlags() *flag.FlagSet
	GetRequiredFlags() []string
}

type CommandInfo struct {
	Name        string
	Description string
	Options     []string
}

// ExitCoder is optionally implemented by command errors that specify a process exit code
// for schedulers and automation scripts.
type ExitCoder interface {
	ExitCode() int
}

type exitCodeError struct {
	core.Err
	code int
}

func (e *exitCodeError) ExitCode() int {
	return e.code
}

// WithExitCode attaches an OS exit code to err (creating a generic execution error if err is nil).
func WithExitCode(code int, err core.Err) core.Err {
	if err == nil {
		err = core.AsErr(ErrExecutionFail, fmt.Sprintf("command exited with status %d", code))
	}
	return &exitCodeError{Err: err, code: code}
}

func VerifyArguments(ctx core.SystemContext, c Command, args []string) core.Err {
	if err := c.GetFlags().Parse(args); err != nil {
		return core.AsErr(core.ErrIndeterminate, err)
	}

	if logger.IsEnabled(MODULE_NAME, logging.LevelDebug) {
		logger.Debug(MODULE_NAME, "runner.parsed.args", ctx, c.Name(), args, c.GetFlags())
	}

	if missing, missed := anyMissingArguments(c); missing {
		return core.AsErr(ErrMissingArgs, fmt.Sprintf("%s is missing mandatory arguments %s", c.Name(), missed))
	}
	return nil
}

func IsFieldEmpty(cmd Command, requiredFieldName string) bool {
	v := reflect.ValueOf(cmd)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	f := v.FieldByName(requiredFieldName)
	return f.IsValid() && f.IsZero()
}

func RegisterCommand(name string, command Command) {
	core.RegisterItem(asCommandName(name), command)
}

func GetCommand(name string) (Command, error) {
	item, found := core.GetItem(asCommandName(name))
	if !found {
		return nil, core.AsErr(core.ErrNotFound, name)
	}

	sys, ok := item.(Command)
	if !ok {
		return nil, core.AsErr(ErrInvalidCommandType, fmt.Sprintf("registry item for %q is type %T, expected Command", name, item))
	}

	return sys, nil
}

func PrintCommandInfo(ci CommandInfo, detail bool) {
	fmt.Printf("\t%-16s: %s\n", ci.Name, ci.Description)
	if detail && len(ci.Options) > 0 {
		fmt.Println("\tOptions:")
		for _, opt := range ci.Options {
			fmt.Printf("\t  %s\n", opt)
		}
		fmt.Println("")
	}
}

func GetCommands() []Command {
	commands := make([]Command, 0)
	for _, c := range core.GetRegisteredObjects(NAMESPACE) {
		if cmd, ok := c.(Command); ok {
			commands = append(commands, cmd)
		} else {
			// panic(fmt.Sprintf("%v is not a command", c))
		}
	}
	return commands
}

func AsCommandInfo(cmd Command) CommandInfo {
	reqs := append([]string(nil), cmd.GetRequiredFlags()...)
	slices.Sort(reqs)

	var opts []string
	usages := make(map[string]string)
	defaults := make(map[string]string)
	if fs := cmd.GetFlags(); fs != nil {
		fs.VisitAll(func(f *flag.Flag) {
			usages[f.Name] = f.Usage
			defaults[f.Name] = f.DefValue
			_, found := slices.BinarySearch(reqs, f.Name)
			if !found {
				opts = append(opts, f.Name)
			}
		})
	}
	slices.Sort(opts)

	var options []string
	for _, r := range reqs {
		options = append(options, fmt.Sprintf("<-%s>: %s, default: %q", r, usages[r], defaults[r]))
	}
	for _, o := range opts {
		options = append(options, fmt.Sprintf("[-%s]: %s, default: %q", o, usages[o], defaults[o]))
	}

	return CommandInfo{
		Name:        cmd.Name(),
		Description: cmd.Description(),
		Options:     options,
	}
}

func GetCommandInfos() []CommandInfo {
	cmds := GetCommands()
	ci := make([]CommandInfo, len(cmds))
	for i := 0; i < len(cmds); i++ {
		ci[i] = AsCommandInfo(cmds[i])
	}
	sort.SliceStable(ci, func(i, j int) bool {
		return strings.Compare(ci[i].Name, ci[j].Name) < 0
	})
	return ci
}

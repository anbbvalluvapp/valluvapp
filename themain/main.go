package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"valluvapp/core"
	"valluvapp/logging"
	"valluvapp/persistence"
	"valluvapp/runner"
	"valluvapp/thesvcs"

	_ "valluvapp/dmodels/agentmodel"
	_ "valluvapp/dmodels/batchmodel"
	_ "valluvapp/dmodels/coremodel"
	_ "valluvapp/dmodels/finrbankmodel"
	_ "valluvapp/dmodels/hcpayermodel"
	_ "valluvapp/dmodels/hcprovidermodel"
	_ "valluvapp/modules/agent"
	_ "valluvapp/modules/batch"
	_ "valluvapp/modules/core"
	_ "valluvapp/modules/finrbank"
	_ "valluvapp/modules/hcpayer"
	_ "valluvapp/modules/hcprovider"

	"golang.org/x/term"
)

var commandInfos []runner.CommandInfo

var Version = ""
var BuiltAt = ""
var GoVersion = "-"

var buildInfo = map[string]string{
	"Version":   Version,
	"BuiltAt":   BuiltAt,
	"GoVersion": GoVersion,
	"Name":      "AnBB Valluvapp",
}

//go:embed resources/*
var embeddedResources embed.FS

func handleHelp(executableName string, args ...string) error {
	isAll := len(args) > 0 && (strings.EqualFold(args[0], "*") || strings.EqualFold(args[0], "all"))
	if len(args) == 0 || isAll {
		fmt.Printf("\nUsage: %s version|help [all|[name1 ..]]|<command> [flags...]\n\n", executableName)
		fmt.Println("available commands:")
		for _, ci := range commandInfos {
			runner.PrintCommandInfo(ci, isAll)
		}
		return nil
	}
	for i := range args {
		args[i] = strings.ToLower(args[i])
	}
	slices.Sort(args)
	args = slices.Compact(args)
	cmdsNotFound := make([]string, 0)
	for _, arg := range args {
		matched := false
		for _, ci := range commandInfos {
			if ci.Name == arg {
				matched = true
				runner.PrintCommandInfo(ci, true)
			}
		}
		if !matched {
			cmdsNotFound = append(cmdsNotFound, arg)
		}
	}
	if len(cmdsNotFound) > 0 {
		fmt.Printf("Unknown commands %v\n", cmdsNotFound)
	}
	return nil
}

func validateSysPassword() error {
	expected := core.GetEnv("VAPP_SYSPASSWORD", core.GetEnv("VAPP_SYSPASSOWRD", "system123"))
	if expected == "" || len(expected) < 8 {
		return errors.New("VAPP_SYSPASSWORD environment variable is not set or doesn't meet requirements.")
	}

	if !term.IsTerminal(int(syscall.Stdin)) {
		return nil
	}

	fmt.Print("Enter system password: ")
	enteredBytes, err := term.ReadPassword(int(syscall.Stdin))
	fmt.Println()
	if err != nil {
		return fmt.Errorf("failed to read password: %w", err)
	}

	if string(enteredBytes) != expected {
		return errors.New("Incorrect.")
	}

	return nil
}

func displayVersionInfo() error {
	if di, ok := debug.ReadBuildInfo(); ok {
		GoVersion = di.GoVersion
	}
	keys := []string{"Name", "Version", "BuiltAt", "GoVersion"}
	for _, k := range keys {
		fmt.Printf("%-15s : %v\n", k, buildInfo[k])
	}
	return nil
}

func main() {
	os.Exit(runMain())
}

func runMain() int {
	defer persistence.CloseAllDBPools()

	execpath, _ := os.Executable()
	executableName := filepath.Base(execpath)
	commandInfos = runner.GetCommandInfos()

	if len(os.Args) < 2 || strings.ToLower(os.Args[1]) == "help" {
		var args []string
		if len(os.Args) > 2 {
			args = os.Args[2:]
		}
		handleHelp(executableName, args...)
		return 0
	}

	if strings.ToLower(os.Args[1]) == "version" {
		if err := displayVersionInfo(); err != nil {
			fmt.Printf("Error displaying version info, err: %v\n", err)
			return 1
		}
		return 0
	}

	if strings.ToLower(os.Args[1]) == "geni18n" {
		cmd, err := runner.GetCommand("geni18n")
		if err != nil {
			fmt.Printf("Error retrieving geni18n command, err: %v\n", err)
			return 1
		}
		sysctx := core.SystemContext{Context: context.Background()}
		if err := cmd.VerifyArgs(sysctx, os.Args[2:]); err != nil {
			fmt.Printf("Error [%v] executing \"geni18n\".\n", err)
			runner.PrintCommandInfo(runner.AsCommandInfo(cmd), true)
			return 1
		}
		if err := cmd.Run(sysctx, core.TenantConfig{}, os.Args[2:]); err != nil {
			fmt.Printf("Error running geni18n: %v\n", err)
			if ec, ok := err.(runner.ExitCoder); ok {
				return ec.ExitCode()
			}
			return 1
		}
		return 0
	}

	if strings.ToLower(os.Args[1]) == "healthcheck" {
		fs := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
		port := fs.String("port", core.GetEnv("VAPP_SVCS_PORT", "9280"), "Target service port")
		verbose := fs.Bool("v", false, "Print negotiated TLS/HTTP status")
		if err := fs.Parse(os.Args[2:]); err != nil {
			return 1
		}
		if err := thesvcs.RunHealthCheck(*port, *verbose); err != nil {
			fmt.Fprintf(os.Stderr, "healthcheck failed: %v\n", err)
			return 1
		}
		return 0
	}

	//the most important thing.  logger initializes with isErrorAndAbove true
	//here reset the sharedState isErrorAndAbove to false
	//if isErrorAndAbove is set to false, effective levels > Error only work
	//all else is suppressed.
	//The whole enchilada is a work around to prevent logs until
	//the command actually starts running because
	//go ensures that all init() and any log comes before even the command
	// is ready to execute
	logger := logging.NewLogger()
	logger.SetLogOnlyErrorsAndAbove(false)

	if err := validateSysPassword(); err != nil {
		log.Println(err)
		return 1
	}

	cmdName := strings.ToLower(os.Args[1])
	cmd, err := runner.GetCommand(cmdName)
	if err != nil {
		log.Printf("Error retrieving command %q. Error: %v\n", cmdName, err)
		return 1
	}

	sysctx := core.GetSysContext()
	if err := cmd.VerifyArgs(sysctx, os.Args[2:]); err != nil {
		log.Printf("Error [%v] executing %q.\n", err, cmdName)
		runner.PrintCommandInfo(runner.AsCommandInfo(cmd), true)
		return 1
	}
	if err := cmd.Run(sysctx, sysctx.GetConfig(), os.Args[2:]); err != nil {
		log.Printf("Error [%v] executing %q.\n", err, cmdName)
		var ec runner.ExitCoder
		if errors.As(err, &ec) {
			return ec.ExitCode()
		}
		return 1
	}

	return 0
}

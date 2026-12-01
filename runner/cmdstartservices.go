package runner

import (
	"flag"
	"fmt"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/thesvcs"

	"github.com/gin-gonic/gin"
)

type StartServicesCommand struct {
	port          string
	mode          string
	recover       bool
	defaultLocale string
	isAdmin       bool
	fs            *flag.FlagSet
	requiredFlags []string

	name        string
	description string
}

func (c *StartServicesCommand) VerifyArgs(ctx core.SystemContext, args []string) core.Err {
	return VerifyArguments(ctx, c, args)
}

func (c *StartServicesCommand) GetRequiredFlags() []string {
	return c.requiredFlags
}

func (c *StartServicesCommand) InitFlags() *flag.FlagSet {
	c.fs = flag.NewFlagSet(c.Name(), flag.ExitOnError)
	c.fs.StringVar(&c.defaultLocale, "defaultLocale", core.GetEnv("VAPP_DEFAULT_LOCALE", ""), "Default locale to use")
	c.fs.BoolVar(&c.recover, "recover", core.GetEnvAsBool("VAPP_GIN_RECOVER", true), "Gin recover behavior control")
	c.fs.StringVar(&c.mode, "mode", core.GetEnv("VAPP_GIN_MODE", gin.ReleaseMode), fmt.Sprintf("Gin mode %s %s %s", gin.ReleaseMode, gin.DebugMode, gin.TestMode))
	if c.isAdmin {
		c.fs.StringVar(&c.port, "port", core.GetEnv("VAPP_ADMIN_PORT", "9480"), "The port for Admin Gin engine to listen on, or via VAPP_ADMIN_PORT env variable, default 9480")
	} else {
		c.fs.StringVar(&c.port, "port", core.GetEnv("VAPP_SVCS_PORT", "9280"), "The port for Gin engine to listen on, or via VAPP_SVCS_PORT env variable, default 9280")
	}
	c.requiredFlags = []string{"port"}
	c.fs.Usage = createUsageFunc(c.fs)
	return c.fs
}

func (c *StartServicesCommand) GetFlags() *flag.FlagSet {
	return c.fs
}

func (c *StartServicesCommand) Name() string {
	return c.name
}

func (c *StartServicesCommand) Description() string {
	return c.description
}

func (c *StartServicesCommand) AreRequiredFlagsPresent() (bool, []string) {
	return anyMissingArguments(c)
}

func (c *StartServicesCommand) Run(ctx core.SystemContext, cfg core.TenantConfig, args []string) core.Err {
	ginCfg := common.GinConfig{Port: c.port, Mode: c.mode, DefaultLocale: c.defaultLocale, Recover: c.recover}
	var err error
	if c.isAdmin {
		err = thesvcs.RunAdminGinEngine(ctx, cfg, ginCfg)
	} else {
		err = thesvcs.RunGinEngine(ctx, cfg, ginCfg)
	}
	if err != nil {
		return core.AsErr(core.ErrSystem, err)
	}
	return nil
}

var startServicesCommand Command
var startAdminCommand Command

func init() {
	startServicesCommand = &StartServicesCommand{
		name:        "startsvcs",
		description: "Start the services for the modules in the configuration",
	}
	startServicesCommand.InitFlags()
	RegisterCommand(startServicesCommand.Name(), startServicesCommand)

	startAdminCommand = &StartServicesCommand{
		name:        "startadmin",
		description: "Start the isolated tenant administration control-plane services (core module only)",
		isAdmin:     true,
	}
	startAdminCommand.InitFlags()
	RegisterCommand(startAdminCommand.Name(), startAdminCommand)
}

package runner

var startServicesCommand Command
var startAdminCommand Command
var startSelfCommand Command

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

	startSelfCommand = &StartServicesCommand{
		name:        "startself",
		description: "Start the isolated customer self-care portal services (/api/:mnemonic/sc/*)",
		isSelf:      true,
	}
	startSelfCommand.InitFlags()
	RegisterCommand(startSelfCommand.Name(), startSelfCommand)
}

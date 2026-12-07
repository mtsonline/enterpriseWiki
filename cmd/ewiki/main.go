// Command ewiki is the Enterprise Wiki server and command line tool.
//
//	ewiki serve              start the server
//	ewiki setup              interactive (or headless) installation
//	ewiki help               list all commands
package main

import (
	"os"

	"github.com/mtsonline/enterprisewiki/internal/cli"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	_ "github.com/mtsonline/enterprisewiki/plugins/all" // compiled-in plugins
)

func main() {
	// Not a command: the host of SDK plugins starts the wiki's own program
	// this way as the launcher that confines a plugin (sdkhost.SandboxMain).
	if len(os.Args) > 1 && os.Args[1] == sdkhost.SandboxArg {
		os.Exit(sdkhost.SandboxMain(os.Args[2:]))
	}
	os.Exit(cli.Main(os.Args[1:]))
}

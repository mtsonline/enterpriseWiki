// Command ewiki is the Enterprise Wiki server and command line tool.
//
//	ewiki serve              start the server
//	ewiki setup              interactive (or headless) installation
//	ewiki help               list all commands
package main

import (
	"os"

	"github.com/mtsonline/enterprisewiki/internal/cli"
	"github.com/mtsonline/enterprisewiki/internal/pluginrunner"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/internal/sdkverify"
	"github.com/mtsonline/enterprisewiki/internal/toolrun"
	_ "github.com/mtsonline/enterprisewiki/plugins/all" // compiled-in plugins
)

func main() {
	// Not a command: the host of SDK plugins starts the wiki's own program
	// this way as the launcher that confines a plugin (sdkhost.SandboxMain).
	if len(os.Args) > 1 && os.Args[1] == sdkhost.SandboxArg {
		os.Exit(sdkhost.SandboxMain(os.Args[2:]))
	}
	// Not a command either: the check of an SDK plugin before it is
	// installed, in a process of its own (sdkverify.Main).
	if len(os.Args) > 1 && os.Args[1] == sdkverify.Arg {
		os.Exit(sdkverify.Main(os.Args[2:]))
	}
	// Not a command either: the probe of the installed SDK plugins with a
	// new program before an update of the wiki, started by the update
	// scripts (sdkverify.ProbeMain).
	if len(os.Args) > 1 && os.Args[1] == sdkverify.ProbeArg {
		os.Exit(sdkverify.ProbeMain(os.Args[2:]))
	}
	// Not a command either: the runner's helper for the files of a plugin,
	// as their owner (pluginrunner.FilesMain).
	if len(os.Args) > 1 && os.Args[1] == pluginrunner.FilesArg {
		os.Exit(pluginrunner.FilesMain(os.Args[2:]))
	}
	// Not a command either: the launcher of external tools that read
	// untrusted files, with the kernel's limits (toolrun.Main).
	if len(os.Args) > 1 && os.Args[1] == toolrun.Arg {
		os.Exit(toolrun.Main(os.Args[2:]))
	}
	toolrun.Enable()
	os.Exit(cli.Main(os.Args[1:]))
}

package server_test

import (
	"os"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/internal/sdkverify"
)

// TestMain: the test program is also the launcher of SDK plugins'
// sandbox, like the wiki's own program (cmd/ewiki).
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == sdkhost.SandboxArg {
		os.Exit(sdkhost.SandboxMain(os.Args[2:]))
	}
	// the check of SDK plugins starts the program anew (TestSDKVerify)
	if len(os.Args) > 1 && os.Args[1] == sdkverify.Arg {
		os.Exit(sdkverify.Main(os.Args[2:]))
	}
	os.Exit(m.Run())
}

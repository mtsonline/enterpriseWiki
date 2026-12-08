package sdkplugins

import (
	"time"

	"github.com/mtsonline/enterprisewiki/sdk/pkg"
)

// OfficialPackageKeys are the project's keys for packages of SDK plugins
// (plan P5b): a package signed with one is official, a partner's key
// endorsed by one is verified. The project owner makes the key of the
// project on his own computer; only its public part comes here. Until then
// the list is empty and no package is official or verified.
var OfficialPackageKeys []pkg.PublicKey

// PackageTrust is what this wiki trusts when it reads a package at now.
// Keys of the organization follow with their trust list (plan P5b, part 2).
func PackageTrust(now time.Time) pkg.Trust {
	return pkg.Trust{Official: OfficialPackageKeys, Now: now}
}

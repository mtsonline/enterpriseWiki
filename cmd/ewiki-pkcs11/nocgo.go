//go:build !cgo || !linux

// Command ewiki-pkcs11 needs cgo and Linux: it loads the PKCS#11 module of
// an HSM and checks the user at the other end of its socket. Build it with
// CGO_ENABLED=1 on Linux (scripts/build-pkcs11.sh).
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "ewiki-pkcs11: built without cgo or not on Linux; build it with CGO_ENABLED=1 on Linux")
	os.Exit(2)
}

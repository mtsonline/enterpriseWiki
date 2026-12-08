// Command ewiki-plugin builds the package of an SDK plugin (.ewp) for the
// wiki, without the wiki:
//
//	ewiki-plugin pack DIR OUT.ewp    pack a plugin laid out in DIR
//	ewiki-plugin check FILE.ewp      read a package as the wiki does
//
// The layout of DIR and the rules of the package are in package pkg.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/mtsonline/enterprisewiki/sdk/manifest"
	"github.com/mtsonline/enterprisewiki/sdk/pkg"
)

const usage = `usage: ewiki-plugin pack DIR OUT.ewp
       ewiki-plugin check FILE.ewp`

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "ewiki-plugin:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	switch {
	case len(args) == 3 && args[0] == "pack":
		return packTo(args[1], args[2], out)
	case len(args) == 2 && args[0] == "check":
		return check(args[1], out)
	}
	return errors.New(usage)
}

// packTo checks the manifest, packs DIR and checks the result like the
// wiki; a package that would be refused is not left behind.
func packTo(dir, dest string, out io.Writer) error {
	raw, err := os.ReadFile(filepath.Join(dir, pkg.ManifestYAML)) // #nosec G304 G703 -- the developer's own directory, named on the command line
	if err != nil {
		return err
	}
	if _, err := manifest.Load(raw); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".ewp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := pkg.PackDir(dir, tmp); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := check(tmp.Name(), io.Discard); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), dest); err != nil { // #nosec G703 -- the package file the developer names on the command line
		return err
	}
	fmt.Fprintln(out, "packed", dest)
	return nil
}

// check reads a package with the SDK's limits and lists its files.
func check(file string, out io.Writer) error {
	f, err := os.Open(file) // #nosec G304 G703 -- a file the developer names on the command line
	if err != nil {
		return err
	}
	defer f.Close()
	p, err := pkg.Read(f, pkg.DefaultLimits(), nil)
	if err != nil {
		return err
	}
	mf, err := manifest.Load(p.Manifest)
	if err != nil {
		return err
	}
	if err := p.CheckID(mf.GetId()); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s %s\n", mf.GetId(), mf.GetVersion())
	for _, path := range p.Paths() {
		fmt.Fprintf(out, "  %s  %d bytes\n", path, p.Sizes[path])
	}
	return nil
}

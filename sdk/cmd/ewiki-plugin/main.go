// Command ewiki-plugin is the tool of the developers of SDK plugins: it
// makes a new plugin, checks it and builds its package (.ewp) for the
// wiki, without the wiki:
//
//	ewiki-plugin new [--module PATH] [--author NAME] [--sdk DIR] ID [DIR]
//	                                 a new plugin that builds and passes
//	                                 lint and its own tests
//	ewiki-plugin lint [--strict] DIR check a plugin like the wiki, and the
//	                                 rules of the project (texts in English
//	                                 and German, permissive licence, numbered
//	                                 migrations, no secrets, gofmt, go vet)
//	ewiki-plugin test [--program FILE] [--database URL] DIR
//	                                 run the plugin as the wiki does:
//	                                 handshake, Start, Ping, every GET
//	                                 action without parameters against the
//	                                 manifest, Stop, end
//	ewiki-plugin pack DIR OUT.ewp    pack a plugin laid out in DIR
//	ewiki-plugin check FILE.ewp      read a package as the wiki does
//	ewiki-plugin keygen NAME         make a signing key: NAME.key (secret), NAME.pub
//	ewiki-plugin sign FILE.ewp NAME.key [ENDORSEMENT.json]
//	                                 sign a package (a partner adds the
//	                                 project's endorsement of its key)
//	ewiki-plugin endorse PROJECT.key PARTNER.pub PARTNER-NAME YYYY-MM-DD NAMESPACE...
//	                                 the project endorses a partner's key
//	                                 (level verified), written to stdout
//	ewiki-plugin revoke PROJECT.key SERIAL ENTRIES.json
//	                                 the project's revocation list, written
//	                                 to stdout (ENTRIES.json: a list of
//	                                 {"plugin", "versions", "reason"} or
//	                                 {"key", "reason"})
//
// The layout of DIR and the rules of the package and its signature are in
// package pkg.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/mtsonline/enterprisewiki/sdk/manifest"
	"github.com/mtsonline/enterprisewiki/sdk/pkg"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

const usage = `usage: ewiki-plugin new [--module PATH] [--author NAME] [--sdk DIR] ID [DIR]
       ewiki-plugin lint [--strict] DIR
       ewiki-plugin test [--program FILE] [--database URL] DIR
       ewiki-plugin pack DIR OUT.ewp
       ewiki-plugin check FILE.ewp
       ewiki-plugin keygen NAME
       ewiki-plugin sign FILE.ewp NAME.key [ENDORSEMENT.json] [--key-change CHANGE.json]
       ewiki-plugin key-change OLD.key NEW.key PLUGIN-ID
       ewiki-plugin endorse PROJECT.key PARTNER.pub PARTNER-NAME YYYY-MM-DD NAMESPACE...
       ewiki-plugin revoke PROJECT.key SERIAL ENTRIES.json`

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "ewiki-plugin:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	switch {
	case len(args) >= 1 && args[0] == "new":
		return newPlugin(args[1:], out)
	case len(args) >= 1 && args[0] == "lint":
		return lint(args[1:], out)
	case len(args) >= 1 && args[0] == "test":
		return testPlugin(args[1:], out)
	case len(args) == 3 && args[0] == "pack":
		return packTo(args[1], args[2], out)
	case len(args) == 2 && args[0] == "check":
		return check(args[1], out)
	case len(args) == 2 && args[0] == "keygen":
		return keygen(args[1], out)
	case len(args) >= 3 && len(args) <= 6 && args[0] == "sign":
		return sign(args[1], args[2], args[3:], out)
	case len(args) == 4 && args[0] == "key-change":
		return keyChange(args[1], args[2], args[3], out)
	case len(args) == 4 && args[0] == "revoke":
		return revoke(args[1], args[2], args[3], out)
	case len(args) >= 6 && args[0] == "endorse":
		return endorse(args[1], args[2], args[3], args[4], args[5:], out)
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
	if err := p.CheckMigrations(mf.GetDatabase()); err != nil {
		return err
	}
	if err := p.CheckLanguages(languageFiles(mf)); err != nil {
		return err
	}
	if err := p.CheckUIScripts(uiScripts(mf)); err != nil {
		return err
	}
	if err := p.CheckUIImages(uiImages(mf)); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s %s\n", mf.GetId(), mf.GetVersion())
	s, key, err := p.Signer(mf.GetId(), mf.GetVersion())
	switch {
	case err != nil:
		return err
	case s == nil:
		fmt.Fprintln(out, "  unsigned (runs only in the development mode)")
	case s.Endorsement != nil:
		fmt.Fprintf(out, "  signed with key %s of %s, endorsed until %s by key %s\n", key.ID(), s.Endorsement.Partner,
			s.Endorsement.Expires, mustID(s.Endorsement.By))
	default:
		fmt.Fprintf(out, "  signed with key %s\n", key.ID())
	}
	if s != nil && s.KeyChange != nil {
		fmt.Fprintf(out, "  the key follows key %s for %s since %s\n", mustID(s.KeyChange.Old), s.KeyChange.Plugin, s.KeyChange.Date)
	}
	for _, path := range p.Paths() {
		fmt.Fprintf(out, "  %s  %d bytes\n", path, p.Sizes[path])
	}
	return nil
}

// mustID names a key given in base64 (checked when the signature was read).
func mustID(b64 string) string {
	k, err := pkg.ParsePublicKey(b64)
	if err != nil {
		return "(invalid)"
	}
	return k.ID()
}

// keygen writes a new signing key: NAME.key readable only by its owner,
// NAME.pub to hand out. Existing files are never overwritten.
func keygen(name string, out io.Writer) error {
	k, err := pkg.GenerateKey()
	if err != nil {
		return err
	}
	if err := writeNew(name+".key", k.MarshalPrivateKey(), 0o600); err != nil {
		return err
	}
	if err := writeNew(name+".pub", []byte(k.Public().String()+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "key %s: keep %s.key secret, hand out %s.pub\n", k.Public().ID(), name, name)
	return nil
}

func writeNew(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode) // #nosec G304 G703 -- a file the developer names on the command line
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func readKey(path string) (*pkg.PrivateKey, error) {
	b, err := os.ReadFile(path) // #nosec G304 G703 -- a file the developer names on the command line
	if err != nil {
		return nil, err
	}
	return pkg.ParsePrivateKey(b)
}

// sign signs the package in place (through a temporary file, so a failed
// signing leaves the package as it was).
func sign(file, keyFile string, rest []string, out io.Writer) error {
	key, err := readKey(keyFile)
	if err != nil {
		return err
	}
	// the options: an endorsement and --key-change CHANGE.json
	var endorsement, change string
	for i := 0; i < len(rest); i++ {
		switch {
		case rest[i] == "--key-change" && i+1 < len(rest) && change == "":
			change = rest[i+1]
			i++
		case endorsement == "" && rest[i] != "--key-change":
			endorsement = rest[i]
		default:
			return errors.New(usage)
		}
	}
	var o pkg.SignOptions
	if endorsement != "" {
		o.Endorsement = &pkg.Endorsement{}
		if err := readJSON(endorsement, o.Endorsement); err != nil {
			return err
		}
	}
	if change != "" {
		o.KeyChange = &pkg.KeyChange{}
		if err := readJSON(change, o.KeyChange); err != nil {
			return err
		}
	}
	in, err := os.Open(file) // #nosec G304 G703 -- a file the developer names on the command line
	if err != nil {
		return err
	}
	defer in.Close()
	p, err := pkg.Read(in, pkg.DefaultLimits(), nil)
	if err != nil {
		return err
	}
	mf, err := manifest.Load(p.Manifest)
	if err != nil {
		return err
	}
	if _, err := in.Seek(0, io.SeekStart); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".ewp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := pkg.SignWith(in, tmp, mf.GetId(), mf.GetVersion(), key, o, pkg.DefaultLimits()); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), file); err != nil { // #nosec G703 -- the package file the developer names on the command line
		return err
	}
	fmt.Fprintf(out, "signed %s %s with key %s\n", mf.GetId(), mf.GetVersion(), key.Public().ID())
	return nil
}

// readJSON reads a JSON file the developer names on the command line.
func readJSON(file string, v any) error {
	b, err := os.ReadFile(file) // #nosec G304 G703 -- a file the developer names on the command line
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	return nil
}

// keyChange writes the publisher's change from the old key to the new one
// for a plugin, signed by both (for sign --key-change).
func keyChange(oldFile, newFile, id string, out io.Writer) error {
	oldKey, err := readKey(oldFile)
	if err != nil {
		return err
	}
	newKey, err := readKey(newFile)
	if err != nil {
		return err
	}
	c, err := pkg.ChangeKey(oldKey, newKey, id, time.Now())
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(c)
}

// endorse writes the project's endorsement of a partner's key.
func endorse(projectKey, partnerPub, partner, last string, namespaces []string, out io.Writer) error {
	key, err := readKey(projectKey)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(partnerPub) // #nosec G304 G703 -- a file the project names on the command line
	if err != nil {
		return err
	}
	pub, err := pkg.ParsePublicKey(string(b))
	if err != nil {
		return err
	}
	day, err := time.Parse(time.DateOnly, last)
	if err != nil {
		return errors.New("the last day as YYYY-MM-DD")
	}
	e, err := pkg.Endorse(key, partner, pub, namespaces, day)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(e)
}

// revoke writes the project's revocation list with the entries of a file.
func revoke(projectKey, serial, entriesFile string, out io.Writer) error {
	key, err := readKey(projectKey)
	if err != nil {
		return err
	}
	n, err := strconv.ParseInt(serial, 10, 64)
	if err != nil {
		return errors.New("the serial number of the list (from 1, higher than the last one)")
	}
	b, err := os.ReadFile(entriesFile) // #nosec G304 G703 -- a file the project names on the command line
	if err != nil {
		return err
	}
	var entries []pkg.Revocation
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&entries); err != nil {
		return fmt.Errorf("%s: %w", entriesFile, err)
	}
	list, err := pkg.Revoke(key, n, time.Now(), entries)
	if err != nil {
		return err
	}
	_, err = out.Write(list)
	return err
}

// uiScripts are the scripts of views the manifest names (ui, way 2).
func uiScripts(mf *pluginv1.Manifest) []string {
	var out []string
	for _, d := range mf.GetUi() {
		if d.GetAsset() != "" {
			out = append(out, d.GetAsset())
		}
	}
	return out
}

// uiImages are the pictures of canvases the manifest names (ui: images).
func uiImages(mf *pluginv1.Manifest) []string {
	var out []string
	for _, d := range mf.GetUi() {
		out = append(out, d.GetImages()...)
	}
	return out
}

// languageFiles are the files of texts the manifest names (languages).
func languageFiles(mf *pluginv1.Manifest) []string {
	var out []string
	for _, l := range mf.GetLanguages() {
		out = append(out, l.GetFile())
	}
	return out
}

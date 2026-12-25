//go:build linux

package sdkhost

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"sort"

	"golang.org/x/sys/unix"
)

// Access for a plugin with a user of its own (a runner with --uid-range):
// the wiki keeps owning the plugin's directory, the run's directory and
// its sockets, and opens them to exactly the plugin's user with POSIX
// access control lists (ACLs). No group is shared, so another plugin, with
// another user, gets nothing, even if its sandbox were broken. Setting an
// ACL needs no privilege: the owner may. A file system without ACLs
// refuses the start with a reason; nothing runs half open.

// ACL tags and the version of the extended attribute
// (linux/posix_acl_xattr.h).
const (
	aclVersion  = 2
	aclUserObj  = 0x01
	aclUser     = 0x02
	aclGroupObj = 0x04
	aclMask     = 0x10
	aclOther    = 0x20
	aclNoID     = 0xffffffff
)

type aclEntry struct {
	tag  uint16
	perm uint16
	id   uint32
}

// encodeACL is the extended attribute of entries, sorted as the kernel
// requires (by tag, then id).
func encodeACL(entries []aclEntry) []byte {
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].tag != entries[j].tag {
			return entries[i].tag < entries[j].tag
		}
		return entries[i].id < entries[j].id
	})
	b := binary.LittleEndian.AppendUint32(nil, aclVersion)
	for _, e := range entries {
		b = binary.LittleEndian.AppendUint16(b, e.tag)
		b = binary.LittleEndian.AppendUint16(b, e.perm)
		b = binary.LittleEndian.AppendUint32(b, e.id)
	}
	return b
}

// userACL is the list for the owner (the wiki) and the plugin's user with
// perm (7 for directories, 6 for sockets); the group and everybody else
// get nothing.
func userACL(pluginUID int, perm uint16, extra ...int) []aclEntry {
	entries := []aclEntry{
		{aclUserObj, perm, aclNoID},
		{aclUser, perm, uint32(pluginUID)}, // #nosec G115 -- a user id of the runner's range (ParseUIDRange: below 2^31)
		{aclGroupObj, 0, aclNoID},
		{aclMask, perm, aclNoID},
		{aclOther, 0, aclNoID},
	}
	for _, uid := range extra {
		entries = append(entries, aclEntry{aclUser, perm, uint32(uid)}) // #nosec G115 -- the wiki's own user id
	}
	return entries
}

// openToUser gives the plugin's user access to path (a directory or a
// socket the wiki owns) and nobody else. A directory also gets the same
// list as the default for what is made inside, with the wiki's user named
// as well: what the plugin makes there stays reachable for the wiki as far
// as the mode it is made with allows.
//
// keeper also names the runner's own user in the list of the directory
// (not in its default, not for sockets).
func openToUser(path string, u *ProcessUser, keeper bool) error {
	if u == nil || u.UID <= 0 {
		return errors.New("no user of the plugin")
	}
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	perm := uint16(6)
	if st.IsDir() {
		perm = 7
	}
	var extra []int
	if keeper && st.IsDir() && u.Keeper > 0 {
		extra = append(extra, u.Keeper)
	}
	if err := unix.Lsetxattr(path, "system.posix_acl_access", encodeACL(userACL(u.UID, perm, extra...)), 0); err != nil {
		return aclError(path, err)
	}
	if st.IsDir() {
		if err := unix.Lsetxattr(path, "system.posix_acl_default", encodeACL(userACL(u.UID, perm, os.Getuid())), 0); err != nil {
			return aclError(path, err)
		}
	}
	return nil
}

func aclError(path string, err error) error {
	if errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOTSUP) {
		return fmt.Errorf("%s: the file system has no access control lists (ACLs), which plugins with users of their own need", path)
	}
	return fmt.Errorf("%s: access control list: %w", path, err)
}

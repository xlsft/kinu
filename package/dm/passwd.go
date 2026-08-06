package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// User is an account record assembled from /etc/passwd and /etc/group.
type User struct {
	Name   string
	UID    uint32
	GID    uint32   // primary group
	Groups []uint32 // supplementary groups, primary excluded
	Home   string
	Shell  string
}

// parsePasswd reads passwd(5) records from file contents.
func parsePasswd(data string) []User {
	var out []User
	for line := range strings.SplitSeq(data, "\n") {
		f := strings.Split(line, ":")
		if len(f) < 7 || f[0] == "" {
			continue
		}
		uid, err1 := strconv.ParseUint(f[2], 10, 32)
		gid, err2 := strconv.ParseUint(f[3], 10, 32)
		if err1 != nil || err2 != nil {
			continue
		}
		out = append(out, User{
			Name:  f[0],
			UID:   uint32(uid),
			GID:   uint32(gid),
			Home:  f[5],
			Shell: f[6],
		})
	}
	return out
}

// parseGroup returns the supplementary group IDs name belongs to,
// reading group(5) records from file contents.
func parseGroup(data, name string) []uint32 {
	var out []uint32
	for line := range strings.SplitSeq(data, "\n") {
		f := strings.Split(line, ":")
		if len(f) < 4 {
			continue
		}
		if !slicesContain(strings.Split(f[3], ","), name) {
			continue
		}
		if gid, err := strconv.ParseUint(f[2], 10, 32); err == nil {
			out = append(out, uint32(gid))
		}
	}
	return out
}

func slicesContain(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// LookupUser resolves name in the passwd and group files at the given
// paths and fills in the account record.
func LookupUser(passwdPath, groupPath, name string) (*User, error) {
	data, err := os.ReadFile(passwdPath)
	if err != nil {
		return nil, fmt.Errorf("dm: read passwd: %w", err)
	}
	for _, u := range parsePasswd(string(data)) {
		if u.Name != name {
			continue
		}
		if gdata, err := os.ReadFile(groupPath); err == nil {
			u.Groups = parseGroup(string(gdata), name)
		}
		return &u, nil
	}
	return nil, fmt.Errorf("dm: unknown user %q", name)
}

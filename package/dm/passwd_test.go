package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLookupUser(t *testing.T) {
	dir := t.TempDir()
	passwd := `root:x:0:0:root:/root:/bin/bash
daemon:x:1:1:daemon:/usr/sbin:/usr/sbin/nologin
alice:x:1000:1000:Alice:/home/alice:/bin/sh
badline:x:notanumber
`
	group := `root:x:0:
wheel:x:10:alice,root
audio:x:29:alice
alice:x:1000:
`
	pp := filepath.Join(dir, "passwd")
	gp := filepath.Join(dir, "group")
	if err := os.WriteFile(pp, []byte(passwd), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gp, []byte(group), 0o644); err != nil {
		t.Fatal(err)
	}

	u, err := LookupUser(pp, gp, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if u.UID != 1000 || u.GID != 1000 || u.Home != "/home/alice" || u.Shell != "/bin/sh" {
		t.Errorf("bad record: %+v", u)
	}
	want := []uint32{10, 29}
	if len(u.Groups) != len(want) {
		t.Fatalf("groups = %v, want %v", u.Groups, want)
	}
	for i := range want {
		if u.Groups[i] != want[i] {
			t.Fatalf("groups = %v, want %v", u.Groups, want)
		}
	}

	if _, err := LookupUser(pp, gp, "mallory"); err == nil {
		t.Error("unknown user resolved")
	}
	if _, err := LookupUser(pp, gp, "badline"); err == nil {
		t.Error("malformed line resolved")
	}
}

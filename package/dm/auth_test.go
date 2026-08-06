package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Test vectors from Ulrich Drepper's sha-crypt specification.
func TestCrypt(t *testing.T) {
	cases := []struct {
		key, setting, want string
	}{
		{
			"Hello world!",
			"$6$saltstring",
			"$6$saltstring$svn8UoSVapNtMuq1ukKS4tPQd8iKwSMHWjl/O817G3uBnIFNjnQJuesI68u4OTLiBFdcbYEdFCoEOfaS35inz1",
		},
		{
			"Hello world!",
			"$5$saltstring",
			"$5$saltstring$5B8vYYiY.CVt1RlTTf8KbXBH3hsxY/GNooZaBBGWEc5",
		},
	}
	for _, c := range cases {
		got, err := crypt(c.key, c.setting)
		if err != nil {
			t.Fatalf("crypt(%q, %q): %v", c.key, c.setting, err)
		}
		if got != c.want {
			t.Errorf("crypt(%q, %q) = %q, want %q", c.key, c.setting, got, c.want)
		}
	}
}

func TestCryptRoundTrip(t *testing.T) {
	setting, err := crypt("hunter2", "$6$rounds=7000$somesalt")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := crypt("hunter2", setting); err != nil || got != setting {
		t.Errorf("round trip = %q, %v; want %q", got, err, setting)
	}
	if got, _ := crypt("hunter3", setting); got == setting {
		t.Error("different key produced the same hash")
	}
}

func TestCryptUnsupported(t *testing.T) {
	if _, err := crypt("x", "$y$j9T$whatever"); err == nil {
		t.Error("yescrypt setting should be rejected")
	}
	if _, err := crypt("x", "plain"); err == nil {
		t.Error("bare string should be rejected")
	}
}

func TestVerifyPassword(t *testing.T) {
	shadow := `# comment
root:!locked:19000:0:99999:7:::
alice:$6$saltstring$svn8UoSVapNtMuq1ukKS4tPQd8iKwSMHWjl/O817G3uBnIFNjnQJuesI68u4OTLiBFdcbYEdFCoEOfaS35inz1:19000:0:99999:7:::
bob::19000:0:99999:7:::
`
	path := filepath.Join(t.TempDir(), "shadow")
	if err := os.WriteFile(path, []byte(shadow), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := VerifyPassword(path, "alice", "Hello world!"); err != nil {
		t.Errorf("valid password rejected: %v", err)
	}
	if err := VerifyPassword(path, "alice", "wrong"); err == nil {
		t.Error("wrong password accepted")
	}
	if err := VerifyPassword(path, "root", "anything"); err == nil {
		t.Error("locked account accepted")
	}
	if err := VerifyPassword(path, "bob", ""); err == nil {
		t.Error("passwordless account accepted")
	}
	if err := VerifyPassword(path, "mallory", "x"); err == nil {
		t.Error("unknown user accepted")
	}
}

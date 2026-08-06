// Package main implements kinu's display manager: a tty greeter that
// authenticates users against the system shadow database and starts
// their session.
package main

import (
	"crypto/sha256"
	"crypto/sha512"
	"errors"
	"fmt"
	"hash"
	"os"
	"strconv"
	"strings"
)

// cryptAlgorithm describes one of the sha2-crypt password schemes.
type cryptAlgorithm struct {
	id    string // magic prefix, e.g. "$6$"
	new   func() hash.Hash
	size  int      // digest size in bytes
	perms [][4]int // digest byte indices per base64 group; -1 is a literal zero
}

var (
	sha512Crypt = cryptAlgorithm{
		id: "$6$", new: sha512.New, size: 64,
		perms: [][4]int{
			{0, 21, 42, 4}, {22, 43, 1, 4}, {44, 2, 23, 4},
			{3, 24, 45, 4}, {25, 46, 4, 4}, {47, 5, 26, 4},
			{6, 27, 48, 4}, {28, 49, 7, 4}, {50, 8, 29, 4},
			{9, 30, 51, 4}, {31, 52, 10, 4}, {53, 11, 32, 4},
			{12, 33, 54, 4}, {34, 55, 13, 4}, {56, 14, 35, 4},
			{15, 36, 57, 4}, {37, 58, 16, 4}, {59, 17, 38, 4},
			{39, 18, 60, 4}, {40, 61, 19, 4}, {62, 20, 41, 4},
			{-1, -1, 63, 2},
		},
	}
	sha256Crypt = cryptAlgorithm{
		id: "$5$", new: sha256.New, size: 32,
		perms: [][4]int{
			{0, 10, 20, 4}, {21, 1, 11, 4}, {12, 22, 2, 4},
			{3, 13, 23, 4}, {24, 4, 14, 4}, {15, 25, 5, 4},
			{6, 16, 26, 4}, {27, 7, 17, 4}, {18, 28, 8, 4},
			{9, 19, 29, 4}, {-1, 31, 30, 3},
		},
	}
)

const itoa64 = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

const (
	defaultRounds = 5000
	minRounds     = 1000
	maxRounds     = 999999999
)

// ErrBadHash is returned for malformed or unsupported shadow entries.
var ErrBadHash = errors.New("dm: unsupported or malformed password hash")

// crypt computes the password hash of key for the given setting
// string: yescrypt ("$y$", see yescrypt.go) or sha256-crypt /
// sha512-crypt (magic, optional rounds and salt), following Ulrich
// Drepper's specification.
func crypt(key string, setting string) (string, error) {
	if strings.HasPrefix(setting, yescryptPrefix) {
		return yescryptCrypt(key, setting)
	}
	var alg *cryptAlgorithm
	switch {
	case strings.HasPrefix(setting, sha512Crypt.id):
		alg = &sha512Crypt
	case strings.HasPrefix(setting, sha256Crypt.id):
		alg = &sha256Crypt
	default:
		return "", ErrBadHash
	}

	rest := setting[len(alg.id):]
	rounds := defaultRounds
	if s, ok := strings.CutPrefix(rest, "rounds="); ok {
		num, tail, _ := strings.Cut(s, "$")
		n, err := strconv.Atoi(num)
		if err != nil {
			return "", ErrBadHash
		}
		rounds = min(max(n, minRounds), maxRounds)
		rest = tail
	}
	salt, _, _ := strings.Cut(rest, "$")
	if len(salt) > 16 {
		salt = salt[:16]
	}
	if salt == "" {
		return "", ErrBadHash
	}
	digest := sha2Crypt(alg, []byte(key), []byte(salt), rounds)

	var sb strings.Builder
	sb.WriteString(alg.id)
	if rounds != defaultRounds {
		fmt.Fprintf(&sb, "rounds=%d$", rounds)
	}
	sb.WriteString(salt)
	sb.WriteByte('$')
	var d [64]byte
	copy(d[:], digest)
	at := func(i int) byte {
		if i < 0 {
			return 0
		}
		return d[i]
	}
	for _, p := range alg.perms {
		b64From24bit(&sb, at(p[0]), at(p[1]), at(p[2]), p[3])
	}
	return sb.String(), nil
}

// sha2Crypt is the shared core of the sha256/sha512-crypt schemes.
func sha2Crypt(alg *cryptAlgorithm, key, salt []byte, rounds int) []byte {
	h := alg.new()

	// Digest B.
	h.Write(key)
	h.Write(salt)
	h.Write(key)
	b := h.Sum(nil)

	// Digest A.
	h.Reset()
	h.Write(key)
	h.Write(salt)
	for i := len(key); i > 0; i -= alg.size {
		n := min(i, alg.size)
		h.Write(b[:n])
	}
	for i := len(key); i > 0; i >>= 1 {
		if i&1 == 1 {
			h.Write(b)
		} else {
			h.Write(key)
		}
	}
	a := h.Sum(nil)

	// Byte sequence P: digest of the key repeated len(key) times,
	// expanded to len(key) bytes.
	h.Reset()
	for range len(key) {
		h.Write(key)
	}
	p := repeatBytes(h.Sum(nil), len(key))

	// Byte sequence S: digest of the salt repeated 16+a[0] times,
	// expanded to len(salt) bytes.
	h.Reset()
	for range 16 + int(a[0]) {
		h.Write(salt)
	}
	s := repeatBytes(h.Sum(nil), len(salt))

	digest := a
	for i := range rounds {
		h.Reset()
		if i&1 == 1 {
			h.Write(p)
		} else {
			h.Write(digest)
		}
		if i%3 != 0 {
			h.Write(s)
		}
		if i%7 != 0 {
			h.Write(p)
		}
		if i&1 == 1 {
			h.Write(digest)
		} else {
			h.Write(p)
		}
		digest = h.Sum(digest[:0])
	}
	return digest
}

// repeatBytes tiles src until it fills n bytes.
func repeatBytes(src []byte, n int) []byte {
	out := make([]byte, 0, n)
	for len(out) < n {
		out = append(out, src...)
	}
	return out[:n]
}

// b64From24bit emits n characters of the crypt base64 alphabet for the
// 24-bit group (c2<<16 | c1<<8 | c0), least significant digit first.
func b64From24bit(sb *strings.Builder, c2, c1, c0 byte, n int) {
	v := uint32(c2)<<16 | uint32(c1)<<8 | uint32(c0)
	for range n {
		sb.WriteByte(itoa64[v&0x3f])
		v >>= 6
	}
}

// shadowEntry is one line of /etc/shadow. Only the fields the greeter
// needs are kept.
type shadowEntry struct {
	Name string
	Hash string
}

// parseShadow reads shadow(5) records from file contents.
func parseShadow(data string) []shadowEntry {
	var out []shadowEntry
	for line := range strings.Lines(data) {
		name, rest, _ := strings.Cut(line, ":")
		hash, _, _ := strings.Cut(rest, ":")
		if name == "" {
			continue
		}
		out = append(out, shadowEntry{Name: name, Hash: hash})
	}
	return out
}

// lookupShadow returns the shadow entry for name, or nil.
func lookupShadow(entries []shadowEntry, name string) *shadowEntry {
	for i := range entries {
		if entries[i].Name == name {
			return &entries[i]
		}
	}
	return nil
}

// VerifyPassword checks password against the user's record in the
// shadow file at path. Accounts without a usable password hash
// (locked, passwordless, or using an unsupported scheme) never match.
func VerifyPassword(path, name, password string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("dm: read shadow: %w", err)
	}
	e := lookupShadow(parseShadow(string(data)), name)
	if e == nil {
		return errors.New("dm: no shadow entry")
	}
	if e.Hash == "" || strings.HasPrefix(e.Hash, "!") || strings.HasPrefix(e.Hash, "*") {
		return errors.New("dm: account has no usable password")
	}
	got, err := crypt(password, e.Hash)
	if err != nil {
		return err
	}
	if got != e.Hash {
		return errors.New("dm: wrong password")
	}
	return nil
}

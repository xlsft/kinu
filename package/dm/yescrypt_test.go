package main

import (
	"strings"
	"testing"
)

// Test vectors generated with the system libcrypt (libxcrypt):
//
//	python3 -c 'import ctypes; lib = ctypes.CDLL("libcrypt.so.2"); \
//	    lib.crypt.restype = ctypes.c_char_p; \
//	    print(lib.crypt(b"password", b"$y$j9T$F5Jx5fExrKuPp53xLKQtr1"))'
//
// The settings cover the prehashing and plain KDF paths, p > 1, t > 0,
// different N and r, salts from 1 to 64 bytes, and empty, long and
// UTF-8 passwords.
func TestYescrypt(t *testing.T) {
	cases := []struct {
		key, setting, want string
	}{
		// The default libxcrypt setting (N=2^12, r=32, p=1, prehash).
		{
			"password",
			"$y$j9T$F5Jx5fExrKuPp53xLKQtr1",
			"$y$j9T$F5Jx5fExrKuPp53xLKQtr1$1dUwUiwUrDJCubrs2ePOH31QZ4PUFwalRkKVpyBevO/",
		},
		{
			"password",
			"$y$j9T$/6k.2IU/5UE08g.1Bsk1E.",
			"$y$j9T$/6k.2IU/5UE08g.1Bsk1E.$B7snXmbbjt9CYMcug1cFY9elwVKf0kRDJ26u6MDoMf5",
		},
		// Empty password (N=2^8, r=8, no prehash).
		{
			"",
			"$y$j45$/6k.2IU/5U.",
			"$y$j45$/6k.2IU/5U.$b4Td.Qf2AR0lWYaKKv3IP1ZoFVmCHS2kJI0obU35BT7",
		},
		{
			"a",
			"$y$j45$/6k.2IU/5U.",
			"$y$j45$/6k.2IU/5U.$ZvSN.ty2epOCCiF5Dl1lHlz.aolqwKOx6dW5RvzCGHD",
		},
		// Password longer than one SHA-256 block.
		{
			strings.Repeat("x", 100),
			"$y$j55$/6k.2IU/5UE08g.1Bsk1E.",
			"$y$j55$/6k.2IU/5UE08g.1Bsk1E.$t.Pp3S9huV3vDBWF2okEP2ebiSeG5Iw5febgEExmsC8",
		},
		// UTF-8 password, 18-byte salt.
		{
			"пароль-üñï",
			"$y$j5T$/6k.2IU/5UE08g.1Bsk1E2V2HEF3KQ/4",
			"$y$j5T$/6k.2IU/5UE08g.1Bsk1E2V2HEF3KQ/4$AzNYqYs8XgI8EU/hXfTc0yBO60Ot/FA4a3oZvEnjk.2",
		},
		{
			"prehash-path",
			"$y$j9T$/6k.2IU/5UE08g.1Bsk1E.",
			"$y$j9T$/6k.2IU/5UE08g.1Bsk1E.$ElM/4adGVGPsPwldJB3uavph/DgvXDDnUKJ3jvkVPL/",
		},
		// p=2 (N=2^9, r=8, no prehash).
		{
			"parallel",
			"$y$j65..$/6k.2IU/5UE08g.1",
			"$y$j65..$/6k.2IU/5UE08g.1$E8AVp76jkcUI7uTekJdIBbrOErMRLoifbYT2dSs.YeB",
		},
		// p=2 with prehashing (N=2^13, r=32).
		{
			"parallel-prehash",
			"$y$jAT..$/6k.2IU/5UE08g.1Bsk1E.",
			"$y$jAT..$/6k.2IU/5UE08g.1Bsk1E.$.tYrO.bHgej69KRlta0BxGDV9FA.s9e/SKAd9i3pwT5",
		},
		// t=2 time factor.
		{
			"time-factor",
			"$y$j55//$/6k.2IU/5UE08g.1Bsk1E.",
			"$y$j55//$/6k.2IU/5UE08g.1Bsk1E.$Bz9u9cq7DbMuxrwT4ZhDXhj35mnxLmp2su3EXNP/JtC",
		},
		// p=3 and t=1 combined.
		{
			"time-parallel",
			"$y$j650/.$/6k.2IU/5UE08g.1Bsk1E.",
			"$y$j650/.$/6k.2IU/5UE08g.1Bsk1E.$n0B3Lz1W6iu2hssEttYl188QGt2UqbtZNSzpqhcwTKA",
		},
		// r=64.
		{
			"big-r",
			"$y$j3kD$/6k.2IU/5UE08g.1Bsk1E.",
			"$y$j3kD$/6k.2IU/5UE08g.1Bsk1E.$Jisji3.tIF9t6J/0soxhmt761E5WwptbBsetuzMKyn8",
		},
		// 1-byte salt.
		{
			"short-salt",
			"$y$j45$/.",
			"$y$j45$/.$9InDzO2oA9d6E2HBsSz65142kLue3x/99ttKKDwNJP7",
		},
		// 64-byte salt (the maximum).
		{
			"max-salt",
			"$y$j45$/6k.2IU/5UE08g.1Bsk1E2V2HEF3KQ/4Ncl4QoV5T.G6WA07ZMm7cYW8fkG9iw0Al6nAoIXBrUHCug1DxsnD./",
			"$y$j45$/6k.2IU/5UE08g.1Bsk1E2V2HEF3KQ/4Ncl4QoV5T.G6WA07ZMm7cYW8fkG9iw0Al6nAoIXBrUHCug1DxsnD./$ugU4h4HlK6C9xxf3mBFCGKcwcTX8Ha5DZaMAzInuX6A",
		},
		// Minimal accepted parameters (N=4 and N=8).
		{
			"pw",
			"$y$j/4$abcd",
			"$y$j/4$abcd$yRJ2dnOlispHjbfu/Ir.iPSTvpEOmNYkZvZSh0xByk2",
		},
		{
			"pw",
			"$y$j04$abcd",
			"$y$j04$abcd$xfpiu2XHejjQeupuxjEjtWb0nLl1GwIrTQitbe5thR0",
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

func TestYescryptRoundTrip(t *testing.T) {
	setting := "$y$j65..$/6k.2IU/5UE08g.1$E8AVp76jkcUI7uTekJdIBbrOErMRLoifbYT2dSs.YeB"
	if got, err := crypt("parallel", setting); err != nil || got != setting {
		t.Errorf("round trip = %q, %v; want %q", got, err, setting)
	}
	if got, _ := crypt("parallem", setting); got == setting {
		t.Error("different key produced the same hash")
	}
}

func TestYescryptBadSettings(t *testing.T) {
	settings := []string{
		"$y$",                               // no params at all
		"$y$j",                              // missing N and r
		"$y$j9",                             // missing r
		"$y$j9T",                            // missing '$'
		"$y$K9T$somesalt",                   // unsupported pwxform flavor
		"$y$j9T$" + strings.Repeat("A", 22), // salt with nonzero padding bits
		"$y$j9T$нек_base64",                 // invalid salt characters
	}
	for _, s := range settings {
		if _, err := crypt("x", s); err == nil {
			t.Errorf("crypt(%q, %q): want error", "x", s)
		}
	}
}

package main

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/binary"
	"strings"
)

// This file is a pure Go port of the yescrypt reference implementation
// (yescrypt-ref.c and yescrypt-common.c by Colin Percival and Alexander
// Peslyak, BSD-licensed, https://github.com/openwall/yescrypt), covering
// what the dm needs to verify "$y$" shadow hashes: the setting string
// parsing, the KDF in YESCRYPT_RW default flavor, and the hash encoding.

// yescrypt flags, see yescrypt.h.
const (
	yescryptWORM       = 0x001
	yescryptRW         = 0x002
	yescryptRWFlavor   = 0x3fc // YESCRYPT_RW_FLAVOR_MASK
	yescryptRWDefaults = 0x0b6 // RW | ROUNDS_6 | GATHER_4 | SIMPLE_2 | SBOX_12K
	yescryptPrehash    = 0x10000000
)

// pwxform tuning parameters (fixed by the reference implementation).
const (
	pwxSimple = 2
	pwxGather = 4
	pwxRounds = 6
	sWidth    = 8

	pwxBytes = pwxGather * pwxSimple * 8           // 64
	pwxWords = pwxBytes / 4                        // 16
	sBytes   = 3 * (1 << sWidth) * pwxSimple * 8   // 12288
	sWords   = sBytes / 4                          // 3072
	sMask    = ((1 << sWidth) - 1) * pwxSimple * 8 // 4080
)

// yescryptParams are the KDF parameters decoded from a setting string.
type yescryptParams struct {
	flags uint32
	N     uint64
	r     uint32
	p     uint32
	t     uint32
	g     uint32
}

// atoi64 maps a crypt base64 character to its value, or 64 for invalid.
func atoi64(c byte) uint32 {
	i := strings.IndexByte(itoa64, c)
	if i < 0 {
		return 64
	}
	return uint32(i)
}

// decode64Uint32 decodes one variable-length encoded integer from s at
// pos, as decode64_uint32() in yescrypt-common.c. min is added to the
// decoded value.
func decode64Uint32(s string, pos int, min uint32) (val uint32, next int, ok bool) {
	start, end, chars, bits := uint32(0), uint32(47), 1, uint(0)

	if pos >= len(s) {
		return 0, 0, false
	}
	c := atoi64(s[pos])
	pos++
	if c > 63 {
		return 0, 0, false
	}

	val = min
	for c > end {
		val += (end + 1 - start) << bits
		start = end + 1
		end = start + (62-end)/2
		chars++
		bits += 6
	}
	val += (c - start) << bits

	for chars--; chars > 0; chars-- {
		if pos >= len(s) {
			return 0, 0, false
		}
		c = atoi64(s[pos])
		pos++
		if c > 63 {
			return 0, 0, false
		}
		bits -= 6
		val += c << bits
	}
	return val, pos, true
}

// decode64 decodes a base64 blob of at most maxLen bytes, as decode64()
// in yescrypt-common.c. Every character of s must be valid base64: the
// caller passes exactly the salt substring, so an early stop means
// garbage inside the salt.
func decode64(s string, maxLen int) ([]byte, bool) {
	var dst []byte
	srclen := len(s)
	pos := 0
	bad := false
	for len(dst) <= maxLen && srclen > 0 {
		var value, bits uint32
		for srclen > 0 {
			srclen--
			c := uint32(64)
			if pos < len(s) {
				c = atoi64(s[pos])
			}
			if c > 63 {
				bad = pos < len(s)
				srclen = 0
				break
			}
			pos++
			value |= c << bits
			bits += 6
			if bits >= 24 {
				break
			}
		}
		if bits == 0 {
			break
		}
		if bits < 12 {
			return nil, false
		}
		for len(dst) < maxLen {
			dst = append(dst, byte(value))
			value >>= 8
			bits -= 8
			if bits < 8 {
				if value != 0 {
					return nil, false
				}
				bits = 0
				break
			}
		}
		if bits != 0 {
			return nil, false
		}
	}
	if srclen == 0 && !bad && len(dst) <= maxLen {
		return dst, true
	}
	return nil, false
}

// encode64 encodes bytes with yescrypt's base64 (least significant bits
// first), as encode64() in yescrypt-common.c.
func encode64(src []byte) string {
	var sb strings.Builder
	for i := 0; i < len(src); {
		var value, bits uint32
		for bits < 24 && i < len(src) {
			value |= uint32(src[i]) << bits
			bits += 8
			i++
		}
		for b := uint32(0); b < bits; b += 6 {
			sb.WriteByte(itoa64[value&0x3f])
			value >>= 6
		}
	}
	return sb.String()
}

// salsa20 applies the Salsa20 core to B[0:16], as salsa20() in
// yescrypt-ref.c, including its SIMD (un)shuffling.
func salsa20(B []uint32, rounds int) {
	var x [16]uint32
	for i := 0; i < 16; i++ {
		x[i*5%16] = B[i]
	}
	for i := 0; i < rounds; i += 2 {
		R := bitsRotateLeft
		x[4] ^= R(x[0]+x[12], 7)
		x[8] ^= R(x[4]+x[0], 9)
		x[12] ^= R(x[8]+x[4], 13)
		x[0] ^= R(x[12]+x[8], 18)

		x[9] ^= R(x[5]+x[1], 7)
		x[13] ^= R(x[9]+x[5], 9)
		x[1] ^= R(x[13]+x[9], 13)
		x[5] ^= R(x[1]+x[13], 18)

		x[14] ^= R(x[10]+x[6], 7)
		x[2] ^= R(x[14]+x[10], 9)
		x[6] ^= R(x[2]+x[14], 13)
		x[10] ^= R(x[6]+x[2], 18)

		x[3] ^= R(x[15]+x[11], 7)
		x[7] ^= R(x[3]+x[15], 9)
		x[11] ^= R(x[7]+x[3], 13)
		x[15] ^= R(x[11]+x[7], 18)

		x[1] ^= R(x[0]+x[3], 7)
		x[2] ^= R(x[1]+x[0], 9)
		x[3] ^= R(x[2]+x[1], 13)
		x[0] ^= R(x[3]+x[2], 18)

		x[6] ^= R(x[5]+x[4], 7)
		x[7] ^= R(x[6]+x[5], 9)
		x[4] ^= R(x[7]+x[6], 13)
		x[5] ^= R(x[4]+x[7], 18)

		x[11] ^= R(x[10]+x[9], 7)
		x[8] ^= R(x[11]+x[10], 9)
		x[9] ^= R(x[8]+x[11], 13)
		x[10] ^= R(x[9]+x[8], 18)

		x[12] ^= R(x[15]+x[14], 7)
		x[13] ^= R(x[12]+x[15], 9)
		x[14] ^= R(x[13]+x[12], 13)
		x[15] ^= R(x[14]+x[13], 18)
	}
	for i := 0; i < 16; i++ {
		B[i] += x[i*5%16]
	}
}

func bitsRotateLeft(v uint32, n int) uint32 {
	return v<<n | v>>(32-n)
}

// blockmixSalsa8 computes B = BlockMix_{salsa20/8}(B), as
// blockmix_salsa8() in yescrypt-ref.c. B and Y are 32*r words each.
func blockmixSalsa8(B, Y []uint32, r int) {
	var X [16]uint32
	copy(X[:], B[(2*r-1)*16:])
	for i := 0; i < 2*r; i++ {
		for k := 0; k < 16; k++ {
			X[k] ^= B[i*16+k]
		}
		salsa20(X[:], 8)
		copy(Y[i*16:], X[:])
	}
	for i := 0; i < r; i++ {
		copy(B[i*16:], Y[(i*2)*16:])
	}
	for i := 0; i < r; i++ {
		copy(B[(i+r)*16:], Y[(i*2+1)*16:])
	}
}

// pwxformCtx holds the S-boxes and running state of pwxform, as
// pwxform_ctx_t in yescrypt-ref.c.
type pwxformCtx struct {
	S          []uint32 // sWords words
	s0, s1, s2 int      // word offsets of the three pair arrays
	w          int      // write position, in pairs
}

// pwxform transforms B[0:pwxWords] using the S-boxes, as pwxform() in
// yescrypt-ref.c.
func pwxform(B []uint32, ctx *pwxformCtx) {
	w := ctx.w
	for i := 0; i < pwxRounds; i++ {
		for j := 0; j < pwxGather; j++ {
			xl := B[j*4]
			xh := B[j*4+1]
			p0 := ctx.s0 + (int(xl&sMask)/8)*2
			p1 := ctx.s1 + (int(xh&sMask)/8)*2
			for k := 0; k < pwxSimple; k++ {
				s0 := uint64(ctx.S[p0+k*2+1])<<32 | uint64(ctx.S[p0+k*2])
				s1 := uint64(ctx.S[p1+k*2+1])<<32 | uint64(ctx.S[p1+k*2])

				xl = B[j*4+k*2]
				xh = B[j*4+k*2+1]

				x := uint64(xh)*uint64(xl) + s0
				x ^= s1

				B[j*4+k*2] = uint32(x)
				B[j*4+k*2+1] = uint32(x >> 32)

				if i != 0 && i != pwxRounds-1 {
					ctx.S[ctx.s2+w*2] = uint32(x)
					ctx.S[ctx.s2+w*2+1] = uint32(x >> 32)
					w++
				}
			}
		}
	}
	ctx.s0, ctx.s1, ctx.s2 = ctx.s2, ctx.s0, ctx.s1
	ctx.w = w & ((1<<sWidth)*pwxSimple - 1)
}

// blockmixPwxform computes B = BlockMix_pwxform(B), as
// blockmix_pwxform() in yescrypt-ref.c. B is 32*r words.
func blockmixPwxform(B []uint32, ctx *pwxformCtx, r int) {
	r1 := 128 * r / pwxBytes
	var X [pwxWords]uint32
	copy(X[:], B[(r1-1)*pwxWords:])
	for i := 0; i < r1; i++ {
		if r1 > 1 {
			for k := 0; k < pwxWords; k++ {
				X[k] ^= B[i*pwxWords+k]
			}
		}
		pwxform(X[:], ctx)
		copy(B[i*pwxWords:], X[:])
	}
	i := (r1 - 1) * pwxBytes / 64
	salsa20(B[i*16:], 2)
	for i++; i < 2*r; i++ {
		for k := 0; k < 16; k++ {
			B[i*16+k] ^= B[(i-1)*16+k]
		}
		salsa20(B[i*16:], 2)
	}
}

// integerify parses the last 64-byte block of B as a little-endian
// integer, as integerify() in yescrypt-ref.c (operating on the SIMD
// shuffled word layout, hence word 13 rather than word 1).
func integerify(B []uint32, r int) uint64 {
	X := B[(2*r-1)*16:]
	return uint64(X[13])<<32 | uint64(X[0])
}

// p2floor returns the largest power of 2 not greater than x.
func p2floor(x uint64) uint64 {
	for x&(x-1) != 0 {
		x &= x - 1
	}
	return x
}

// wrap wraps x to the range 0..i-1, as wrap() in yescrypt-ref.c.
func wrap(x, i uint64) uint64 {
	n := p2floor(i)
	return (x & (n - 1)) + (i - n)
}

// smix1 computes the first loop of B = SMix_r(B, N), as smix1() in
// yescrypt-ref.c minus ROM support (the dm never sees shared ROMs).
func smix1(B []uint32, r int, N uint64, flags uint32, V, XY []uint32, ctx *pwxformCtx) {
	s := 32 * r
	X := XY[:s]
	Y := XY[s:]
	for k := 0; k < 2*r; k++ {
		for i := 0; i < 16; i++ {
			X[k*16+i] = B[k*16+(i*5%16)]
		}
	}
	for i := uint64(0); i < N; i++ {
		copy(V[int(i)*s:], X)
		if flags&yescryptRW != 0 && i > 1 {
			j := wrap(integerify(X, r), i)
			for k := 0; k < s; k++ {
				X[k] ^= V[int(j)*s+k]
			}
		}
		if ctx != nil {
			blockmixPwxform(X, ctx, r)
		} else {
			blockmixSalsa8(X, Y, r)
		}
	}
	for k := 0; k < 2*r; k++ {
		for i := 0; i < 16; i++ {
			B[k*16+(i*5%16)] = X[k*16+i]
		}
	}
}

// smix2 computes the second loop of B = SMix_r(B, N), as smix2() in
// yescrypt-ref.c minus ROM support.
func smix2(B []uint32, r int, N, Nloop uint64, flags uint32, V, XY []uint32, ctx *pwxformCtx) {
	s := 32 * r
	X := XY[:s]
	Y := XY[s:]
	for k := 0; k < 2*r; k++ {
		for i := 0; i < 16; i++ {
			X[k*16+i] = B[k*16+(i*5%16)]
		}
	}
	for i := uint64(0); i < Nloop; i++ {
		j := integerify(X, r) & (N - 1)
		for k := 0; k < s; k++ {
			X[k] ^= V[int(j)*s+k]
		}
		if flags&yescryptRW != 0 {
			copy(V[int(j)*s:], X)
		}
		if ctx != nil {
			blockmixPwxform(X, ctx, r)
		} else {
			blockmixSalsa8(X, Y, r)
		}
	}
	for k := 0; k < 2*r; k++ {
		for i := 0; i < 16; i++ {
			B[k*16+(i*5%16)] = X[k*16+i]
		}
	}
}

// smix computes B = SMix_r(B, N), as smix() in yescrypt-ref.c. For
// YESCRYPT_RW it also rekeys passwd (HMAC of the first block's tail)
// as a side effect.
func smix(B []uint32, r int, N uint64, p, t uint32, flags uint32, V, XY []uint32, ctxs []pwxformCtx, passwd []byte) {
	s := 32 * r
	Nchunk := N / uint64(p)
	NloopAll := Nchunk
	if flags&yescryptRW != 0 {
		if t <= 1 {
			if t != 0 {
				NloopAll *= 2
			}
			NloopAll = (NloopAll + 2) / 3
		} else {
			NloopAll *= uint64(t - 1)
		}
	} else if t != 0 {
		if t == 1 {
			NloopAll += (NloopAll + 1) / 2
		}
		NloopAll *= uint64(t)
	}

	NloopRW := uint64(0)
	if flags&yescryptRW != 0 {
		NloopRW = NloopAll / uint64(p)
	}

	Nchunk &^= 1
	NloopAll++
	NloopAll &^= 1
	NloopRW++
	NloopRW &^= 1

	for i, Vchunk := uint32(0), uint64(0); i < p; i, Vchunk = i+1, Vchunk+Nchunk {
		Np := Nchunk
		if i == p-1 {
			Np = N - Vchunk
		}
		Bp := B[int(i)*s:]
		Vp := V[int(Vchunk)*s:]
		var ctxI *pwxformCtx
		if flags&yescryptRW != 0 {
			ctxI = &ctxs[i]
			// Fill the S-boxes.
			smix1(Bp, 1, sBytes/128, 0, ctxI.S, XY, nil)
			ctxI.s2 = 0
			ctxI.s1 = (1 << sWidth) * pwxSimple * 2
			ctxI.s0 = ctxI.s1 + (1<<sWidth)*pwxSimple*2
			ctxI.w = 0
			if i == 0 && passwd != nil {
				var tail [64]byte
				for k := 0; k < 16; k++ {
					binary.LittleEndian.PutUint32(tail[k*4:], Bp[s-16+k])
				}
				copy(passwd, hmacSHA256(tail[:], passwd))
			}
		}
		smix1(Bp, r, Np, flags, Vp, XY, ctxI)
		smix2(Bp, r, p2floor(Np), NloopRW, flags, Vp, XY, ctxI)
	}

	for i := uint32(0); i < p; i++ {
		Bp := B[int(i)*s:]
		var ctxI *pwxformCtx
		if flags&yescryptRW != 0 {
			ctxI = &ctxs[i]
		}
		smix2(Bp, r, N, NloopAll-NloopRW, flags&^yescryptRW, V, XY, ctxI)
	}
}

// hmacSHA256 returns HMAC-SHA256(key, msg).
func hmacSHA256(key, msg []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write(msg)
	return h.Sum(nil)
}

// pbkdf2SHA256 is PBKDF2-HMAC-SHA256 with one iteration, as used by
// yescrypt.
func pbkdf2SHA256(passwd, salt []byte, dkLen int) ([]byte, error) {
	return pbkdf2.Key(sha256.New, string(passwd), salt, 1, dkLen)
}

// yescryptKdfBody computes the KDF core, as yescrypt_kdf_body() in
// yescrypt-ref.c with shared ROM support removed.
func yescryptKdfBody(passwd, salt []byte, flags uint32, N uint64, r, p, t uint32, buflen int) ([]byte, error) {
	base := flags &^ yescryptPrehash
	if base != 0 && base != yescryptWORM && base != yescryptRWDefaults {
		return nil, ErrBadHash
	}
	if N&(N-1) != 0 || N <= 1 || r < 1 || p < 1 || uint64(r)*uint64(p) >= 1<<30 {
		return nil, ErrBadHash
	}
	if flags&yescryptRW != 0 && N/uint64(p) <= 1 {
		return nil, ErrBadHash
	}
	// Cap memory usage: V alone is 128*r*N bytes.
	if N > (1<<30)/(128*uint64(r)) {
		return nil, ErrBadHash
	}

	if flags != 0 {
		key := "yescrypt"
		if flags&yescryptPrehash != 0 {
			key = "yescrypt-prehash"
		}
		passwd = hmacSHA256([]byte(key), passwd)
	}

	bSize := 128 * int(r) * int(p)
	B, err := pbkdf2SHA256(passwd, salt, bSize)
	if err != nil {
		return nil, err
	}
	Bw := make([]uint32, bSize/4)
	for i := range Bw {
		Bw[i] = binary.LittleEndian.Uint32(B[i*4:])
	}

	var pwb []byte // passwd bytes for the final PBKDF2 (may be rekeyed)
	if flags != 0 {
		pwb = append([]byte(nil), B[:32]...)
	} else {
		pwb = passwd
	}

	V := make([]uint32, 32*int(r)*int(N))
	XY := make([]uint32, 64*int(r))
	if flags&yescryptRW != 0 {
		S := make([]uint32, sWords*int(p))
		ctxs := make([]pwxformCtx, p)
		for i := range ctxs {
			ctxs[i].S = S[i*sWords : (i+1)*sWords]
		}
		smix(Bw, int(r), N, p, t, flags, V, XY, ctxs, pwb)
	} else {
		for i := uint32(0); i < p; i++ {
			smix(Bw[int(i)*32*int(r):], int(r), N, 1, t, flags, V, XY, nil, nil)
		}
	}
	for i := range Bw {
		binary.LittleEndian.PutUint32(B[i*4:], Bw[i])
	}

	buf, err := pbkdf2SHA256(pwb, B, buflen)
	if err != nil {
		return nil, err
	}
	if flags != 0 && flags&yescryptPrehash == 0 {
		// ClientKey, then StoredKey (SCRAM-style final steps).
		dkp := buf
		if buflen < 32 {
			dkp, err = pbkdf2SHA256(pwb, B, 32)
			if err != nil {
				return nil, err
			}
		}
		ck := hmacSHA256(dkp[:32], []byte("Client Key"))
		sk := sha256.Sum256(ck)
		n := min(buflen, 32)
		copy(buf[:n], sk[:n])
	}
	return buf, nil
}

// yescryptKdf computes the yescrypt KDF, as yescrypt_kdf() in
// yescrypt-ref.c, including the prehashing done for larger settings.
func yescryptKdf(passwd, salt []byte, params yescryptParams) ([]byte, error) {
	if params.g != 0 {
		return nil, ErrBadHash // hash upgrades are not supported
	}
	if params.flags&yescryptRW != 0 &&
		params.p >= 1 && params.N/uint64(params.p) >= 0x100 &&
		params.N/uint64(params.p)*uint64(params.r) >= 0x20000 {
		dk, err := yescryptKdfBody(passwd, salt,
			params.flags|yescryptPrehash, params.N>>6, params.r, params.p, 0, 32)
		if err != nil {
			return nil, err
		}
		passwd = dk
	}
	return yescryptKdfBody(passwd, salt,
		params.flags, params.N, params.r, params.p, params.t, 32)
}

// yescryptPrefix is the setting string magic selecting yescrypt.
const yescryptPrefix = "$y$"

// yescryptCrypt parses a "$y$" setting string and computes the full
// hash string, as yescrypt_r() (without key encryption) in
// yescrypt-common.c.
func yescryptCrypt(password, setting string) (string, error) {
	if !strings.HasPrefix(setting, yescryptPrefix) {
		return "", ErrBadHash
	}
	rest := setting[3:]
	pos := 0

	params := yescryptParams{p: 1}

	flavor, pos, ok := decode64Uint32(rest, pos, 0)
	if !ok {
		return "", ErrBadHash
	}
	switch {
	case flavor < yescryptRW:
		params.flags = flavor
	case flavor <= yescryptRW+(yescryptRWFlavor>>2):
		params.flags = yescryptRW + (flavor-yescryptRW)<<2
	default:
		return "", ErrBadHash
	}

	var nLog2 uint32
	nLog2, pos, ok = decode64Uint32(rest, pos, 1)
	if !ok || nLog2 > 63 {
		return "", ErrBadHash
	}
	params.N = 1 << nLog2

	params.r, pos, ok = decode64Uint32(rest, pos, 1)
	if !ok {
		return "", ErrBadHash
	}

	if pos >= len(rest) {
		return "", ErrBadHash
	}
	if rest[pos] != '$' {
		var have uint32
		have, pos, ok = decode64Uint32(rest, pos, 1)
		if !ok {
			return "", ErrBadHash
		}
		if have&1 != 0 {
			params.p, pos, ok = decode64Uint32(rest, pos, 2)
			if !ok {
				return "", ErrBadHash
			}
		}
		if have&2 != 0 {
			params.t, pos, ok = decode64Uint32(rest, pos, 1)
			if !ok {
				return "", ErrBadHash
			}
		}
		if have&4 != 0 {
			params.g, pos, ok = decode64Uint32(rest, pos, 1)
			if !ok {
				return "", ErrBadHash
			}
		}
		if have&8 != 0 {
			// NROM (shared ROM) is not supported by the dm.
			return "", ErrBadHash
		}
	}
	if pos >= len(rest) || rest[pos] != '$' {
		return "", ErrBadHash
	}
	pos++

	prefix := rest[:pos]
	saltstr := rest[pos:]
	if i := strings.LastIndexByte(saltstr, '$'); i >= 0 {
		saltstr = saltstr[:i]
	}
	salt, ok := decode64(saltstr, 64)
	if !ok {
		return "", ErrBadHash
	}

	hashbin, err := yescryptKdf([]byte(password), salt, params)
	if err != nil {
		return "", err
	}
	return "$y$" + prefix + saltstr + "$" + encode64(hashbin), nil
}

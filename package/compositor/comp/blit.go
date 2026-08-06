package comp

// paintBackground fills the framebuffer with a vertical gradient.
// Pixels are little-endian xrgb8888 (B, G, R, X).
func paintBackground(fb []byte, w, h int32) {
	for y := int32(0); y < h; y++ {
		t := float64(y) / float64(h)
		r := byte(0x1a + t*(0x2e-0x1a))
		g := byte(0x1b + t*(0x32-0x1b))
		b := byte(0x26 + t*(0x44-0x26))
		row := fb[y*w*4 : (y+1)*w*4]
		for x := int32(0); x < w; x++ {
			row[x*4+0] = b
			row[x*4+1] = g
			row[x*4+2] = r
			row[x*4+3] = 0xff
		}
	}
}

// blit copies src (8888, little-endian BGRA) into dst at (x, y), clipped
// to the output. With alpha=true pixels are blended source-over treating
// src as premultiplied (as wl_shm argb8888 requires); otherwise they are
// copied as opaque.
func blit(dst []byte, dstW, dstH int32, src []byte, srcW, srcH, srcStride int32, x, y int32, alpha bool) {
	// clip
	sx, sy := int32(0), int32(0)
	if x < 0 {
		sx = -x
	}
	if y < 0 {
		sy = -y
	}
	w := srcW - sx
	if x+w > dstW {
		w = dstW - x
	}
	h := srcH - sy
	if y+h > dstH {
		h = dstH - y
	}
	if w <= 0 || h <= 0 {
		return
	}

	dx, dy := x+sx, y+sy
	for row := int32(0); row < h; row++ {
		sOff := (sy+row)*srcStride + sx*4
		dOff := (dy+row)*dstW*4 + dx*4
		if !alpha {
			copy(dst[dOff:dOff+w*4], src[sOff:sOff+w*4])
			// force opaque: X channel is undefined for xrgb8888
			for i := dOff + 3; i < dOff+w*4; i += 4 {
				dst[i] = 0xff
			}
			continue
		}
		for col := int32(0); col < w; col++ {
			s := sOff + col*4
			d := dOff + col*4
			a := uint32(src[s+3])
			switch a {
			case 0xff:
				copy(dst[d:d+4], src[s:s+4])
			case 0:
			default:
				// premultiplied source-over: dst = src + dst*(1-a)
				ia := 255 - a
				dst[d+0] = src[s+0] + byte(uint32(dst[d+0])*ia/255)
				dst[d+1] = src[s+1] + byte(uint32(dst[d+1])*ia/255)
				dst[d+2] = src[s+2] + byte(uint32(dst[d+2])*ia/255)
				dst[d+3] = 0xff
			}
		}
	}
}

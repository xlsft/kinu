package drmb

// Software cursor: a 16x24 arrow, white fill with a black outline,
// generated from ASCII art at init ('X' outline, '.' fill, ' '
// transparent).

const (
	cursorW = 16
	cursorH = 24
)

var cursorArt = [cursorH]string{
	"X               ",
	"XX              ",
	"X.X             ",
	"X..X            ",
	"X...X           ",
	"X....X          ",
	"X.....X         ",
	"X......X        ",
	"X.......X       ",
	"X........X      ",
	"X.........X     ",
	"X..........X    ",
	"X...........X   ",
	"X............X  ",
	"X.....XXXXXXX   ",
	"X..X..X         ",
	"X.X X..X        ",
	"XX  X..X        ",
	"X    X..X       ",
	"     X..X       ",
	"      X..X      ",
	"      X..X      ",
	"      XXXX      ",
	"                ",
}

// cursorPix is the cursor sprite in premultiplied ARGB.
var cursorPix [cursorW * cursorH]uint32

func init() {
	for y, row := range cursorArt {
		for x := 0; x < cursorW && x < len(row); x++ {
			switch row[x] {
			case 'X':
				cursorPix[y*cursorW+x] = 0xFF000000
			case '.':
				cursorPix[y*cursorW+x] = 0xFFFFFFFF
			}
		}
	}
}

// compositeCursor blends the cursor sprite over dst (xrgb8888,
// little-endian B,G,R,X, w*h*4 bytes) with its top-left corner at
// (x, y), clipping to the framebuffer.
func compositeCursor(dst []byte, w, h, x, y int) {
	for cy := 0; cy < cursorH; cy++ {
		dy := y + cy
		if dy < 0 || dy >= h {
			continue
		}
		for cx := 0; cx < cursorW; cx++ {
			p := cursorPix[cy*cursorW+cx]
			a := p >> 24
			if a == 0 {
				continue
			}
			dx := x + cx
			if dx < 0 || dx >= w {
				continue
			}
			// Premultiplied over: dst = src + dst * (1 - srcA).
			inv := 0xFF - a
			off := (dy*w + dx) * 4
			dst[off+0] = uint8(p&0xFF + (uint32(dst[off+0])*inv+127)/255)
			dst[off+1] = uint8(p>>8&0xFF + (uint32(dst[off+1])*inv+127)/255)
			dst[off+2] = uint8(p>>16&0xFF + (uint32(dst[off+2])*inv+127)/255)
		}
	}
}

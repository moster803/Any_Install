package archive

import (
	"bufio"
	"errors"
	"io"
	"math/bits"
)

// deflate64 is the number of the "enhanced deflate" method in zip files.
// Windows itself uses it when it zips big folders, about 2 GB and more, but
// Go's zip package does not know it.
const deflate64 = 9

// inflate64 unpacks Deflate64. The differences to Deflate are a window of
// 64 KB instead of 32, two more distance codes, and length code 285, which
// stands for 3 to 65538 bytes. The zip package compares the checksum of
// the result, so a mistake in here could not go unnoticed.
type inflate64 struct {
	r    *bufio.Reader
	acc  uint64 // bits read, but not used yet
	n    uint   // number of bits in acc
	last bool   // the current block is the last one
	err  error

	stored       int        // bytes left in a block without compression
	lit, dist    *huffman64 // codes of a compressed block, nil outside
	length, back int        // rest of a match
	win          [1 << 16]byte
	pos          uint16
	full         bool // the window was filled once
}

var errDeflate64 = errors.New("invalid deflate64 data")

var (
	len64Base   = [29]int{3, 4, 5, 6, 7, 8, 9, 10, 11, 13, 15, 17, 19, 23, 27, 31, 35, 43, 51, 59, 67, 83, 99, 115, 131, 163, 195, 227, 3}
	len64Extra  = [29]uint{0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 1, 1, 2, 2, 2, 2, 3, 3, 3, 3, 4, 4, 4, 4, 5, 5, 5, 5, 16}
	codeOrder64 = [19]int{16, 17, 18, 0, 8, 7, 9, 6, 10, 5, 11, 4, 12, 3, 13, 2, 14, 1, 15}
)

func newInflate64(r io.Reader) io.ReadCloser {
	return io.NopCloser(&inflate64{r: bufio.NewReader(r)})
}

func (f *inflate64) Read(p []byte) (n int, err error) {
	for n < len(p) && f.err == nil {
		var b byte
		switch {
		case f.length > 0:
			f.length--
			b = f.win[f.pos-uint16(f.back)]
		case f.stored > 0:
			f.stored--
			b = byte(f.take(8))
		case f.lit != nil:
			sym := f.symbol(f.lit)
			switch {
			case f.err != nil || sym > 285:
				f.fail(errDeflate64)
				continue
			case sym == 256:
				f.lit = nil
				continue
			case sym > 256:
				f.match(sym - 257)
				continue
			}
			b = byte(sym)
		case f.last:
			f.err = io.EOF
			continue
		default:
			f.block()
			continue
		}
		if f.err != nil {
			break
		}
		f.win[f.pos] = b
		f.pos++
		f.full = f.full || f.pos == 0
		p[n] = b
		n++
	}
	if n > 0 {
		return n, nil
	}
	return 0, f.err
}

// fail remembers the first error.
func (f *inflate64) fail(err error) {
	if f.err == nil {
		f.err = err
	}
}

// fill makes sure that acc holds n bits, unless the data ends before.
func (f *inflate64) fill(n uint) {
	for f.n < n {
		c, err := f.r.ReadByte()
		if err != nil {
			if err != io.EOF {
				f.fail(err)
			}
			return
		}
		f.acc |= uint64(c) << f.n
		f.n += 8
	}
}

func (f *inflate64) take(n uint) int {
	f.fill(n)
	if f.n < n {
		f.fail(io.ErrUnexpectedEOF)
		return 0
	}
	v := int(f.acc & (1<<n - 1))
	f.acc >>= n
	f.n -= n
	return v
}

func (f *inflate64) symbol(h *huffman64) int {
	f.fill(h.bits)
	e := h.table[f.acc&(1<<h.bits-1)]
	n := uint(e & 15)
	switch {
	case n == 0:
		f.fail(errDeflate64)
	case n > f.n:
		f.fail(io.ErrUnexpectedEOF)
	default:
		f.acc >>= n
		f.n -= n
	}
	return int(e >> 4)
}

func (f *inflate64) match(code int) {
	length := len64Base[code] + f.take(len64Extra[code])
	d := f.symbol(f.dist)
	if f.err != nil {
		return
	}
	back := d + 1
	if d >= 4 {
		extra := uint(d/2 - 1)
		back = (2+d&1)<<extra + 1 + f.take(extra)
	}
	if !f.full && back > int(f.pos) {
		f.fail(errDeflate64) // before the beginning
		return
	}
	f.length, f.back = length, back
}

// block reads the header of the next block.
func (f *inflate64) block() {
	f.last = f.take(1) == 1
	switch f.take(2) {
	case 0:
		f.take(f.n % 8)
		n, inverse := f.take(16), f.take(16)
		if n != inverse^0xffff {
			f.fail(errDeflate64)
		}
		f.stored = n
	case 1:
		var l [288]byte
		for i := range l {
			switch {
			case i < 144, i >= 280:
				l[i] = 8
			case i < 256:
				l[i] = 9
			default:
				l[i] = 7
			}
		}
		var d [32]byte
		for i := range d {
			d[i] = 5
		}
		f.lit, f.dist = f.codes(l[:]), f.codes(d[:])
	case 2:
		nl, nd, nc := f.take(5)+257, f.take(5)+1, f.take(4)+4
		var cl [19]byte
		for i := range nc {
			cl[codeOrder64[i]] = byte(f.take(3))
		}
		h := f.codes(cl[:])
		l := make([]byte, 0, nl+nd)
		for len(l) < nl+nd && f.err == nil {
			sym := f.symbol(h)
			var b byte
			n := 1
			switch {
			case sym < 16:
				b = byte(sym)
			case sym == 16 && len(l) == 0:
				f.fail(errDeflate64)
			case sym == 16:
				b, n = l[len(l)-1], 3+f.take(2)
			case sym == 17:
				n = 3 + f.take(3)
			default:
				n = 11 + f.take(7)
			}
			for ; n > 0; n-- {
				l = append(l, b)
			}
		}
		if len(l) != nl+nd {
			f.fail(errDeflate64)
			return
		}
		f.lit, f.dist = f.codes(l[:nl]), f.codes(l[nl:])
	default:
		f.fail(errDeflate64)
	}
}

// huffman64 finds the symbol for the next bits in one step: table is
// indexed with that many bits and holds symbol<<4 | length of its code.
type huffman64 struct {
	bits  uint
	table []uint32
}

// codes builds the canonical code with the given lengths (0 = not used).
func (f *inflate64) codes(lengths []byte) *huffman64 {
	h := &huffman64{}
	var count, next [16]int
	for _, l := range lengths {
		if l > 0 {
			count[l]++
			h.bits = max(h.bits, uint(l))
		}
	}
	for l := 1; l < 16; l++ {
		next[l] = (next[l-1] + count[l-1]) << 1
		if next[l]+count[l] > 1<<l {
			f.fail(errDeflate64) // more codes than fit
		}
	}
	h.table = make([]uint32, 1<<h.bits)
	if f.err != nil {
		return h
	}
	for sym, l := range lengths {
		if l == 0 {
			continue
		}
		first := int(bits.Reverse16(uint16(next[l])) >> (16 - l))
		next[l]++
		for i := first; i < len(h.table); i += 1 << l {
			h.table[i] = uint32(sym)<<4 | uint32(l)
		}
	}
	return h
}

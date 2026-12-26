package archive

import (
	"bytes"
	"compress/flate"
	"fmt"
	"io"
	"math/bits"
	"math/rand"
	"path/filepath"
	"testing"
	"testing/iotest"
)

// The sample comes from another implementation of Deflate64. Its zeros are
// stored as matches of up to 65538 bytes, which only exist there. This is
// what Windows makes of big folders ("Send to > Compressed folder").
func TestDeflate64Zip(t *testing.T) {
	src := open(t, filepath.Join("testdata", "deflate64.zip"))
	if got := list(t, src); got != "Big/,Big/ModInfo.xml,Big/zeros.bin" {
		t.Errorf("entries = %s", got)
	}
	got := unpacked(t, src, "Big")
	if got["ModInfo.xml"] != "<xml><Name value=\"Big\"/><Version value=\"1.0\"/></xml>\n" || got["zeros.bin"] != string(make([]byte, 200000)) {
		t.Errorf("ModInfo.xml = %q, zeros.bin has %d bytes", got["ModInfo.xml"], len(got["zeros.bin"]))
	}
}

// bitWriter writes a block with the fixed codes, and what it should give.
type bitWriter struct {
	out  bytes.Buffer
	acc  uint64
	n    uint
	want []byte
}

func (w *bitWriter) bits(v, n int) {
	w.acc |= uint64(v) << w.n
	for w.n += uint(n); w.n >= 8; w.n -= 8 {
		w.out.WriteByte(byte(w.acc))
		w.acc >>= 8
	}
}

func (w *bitWriter) code(v, n int) { w.bits(int(bits.Reverse16(uint16(v))>>(16-n)), n) }

func (w *bitWriter) symbol(s int) {
	switch {
	case s < 144:
		w.code(0x30+s, 8)
	case s < 256:
		w.code(0x190+s-144, 9)
	case s < 280:
		w.code(s-256, 7)
	default:
		w.code(0xc0+s-280, 8)
	}
}

func (w *bitWriter) literal(b byte) {
	w.symbol(int(b))
	w.want = append(w.want, b)
}

func (w *bitWriter) match(length, back int) {
	code := 28 // for all long matches, to use the 16 extra bits often
	if length < 11 {
		code = length - 3
	}
	w.symbol(257 + code)
	w.bits(length-len64Base[code], int(len64Extra[code]))
	d, base, extra := 0, 1, 0
	for back >= base+1<<extra {
		base += 1 << extra
		if d++; d >= 4 && d%2 == 0 {
			extra++
		}
	}
	w.code(d, 5)
	w.bits(back-base, extra)
	for range length {
		w.want = append(w.want, w.want[len(w.want)-back])
	}
}

func inflated(data []byte) ([]byte, error) {
	r := newInflate64(bytes.NewReader(data))
	defer r.Close()
	return io.ReadAll(io.LimitReader(r, 100<<20))
}

func TestInflate64Matches(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	w := &bitWriter{}
	w.bits(1, 1) // last block
	w.bits(1, 2) // fixed codes
	for range 1000 {
		w.literal(byte(rnd.Intn(256)))
	}
	// Every distance code, and the limits of length and distance.
	for back := 1; back <= 1000; back += 7 {
		w.match(3+rnd.Intn(40), back)
	}
	w.match(65538, 1000)
	for _, back := range []int{32768, 32769, 49152, 49153, 65535, 65536} {
		w.match(3, back)
		w.match(258, back)
		w.literal(byte(back))
	}
	for range 300 {
		w.match(3+rnd.Intn(600), 1+rnd.Intn(65536))
		w.literal(byte(rnd.Intn(256)))
	}
	w.symbol(256)
	w.bits(0, 7)
	got, err := inflated(w.out.Bytes())
	if err != nil || !bytes.Equal(got, w.want) {
		t.Fatalf("%d bytes, %v, want %d", len(got), err, len(w.want))
	}
	// The same in small pieces.
	r := newInflate64(iotest.OneByteReader(bytes.NewReader(w.out.Bytes())))
	if got, err = io.ReadAll(iotest.HalfReader(r)); err != nil || !bytes.Equal(got, w.want) {
		t.Fatalf("in pieces: %d bytes, %v", len(got), err)
	}
}

// Without matches of 258 bytes, normal Deflate data means the same in both
// formats. This checks blocks with their own codes and stored blocks.
func TestInflate64NormalBlocks(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	var text bytes.Buffer
	for i := range 40000 {
		fmt.Fprintf(&text, "<item id=%q count=\"%d\"/>\n", fmt.Sprint("block", i%977), rnd.Intn(5000))
	}
	noise := make([]byte, 200000)
	rnd.Read(noise)
	for name, content := range map[string][]byte{"text": text.Bytes(), "noise": noise, "empty": nil} {
		for _, level := range []int{flate.NoCompression, flate.BestSpeed, flate.BestCompression, flate.HuffmanOnly} {
			var buf bytes.Buffer
			fw, err := flate.NewWriter(&buf, level)
			if err != nil {
				t.Fatal(err)
			}
			fw.Write(content)
			fw.Close()
			got, err := inflated(buf.Bytes())
			if err != nil || !bytes.Equal(got, content) {
				t.Errorf("%s, level %d: %d bytes, %v, want %d", name, level, len(got), err, len(content))
			}
		}
	}
}

func TestInflate64Damage(t *testing.T) {
	var buf bytes.Buffer
	fw, _ := flate.NewWriter(&buf, flate.BestCompression)
	for i := range 300 {
		fmt.Fprint(fw, i, " and ")
	}
	fw.Close()
	whole := buf.Bytes()
	soon(t, "damaged data", func() {
		for n := range whole {
			if _, err := inflated(whole[:n]); err == nil {
				t.Errorf("cut off after %d bytes: no error", n)
			}
			b := bytes.Clone(whole)
			b[n] ^= 0x55
			inflated(b) // anything but a crash or an endless loop
		}
		rnd := rand.New(rand.NewSource(1))
		for range 5000 {
			b := make([]byte, 200)
			rnd.Read(b)
			inflated(b)
		}
	})
	// A match that begins before the data.
	w := &bitWriter{}
	w.bits(3, 3)
	w.literal('a')
	w.symbol(257)
	w.code(1, 5) // 2 back
	w.symbol(256)
	w.bits(0, 7)
	if got, err := inflated(w.out.Bytes()); err == nil {
		t.Errorf("match before the beginning: %q, no error", got)
	}
}

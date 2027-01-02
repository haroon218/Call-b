// Package fax turns PDF files into the pictures that fax machines exchange, and back.
package fax

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/go-pdf/fpdf"
	"golang.org/x/image/tiff"

	"github.com/haroon218/call-b/internal/papers"
)

// A fax line has 1728 dots on 215 mm. Fine quality has 196 lines on an inch, normal quality 98.
const (
	Dots     = 1728
	perInchX = 204.0
	perInchY = 196.0
	MaxPages = 100
)

var (
	ErrLong  = fmt.Errorf("a fax has at most %d pages", MaxPages)
	ErrEmpty = errors.New("there is no page in it")
)

// Page is one page in black and white, as rows of bytes where a set bit is black.
type Page struct {
	W, H int
	Bits []byte
}

func (p *Page) black(x, y int) bool { return p.Bits[y*((p.W+7)/8)+x/8]&(0x80>>(x%8)) != 0 }
func (p *Page) set(x, y int)        { p.Bits[y*((p.W+7)/8)+x/8] |= 0x80 >> (x % 8) }

func blank(w, h int) *Page { return &Page{w, h, make([]byte, (w+7)/8*h)} }

// FromPDF draws a PDF file, page by page. sizes are its pages as papers.Clean found them.
func FromPDF(ctx context.Context, pdf []byte, sizes []papers.Size, fine bool) ([]*Page, error) {
	if len(sizes) == 0 {
		return nil, ErrEmpty
	}
	if len(sizes) > MaxPages {
		return nil, ErrLong
	}
	dir, err := os.MkdirTemp("", "fax")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	in := filepath.Join(dir, "in.pdf")
	if err = os.WriteFile(in, pdf, 0o600); err != nil {
		return nil, err
	}
	ctx, stop := context.WithTimeout(ctx, 2*time.Minute)
	defer stop()
	down := perInchY
	if !fine {
		down /= 2
	}
	var out []*Page
	for i, z := range sizes {
		w, h := z.W, z.H
		turn := w > h*1.05 // a wide page is read from the side
		if turn {
			w, h = h, w
		}
		k := min(1, 215/25.4*72/w, 297/25.4*72/h) // larger pages shrink to the paper
		x, y := int(math.Round(w*k/72*perInchX)), int(math.Round(h*k/72*down))
		x, y = max(1, min(x, Dots)), max(1, y)
		dx, dy := x, y
		if turn {
			dx, dy = int(math.Round(h*k/72*perInchX)), int(math.Round(w*k/72*down))
		}
		c := exec.CommandContext(ctx, "pdftoppm", "-mono", "-f", strconv.Itoa(i+1), "-l", strconv.Itoa(i+1), "-scale-to-x", strconv.Itoa(dx), "-scale-to-y", strconv.Itoa(dy), in)
		c.Env = append(os.Environ(), "HOME="+dir)
		b, err := c.Output()
		if err != nil {
			return nil, fmt.Errorf("page %d: %w", i+1, err)
		}
		p, err := readPBM(b)
		if err != nil {
			return nil, fmt.Errorf("page %d: %w", i+1, err)
		}
		if turn {
			p = turned(p, x, y)
		}
		out = append(out, framed(p))
	}
	return out, nil
}

// readPBM reads the picture that pdftoppm -mono writes.
func readPBM(b []byte) (*Page, error) {
	var w, h int
	if n, err := fmt.Sscanf(string(b[:min(40, len(b))]), "P4\n%d %d", &w, &h); err != nil || n != 2 || w < 1 || h < 1 || w > 20000 || h > 20000 {
		return nil, errors.New("the picture of the page cannot be read")
	}
	size := (w + 7) / 8 * h
	if len(b) < size {
		return nil, errors.New("the picture of the page is cut off")
	}
	return &Page{w, h, b[len(b)-size:]}, nil
}

// turned turns a wide page by a quarter and brings it to the size w by h.
func turned(p *Page, w, h int) *Page {
	out := blank(w, h)
	for y := range h {
		for x := range w {
			if p.black(min(p.W-1, y*p.W/h), min(p.H-1, (w-1-x)*p.H/w)) {
				out.set(x, y)
			}
		}
	}
	return out
}

// framed puts a page into the middle of the full width.
func framed(p *Page) *Page {
	if p.W == Dots {
		return p
	}
	out := blank(Dots, p.H)
	left := (Dots - p.W) / 2
	for y := range p.H {
		for x := range min(p.W, Dots) {
			if p.black(x, y) {
				out.set(x+max(0, left), y)
			}
		}
	}
	return out
}

type bitWriter struct {
	b    []byte
	hold uint32
	n    uint32
}

func (w *bitWriter) put(c code) {
	for i := int(c.n) - 1; i >= 0; i-- {
		w.hold = w.hold<<1 | c.bits>>i&1
		if w.n++; w.n == 8 {
			w.b = append(w.b, byte(w.hold))
			w.hold, w.n = 0, 0
		}
	}
}

func (w *bitWriter) end() {
	for w.n != 0 {
		w.put(code{0, 1})
	}
}

func (w *bitWriter) run(n int, black bool) {
	long, short := whiteLong[:], whiteShort[:]
	if black {
		long, short = blackLong[:], blackShort[:]
	}
	for n >= 2624 {
		w.put(long[39])
		n -= 2560
	}
	if n >= 64 {
		w.put(long[n/64-1])
		n %= 64
	}
	w.put(short[n])
}

// packed writes a page the way of T.4 in one dimension, which every machine and program reads.
func packed(p *Page) []byte {
	w := &bitWriter{}
	for y := range p.H {
		w.put(code{1, 12}) // a new line
		black, from := false, 0
		for from < p.W {
			to := from
			for to < p.W && p.black(to, y) == black {
				to++
			}
			w.run(to-from, black)
			from, black = to, !black
		}
	}
	for range 6 {
		w.put(code{1, 12})
	}
	w.end()
	return w.b
}

// TIFF writes pages into the file that SendFAX reads.
func TIFF(pages []*Page, fine bool) []byte {
	le := binary.LittleEndian
	out := []byte{'I', 'I', 42, 0, 0, 0, 0, 0}
	next := 4 // where the address of the next page goes
	down := uint32(196)
	if !fine {
		down = 98
	}
	for i, p := range pages {
		data := packed(p)
		at := len(out)
		out = append(out, data...)
		if len(out)%2 == 1 {
			out = append(out, 0)
		}
		res := len(out)
		out = le.AppendUint32(le.AppendUint32(out, 204), 1)
		out = le.AppendUint32(le.AppendUint32(out, down), 1)
		le.PutUint32(out[next:], uint32(len(out)))
		type tag struct {
			id, kind uint16
			n, v     uint32
		}
		tags := []tag{{254, 4, 1, 2}, {256, 4, 1, uint32(p.W)}, {257, 4, 1, uint32(p.H)}, {258, 3, 1, 1}, {259, 3, 1, 3}, {262, 3, 1, 0}, {266, 3, 1, 1}, {273, 4, 1, uint32(at)}, {277, 3, 1, 1}, {278, 4, 1, uint32(p.H)},
			{279, 4, 1, uint32(len(data))}, {282, 5, 1, uint32(res)}, {283, 5, 1, uint32(res + 8)}, {292, 4, 1, 0}, {296, 3, 1, 2}, {297, 3, 2, uint32(i) | uint32(len(pages))<<16}}
		out = le.AppendUint16(out, uint16(len(tags)))
		for _, t := range tags {
			out = le.AppendUint16(le.AppendUint16(out, t.id), t.kind)
			out = le.AppendUint32(le.AppendUint32(out, t.n), t.v)
		}
		next = len(out)
		out = le.AppendUint32(out, 0)
	}
	return out
}

func order(b []byte) (binary.ByteOrder, error) {
	if len(b) >= 8 {
		switch string(b[:4]) {
		case "II*\x00":
			return binary.LittleEndian, nil
		case "MM\x00*":
			return binary.BigEndian, nil
		}
	}
	return nil, errors.New("this is not a TIFF file")
}

// starts finds the address of every page in a TIFF file.
func starts(b []byte) ([]uint32, error) {
	o, err := order(b)
	if err != nil {
		return nil, err
	}
	var out []uint32
	for at := o.Uint32(b[4:]); at != 0 && len(out) < 1000; {
		if int64(at)+2 > int64(len(b)) {
			break // the last page was cut off
		}
		end := int64(at) + 2 + 12*int64(o.Uint16(b[at:]))
		if end+4 > int64(len(b)) {
			break
		}
		out = append(out, at)
		at = o.Uint32(b[end:])
	}
	if len(out) == 0 {
		return nil, ErrEmpty
	}
	return out, nil
}

// Count says how many pages a TIFF file has.
func Count(b []byte) int { l, _ := starts(b); return len(l) }

// Rest is the file without its first pages, for a fax that broke off.
func Rest(b []byte, skip int) []byte {
	l, err := starts(b)
	if err != nil || skip <= 0 || skip >= len(l) {
		return b
	}
	o, _ := order(b)
	out := bytes.Clone(b)
	o.PutUint32(out[4:], l[skip])
	return out
}

// ToPDF turns what a machine has sent into a PDF file with pages of the right size.
func ToPDF(b []byte) (pdf []byte, pages int, err error) {
	defer func() {
		if p := recover(); p != nil { // a broken file must not stop the server
			pdf, pages, err = nil, 0, fmt.Errorf("the fax cannot be read: %v", p)
		}
	}()
	l, err := starts(b)
	if err != nil {
		return nil, 0, err
	}
	o, _ := order(b)
	doc := fpdf.New("P", "mm", "A4", "")
	doc.SetMargins(0, 0, 0)
	doc.SetAutoPageBreak(false, 0)
	doc.SetCreator("Switchyard", true)
	for i, at := range l {
		one := bytes.Clone(b)
		o.PutUint32(one[4:], at)
		cfg, e := tiff.DecodeConfig(bytes.NewReader(one))
		if e != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 6000 || cfg.Height > 40000 {
			continue
		}
		pic := group3(one, o, at)
		if pic == nil {
			if pic, e = tiff.Decode(bytes.NewReader(one)); e != nil {
				continue
			}
		}
		rx, ry := density(one, o, at)
		w, h := float64(cfg.Width)/rx*25.4, float64(cfg.Height)/ry*25.4
		var buf bytes.Buffer
		if e = png.Encode(&buf, twoColours(pic)); e != nil {
			return nil, 0, e
		}
		name := "p" + strconv.Itoa(i)
		size := fpdf.SizeType{Wd: 210, Ht: 297}
		if h > 297.5 {
			size.Ht = h
		}
		if w > size.Wd { // the margin of the scanner is wider than the sheet
			h, w = h*size.Wd/w, size.Wd
		}
		doc.AddPageFormat("P", size)
		doc.RegisterImageOptionsReader(name, fpdf.ImageOptions{ImageType: "PNG"}, &buf)
		doc.ImageOptions(name, (size.Wd-w)/2, 0, w, h, false, fpdf.ImageOptions{ImageType: "PNG"}, 0, "")
		pages++
	}
	if pages == 0 {
		return nil, 0, ErrEmpty
	}
	var out bytes.Buffer
	if err = doc.Output(&out); err != nil {
		return nil, 0, err
	}
	return out.Bytes(), pages, nil
}

func twoColours(m image.Image) image.Image {
	r := m.Bounds()
	out := image.NewPaletted(image.Rect(0, 0, r.Dx(), r.Dy()), color.Palette{color.White, color.Black})
	g, gray := m.(*image.Gray)
	for y := range r.Dy() {
		for x := range r.Dx() {
			if gray && g.Pix[y*g.Stride+x] < 128 || !gray && color.GrayModel.Convert(m.At(r.Min.X+x, r.Min.Y+y)).(color.Gray).Y < 128 {
				out.Pix[y*out.Stride+x] = 1
			}
		}
	}
	return out
}

// density reads how many dots a page has on an inch.
func density(b []byte, o binary.ByteOrder, at uint32) (x, y float64) {
	x, y = perInchX, perInchY
	unit := uint32(2)
	n := int(o.Uint16(b[at:]))
	for i := range n {
		e := b[int(at)+2+12*i:]
		v := o.Uint32(e[8:])
		switch o.Uint16(e) {
		case 282, 283:
			if int64(v)+8 <= int64(len(b)) {
				if d := o.Uint32(b[v+4:]); d != 0 {
					if r := float64(o.Uint32(b[v:])) / float64(d); r > 10 && r < 2000 {
						if o.Uint16(e) == 282 {
							x = r
						} else {
							y = r
						}
					}
				}
			}
		case 296:
			unit = uint32(o.Uint16(e[8:]))
		}
	}
	if unit == 3 { // dots on a centimetre
		x, y = x*2.54, y*2.54
	}
	return
}

// Picture puts a photo or a scan on a page of its own.
func Picture(b []byte) ([]byte, error) {
	cfg, kind, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || kind != "jpeg" && kind != "png" || cfg.Width < 1 || cfg.Height < 1 || cfg.Width*cfg.Height > 60e6 {
		return nil, ErrEmpty
	}
	pic, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, ErrEmpty
	}
	flat := image.NewGray(image.Rect(0, 0, cfg.Width, cfg.Height)) // no colours and no transparency
	draw.Draw(flat, flat.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(flat, flat.Bounds(), pic, pic.Bounds().Min, draw.Over)
	var buf, out bytes.Buffer
	if err = png.Encode(&buf, flat); err != nil {
		return nil, err
	}
	pw, ph, way := 210.0, 297.0, "P"
	if cfg.Width > cfg.Height {
		pw, ph, way = ph, pw, "L"
	}
	k := min((pw-20)/float64(cfg.Width), (ph-20)/float64(cfg.Height))
	w, h := float64(cfg.Width)*k, float64(cfg.Height)*k
	doc := fpdf.New(way, "mm", "A4", "")
	doc.AddPage()
	doc.RegisterImageOptionsReader("p", fpdf.ImageOptions{ImageType: "PNG"}, &buf)
	doc.ImageOptions("p", (pw-w)/2, (ph-h)/2, w, h, false, fpdf.ImageOptions{ImageType: "PNG"}, 0, "")
	err = doc.Output(&out)
	return out.Bytes(), err
}

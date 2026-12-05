package main

import (
	"bufio"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

var errRaster = errors.New("invalid or unsupported Apple Raster document")

// rasterPDF streams the rows into PDF image objects, using only one scanline
// of memory. Each image is drawn at the physical size from the URF header.
func rasterPDF(out *os.File, source io.Reader) error {
	in := bufio.NewReader(source)
	var fileHeader [12]byte
	if _, err := io.ReadFull(in, fileHeader[:]); err != nil {
		return err
	}
	if string(fileHeader[:8]) != "UNIRAST\x00" {
		return errRaster
	}
	pages := int(binary.BigEndian.Uint32(fileHeader[8:]))
	if pages < 1 || pages > 500 {
		return errRaster
	}

	var offsets []int64
	var writeErr error
	write := func(format string, args ...any) {
		if writeErr == nil {
			_, writeErr = fmt.Fprintf(out, format, args...)
		}
	}
	start := func() {
		at, err := out.Seek(0, io.SeekCurrent)
		if err != nil {
			writeErr = err
		}
		offsets = append(offsets, at)
		write("%d 0 obj\n", len(offsets))
	}
	write("%%PDF-1.4\n%%\xe2\xe3\xcf\xd3\n")
	start()
	write("<< /Type /Catalog /Pages 2 0 R >>\nendobj\n")
	start()
	write("<< /Type /Pages /Count %d /Kids [", pages)
	for page := 0; page < pages; page++ {
		write("%d 0 R ", 3+4*page)
	}
	write("] >>\nendobj\n")

	remainingPixels := uint64(180_000_000)
	for page := 0; page < pages; page++ {
		var header [32]byte
		if _, err := io.ReadFull(in, header[:]); err != nil {
			return err
		}
		channels, space := 1, "DeviceGray"
		switch {
		case header[0] == 8 && header[1] == 0:
		case header[0] == 24 && header[1] == 1:
			channels, space = 3, "DeviceRGB"
		default:
			return errRaster
		}
		width := binary.BigEndian.Uint32(header[12:])
		height := binary.BigEndian.Uint32(header[16:])
		dpi := binary.BigEndian.Uint32(header[20:])
		pixels := uint64(width) * uint64(height)
		if width == 0 || height == 0 || width > 12000 || height > 12000 ||
			dpi < 72 || dpi > 1200 || pixels > remainingPixels {
			return errRaster
		}
		remainingPixels -= pixels

		w, h := 72*float64(width)/float64(dpi), 72*float64(height)/float64(dpi)
		content := fmt.Sprintf("q %.4f 0 0 %.4f 0 0 cm /Im Do Q\n", w, h)
		start()
		id := len(offsets)
		write("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.4f %.4f] /Resources << /XObject << /Im %d 0 R >> >> /Contents %d 0 R >>\nendobj\n", w, h, id+2, id+1)
		start()
		write("<< /Length %d >>\nstream\n%sendstream\nendobj\n", len(content), content)
		start()
		write("<< /Type /XObject /Subtype /Image /Width %d /Height %d /BitsPerComponent 8 /ColorSpace /%s /Filter /FlateDecode /Length %d 0 R >>\nstream\n", width, height, space, id+3)
		if writeErr != nil {
			return writeErr
		}
		begin, err := out.Seek(0, io.SeekCurrent)
		if err != nil {
			return err
		}
		compressed, err := zlib.NewWriterLevel(out, zlib.BestSpeed)
		if err != nil {
			return err
		}
		err = copyRasterRows(compressed, in, int(width), int(height), channels)
		closeErr := compressed.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		end, err := out.Seek(0, io.SeekCurrent)
		if err != nil {
			return err
		}
		write("\nendstream\nendobj\n")
		start()
		write("%d\nendobj\n", end-begin)
	}

	if _, err := in.ReadByte(); err != io.EOF {
		return errRaster
	}
	xref, err := out.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	write("xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, offset := range offsets {
		write("%010d 00000 n \n", offset)
	}
	write("trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return writeErr
}

func copyRasterRows(out io.Writer, in *bufio.Reader, width, height, channels int) error {
	row := make([]byte, width*channels)
	for y := 0; y < height; {
		repeat, err := in.ReadByte()
		if err != nil {
			return err
		}
		lines := int(repeat) + 1
		if lines > height-y {
			return errRaster
		}
		for x := 0; x < len(row); {
			control, err := in.ReadByte()
			if err != nil {
				return err
			}
			if control == 128 {
				for i := x; i < len(row); i++ {
					row[i] = 255
				}
				break
			}
			run := (int(control) + 1) * channels
			if control > 128 {
				run = (257 - int(control)) * channels
			}
			if run > len(row)-x {
				return errRaster
			}
			if control > 128 {
				if _, err := io.ReadFull(in, row[x:x+run]); err != nil {
					return err
				}
			} else {
				pixel := row[x : x+channels]
				if _, err := io.ReadFull(in, pixel); err != nil {
					return err
				}
				for i := x + channels; i < x+run; i += channels {
					copy(row[i:i+channels], pixel)
				}
			}
			x += run
		}
		for range lines {
			if _, err := out.Write(row); err != nil {
				return err
			}
		}
		y += lines
	}
	return nil
}

func writeDocument(out *os.File, source io.Reader, format string) error {
	limited := &io.LimitedReader{R: source, N: maxDocument + 1}
	if format == urf {
		if err := rasterPDF(out, limited); err != nil {
			return err
		}
	} else {
		in := bufio.NewReader(limited)
		if header, _ := in.Peek(5); string(header) != "%PDF-" {
			return errors.New("invalid PDF header")
		}
		if _, err := io.Copy(out, in); err != nil {
			return err
		}
	}
	if limited.N == 0 {
		return errors.New("print job exceeds the size limit")
	}
	return nil
}

func printSettings(opts options) string {
	scale := "fit"
	if opts.layout {
		scale = "noscale"
	}
	settings := []string{scale, fmt.Sprintf("%dx", opts.copies), "paper=" + opts.paper, "simplex"}
	if opts.mono {
		settings = append(settings, "monochrome")
	} else {
		settings = append(settings, "color")
	}
	return strings.Join(settings, ",")
}

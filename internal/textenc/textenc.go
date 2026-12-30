// Package textenc reads and writes text that is not UTF-8: files of Notepad,
// PowerShell and Office in UTF-16 or an old Windows code page, and what
// programs write in the code page of the console. A model only sees UTF-8, and
// a file that it changes keeps the encoding it had.
package textenc

import (
	"bytes"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

// Encoding is how a text is stored. The zero value is UTF-8, as it is.
type Encoding struct {
	name string
	enc  encoding.Encoding
	bom  string
}

var (
	utf8BOM = Encoding{name: "UTF-8", bom: "\xef\xbb\xbf"}
	utf16LE = Encoding{name: "UTF-16", bom: "\xff\xfe", enc: unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM)}
	utf16BE = Encoding{name: "UTF-16", bom: "\xfe\xff", enc: unicode.UTF16(unicode.BigEndian, unicode.IgnoreBOM)}
)

// Decode returns the text of data and how it was encoded. Data that is no text,
// or that could not be written back byte by byte, is returned as it is.
func Decode(data []byte) (string, Encoding) {
	for _, e := range []Encoding{utf8BOM, utf16LE, utf16BE} {
		if bytes.HasPrefix(data, []byte(e.bom)) {
			if s, ok := e.decode(data); ok {
				return s, e
			}
			return string(data), Encoding{}
		}
	}
	if looksUTF16(data) {
		e := utf16LE
		e.bom = ""
		if s, ok := e.decode(data); ok {
			return s, e
		}
	}
	if utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return string(data), Encoding{}
	}
	if page := charmapOf(ansiPage()); page != nil {
		e := Encoding{name: page.String(), enc: page}
		if s, ok := e.decode(data); ok {
			return s, e
		}
	}
	return string(data), Encoding{}
}

// Text is Decode for those who only read.
func Text(data []byte) string {
	s, _ := Decode(data)
	return s
}

func (e Encoding) decode(data []byte) (string, bool) {
	body := data[len(e.bom):]
	s := string(body)
	if e.enc != nil {
		out, err := e.enc.NewDecoder().Bytes(body)
		if err != nil {
			return "", false
		}
		s = string(out)
	}
	if !utf8.ValidString(s) {
		return "", false
	}
	back, err := e.Encode(s)
	return s, err == nil && bytes.Equal(back, data)
}

// Encode is the way back to bytes. It fails when the encoding lacks a character.
func (e Encoding) Encode(s string) ([]byte, error) {
	if e.enc == nil {
		return []byte(e.bom + s), nil
	}
	out, err := e.enc.NewEncoder().Bytes([]byte(s))
	if err != nil {
		for _, r := range s {
			if _, err := e.enc.NewEncoder().String(string(r)); err != nil {
				return nil, fmt.Errorf("the file is stored as %s, which has no %q; use other characters", e.name, r)
			}
		}
		return nil, err
	}
	return append([]byte(e.bom), out...), nil
}

// looksUTF16 reports whether data is mostly plain letters with a zero byte
// after each: UTF-16 as Windows programs write it to a pipe, without a mark.
func looksUTF16(data []byte) bool {
	n := min(len(data), 512) &^ 1
	if n < 2 || len(data)%2 != 0 {
		return false
	}
	zero := 0
	for i := 0; i < n; i += 2 {
		if data[i] == 0 {
			return false
		}
		if data[i+1] == 0 {
			zero++
		}
	}
	return zero*10 >= n/2*7
}

// Output returns what a program wrote as UTF-8. Programs do not say which
// encoding they use, and one shell command can run several of them, so every
// line is looked at by itself.
func Output(data []byte) string {
	if utf8.Valid(data) && bytes.IndexByte(data, 0) < 0 {
		return string(data)
	}
	if bytes.HasPrefix(data, []byte(utf16LE.bom)) || looksUTF16(data) {
		return Text(data)
	}
	oem, ansi := outputPages()
	var b strings.Builder
	for _, line := range bytes.SplitAfter(data, []byte("\n")) {
		page := ansi
		if looksOEM(line) {
			page = oem
		}
		if m := charmapOf(page); m != nil && !utf8.Valid(line) && bytes.IndexByte(line, 0) < 0 {
			if out, err := m.NewDecoder().Bytes(line); err == nil {
				line = out
			}
		}
		b.Write(line)
	}
	return b.String()
}

// looksOEM reports whether the bytes above ASCII are those of a console code
// page: its letters are where the Windows pages have rare signs, and its lines
// for boxes and trees come in runs.
func looksOEM(line []byte) bool {
	for i, c := range line {
		if c >= 0x80 && c <= 0x90 || c >= 0x93 && c <= 0x95 || c >= 0x98 && c <= 0xa5 {
			return true
		}
		if i > 0 && c == line[i-1] && (c == 0xc4 || c == 0xcd || c == 0xdb) {
			return true
		}
	}
	return false
}

// charmapOf returns the table of a Windows code page, or nil.
func charmapOf(page uint32) *charmap.Charmap {
	return map[uint32]*charmap.Charmap{
		437: charmap.CodePage437, 850: charmap.CodePage850, 852: charmap.CodePage852, 855: charmap.CodePage855,
		858: charmap.CodePage858, 860: charmap.CodePage860, 862: charmap.CodePage862, 863: charmap.CodePage863,
		865: charmap.CodePage865, 866: charmap.CodePage866, 874: charmap.Windows874,
		1250: charmap.Windows1250, 1251: charmap.Windows1251, 1252: charmap.Windows1252, 1253: charmap.Windows1253,
		1254: charmap.Windows1254, 1255: charmap.Windows1255, 1256: charmap.Windows1256, 1257: charmap.Windows1257,
		1258: charmap.Windows1258,
	}[page]
}

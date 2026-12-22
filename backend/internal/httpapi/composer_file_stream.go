package httpapi

import (
	"bufio"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/simplifiedchinese"
	unicodeenc "golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
	"tugantry/backend/internal/attachmentpolicy"
	"tugantry/backend/internal/runtime"
)

var declaredFileEncoding = regexp.MustCompile(`(?i)(?:encoding\s*=\s*["']|charset\s*=\s*["']?)([a-z0-9_-]+)`)
var oleHeader = []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}

func safeComposerName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, name)
	return string([]rune(name)[:min(120, len([]rune(name)))])
}

// validateComposerDocument does not change bytes. The original accepted formats
// remain first; compatibility formats are additive and versioned.
func validateComposerDocument(file *os.File, name string, size int64) (runtime.Attachment, string) {
	ext := strings.ToLower(filepath.Ext(name))
	typ, ok := composerFileTypes[ext]
	if !ok {
		return runtime.Attachment{}, "unsupported_attachment_type"
	}
	meta := runtime.Attachment{Name: safeComposerName(name), MIMEType: typ, Size: size}
	if size <= 0 {
		return meta, "attachment_empty"
	}
	if size > attachmentpolicy.MaxDocumentBytes() {
		return meta, "attachment_too_large"
	}
	head := make([]byte, 4096)
	n, _ := file.ReadAt(head, 0)
	head = head[:n]
	valid := false
	switch ext {
	case ".pdf":
		valid = bytes.HasPrefix(head, []byte("%PDF-"))
	case ".zip", ".docx", ".xlsx", ".pptx":
		valid = bytes.HasPrefix(head, []byte{'P', 'K', 3, 4}) || bytes.HasPrefix(head, []byte{'P', 'K', 5, 6})
	case ".doc", ".ppt":
		valid = bytes.HasPrefix(head, oleHeader)
	case ".xls":
		valid = bytes.HasPrefix(head, oleHeader)
		if valid {
			meta.ActualFormat = "xls"
			break
		}
		enc, err := composerTextEncoding(file, head, true)
		if err != nil {
			return meta, "attachment_encoding_invalid"
		}
		meta.TextEncoding, meta.FormatVersion = enc, 2
		if validHTMLTable(file, enc) {
			meta.ActualFormat = "html-table"
			valid = true
		} else if validSpreadsheetML(file, enc) {
			meta.ActualFormat = "spreadsheetml"
			valid = true
		}
	default:
		// JSON intentionally keeps its previous UTF-8 text contract.
		enc, err := composerTextEncoding(file, head, ext != ".json")
		if err != nil {
			return meta, "attachment_encoding_invalid"
		}
		meta.TextEncoding, valid = enc, true
		if enc != "utf-8" {
			meta.FormatVersion = 2
		}
	}
	if !valid {
		return meta, "attachment_content_mismatch"
	}
	if meta.ActualFormat == "" {
		meta.ActualFormat = strings.TrimPrefix(ext, ".")
	}
	_, _ = file.Seek(0, io.SeekStart)
	return meta, ""
}
func textDecoder(name string) encoding.Encoding {
	switch name {
	case "utf-16le":
		return unicodeenc.UTF16(unicodeenc.LittleEndian, unicodeenc.IgnoreBOM)
	case "utf-16be":
		return unicodeenc.UTF16(unicodeenc.BigEndian, unicodeenc.IgnoreBOM)
	case "gb18030", "gbk":
		return simplifiedchinese.GB18030
	}
	return nil
}
func composerTextReader(file *os.File, enc string) io.Reader {
	_, _ = file.Seek(0, io.SeekStart)
	if decoder := textDecoder(enc); decoder != nil {
		return transform.NewReader(file, decoder.NewDecoder())
	}
	return file
}
func validComposerText(file *os.File, enc string) bool {
	reader := bufio.NewReaderSize(composerTextReader(file, enc), 64*1024)
	for {
		r, size, err := reader.ReadRune()
		if err == io.EOF {
			return true
		}
		if err != nil || r == 0 || (r == utf8.RuneError && (size == 1 || enc != "utf-8")) {
			return false
		}
	}
}
func composerTextEncoding(file *os.File, head []byte, expanded bool) (string, error) {
	invalid := errors.New("invalid text encoding")
	// Keep every previously valid UTF-8 document, including a literal U+FFFD.
	if validComposerText(file, "utf-8") {
		return "utf-8", nil
	}
	if !expanded {
		return "", invalid
	}
	selected := ""
	switch {
	case bytes.HasPrefix(head, []byte{0xff, 0xfe}):
		selected = "utf-16le"
	case bytes.HasPrefix(head, []byte{0xfe, 0xff}):
		selected = "utf-16be"
	case bytes.HasPrefix(head, []byte{0xef, 0xbb, 0xbf}):
		return "", invalid
	default:
		if match := declaredFileEncoding.FindSubmatch(head); len(match) > 1 {
			switch strings.ToLower(string(match[1])) {
			case "utf-8", "utf8":
				return "", invalid
			case "gbk", "gb2312", "gb18030":
				selected = "gb18030"
			default:
				return "", invalid
			}
		} else {
			selected = "gb18030"
		}
	}
	if validComposerText(file, selected) {
		return selected, nil
	}
	return "", invalid
}
func validHTMLTable(file *os.File, enc string) bool {
	tokenizer := html.NewTokenizer(composerTextReader(file, enc))
	tokenizer.SetMaxBuf(1024 * 1024)
	table, row, cell, found := 0, 0, 0, false
	for {
		kind := tokenizer.Next()
		if kind == html.ErrorToken {
			return tokenizer.Err() == io.EOF && found && table == 0 && row == 0 && cell == 0
		}
		token := tokenizer.Token()
		if kind == html.StartTagToken {
			switch token.Data {
			case "table":
				table++
			case "tr":
				if table > 0 {
					row++
				}
			case "td", "th":
				if row > 0 {
					cell++
					found = true
				}
			}
		} else if kind == html.EndTagToken {
			switch token.Data {
			case "table":
				if table > 0 {
					table--
					row, cell = 0, 0
				}
			case "tr":
				if row > 0 {
					row--
					cell = 0
				}
			case "td", "th":
				if cell > 0 {
					cell--
				}
			}
		}
	}
}

// encoding/xml can otherwise buffer an entire file as one attribute or text
// token. Bound each token as well as the overall request, as the HTML path does.
type composerXMLReader struct {
	reader    io.Reader
	remaining int
}

func (r *composerXMLReader) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, errors.New("XML token too large")
	}
	n, err := r.reader.Read(p[:min(len(p), r.remaining)])
	r.remaining -= n
	return n, err
}

func validSpreadsheetML(file *os.File, enc string) bool {
	reader := &composerXMLReader{reader: composerTextReader(file, enc)}
	decoder := xml.NewDecoder(reader)
	decoder.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) { return input, nil } // Already decoded strictly.
	const ns = "urn:schemas-microsoft-com:office:spreadsheet"
	var stack []xml.Name
	found := false
	for {
		reader.remaining = 1024 * 1024
		token, err := decoder.Token()
		if err == io.EOF {
			return found && len(stack) == 0
		}
		if err != nil {
			return false
		}
		switch v := token.(type) {
		case xml.Directive:
			return false // No DTD/entity declarations.
		case xml.StartElement:
			if len(stack) == 0 && (v.Name.Space != ns || v.Name.Local != "Workbook") {
				return false
			}
			if len(stack) > 64 {
				return false
			}
			if v.Name.Space == ns && v.Name.Local == "Data" && len(stack) >= 5 {
				names := []string{"Workbook", "Worksheet", "Table", "Row", "Cell"}
				match := true
				for i, name := range names {
					if stack[i].Space != ns || stack[i].Local != name {
						match = false
					}
				}
				found = found || match
			}
			stack = append(stack, v.Name)
		case xml.EndElement:
			if len(stack) == 0 {
				return false
			}
			stack = stack[:len(stack)-1]
		}
	}
}

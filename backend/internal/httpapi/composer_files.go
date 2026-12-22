package httpapi

import (
	"bytes"
	"mime"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"tugantry/backend/internal/attachmentpolicy"
	"tugantry/backend/internal/runtime"
)

var composerFileTypes = map[string]string{
	".pdf": "application/pdf", ".doc": "application/msword",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xls":  "application/vnd.ms-excel", ".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".ppt": "application/vnd.ms-powerpoint", ".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".txt": "text/plain", ".md": "text/markdown", ".csv": "text/csv", ".json": "application/json", ".zip": "application/zip",
}

func sanitizeComposerAttachment(name string, data []byte) (runtime.Attachment, []byte, string) {
	metadata, sanitized, reason, _ := sanitizeComposerAttachmentDetailed(name, data)
	return metadata, sanitized, reason
}

func sanitizeComposerAttachmentDetailed(name string, data []byte) (runtime.Attachment, []byte, string, *imageValidationDetails) {
	ext := strings.ToLower(filepath.Ext(name))
	typ, ok := composerFileTypes[ext]
	if !ok {
		return sanitizeImageAttachmentDetailed(name, data, runtime.MaxTaskAttachmentBytes, attachmentpolicy.Legacy().ImagePixels, attachmentpolicy.Legacy().ImageDimension)
	}
	if len(data) == 0 || len(data) > runtime.MaxTaskAttachmentBytes {
		return runtime.Attachment{}, nil, "attachment_too_large", nil
	}
	valid := false
	switch ext {
	case ".pdf":
		valid = bytes.HasPrefix(data, []byte("%PDF-"))
	case ".zip", ".docx", ".xlsx", ".pptx":
		valid = bytes.HasPrefix(data, []byte{'P', 'K', 3, 4}) || bytes.HasPrefix(data, []byte{'P', 'K', 5, 6})
	case ".doc", ".xls", ".ppt":
		valid = bytes.HasPrefix(data, []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1})
	default:
		valid = utf8.Valid(data) && !bytes.ContainsRune(data, 0)
	}
	if !valid {
		return runtime.Attachment{}, nil, "unsupported_attachment_type", nil
	}
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, name)
	if len([]rune(name)) > 120 {
		name = string([]rune(name)[:120])
	}
	return runtime.Attachment{Name: name, MIMEType: typ, Size: int64(len(data))}, data, "", nil
}

func composerFileMIME(typ string) bool {
	for _, value := range composerFileTypes {
		if value == typ {
			return true
		}
	}
	return false
}

func composerDisposition(name string) string {
	return mime.FormatMediaType("attachment", map[string]string{"filename": name})
}

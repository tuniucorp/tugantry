package attachmentpolicy

import "testing"

func TestAttachmentBoundaries(t *testing.T) {
	p := Current()
	if p.Version != 4 || p.MaxCount != 10 || p.DocumentBytes != 50*1024*1024 || p.ImageBytes != 15*1024*1024 || p.TotalBytes != 500*1024*1024 || p.ImageTotalBytes != 150*1024*1024 {
		t.Fatalf("unexpected attachment limits: %+v", p)
	}
	if MaxDocumentBytes() != 50*1024*1024 || MaxImageBytes() != 15*1024*1024 || MaxCount() != 20 || MaxImagePixels() != 16000000 || MaxImageDimension() != 16384 {
		t.Fatalf("unexpected aggregate limits: doc=%d img=%d count=%d pixels=%d dim=%d", MaxDocumentBytes(), MaxImageBytes(), MaxCount(), MaxImagePixels(), MaxImageDimension())
	}
	cases := []struct {
		name   string
		files  []File
		reason string
	}{
		{"empty file", []File{{Size: 0}}, "attachment_empty"},
		{"document boundary", []File{{Size: p.DocumentBytes}}, ""},
		{"document plus byte", []File{{Size: p.DocumentBytes + 1}}, "attachment_too_large"},
		{"image boundary", []File{{Size: p.ImageBytes, Image: true}}, ""},
		{"image plus byte", []File{{Size: p.ImageBytes + 1, Image: true}}, "attachment_too_large"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Validate(c.files, p); got != c.reason {
				t.Fatalf("%s != %s", got, c.reason)
			}
		})
	}
	// Every mix of ten files at their individual limits must fit, including
	// 500 MiB of documents and 150 MiB of images.
	for imageCount := 0; imageCount <= 10; imageCount++ {
		files := make([]File, 10)
		for i := range files {
			files[i] = File{Size: 50 * 1024 * 1024}
			if i < imageCount {
				files[i] = File{Size: 15 * 1024 * 1024, Image: true}
			}
		}
		if reason := Validate(files, p); reason != "" {
			t.Fatalf("ten files with %d images rejected: %s", imageCount, reason)
		}
		if Validate(append(files, File{Size: 1}), p) != "attachment_count_exceeded" {
			t.Fatalf("eleventh file accepted with %d images", imageCount)
		}
	}
	v3, ok := ForVersion(3)
	if !ok || v3.MaxCount != 10 || v3.DocumentBytes != 30*1024*1024 || v3.ImageBytes != 15*1024*1024 {
		t.Fatalf("policy 3 altered: %+v", v3)
	}
	if Validate([]File{{Size: 30 << 20}}, v3) != "" || Validate([]File{{Size: (30 << 20) + 1}}, v3) != "attachment_too_large" {
		t.Fatal("policy 3 30 MiB boundary broken")
	}
	if Validate([]File{{Size: 8 * 1024 * 1024}}, Legacy()) != "" {
		t.Fatal("15 MiB legacy reduced to 7")
	}
	legacyFiles := []File{{Size: 15 << 20}, {Size: 15 << 20}, {Size: 15 << 20}, {Size: 15 << 20}}
	if Validate(legacyFiles, Legacy()) != "" || Validate(append(legacyFiles, File{Size: 1}), Legacy()) != "attachment_count_exceeded" {
		t.Fatal("legacy four-file limit changed")
	}
}

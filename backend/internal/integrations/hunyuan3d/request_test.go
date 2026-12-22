package hunyuan3d

import "testing"

func TestValidateDefaultsProText(t *testing.T) {
	value, digest, preview, err := Validate(Payload{Prompt: "一只拿着工具的小牛"})
	if err != nil || value.Mode != "pro" || value.Model != "3.1" || value.FaceCount != 500000 || len(digest) != 64 || preview == "" {
		t.Fatalf("unexpected result: %#v %q %q %v", value, digest, preview, err)
	}
}

func TestValidateRejectsRapidAndRapidOnlyFormat(t *testing.T) {
	if _, _, _, err := Validate(Payload{Mode: "rapid", Prompt: "一只小牛"}); err == nil {
		t.Fatal("expected unsupported rapid mode rejection")
	}
	if _, _, _, err := Validate(Payload{Prompt: "一只小牛", ResultFormat: "GLB"}); err == nil {
		t.Fatal("expected unsupported GLB format selection rejection")
	}
}

func TestValidateProAndRejectsAmbiguousInput(t *testing.T) {
	value, _, _, err := Validate(Payload{Mode: "pro", Prompt: "行李箱", GenerateType: "Normal"})
	if err != nil || value.Model != "3.1" || value.FaceCount != 500000 {
		t.Fatalf("unexpected pro defaults: %#v %v", value, err)
	}
	if _, _, _, err = Validate(Payload{Prompt: "x", AttachmentID: "attachment_1", ImageSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", ImageName: "x.png"}); err == nil {
		t.Fatal("expected ambiguous input rejection")
	}
}

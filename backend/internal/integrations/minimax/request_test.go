package minimax

import "testing"

func TestReviewedGenerationFormats(t *testing.T) {
	defaults, _, _, err := ValidateImage(ImagePayload{Prompt: "默认图片"})
	if err != nil || defaults.Count != 1 || defaults.AspectRatio != "1:1" {
		t.Fatalf("unexpected image defaults: %#v %v", defaults, err)
	}
	image, digest, _, err := ValidateImage(ImagePayload{Prompt: "一只猫", AspectRatio: "16:9", Count: 2, PromptOptimizer: true})
	if err != nil || image.AspectRatio != "16:9" || len(digest) != 64 {
		t.Fatalf("unexpected image validation: %#v %s %v", image, digest, err)
	}
	if _, _, _, err = ValidateImage(ImagePayload{Prompt: "cat", Count: 9}); err == nil {
		t.Fatal("unreviewed image count accepted")
	}
	video, _, _, err := ValidateVideo(VideoPayload{Prompt: "海边日落", Duration: 5, Resolution: "2K", Ratio: "16:9"})
	if err != nil || video.Duration != 5 || video.Resolution != "2K" || video.Ratio != "16:9" {
		t.Fatalf("unexpected video validation: %#v %v", video, err)
	}
	if _, _, _, err = ValidateVideo(VideoPayload{Prompt: "cat", Duration: 16, Resolution: "2K", Ratio: "16:9"}); err == nil {
		t.Fatal("unsupported H3 duration accepted")
	}
	if _, _, _, err = ValidateVideo(VideoPayload{Prompt: "cat", Duration: 5, Resolution: "1080P", Ratio: "adaptive"}); err == nil {
		t.Fatal("unsupported H3 text-to-video format accepted")
	}
}

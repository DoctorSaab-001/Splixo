package client

import (
	"errors"
	"strings"
	"testing"
)

func testYouTubeFormat(id string, height int, video, audio bool, size int64, needsFFmpeg bool) YouTubeFormat {
	return YouTubeFormat{
		FormatID:       id,
		Height:         height,
		HasVideo:       video,
		HasAudio:       audio,
		Filesize:       size,
		RequiresFFmpeg: needsFFmpeg,
		Quality:        "test",
	}
}

func TestParseYouTubeVideoID(t *testing.T) {
	cases := map[string]string{
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ":        "dQw4w9WgXcQ",
		"https://youtube.com/watch?v=dQw4w9WgXcQ&list=PL123": "dQw4w9WgXcQ",
		"https://m.youtube.com/watch?v=dQw4w9WgXcQ":          "dQw4w9WgXcQ",
		"https://music.youtube.com/watch?v=dQw4w9WgXcQ":      "dQw4w9WgXcQ",
		"https://youtu.be/dQw4w9WgXcQ":                       "dQw4w9WgXcQ",
		"https://www.youtube.com/shorts/dQw4w9WgXcQ":         "dQw4w9WgXcQ",
		"https://www.youtube.com/embed/dQw4w9WgXcQ":          "dQw4w9WgXcQ",
		"youtube.com/watch?v=dQw4w9WgXcQ":                    "dQw4w9WgXcQ",
	}
	for input, want := range cases {
		got, err := parseYouTubeVideoID(input)
		if err != nil {
			t.Errorf("parseYouTubeVideoID(%q) error: %v", input, err)
			continue
		}
		if got != want {
			t.Errorf("parseYouTubeVideoID(%q) = %q, want %q", input, got, want)
		}
	}
	for _, input := range []string{"", "https://example.com/watch?v=dQw4w9WgXcQ", "https://youtu.be/short", "not a url"} {
		if _, err := parseYouTubeVideoID(input); err == nil {
			t.Errorf("parseYouTubeVideoID(%q) expected error", input)
		}
	}
	if !isYouTubeURL("https://www.youtube.com/watch?v=dQw4w9WgXcQ") {
		t.Error("isYouTubeURL accepted a valid watch URL")
	}
	if isYouTubeURL("https://example.com/watch?v=dQw4w9WgXcQ") {
		t.Error("isYouTubeURL accepted a non-YouTube URL")
	}
}

func TestGroupYouTubeFormats(t *testing.T) {
	formats := []YouTubeFormat{
		testYouTubeFormat("313", 2160, true, false, 100<<20, true),
		testYouTubeFormat("302", 1440, true, true, 80<<20, false),
		testYouTubeFormat("299", 1080, true, true, 60<<20, false),
		testYouTubeFormat("22", 720, true, true, 30<<20, false),
		testYouTubeFormat("140", 0, false, true, 5<<20, false),
	}
	groups := groupYouTubeFormats(formats)
	if len(groups) != 5 {
		t.Fatalf("got %d groups, want 5", len(groups))
	}
	if groups[0].Height != 2160 || groups[0].ProgressiveFormatID != "" || groups[0].VideoOnlyFormatID != "313" {
		t.Errorf("2160 group = %+v", groups[0])
	}
	if !groups[0].BestRequiresFFmpeg || !strings.Contains(groups[0].BestFormatID, "bv*[height=2160]") {
		t.Errorf("2160 best should be a merged selector: %+v", groups[0])
	}
	if groups[1].Height != 1440 || groups[1].ProgressiveFormatID != "302" || groups[1].BestFormatID != "302" {
		t.Errorf("1440 group = %+v", groups[1])
	}
	if groups[4].Height != 0 || groups[4].AudioFormatID != "140" || groups[4].BestFormatID != "ba" {
		t.Errorf("audio group = %+v", groups[4])
	}
}

func TestResolveYouTubeFormatMissingFFmpegFallback(t *testing.T) {
	probe := &YouTubeProbe{Formats: []YouTubeFormat{
		testYouTubeFormat("313", 2160, true, false, 100<<20, true),
		testYouTubeFormat("299", 1080, true, true, 60<<20, false),
		testYouTubeFormat("140", 0, false, true, 5<<20, false),
	}}
	selector, format, exact, err := resolveYouTubeFormatSelection(probe, "best", false)
	if err != nil {
		t.Fatalf("resolve best without ffmpeg: %v", err)
	}
	if !exact || selector != "299" || format.FormatID != "299" {
		t.Errorf("got selector=%q format=%+v exact=%v, want 299", selector, format, exact)
	}
	selector, _, _, err = resolveYouTubeFormatSelection(probe, "bv*[height=2160]+ba/b[height<=2160]", false)
	if err != nil {
		t.Fatalf("resolve merge selector without ffmpeg: %v", err)
	}
	if selector != "299" {
		t.Errorf("merge selector resolved to %q, want 299 fallback", selector)
	}
	if _, _, _, err := resolveYouTubeFormatSelection(probe, "bestaudio", false); err != nil {
		t.Fatalf("resolve bestaudio: %v", err)
	}
}

func TestTerminalYouTubeJobStates(t *testing.T) {
	for _, state := range []string{"completed", "failed", "cancelled", " COMPLETED ", "Cancelled"} {
		if !isTerminalYouTubeJobState(state) {
			t.Errorf("expected %q to be terminal", state)
		}
	}
	for _, state := range []string{"downloading", "cancelling", "paused", ""} {
		if isTerminalYouTubeJobState(state) {
			t.Errorf("expected %q to be non-terminal", state)
		}
	}
}

func TestResolveYouTubeFormatMissingFFmpegPrefersVideoOverAudio(t *testing.T) {
	probe := &YouTubeProbe{Formats: []YouTubeFormat{
		testYouTubeFormat("313", 2160, true, false, 100<<20, false),
		testYouTubeFormat("140", 0, false, true, 5<<20, false),
	}}
	selector, format, exact, err := resolveYouTubeFormatSelection(probe, "best", false)
	if err != nil {
		t.Fatalf("resolve best without ffmpeg: %v", err)
	}
	if !exact || selector != "313" || format.FormatID != "313" {
		t.Errorf("got selector=%q format=%+v exact=%v, want video-only 313", selector, format, exact)
	}
}

func TestResolveYouTubeFormatMissingFFmpegNoFallback(t *testing.T) {
	probe := &YouTubeProbe{Formats: []YouTubeFormat{
		testYouTubeFormat("313", 2160, true, false, 100<<20, true),
	}}
	_, _, _, err := resolveYouTubeFormatSelection(probe, "best", false)
	if err == nil {
		t.Fatal("expected missing-ffmpeg error")
	}
	var youtubeErr *YouTubeError
	if !errors.As(err, &youtubeErr) || youtubeErr.Reason != "missing-ffmpeg" {
		t.Errorf("got %v, want missing-ffmpeg", err)
	}
}

func TestResolveYouTubeFormatWithFFmpegUsesMergedSelector(t *testing.T) {
	probe := &YouTubeProbe{Formats: []YouTubeFormat{
		testYouTubeFormat("313", 2160, true, false, 100<<20, true),
		testYouTubeFormat("140", 0, false, true, 5<<20, false),
	}}
	selector, _, exact, err := resolveYouTubeFormatSelection(probe, "best", true)
	if err != nil {
		t.Fatalf("resolve best with ffmpeg: %v", err)
	}
	if exact || selector != "bv*+ba/b" {
		t.Errorf("got selector=%q exact=%v, want merged selector", selector, exact)
	}
}

func TestParseYtdlpProgress(t *testing.T) {
	line := "[download]  45.3% of ~  100.00MiB at  2.00MiB/s ETA 00:30"
	downloaded, total, speed, eta, ok := parseYtdlpProgress(line)
	if !ok {
		t.Fatal("expected progress line to parse")
	}
	if total != 100<<20 {
		t.Errorf("total = %d, want %d", total, 100<<20)
	}
	if speed != 2<<20 {
		t.Errorf("speed = %d, want %d", speed, 2<<20)
	}
	if eta != "00:30" {
		t.Errorf("eta = %q, want 00:30", eta)
	}
	wantDownloaded := int64(100<<20) * 453 / 1000
	if downloaded != wantDownloaded {
		t.Errorf("downloaded = %d, want %d", downloaded, wantDownloaded)
	}
	if _, _, _, _, ok := parseYtdlpProgress("some unrelated output"); ok {
		t.Error("unrelated line parsed as progress")
	}
}

func TestParseByteSize(t *testing.T) {
	cases := map[string]int64{
		"0B":       0,
		"500B":     500,
		"10.00MiB": 10 << 20,
		"1.5GiB":   1536 << 20,
		"2KiB":     2 << 10,
	}
	for input, want := range cases {
		got, ok := parseByteSize(input)
		if !ok || got != want {
			t.Errorf("parseByteSize(%q) = %d, %v; want %d, true", input, got, ok, want)
		}
	}
}

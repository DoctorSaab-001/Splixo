package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// YouTubeFormat is one row returned by the yt-dlp probe. It is deliberately
// plain JSON so the WPF client and browser extension can render the same list.
type YouTubeFormat struct {
	FormatID       string `json:"formatId"`
	Format         string `json:"format"`
	Extension      string `json:"extension"`
	Width          int    `json:"width,omitempty"`
	Height         int    `json:"height,omitempty"`
	FPS            int    `json:"fps,omitempty"`
	VCodec         string `json:"vcodec,omitempty"`
	ACodec         string `json:"acodec,omitempty"`
	HasVideo       bool   `json:"hasVideo"`
	HasAudio       bool   `json:"hasAudio"`
	Filesize       int64  `json:"filesize,omitempty"`
	FilesizeApprox int64  `json:"filesizeApprox,omitempty"`
	Bitrate        int64  `json:"bitrate,omitempty"`
	Note           string `json:"note,omitempty"`
	Quality        string `json:"quality"`
	RequiresFFmpeg bool   `json:"requiresFFmpeg"`
}

// YouTubeProbe is the result of probing a YouTube URL.
type YouTubeProbe struct {
	VideoID       string                `json:"videoId"`
	Title         string                `json:"title"`
	Uploader      string                `json:"uploader"`
	Duration      int64                 `json:"duration"`
	Formats       []YouTubeFormat       `json:"formats"`
	Progressive   []YouTubeFormat       `json:"progressiveFormats"`
	AudioOnly     []YouTubeFormat       `json:"audioOnlyFormats"`
	QualityGroups []YouTubeQualityGroup `json:"qualityGroups"`
	BestFormat    string                `json:"bestFormat"`
	BestAudioOnly string                `json:"bestAudioOnly"`
	Warning       string                `json:"warning,omitempty"`
}

// YouTubeError is a user-facing yt-dlp failure with a stable reason code.
type YouTubeError struct {
	Reason string `json:"reason"`
	Msg    string `json:"message"`
}

func (e *YouTubeError) Error() string { return e.Msg }

// ytdlpBinary locates the existing yt-dlp executable. It never downloads or
// installs anything; a missing binary is a clear, non-crashing error.
func ytdlpBinary() (string, error) {
	if path, err := exec.LookPath("yt-dlp"); err == nil {
		return path, nil
	}
	candidates := []string{
		filepath.Join("bin", "yt-dlp.exe"),
		filepath.Join("bin", "yt-dlp"),
		filepath.Join("native", "bin", "yt-dlp.exe"),
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "yt-dlp.exe"),
			filepath.Join(dir, "yt-dlp"),
		)
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", &YouTubeError{
		Reason: "missing-ytdlp",
		Msg:    "yt-dlp was not found. Install it and ensure it is on PATH, or place yt-dlp.exe next to splixo-client.exe.",
	}
}

func ffmpegAvailable() bool { return ffmpegAvailability() }

var ffmpegAvailability = func() bool {
	if _, err := exec.LookPath("ffmpeg"); err == nil {
		return true
	}
	if exe, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(exe), "ffmpeg.exe")
		if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

type ytdlpJSON struct {
	ID       string            `json:"id"`
	Title    string            `json:"title"`
	Uploader string            `json:"uploader"`
	Duration int64             `json:"duration"`
	Formats  []json.RawMessage `json:"formats"`
}

func probeYtdlp(ctx context.Context, rawURL string) (*YouTubeProbe, error) {
	binary, err := ytdlpBinary()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary,
		"--no-playlist",
		"--skip-download",
		"--dump-single-json",
		"--ignore-config",
		"--no-warnings",
		rawURL,
	)
	var stdout, stderr bytesBuffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	if runErr != nil {
		return nil, classifyYtdlpError(runErr, stderr.String())
	}
	var payload ytdlpJSON
	if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
		return nil, &YouTubeError{Reason: "parse-failed", Msg: "yt-dlp returned unreadable JSON: " + err.Error()}
	}
	probe := &YouTubeProbe{
		VideoID:  payload.ID,
		Title:    payload.Title,
		Uploader: payload.Uploader,
		Duration: payload.Duration,
	}
	for _, raw := range payload.Formats {
		var format ytdlpFormat
		if err := json.Unmarshal(raw, &format); err != nil {
			continue
		}
		if format.FormatID == "" {
			continue
		}
		if strings.EqualFold(format.VCodec, "none") && strings.EqualFold(format.ACodec, "none") {
			// Storyboard/image entries are not downloadable streams.
			continue
		}
		converted := ytdlpFormatToYouTubeFormat(format)
		if converted.FormatID == "" {
			continue
		}
		probe.Formats = append(probe.Formats, converted)
	}
	sort.Slice(probe.Formats, func(i, j int) bool {
		left, right := probe.Formats[i], probe.Formats[j]
		if left.HasVideo != right.HasVideo {
			return left.HasVideo
		}
		if left.HasAudio != right.HasAudio {
			return left.HasAudio
		}
		return left.Height > right.Height
	})
	for _, format := range probe.Formats {
		if format.HasVideo && format.HasAudio {
			probe.Progressive = append(probe.Progressive, format)
			if probe.BestFormat == "" {
				probe.BestFormat = format.FormatID
			}
		}
		if !format.HasVideo && format.HasAudio {
			probe.AudioOnly = append(probe.AudioOnly, format)
			if probe.BestAudioOnly == "" {
				probe.BestAudioOnly = format.FormatID
			}
		}
	}
	probe.QualityGroups = groupYouTubeFormats(probe.Formats)
	ffmpeg := ffmpegAvailable()
	switch {
	case ffmpeg && probe.hasVideoOnlyFormat():
		probe.BestFormat = "bv*+ba/b"
	case !ffmpeg:
		if fallback, ok := fallbackNoFFmpegFormat(probe, false); ok {
			probe.BestFormat = fallback.FormatID
		} else if probe.BestFormat != "" {
			// Keep the best progressive/audio format already selected.
		} else {
			probe.BestFormat = "b"
		}
	case probe.BestFormat != "":
		// Keep the best progressive/audio format already selected.
	default:
		probe.BestFormat = "b"
	}
	if probe.BestAudioOnly == "" && len(probe.AudioOnly) > 0 {
		probe.BestAudioOnly = "ba"
	}
	if !ffmpeg && len(probe.Progressive) == 0 && len(probe.Formats) > 0 {
		probe.Warning = "ffmpeg was not found. Merged video+audio downloads are unavailable; the best download is video-only or audio-only. Install ffmpeg for merged quality."
	}
	return probe, nil
}

func (p *YouTubeProbe) hasVideoOnlyFormat() bool {
	for _, format := range p.Formats {
		if format.HasVideo && !format.HasAudio {
			return true
		}
	}
	return false
}

type ytdlpFormat struct {
	FormatID       string  `json:"format_id"`
	FormatNote     string  `json:"format_note"`
	Ext            string  `json:"ext"`
	Width          int     `json:"width"`
	Height         int     `json:"height"`
	FPS            float64 `json:"fps"`
	VCodec         string  `json:"vcodec"`
	ACodec         string  `json:"acodec"`
	Filesize       int64   `json:"filesize"`
	FilesizeApprox int64   `json:"filesize_approx"`
	Bitrate        float64 `json:"bitrate"`
	Tbr            float64 `json:"tbr"`
	Format         string  `json:"format"`
}

func formatBitrate(bitrate, tbr float64) int64 {
	if bitrate > 0 {
		return int64(bitrate)
	}
	if tbr > 0 {
		return int64(tbr * 1000)
	}
	return 0
}

func ytdlpFormatToYouTubeFormat(format ytdlpFormat) YouTubeFormat {
	hasVideo := format.VCodec != "" && !strings.EqualFold(format.VCodec, "none")
	hasAudio := format.ACodec != "" && !strings.EqualFold(format.ACodec, "none")
	requiresFFmpeg := hasVideo && hasAudio && format.Ext != "mp4" && format.Ext != "webm"
	return YouTubeFormat{
		FormatID:       format.FormatID,
		Format:         format.Format,
		Extension:      strings.ToLower(format.Ext),
		Width:          format.Width,
		Height:         format.Height,
		FPS:            int(format.FPS),
		VCodec:         format.VCodec,
		ACodec:         format.ACodec,
		HasVideo:       hasVideo,
		HasAudio:       hasAudio,
		Filesize:       format.Filesize,
		FilesizeApprox: format.FilesizeApprox,
		Bitrate:        formatBitrate(format.Bitrate, format.Tbr),
		Note:           format.FormatNote,
		RequiresFFmpeg: requiresFFmpeg,
	}
}

func (f YouTubeFormat) QualityLabel() string {
	parts := make([]string, 0, 3)
	if f.Height > 0 {
		parts = append(parts, fmt.Sprintf("%dp", f.Height))
	}
	if f.FPS > 0 {
		parts = append(parts, fmt.Sprintf("%dfps", f.FPS))
	}
	if f.HasVideo && f.HasAudio {
		parts = append(parts, "progressive")
	} else if f.HasVideo {
		parts = append(parts, "video-only")
	} else if f.HasAudio {
		parts = append(parts, "audio-only")
	}
	if f.RequiresFFmpeg && !ffmpegAvailable() {
		parts = append(parts, "needs ffmpeg")
	}
	if len(parts) == 0 {
		return f.Note
	}
	return strings.Join(parts, " · ")
}

func (f YouTubeFormat) Size() int64 {
	if f.Filesize > 0 {
		return f.Filesize
	}
	return f.FilesizeApprox
}

func classifyYtdlpError(runErr error, stderr string) error {
	detail := strings.ToLower(stderr + " " + runErr.Error())
	switch {
	case strings.Contains(detail, "is not available") && strings.Contains(detail, "drm"):
		return &YouTubeError{Reason: "drm", Msg: "This video is DRM-protected and cannot be downloaded."}
	case strings.Contains(detail, "age-restricted"):
		return &YouTubeError{Reason: "age-gated", Msg: "This video is age-restricted and requires an authenticated age gate."}
	case strings.Contains(detail, "members-only") || strings.Contains(detail, "member-only"):
		return &YouTubeError{Reason: "members-only", Msg: "This video is members-only. Join the channel or use an authorized account."}
	case strings.Contains(detail, "not available in your country") || strings.Contains(detail, "copyright"):
		return &YouTubeError{Reason: "geo-locked", Msg: "This video is not available in your region."}
	case strings.Contains(detail, "private video"):
		return &YouTubeError{Reason: "private", Msg: "This video is private."}
	case strings.Contains(detail, "removed"):
		return &YouTubeError{Reason: "unavailable", Msg: "This video is no longer available."}
	case strings.Contains(detail, "confirm you are not a bot") || strings.Contains(detail, "not a bot"):
		return &YouTubeError{Reason: "bot-check", Msg: "YouTube is asking you to confirm you are not a bot. Retry in a browser and try again."}
	case strings.Contains(detail, "sign in to confirm you're not a bot") || strings.Contains(detail, "verify you are not a bot"):
		return &YouTubeError{Reason: "bot-check", Msg: "YouTube bot check required. Sign in to YouTube and retry."}
	case strings.Contains(detail, "no video formats") || strings.Contains(detail, "no formats found"):
		return &YouTubeError{Reason: "no-formats", Msg: "No downloadable formats were found for this video."}
	case errors.Is(runErr, context.DeadlineExceeded):
		return &YouTubeError{Reason: "timeout", Msg: "yt-dlp timed out while probing the video."}
	}
	return &YouTubeError{Reason: "yt-dlp-failed", Msg: strings.TrimSpace(stderr)}
}

func maxInt64(left, right int64) int64 {
	if left > right {
		return left
	}
	return right
}

type bytesBuffer struct {
	strings.Builder
}

func (b *bytesBuffer) Write(p []byte) (int, error) { return b.Builder.Write(p) }
func (b *bytesBuffer) Bytes() []byte               { return []byte(b.Builder.String()) }

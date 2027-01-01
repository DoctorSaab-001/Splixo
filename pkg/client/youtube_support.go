package client

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// YouTubeQualityGroup is one height tier from a probe. BestFormatID is a
// yt-dlp -f selector: a concrete progressive/audio ID when one exists, or a
// merged bv*+ba/b[height<=H] selector that needs ffmpeg.
type YouTubeQualityGroup struct {
	Height              int    `json:"height"`
	Label               string `json:"label"`
	ProgressiveFormatID string `json:"progressiveFormatId"`
	ProgressiveSize     int64  `json:"progressiveSize"`
	VideoOnlyFormatID   string `json:"videoOnlyFormatId"`
	AudioFormatID       string `json:"audioFormatId"`
	BestFormatID        string `json:"bestFormatId"`
	BestRequiresFFmpeg  bool   `json:"bestRequiresFFmpeg"`
	Size                int64  `json:"size"`
}

var ytdlpProgressPattern = regexp.MustCompile(`\[download\]\s+(?:\d+(?:\.\d+)?)%\s+of\s+~?\s*(\S+(?:[KMGTP]i?B|B))\s+at\s+(\S+(?:[KMGTP]i?B|B|/s))\s+ETA\s+(\S+)`)
var ytdlpPercentPattern = regexp.MustCompile(`\[download\]\s+(\d+(?:\.\d+)?)%`)

// isYouTubeURL reports whether raw is a supported YouTube watch/share URL.
func isYouTubeURL(raw string) bool {
	_, err := parseYouTubeVideoID(raw)
	return err == nil
}

// parseYouTubeVideoID extracts the 11-character video ID from youtube.com,
// www.youtube.com, m.youtube.com, music.youtube.com, youtu.be and shorts URLs.
func parseYouTubeVideoID(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", &YouTubeError{Reason: "invalid-url", Msg: "Enter a YouTube URL."}
	}
	if !strings.HasPrefix(trimmed, "http://") && !strings.HasPrefix(trimmed, "https://") {
		trimmed = "https://" + strings.TrimPrefix(trimmed, "//")
	}
	parsed, err := url.ParseRequestURI(trimmed)
	if err != nil {
		return "", &YouTubeError{Reason: "invalid-url", Msg: "Enter a valid YouTube URL."}
	}
	host := strings.ToLower(parsed.Hostname())
	host = strings.TrimPrefix(host, "www.")
	host = strings.TrimPrefix(host, "m.")
	host = strings.TrimPrefix(host, "music.")
	switch host {
	case "youtube.com", "youtu.be":
		if host == "youtu.be" {
			parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
			if len(parts) > 0 && len(parts[0]) == 11 {
				return parts[0], nil
			}
			return "", &YouTubeError{Reason: "invalid-url", Msg: "Enter a valid youtu.be URL."}
		}
		if parsed.Path == "/watch" {
			if id := parsed.Query().Get("v"); len(id) == 11 {
				return id, nil
			}
		}
		for _, prefix := range []string{"/shorts/", "/embed/", "/v/", "/live/"} {
			if strings.HasPrefix(parsed.Path, prefix) {
				parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
				if len(parts) > 1 && len(parts[1]) == 11 {
					return parts[1], nil
				}
			}
		}
	}
	return "", &YouTubeError{Reason: "invalid-url", Msg: "Enter a youtube.com/watch, youtu.be, or youtube.com/shorts URL."}
}

// bestFormatSelector returns the default yt-dlp format selector. Merged
// video+audio needs ffmpeg; without it a progressive "b" format is used.
func bestFormatSelector(ffmpeg bool) string {
	if ffmpeg {
		return "bv*+ba/b"
	}
	return "b"
}

// groupYouTubeFormats merges formats into height tiers. Audio-only gets a
// final Height 0 group with the "ba" selector.
func groupYouTubeFormats(formats []YouTubeFormat) []YouTubeQualityGroup {
	if len(formats) == 0 {
		return nil
	}
	heights := make(map[int]struct{})
	for _, format := range formats {
		if format.HasVideo && format.Height > 0 {
			heights[format.Height] = struct{}{}
		}
	}
	ordered := make([]int, 0, len(heights))
	for height := range heights {
		ordered = append(ordered, height)
	}
	// insertion sort descending; avoids importing sort for a tiny list
	for i := 1; i < len(ordered); i++ {
		for j := i; j > 0 && ordered[j-1] < ordered[j]; j-- {
			ordered[j-1], ordered[j] = ordered[j], ordered[j-1]
		}
	}
	groups := make([]YouTubeQualityGroup, 0, len(ordered)+1)
	for _, height := range ordered {
		progressive := pickYouTubeFormat(formats, func(f YouTubeFormat) bool {
			return f.HasVideo && f.HasAudio && f.Height == height
		})
		videoOnly := pickYouTubeFormat(formats, func(f YouTubeFormat) bool {
			return f.HasVideo && !f.HasAudio && f.Height == height
		})
		group := YouTubeQualityGroup{
			Height:              height,
			Label:               fmt.Sprintf("%dp", height),
			ProgressiveFormatID: formatIDOrEmpty(progressive),
			ProgressiveSize:     sizeOf(progressive),
			VideoOnlyFormatID:   formatIDOrEmpty(videoOnly),
		}
		switch {
		case progressive != nil:
			group.BestFormatID = progressive.FormatID
			group.Size = group.ProgressiveSize
		case videoOnly != nil:
			group.BestFormatID = fmt.Sprintf("bv*[height=%d]+ba/b[height<=%d]", height, height)
			group.BestRequiresFFmpeg = true
			group.Size = sizeOf(videoOnly)
		default:
			group.BestFormatID = fmt.Sprintf("bv*[height=%d]+ba/b[height<=%d]", height, height)
			group.BestRequiresFFmpeg = true
		}
		groups = append(groups, group)
	}
	audio := pickYouTubeFormat(formats, func(f YouTubeFormat) bool {
		return !f.HasVideo && f.HasAudio
	})
	if audio != nil {
		groups = append(groups, YouTubeQualityGroup{
			Height:             0,
			Label:              "Audio",
			AudioFormatID:      audio.FormatID,
			BestFormatID:       "ba",
			BestRequiresFFmpeg: false,
			Size:               sizeOf(audio),
		})
	}
	return groups
}

func pickYouTubeFormat(formats []YouTubeFormat, predicate func(YouTubeFormat) bool) *YouTubeFormat {
	var best *YouTubeFormat
	for i := range formats {
		format := formats[i]
		if !predicate(format) {
			continue
		}
		if best == nil || formatPreference(format) > formatPreference(*best) {
			copy := format
			best = &copy
		}
	}
	return best
}

func formatPreference(format YouTubeFormat) int64 {
	return maxInt64(format.Size(), format.Bitrate)
}

func sizeOf(format *YouTubeFormat) int64 {
	if format == nil {
		return 0
	}
	return format.Size()
}

func formatIDOrEmpty(format *YouTubeFormat) string {
	if format == nil {
		return ""
	}
	return format.FormatID
}

// resolveYouTubeFormatSelection maps a UI/API format selector to the actual
// yt-dlp -f value. When ffmpeg is unavailable, merged selectors fall back to
// a progressive or audio-only format instead of failing. The bool reports
// whether the result is a concrete format rather than a selector.
func resolveYouTubeFormatSelection(probe *YouTubeProbe, formatID string, ffmpeg bool) (string, YouTubeFormat, bool, error) {
	requested := strings.TrimSpace(formatID)
	if requested == "" {
		requested = "best"
	}
	if requested == "best" || requested == "bestvideo" || requested == "bv*+ba/b" {
		if ffmpeg {
			return "bv*+ba/b", YouTubeFormat{FormatID: "bv*+ba/b", Quality: "best merged"}, false, nil
		}
		if fallback, ok := fallbackNoFFmpegFormat(probe, false); ok {
			return fallback.FormatID, fallback, true, nil
		}
		return "", YouTubeFormat{}, false, &YouTubeError{Reason: "missing-ffmpeg", Msg: "Merging video and audio needs ffmpeg, and ffmpeg was not found. Choose a progressive or audio-only format."}
	}
	if requested == "bestaudio" || requested == "ba" {
		audio := pickYouTubeFormat(probe.Formats, func(f YouTubeFormat) bool {
			return !f.HasVideo && f.HasAudio && !f.RequiresFFmpeg
		})
		if audio == nil {
			audio = pickYouTubeFormat(probe.Formats, func(f YouTubeFormat) bool {
				return !f.HasVideo && f.HasAudio
			})
		}
		if audio == nil {
			return "", YouTubeFormat{}, false, &YouTubeError{Reason: "no-formats", Msg: "No audio-only formats were found for this video."}
		}
		return "ba", *audio, true, nil
	}
	for i := range probe.Formats {
		format := probe.Formats[i]
		if format.FormatID != requested {
			continue
		}
		if !ffmpeg && format.RequiresFFmpeg {
			if fallback, ok := fallbackNoFFmpegFormat(probe, false); ok {
				return fallback.FormatID, fallback, true, nil
			}
			return "", YouTubeFormat{}, false, &YouTubeError{Reason: "missing-ffmpeg", Msg: "This format needs ffmpeg to merge streams, and ffmpeg was not found. Choose a progressive or audio-only format."}
		}
		return requested, format, true, nil
	}
	// Unknown values are treated as yt-dlp selectors (for example a group's
	// bv*+ba/b[height<=1080] selector). Without ffmpeg, merge selectors are
	// rewritten to the best non-merge fallback.
	if !ffmpeg && looksLikeMergeSelector(requested) {
		if fallback, ok := fallbackNoFFmpegFormat(probe, false); ok {
			return fallback.FormatID, fallback, true, nil
		}
		return "", YouTubeFormat{}, false, &YouTubeError{Reason: "missing-ffmpeg", Msg: "This selector needs ffmpeg to merge streams, and ffmpeg was not found. Choose a progressive or audio-only format."}
	}
	return requested, YouTubeFormat{FormatID: requested, Quality: requested}, false, nil
}

func looksLikeMergeSelector(selector string) bool {
	lower := strings.ToLower(selector)
	return strings.Contains(lower, "+") || strings.Contains(lower, "bv") || strings.Contains(lower, "/b")
}

func fallbackNoFFmpegFormat(probe *YouTubeProbe, preferAudio bool) (YouTubeFormat, bool) {
	if probe == nil {
		return YouTubeFormat{}, false
	}
	progressive := pickYouTubeFormat(probe.Formats, func(f YouTubeFormat) bool {
		return f.HasVideo && f.HasAudio && !f.RequiresFFmpeg
	})
	videoOnly := pickYouTubeFormat(probe.Formats, func(f YouTubeFormat) bool {
		return f.HasVideo && !f.HasAudio && !f.RequiresFFmpeg
	})
	audioOnly := pickYouTubeFormat(probe.Formats, func(f YouTubeFormat) bool {
		return !f.HasVideo && f.HasAudio && !f.RequiresFFmpeg
	})
	if preferAudio {
		switch {
		case audioOnly != nil:
			return *audioOnly, true
		case progressive != nil:
			return *progressive, true
		case videoOnly != nil:
			return *videoOnly, true
		}
		return YouTubeFormat{}, false
	}
	switch {
	case progressive != nil:
		return *progressive, true
	case videoOnly != nil:
		return *videoOnly, true
	case audioOnly != nil:
		return *audioOnly, true
	}
	return YouTubeFormat{}, false
}

var byteSizePattern = regexp.MustCompile(`(?i)^(\d+(?:\.\d+)?)\s*([KMGTP]?i?B)?$`)

// parseByteSize converts yt-dlp style sizes (10.00MiB, 1.5GiB, 500B) to bytes.
func parseByteSize(value string) (int64, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	matches := byteSizePattern.FindStringSubmatch(value)
	if matches == nil {
		return 0, false
	}
	number, err := strconv.ParseFloat(matches[1], 64)
	if err != nil {
		return 0, false
	}
	unit := strings.ToLower(strings.ReplaceAll(matches[2], "", ""))
	mult := int64(1)
	switch unit {
	case "kb", "kib":
		mult = 1024
	case "mb", "mib":
		mult = 1024 * 1024
	case "gb", "gib":
		mult = 1024 * 1024 * 1024
	case "tb", "tib":
		mult = 1024 * 1024 * 1024 * 1024
	case "pb", "pib":
		mult = 1024 * 1024 * 1024 * 1024 * 1024
	}
	return int64(number * float64(mult)), true
}

// parseYtdlpProgress extracts downloaded/total bytes, speed and ETA from a
// yt-dlp --newline progress line.
func parseYtdlpProgress(line string) (downloaded, total, speed int64, eta string, ok bool) {
	matches := ytdlpProgressPattern.FindStringSubmatch(line)
	if matches == nil {
		if !ytdlpPercentPattern.MatchString(line) {
			return 0, 0, 0, "", false
		}
		percentText := ytdlpPercentPattern.FindStringSubmatch(line)[1]
		percent, err := strconv.ParseFloat(percentText, 64)
		if err != nil {
			return 0, 0, 0, "", false
		}
		return int64(percent / 100), 0, 0, "", true
	}
	totalBytes, okTotal := parseByteSize(matches[1])
	speedBytes, okSpeed := parseByteSize(strings.TrimSuffix(matches[2], "/s"))
	if !okTotal {
		return 0, 0, 0, "", false
	}
	if okSpeed {
		speed = speedBytes
	}
	percentText := ytdlpPercentPattern.FindStringSubmatch(line)
	if percentText == nil {
		return 0, totalBytes, speed, matches[3], true
	}
	percent, err := strconv.ParseFloat(percentText[1], 64)
	if err != nil {
		return 0, totalBytes, speed, matches[3], true
	}
	downloaded = int64(float64(totalBytes) * percent / 100)
	return downloaded, totalBytes, speed, matches[3], true
}

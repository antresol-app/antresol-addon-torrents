// Code copied from the core by tools/corecopy.sh. DO NOT EDIT.

// Package media wraps ffprobe/ffmpeg: stream inspection, the direct/remux/
// transcode playback decision and HLS transcoding sessions. It is standalone
// and consumes only values passed in by the caller.
package media

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type VideoStream struct {
	// Index is the stream's ffprobe index: the main video stream, which is
	// not always 0 (a cover picture may come first). 0 in probe-cache rows
	// made before it was recorded.
	Index          int `json:",omitempty"`
	Codec, Profile string
	Width, Height  int
	HDR            bool
	BitRate        int64
	PixFmt         string
	BitDepth       int // 8 when unknown
	// CodecTag is ffprobe's codec_tag_string ("hvc1", "hev1", "avc1"…);
	// "" in probe-cache rows made before it was recorded.
	CodecTag string
	// ColorTransfer is ffprobe's color_transfer ("smpte2084" = PQ,
	// "arib-std-b67" = HLG, …); "" when unknown or in older cache rows.
	ColorTransfer string `json:",omitempty"`
	// HDRMastering and HDRLightLevel: an HDR10 (PQ) source carries
	// mastering-display and content-light-level metadata (in the container
	// or the first frame); nil = not looked at (SDR, HLG, a probe-cache row
	// made before they were recorded, a failed look).
	HDRMastering  *bool `json:",omitempty"`
	HDRLightLevel *bool `json:",omitempty"`
	// DolbyVision: the stream carries a Dolby Vision configuration record.
	DolbyVision bool `json:",omitempty"`
	// DVProfile and DVCompat are that record's dv_profile and
	// dv_bl_signal_compatibility_id (0: none, or a probe-cache row made
	// before they were recorded; see DVNoCompatibleBase).
	DVProfile int `json:",omitempty"`
	DVCompat  int `json:",omitempty"`
	// FieldOrder is ffprobe's field_order ("progressive", "tt", "bb", "tb",
	// "bt", "unknown"); "" in probe-cache rows made before it was recorded.
	FieldOrder string `json:",omitempty"`
	// FrameRate is the average frames a second (ffprobe's avg_frame_rate);
	// 0 when unknown and in probe-cache rows made before it was recorded.
	FrameRate float64 `json:",omitempty"`
	// Rate is the frame rate as ffprobe gives it, exact (24000/1001): the
	// average (avg_frame_rate), or r_frame_rate when that is unknown; zero
	// when neither is known and in probe-cache rows made before it was
	// recorded.
	Rate Rational `json:",omitzero"`
}

// Rational is Num/Den, both positive when it is known.
type Rational struct{ Num, Den int64 }

// parseRational reads ffprobe's "num/den"; the zero Rational for one that is
// not two positive numbers.
func parseRational(s string) Rational {
	num, den, ok := strings.Cut(s, "/")
	n, err := strconv.ParseInt(num, 10, 32)
	d, derr := strconv.ParseInt(den, 10, 32)
	if !ok || err != nil || derr != nil || n <= 0 || d <= 0 {
		return Rational{}
	}
	return Rational{n, d}
}

// Interlaced: the picture is stored as fields (top or bottom first). An
// unknown or unrecorded order counts as progressive: ffprobe says "unknown"
// for most files it simply cannot tell.
func (v VideoStream) Interlaced() bool {
	switch v.FieldOrder {
	case "tt", "bb", "tb", "bt":
		return true
	}
	return false
}

// NoHDRMastering: a PQ source known to lack mastering-display metadata
// (VA-API's tone mapping refuses it).
func (v *VideoStream) NoHDRMastering() bool {
	return v.HDRTransfer() == "smpte2084" && v.HDRMastering != nil && !*v.HDRMastering
}

// NeedsHDRMeta: a PQ source whose HDR10 metadata was not looked at yet
// (an older probe-cache row): ProbeHDRMeta fills it in.
func (v *VideoStream) NeedsHDRMeta() bool {
	return v.HDRTransfer() == "smpte2084" && v.HDRMastering == nil
}

// DVNoCompatibleBase: a Dolby Vision picture without a base layer another
// decoder shows right (profile 5, IPTPQc2; 10.0): a player without Dolby
// Vision and a transcode that does not apply the RPU both show it tinted
// green and purple. A record's compatibility id says it (0: none); a
// probe-cache row made before the id was recorded counts as one when
// profile 5 is named or the picture signals no HDR transfer of its own
// (profile 8.1 and 8.4 carry PQ or HLG; 5 says nothing).
func (v *VideoStream) DVNoCompatibleBase() bool {
	switch {
	case v == nil || !v.DolbyVision:
		return false
	case v.DVProfile == 5:
		return true
	case v.DVProfile > 0:
		return v.DVCompat == 0
	}
	return !v.HDR && (v.ColorTransfer == "" || v.ColorTransfer == "unknown" || v.ColorTransfer == "unspecified")
}

// DVSampleEntry: the file's sample entry is a Dolby Vision one (MP4 dvh1,
// dvhe, dav1, dva1, dvav): a player without Dolby Vision may refuse the
// track even when its base layer is HEVC, AV1 or H.264 it decodes.
func (v *VideoStream) DVSampleEntry() bool {
	if v == nil {
		return false
	}
	switch v.CodecTag {
	case "dvh1", "dvhe", "dav1", "dva1", "dvav":
		return true
	}
	return false
}

// HDRMeta is the HDR10 metadata ProbeHDRMeta found.
type HDRMeta struct{ Mastering, LightLevel bool }

// SetHDRMeta records m on v.
func (v *VideoStream) SetHDRMeta(m HDRMeta) {
	v.HDRMastering, v.HDRLightLevel = &m.Mastering, &m.LightLevel
}

// HDRTransfer is the transfer of an HDR picture (PQ or HLG; PQ for a
// cache row that knows only HDR), "" for SDR.
func (v *VideoStream) HDRTransfer() string {
	switch {
	case v == nil || !v.HDR:
		return ""
	case v.ColorTransfer == "arib-std-b67":
		return "arib-std-b67"
	}
	return "smpte2084"
}

type AudioStream struct {
	Index              int
	Codec, Lang, Title string
	// Profile is ffprobe's ("LC", "HE-AAC"…); "" in probe-cache rows made
	// before it was recorded.
	Profile    string `json:",omitempty"`
	Channels   int
	Default    bool
	SampleRate int   `json:",omitempty"` // Hz, 0 when unknown
	BitDepth   int   // bits per sample of lossless audio, 0 when unknown
	BitRate    int64 // bit/s; the container's for an audio-only file without one
	// StatBytes and StatBitRate are the stream's size and average bit rate
	// as a Matroska muxer's statistics tags give them (NUMBER_OF_BYTES,
	// BPS): ffprobe gives no bit rate of a lossless track in Matroska. 0:
	// no such tag (a probe-cache row made before they were recorded, too).
	StatBytes   int64 `json:",omitempty"`
	StatBitRate int64 `json:",omitempty"`
	// Stated: Lang was stated by an admin or detected (internal/audiolang),
	// and is not the file's own tag, which FileLang keeps. Only in a stored
	// probe.
	Stated   bool   `json:",omitempty"`
	FileLang string `json:",omitempty"`
	// Detected: the stated Lang is the language model's guess, not an
	// admin's word. Nothing irreversible goes by it (the optimizer).
	Detected bool `json:",omitempty"`
}

type SubStream struct {
	Index int
	// Codec is ffprobe's codec_name ("subrip", "ass", "mov_text",
	// "hdmv_pgs_subtitle"…).
	Codec, Lang, Title string
	Forced, Default    bool
}

type ProbeResult struct {
	Container  string
	DurationMs int64
	Video      *VideoStream
	Audio      []AudioStream
	Subs       []SubStream
	// StartMs is where the file's timeline begins (format start_time, ms:
	// ffmpeg presents every stream of the file from it); nil: unknown (a
	// probe cached before it was kept).
	StartMs *float64 `json:",omitempty"`
	// DataStreams are the ffprobe indices of the data streams (timecode,
	// chapter text of an MP4): the optimizer's command leaves them out, and
	// the streams after one get a lower output index. Empty in probe-cache
	// rows made before it was recorded.
	DataStreams []int `json:",omitempty"`
}

type ffprobeOut struct {
	Format struct {
		FormatName string `json:"format_name"`
		Duration   string `json:"duration"`
		BitRate    string `json:"bit_rate"`
		StartTime  string `json:"start_time"`
	} `json:"format"`
	Streams []struct {
		Index         int               `json:"index"`
		CodecType     string            `json:"codec_type"`
		CodecName     string            `json:"codec_name"`
		CodecTag      string            `json:"codec_tag_string"`
		Profile       string            `json:"profile"`
		Width         int               `json:"width"`
		Height        int               `json:"height"`
		ColorTransfer string            `json:"color_transfer"`
		FieldOrder    string            `json:"field_order"`
		AvgFrameRate  string            `json:"avg_frame_rate"`
		RFrameRate    string            `json:"r_frame_rate"`
		BitRate       string            `json:"bit_rate"`
		PixFmt        string            `json:"pix_fmt"`
		RawBits       string            `json:"bits_per_raw_sample"`
		Channels      int               `json:"channels"`
		SampleRate    string            `json:"sample_rate"`
		BitsPerSample int               `json:"bits_per_sample"`
		Disposition   map[string]int    `json:"disposition"`
		Tags          map[string]string `json:"tags"`
		SideData      []ffprobeSideData `json:"side_data_list"`
	} `json:"streams"`
}

type ffprobeSideData struct {
	Type string `json:"side_data_type"`
	// a Dolby Vision configuration record's profile and base-layer
	// compatibility id
	DVProfile int `json:"dv_profile"`
	DVCompat  int `json:"dv_bl_signal_compatibility_id"`
}

// The side data names of HDR10 metadata (stream and frame side_data_list).
const (
	sideMastering   = "Mastering display metadata"
	sideLightLevel  = "Content light level metadata"
	sideDolbyVision = "DOVI configuration record"
)

func hdrMetaOf(sd []ffprobeSideData) HDRMeta {
	var m HDRMeta
	for _, d := range sd {
		switch d.Type {
		case sideMastering:
			m.Mastering = true
		case sideLightLevel:
			m.LightLevel = true
		}
	}
	return m
}

// Probe runs ffprobe on path: a local file, or a loopback http URL (see
// InputArgs; other URLs are refused).
func Probe(ctx context.Context, ffprobe, path string) (ProbeResult, error) {
	return probe(ctx, ffprobe, path, nil, nil)
}

// inputProbeLimits are ffprobe's analysis limits for an input a client
// started (ProbeInput): the defaults read 5 MB and analyse 5 s of a
// stream, which over a loopback http input from a source that is still
// downloading is seconds of the start's wait.
var inputProbeLimits = []string{"-probesize", "2M", "-analyzeduration", "1M"}

// ProbeInput is Probe for an input a client is about to play: it reads
// less (inputProbeLimits). When that leaves the streams incomplete (a
// video without its size, an audio stream without channels, no audio at
// all, or an HDR10 picture whose metadata look found no frame), the file
// is probed once more with the defaults, so a late audio track or a big
// first frame is never lost to the quick look.
func ProbeInput(ctx context.Context, ffprobe, path string) (ProbeResult, error) {
	r, err := probe(ctx, ffprobe, path, inputProbeLimits, nil)
	if err != nil || !r.incomplete() {
		return r, err
	}
	if full, ferr := probe(ctx, ffprobe, path, nil, nil); ferr == nil {
		return full, nil
	}
	return r, nil // the quick look stands when the full one fails
}

// incomplete: ffprobe's quick look may have stopped before it saw every
// stream's first packets.
func (r ProbeResult) incomplete() bool {
	if r.Video == nil && len(r.Audio) == 0 {
		return true
	}
	if r.Video != nil && (r.Video.Width == 0 || r.Video.Height == 0 || r.Video.PixFmt == "") {
		return true
	}
	if r.Video != nil && len(r.Audio) == 0 {
		return true
	}
	if r.Video.NeedsHDRMeta() {
		return true // the first frame's look did not reach a frame
	}
	for _, a := range r.Audio {
		if a.Channels == 0 {
			return true
		}
	}
	return false
}

// probe is Probe with extra ffprobe limits (nil: the defaults) and a hook
// that sets up each ffprobe command before it runs (nil: none).
func probe(ctx context.Context, ffprobe, path string, limits []string, prep func(*exec.Cmd)) (ProbeResult, error) {
	opts, operand, err := InputArgs(path)
	if err != nil {
		return ProbeResult{}, err
	}
	args := append([]string{"-v", "error"}, opts...)
	args = append(args, limits...)
	args = append(args, "-print_format", "json", "-show_format", "-show_streams", operand)
	cmd := exec.CommandContext(ctx, ffprobe, args...)
	if prep != nil {
		prep(cmd)
	}
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return ProbeResult{}, fmt.Errorf("ffprobe: %w: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return ProbeResult{}, fmt.Errorf("ffprobe: %w", err)
	}
	r, err := parseProbe(out, path)
	if err == nil && r.Video != nil && r.Video.NeedsHDRMeta() {
		// HDR10 metadata is mostly in the bitstream (SEI), seen only by
		// decoding: the first frame tells
		if m, err := probeHDRMeta(ctx, ffprobe, path, limits, prep); err == nil {
			r.Video.SetHDRMeta(m)
		}
	}
	return r, err
}

// ProbeHDRMeta looks for HDR10 metadata of path's video: the stream's side
// data (the container's) and that of its first decoded frame (SEI).
func ProbeHDRMeta(ctx context.Context, ffprobe, path string) (HDRMeta, error) {
	return probeHDRMeta(ctx, ffprobe, path, nil, nil)
}

func probeHDRMeta(ctx context.Context, ffprobe, path string, limits []string, prep func(*exec.Cmd)) (HDRMeta, error) {
	opts, operand, err := InputArgs(path)
	if err != nil {
		return HDRMeta{}, err
	}
	args := append([]string{"-v", "error"}, opts...)
	args = append(args, limits...)
	args = append(args, "-select_streams", "V:0", "-read_intervals", "%+#1",
		"-print_format", "json", "-show_streams", "-show_frames", operand)
	cmd := exec.CommandContext(ctx, ffprobe, args...)
	if prep != nil {
		prep(cmd)
	}
	out, err := cmd.Output()
	if err != nil {
		return HDRMeta{}, fmt.Errorf("ffprobe hdr metadata: %w", err)
	}
	return parseHDRMeta(out)
}

func parseHDRMeta(js []byte) (HDRMeta, error) {
	var o struct {
		Streams []struct {
			SideData []ffprobeSideData `json:"side_data_list"`
		} `json:"streams"`
		Frames []struct {
			SideData []ffprobeSideData `json:"side_data_list"`
		} `json:"frames"`
	}
	if err := json.Unmarshal(js, &o); err != nil {
		return HDRMeta{}, fmt.Errorf("ffprobe json: %w", err)
	}
	if len(o.Frames) == 0 {
		return HDRMeta{}, fmt.Errorf("ffprobe hdr metadata: no video frame")
	}
	var m HDRMeta
	for _, s := range o.Streams {
		sm := hdrMetaOf(s.SideData)
		m.Mastering, m.LightLevel = m.Mastering || sm.Mastering, m.LightLevel || sm.LightLevel
	}
	fm := hdrMetaOf(o.Frames[0].SideData)
	m.Mastering, m.LightLevel = m.Mastering || fm.Mastering, m.LightLevel || fm.LightLevel
	return m, nil
}

// ProbeAudioFile is Probe of an external audio file, read with the audio
// demuxers only (AudioFormats): a downloaded file named .ac3 that is
// something else is an error, not a guess.
func ProbeAudioFile(ctx context.Context, ffprobe, path string) (ProbeResult, error) {
	args := []string{"-v", "error", "-protocol_whitelist", "file", "-format_whitelist", AudioFormats,
		"-print_format", "json", "-show_format", "-show_streams", "file:" + strings.TrimPrefix(path, "file:")}
	out, err := exec.CommandContext(ctx, ffprobe, args...).Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return ProbeResult{}, fmt.Errorf("ffprobe: %w: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return ProbeResult{}, fmt.Errorf("ffprobe: %w", err)
	}
	return parseProbe(out, path)
}

// frameRate reads ffprobe's "num/den" frames a second; 0 when it names none
// ("0/0").
func frameRate(s string) float64 {
	num, den, ok := strings.Cut(s, "/")
	n, err := strconv.ParseUint(num, 10, 32)
	d, derr := strconv.ParseUint(den, 10, 32)
	if !ok || err != nil || derr != nil || d == 0 {
		return 0
	}
	return float64(n) / float64(d)
}

func parseProbe(js []byte, path string) (ProbeResult, error) {
	var o ffprobeOut
	if err := json.Unmarshal(js, &o); err != nil {
		return ProbeResult{}, fmt.Errorf("ffprobe json: %w", err)
	}
	r := ProbeResult{Container: containerName(o.Format.FormatName, path)}
	if f, err := strconv.ParseFloat(o.Format.Duration, 64); err == nil {
		r.DurationMs = int64(f*1000 + 0.5)
	}
	if f, err := strconv.ParseFloat(o.Format.StartTime, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
		ms := math.Round(f*1e6) / 1e3
		r.StartMs = &ms
	}
	for _, s := range o.Streams {
		lang, title := s.Tags["language"], s.Tags["title"]
		if lang == "" {
			lang = s.Tags["LANGUAGE"]
		}
		if title == "" {
			title = s.Tags["TITLE"]
		}
		switch s.CodecType {
		case "video":
			if r.Video != nil || s.Disposition["attached_pic"] == 1 {
				continue
			}
			br, _ := strconv.ParseInt(s.BitRate, 10, 64)
			if br == 0 { // mkv rarely stores per-stream bitrate; fall back to the container's
				br, _ = strconv.ParseInt(o.Format.BitRate, 10, 64)
			}
			r.Video = &VideoStream{
				Index: s.Index, Codec: s.CodecName, Profile: s.Profile, Width: s.Width, Height: s.Height,
				HDR:     s.ColorTransfer == "smpte2084" || s.ColorTransfer == "arib-std-b67",
				BitRate: br, PixFmt: s.PixFmt, BitDepth: bitDepth(s.RawBits, s.PixFmt), CodecTag: s.CodecTag,
				ColorTransfer: s.ColorTransfer, FieldOrder: s.FieldOrder, FrameRate: frameRate(s.AvgFrameRate),
			}
			if r.Video.Rate = parseRational(s.AvgFrameRate); r.Video.Rate.Num == 0 {
				r.Video.Rate = parseRational(s.RFrameRate)
			}
			for _, d := range s.SideData {
				if d.Type == sideDolbyVision {
					r.Video.DolbyVision = true
					r.Video.DVProfile, r.Video.DVCompat = d.DVProfile, d.DVCompat
				}
			}
			// the container's HDR10 metadata settles it; else the first
			// frame's (Probe)
			if m := hdrMetaOf(s.SideData); m.Mastering && r.Video.HDRTransfer() == "smpte2084" {
				r.Video.SetHDRMeta(m)
			}
		case "audio":
			a := AudioStream{Index: s.Index, Codec: s.CodecName, Lang: lang,
				Title: title, Profile: s.Profile, Channels: s.Channels, Default: s.Disposition["default"] == 1}
			a.SampleRate, _ = strconv.Atoi(s.SampleRate)
			a.BitRate, _ = strconv.ParseInt(s.BitRate, 10, 64)
			a.StatBytes, a.StatBitRate = statTag(s.Tags, "NUMBER_OF_BYTES"), statTag(s.Tags, "BPS")
			if n, err := strconv.Atoi(s.RawBits); err == nil && n > 0 {
				a.BitDepth = n
			} else if s.BitsPerSample > 0 {
				a.BitDepth = s.BitsPerSample
			}
			r.Audio = append(r.Audio, a)
		case "subtitle":
			r.Subs = append(r.Subs, SubStream{Index: s.Index, Codec: s.CodecName, Lang: lang,
				Title: title, Forced: s.Disposition["forced"] == 1, Default: s.Disposition["default"] == 1})
		case "data":
			r.DataStreams = append(r.DataStreams, s.Index)
		}
	}
	// FLAC and Vorbis rarely store a stream bitrate: an audio-only file's
	// container bitrate is the stream's.
	if r.Video == nil && len(r.Audio) == 1 && r.Audio[0].BitRate == 0 {
		r.Audio[0].BitRate, _ = strconv.ParseInt(o.Format.BitRate, 10, 64)
	}
	return r, nil
}

// statTag is the value of a Matroska statistics tag of a stream: name, or
// name-<lang> as mkvmerge writes it (BPS-eng); 0 when there is none.
func statTag(tags map[string]string, name string) int64 {
	for k, v := range tags {
		if k == name || strings.HasPrefix(k, name+"-") {
			if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && n > 0 {
				return n
			}
		}
	}
	return 0
}

// containerName normalizes ffprobe's format_name ("matroska,webm",
// "mov,mp4,m4a,...") to the short names used in ClientCaps.Containers.
func containerName(format, path string) string {
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
	has := func(n string) bool {
		for _, p := range strings.Split(format, ",") {
			if p == n {
				return true
			}
		}
		return false
	}
	switch {
	case has("matroska"):
		if ext == "webm" {
			return "webm"
		}
		return "mkv"
	case has("mp4"):
		if ext == "mov" {
			return "mov"
		}
		return "mp4"
	case has("mpegts"):
		return "ts"
	}
	if i := strings.IndexByte(format, ','); i >= 0 {
		return format[:i]
	}
	return format
}

var highDepthPixFmt = regexp.MustCompile(`(?:p(9|1[0246])(?:le|be)?$)|(?:^p01[026])`)

// bitDepth prefers bits_per_raw_sample and falls back to the pixel format.
func bitDepth(raw, pixFmt string) int {
	if n, err := strconv.Atoi(raw); err == nil && n > 0 {
		return n
	}
	if m := highDepthPixFmt.FindStringSubmatch(pixFmt); m != nil {
		if m[1] != "" {
			n, _ := strconv.Atoi(m[1])
			return n
		}
		return 10
	}
	return 8
}

// OwnLang is the stream as the file itself has it: a stated or detected
// language taken off again.
func (a AudioStream) OwnLang() AudioStream {
	if a.Stated {
		a.Lang, a.FileLang, a.Stated, a.Detected = a.FileLang, "", false, false
	}
	return a
}

package file_managements

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"go-api/constant"
	"go-api/modules/models"
	"go-api/modules/storages"
)

// mediaProcessor converts uploaded audio/video with ffmpeg into a file every browser can play and
// seek: AAC in .m4a for audio, H.264 + AAC in .mp4 for video. -movflags +faststart puts the MP4
// index at the start of the file, so a player can jump to any time with a Range request without
// downloading the end of the file first.
//
// The converted file is saved as a new storage record owned by the same user. Its id is returned
// in the output meta (storage_id) and it is played through GET /storages/{id}/content.
type mediaProcessor struct {
	config   mediaConfig
	maxBytes int64
	timeout  time.Duration
	store    mediaStore
}

type mediaConfig struct {
	ffmpegPath  string
	ffprobePath string
	threads     int // 0 lets ffmpeg decide

	audioBitrate  string // audio-only output, ex: 64k
	audioChannels int    // audio-only output, 1 = mono (fine for speech)

	videoMaxHeight    int    // larger videos are scaled down, smaller ones are kept
	videoCRF          int    // x264 quality, lower is better and bigger (18-28 is usual)
	videoPreset       string // x264 speed/size trade-off
	videoAudioBitrate string // audio track of a video output
}

// mediaStore saves converted files; the local implementation is localMediaStore.
type mediaStore interface {
	Save(ctx context.Context, source models.Storages, outputPath, ext, mimeType string) (*models.Storages, error)
	Discard(ctx context.Context, storageID uint64) error
}

const (
	mediaKindAudio = "audio"
	mediaKindVideo = "video"

	mediaOutputType  = "media"
	maxToolOutput    = 1 << 20 // bytes of ffprobe/ffmpeg stdout+stderr kept in memory
	mediaSaveTimeout = 30 * time.Second
)

// mediaDemuxers are the input formats accepted, by the first name of ffprobe's format_name.
// It is an allowlist on purpose: playlist-like formats (hls, concat, ...) can make ffmpeg read
// other local files or URLs, so anything not listed is rejected before ffmpeg runs.
var mediaDemuxers = []string{
	"mp3", "wav", "w64", "flac", "ogg", "aac", "aiff", "amr", // audio
	"mov", "matroska", "avi", "mpeg", "mpegts", "flv", "asf", // video (mov = mp4/m4a/3gp/mov)
}

var mediaMimes = []string{
	"audio/mpeg", "audio/mp3", "audio/x-mpeg", "audio/wav", "audio/wave", "audio/x-wav", "audio/vnd.wave",
	"audio/mp4", "audio/x-m4a", "audio/x-mp4a", "audio/aac", "audio/ogg", "audio/webm", "audio/flac",
	"audio/aiff", "audio/x-aiff", "audio/amr", "audio/3gpp", "audio/3gpp2",
	"video/mp4", "video/x-m4v", "video/quicktime", "video/webm", "video/x-matroska", "video/matroska",
	"video/x-msvideo", "video/avi", "video/msvideo", "video/mpeg", "video/3gpp", "video/3gpp2",
	"video/3gp", "video/3g2", "video/ogg", "video/x-flv", "video/x-ms-wmv", "video/x-ms-asf", "video/asf",
}

var mediaExtensions = []string{
	".mp3", ".wav", ".m4a", ".aac", ".ogg", ".oga", ".opus", ".flac", ".aiff", ".amr",
	".mp4", ".m4v", ".mov", ".webm", ".mkv", ".avi", ".mpeg", ".mpg", ".3gp", ".flv", ".wmv",
}

func (p mediaProcessor) Action() string               { return ActionMediaTranscode }
func (p mediaProcessor) OutputType() string           { return mediaOutputType }
func (p mediaProcessor) AcceptedMimes() []string      { return mediaMimes }
func (p mediaProcessor) AcceptedExtensions() []string { return mediaExtensions }
func (p mediaProcessor) MaxFileBytes() int64          { return p.maxBytes }
func (p mediaProcessor) Params() []ParamSpec          { return []ParamSpec{} }
func (p mediaProcessor) Timeout() time.Duration       { return p.timeout }

func (p mediaProcessor) ValidateParams(params map[string]any) (map[string]string, error) {
	return validateParams(nil, params)
}

// IsMediaMime reports whether a sniffed mime is audio or video, i.e. worth a media_transcode job.
func IsMediaMime(mimeType string) bool {
	return strings.HasPrefix(mimeType, "audio/") || strings.HasPrefix(mimeType, "video/")
}

func (p mediaProcessor) Process(ctx context.Context, job Job) (*Result, error) {
	if job.FilePath == "" {
		return nil, &ProcessError{Code: "internal_error", Message: "failed to process the file", Internal: "job has no file path"}
	}

	started := time.Now()
	probe, err := p.probe(ctx, job.FilePath)
	if err != nil {
		return nil, err
	}

	demuxer, kind, err := probe.classify()
	if err != nil {
		return nil, err
	}

	ext, mimeType := ".m4a", "audio/mp4"
	if kind == mediaKindVideo {
		ext, mimeType = ".mp4", "video/mp4"
	}

	tmpDir, err := os.MkdirTemp("", "media-transcode-*")
	if err != nil {
		return nil, &ProcessError{Code: "internal_error", Message: "failed to process the file", Internal: err.Error()}
	}
	defer os.RemoveAll(tmpDir)

	outputPath := filepath.Join(tmpDir, "output"+ext)
	if _, err := runTool(ctx, p.config.ffmpegPath, p.config.ffmpegArgs(kind, demuxer, job.FilePath, outputPath)); err != nil {
		return nil, toolError(ctx, err, "transcode_failed", "the file could not be converted")
	}

	stat, err := os.Stat(outputPath)
	if err != nil || stat.Size() == 0 {
		return nil, &ProcessError{Code: "transcode_failed", Message: "the file could not be converted", Internal: "ffmpeg wrote no output"}
	}

	// the conversion may have used most of the timeout; saving still gets its own time
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mediaSaveTimeout)
	defer cancel()

	saved, err := p.store.Save(saveCtx, job.Storage, outputPath, ext, mimeType)
	if err != nil {
		return nil, &ProcessError{Code: "internal_error", Message: "failed to save the converted file", Internal: err.Error()}
	}

	return &Result{
		Output: map[string]string{
			"storage_id":       saved.ID.String(),
			"kind":             kind,
			"mime":             mimeType,
			"duration_seconds": probe.Format.Duration,
			"size_bytes":       strconv.FormatInt(stat.Size(), 10),
		},
		Request: map[string]string{
			"engine":       "ffmpeg",
			"input_format": demuxer,
			"elapsed_ms":   strconv.FormatInt(time.Since(started).Milliseconds(), 10),
		},
	}, nil
}

// Discard removes the converted file when the worker could not record the result.
func (p mediaProcessor) Discard(ctx context.Context, result *Result) {
	if result == nil {
		return
	}

	storageID, err := strconv.ParseUint(result.Output["storage_id"], 10, 64)
	if err != nil || storageID == 0 {
		return
	}

	if err := p.store.Discard(ctx, storageID); err != nil {
		log.Printf("file managements: failed to discard converted storage %d, err := %s", storageID, err.Error())
	}
}

type probeResult struct {
	Format struct {
		FormatName string `json:"format_name"`
		Duration   string `json:"duration"`
	} `json:"format"`
	Streams []struct {
		CodecType   string `json:"codec_type"`
		Disposition struct {
			AttachedPic int `json:"attached_pic"`
		} `json:"disposition"`
	} `json:"streams"`
}

func (p mediaProcessor) probe(ctx context.Context, path string) (*probeResult, error) {
	stdout, err := runTool(ctx, p.config.ffprobePath, []string{
		"-v", "error", "-hide_banner",
		"-protocol_whitelist", "file",
		// only the allowed demuxers may parse the file: probing an HLS/concat playlist could
		// otherwise make ffprobe open other local files before classify() rejects it
		"-format_whitelist", strings.Join(mediaDemuxers, ","),
		"-show_entries", "format=format_name,duration:stream=codec_type:stream_disposition=attached_pic",
		"-of", "json",
		"file:" + path,
	})
	if err != nil {
		return nil, toolError(ctx, err, "unsupported_media", "the file is not a supported audio or video file")
	}

	var probe probeResult
	if err := json.Unmarshal(stdout, &probe); err != nil {
		return nil, &ProcessError{Code: "unsupported_media", Message: "the file is not a supported audio or video file", Internal: "ffprobe output: " + err.Error()}
	}

	return &probe, nil
}

// classify returns the demuxer to pin and whether the output is audio or video. A video stream
// that is only cover art (attached_pic, common in mp3/m4a) does not make the file a video.
func (probe probeResult) classify() (demuxer, kind string, err error) {
	demuxer, _, _ = strings.Cut(probe.Format.FormatName, ",")
	if !slices.Contains(mediaDemuxers, demuxer) {
		return "", "", &ProcessError{
			Code:     "unsupported_media",
			Message:  "the file is not a supported audio or video file",
			Internal: fmt.Sprintf("format %q is not allowed", probe.Format.FormatName),
		}
	}

	hasAudio := false
	for _, stream := range probe.Streams {
		switch {
		case stream.CodecType == "video" && stream.Disposition.AttachedPic == 0:
			return demuxer, mediaKindVideo, nil
		case stream.CodecType == "audio":
			hasAudio = true
		}
	}

	if !hasAudio {
		return "", "", &ProcessError{Code: "unsupported_media", Message: "the file has no audio or video", Internal: "no playable stream"}
	}
	return demuxer, mediaKindAudio, nil
}

// ffmpegArgs builds the command line. It is passed to exec directly (no shell), so nothing here
// is interpreted by a shell; the quotes in the scale filter are ffmpeg's own filter escaping.
func (c mediaConfig) ffmpegArgs(kind, demuxer, inputPath, outputPath string) []string {
	args := []string{
		"-nostdin", "-hide_banner", "-loglevel", "error", "-y",
		// read only local files, with the demuxer ffprobe found, so ffmpeg can't be pointed elsewhere
		"-protocol_whitelist", "file",
		"-f", demuxer,
		"-i", "file:" + inputPath,
	}

	if c.threads > 0 {
		args = append(args, "-threads", strconv.Itoa(c.threads))
	}

	switch kind {
	case mediaKindVideo:
		args = append(args,
			"-map", "0:V:0", // first real video stream (V skips cover art)
			"-map", "0:a:0?", // first audio stream, if there is one
			"-sn", "-dn",
			"-c:v", "libx264", "-preset", c.videoPreset, "-crf", strconv.Itoa(c.videoCRF),
			"-pix_fmt", "yuv420p", // 8-bit 4:2:0, the only H.264 flavour every browser plays
			// cap the height, keep the aspect ratio; H.264 needs even dimensions
			"-vf", fmt.Sprintf("scale=-2:'min(%d,trunc(ih/2)*2)'", c.videoMaxHeight),
			"-c:a", "aac", "-b:a", c.videoAudioBitrate, "-ac", "2",
			"-f", "mp4",
		)
	default:
		args = append(args,
			"-map", "0:a:0",
			"-vn", "-sn", "-dn",
			"-c:a", "aac", "-b:a", c.audioBitrate, "-ac", strconv.Itoa(c.audioChannels),
			"-f", "ipod", // the .m4a muxer
		)
	}

	return append(args,
		"-map_metadata", "-1", // don't copy tags (titles, GPS, ...) from the upload
		"-movflags", "+faststart",
		"file:"+outputPath,
	)
}

// runTool runs ffmpeg/ffprobe and returns stdout. On failure the error includes stderr.
func runTool(ctx context.Context, path string, args []string) ([]byte, error) {
	stdout := &cappedBuffer{max: maxToolOutput}
	stderr := &cappedBuffer{max: maxToolOutput}

	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = 5 * time.Second

	if err := cmd.Run(); err != nil {
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return nil, fmt.Errorf("%w: %s", err, message)
		}
		return nil, err
	}

	return stdout.Bytes(), nil
}

// toolError turns a failed ffmpeg/ffprobe run into a ProcessError.
func toolError(ctx context.Context, err error, code, message string) *ProcessError {
	internal := truncate(err.Error(), maxInternalErrorLength)
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return &ProcessError{Code: "media_tools_unavailable", Message: "media processing is not available right now", Internal: internal}
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return &ProcessError{Code: "processing_timeout", Message: "processing the file took too long", Internal: internal}
	case ctx.Err() != nil:
		return &ProcessError{Code: "internal_error", Message: "failed to process the file", Internal: internal}
	}
	return &ProcessError{Code: code, Message: message, Internal: internal}
}

// cappedBuffer keeps the first max bytes written and drops the rest, so a tool that prints a lot
// can't use unbounded memory.
type cappedBuffer struct {
	bytes.Buffer
	max int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.Len(); room > 0 {
		b.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// localMediaStore saves converted files on local disk next to the uploads.
type localMediaStore struct {
	repo Repository
}

func (s localMediaStore) Save(ctx context.Context, source models.Storages, outputPath, ext, mimeType string) (*models.Storages, error) {
	datePath, filename, err := storages.SaveLocalFile(outputPath, source.Type, ext)
	if err != nil {
		return nil, err
	}

	storageModel := models.Storages{
		Type:             source.Type,
		Path:             datePath,
		Filename:         filename,
		Mime:             mimeType,
		OriginalFilename: convertedFilename(source.OriginalFilename, ext),
		Status:           constant.StatusActive,
		CreatedBy:        source.CreatedBy,
		Visibility:       storages.DerivedVisibility(source.Visibility),
	}

	if err := s.repo.CreateStorage(ctx, &storageModel, systemActorID); err != nil {
		_ = storages.RemoveLocalFile(storageModel)
		return nil, err
	}

	return &storageModel, nil
}

func (s localMediaStore) Discard(ctx context.Context, storageID uint64) error {
	storageModel, notFound, err := s.repo.GetStorage(ctx, storageID)
	if err != nil || notFound {
		return err
	}

	if err := storages.RemoveLocalFile(*storageModel); err != nil {
		return err
	}
	return s.repo.DeleteStorage(ctx, storageID, systemActorID)
}

// convertedFilename is "talk.wav" -> "talk.m4a".
func convertedFilename(original, ext string) string {
	base := strings.TrimSuffix(original, filepath.Ext(original))
	if strings.TrimSpace(base) == "" {
		base = "media"
	}
	return base + ext
}

// mediaProcessorFromEnv registers media_transcode when FILE_MANAGEMENT_MEDIA_ENABLED is true.
// Converted files are written to local disk, so it is only registered with STORAGE_DRIVER=local.
func mediaProcessorFromEnv(repo Repository) (Processor, bool) {
	enabled, _ := strconv.ParseBool(strings.TrimSpace(os.Getenv("FILE_MANAGEMENT_MEDIA_ENABLED")))
	if !enabled {
		return nil, false
	}

	if !storages.IsLocalDriver() {
		log.Printf("file managements: media_transcode needs STORAGE_DRIVER=local, not registered")
		return nil, false
	}

	config := mediaConfig{
		ffmpegPath:        envString("FILE_MANAGEMENT_FFMPEG_PATH", "ffmpeg"),
		ffprobePath:       envString("FILE_MANAGEMENT_FFPROBE_PATH", "ffprobe"),
		threads:           envInt("FILE_MANAGEMENT_MEDIA_THREADS", 0),
		audioBitrate:      envString("FILE_MANAGEMENT_MEDIA_AUDIO_BITRATE", "64k"),
		audioChannels:     envInt("FILE_MANAGEMENT_MEDIA_AUDIO_CHANNELS", 1),
		videoMaxHeight:    envInt("FILE_MANAGEMENT_MEDIA_VIDEO_MAX_HEIGHT", 720),
		videoCRF:          envInt("FILE_MANAGEMENT_MEDIA_VIDEO_CRF", 23),
		videoPreset:       envString("FILE_MANAGEMENT_MEDIA_VIDEO_PRESET", "veryfast"),
		videoAudioBitrate: envString("FILE_MANAGEMENT_MEDIA_VIDEO_AUDIO_BITRATE", "128k"),
	}

	// the API only needs the action registered; the worker is the one that runs the tools
	for _, tool := range []string{config.ffmpegPath, config.ffprobePath} {
		if _, err := exec.LookPath(tool); err != nil {
			log.Printf("file managements: %s not found, media_transcode jobs fail until it is installed on the worker", tool)
		}
	}

	return mediaProcessor{
		config:   config,
		maxBytes: int64(envInt("FILE_MANAGEMENT_MEDIA_MAX_MB", 500)) << 20,
		timeout:  envDuration("FILE_MANAGEMENT_MEDIA_TIMEOUT_SECONDS", 20*time.Minute),
		store:    localMediaStore{repo: repo},
	}, true
}

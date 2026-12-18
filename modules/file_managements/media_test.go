package file_managements

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"go-api/constant"
	"go-api/modules/models"
	"go-api/modules/storages"
)

func TestProbeClassify(t *testing.T) {
	type stream struct {
		codecType   string
		attachedPic int
	}
	cases := []struct {
		name, format string
		streams      []stream
		kind         string // "" = rejected
	}{
		{"mp3 with cover art", "mp3", []stream{{"audio", 0}, {"video", 1}}, mediaKindAudio},
		{"mp4 video", "mov,mp4,m4a,3gp,3g2,mj2", []stream{{"video", 0}, {"audio", 0}}, mediaKindVideo},
		{"video without audio", "matroska,webm", []stream{{"video", 0}}, mediaKindVideo},
		{"wav", "wav", []stream{{"audio", 0}}, mediaKindAudio},
		{"hls playlist", "hls", []stream{{"audio", 0}}, ""},
		{"concat script", "concat", []stream{{"video", 0}}, ""},
		{"image only", "mov,mp4,m4a,3gp,3g2,mj2", []stream{{"video", 1}}, ""},
		{"no streams", "ogg", nil, ""},
	}

	for _, c := range cases {
		var probe probeResult
		probe.Format.FormatName = c.format
		for _, s := range c.streams {
			entry := struct {
				CodecType   string `json:"codec_type"`
				Disposition struct {
					AttachedPic int `json:"attached_pic"`
				} `json:"disposition"`
			}{CodecType: s.codecType}
			entry.Disposition.AttachedPic = s.attachedPic
			probe.Streams = append(probe.Streams, entry)
		}

		_, kind, err := probe.classify()
		if c.kind == "" {
			var processErr *ProcessError
			if !errors.As(err, &processErr) || processErr.Code != "unsupported_media" {
				t.Errorf("%s: err = %v, want unsupported_media", c.name, err)
			}
			continue
		}
		if err != nil || kind != c.kind {
			t.Errorf("%s: kind = %q, err = %v, want %q", c.name, kind, err, c.kind)
		}
	}
}

func TestFfmpegArgsPinInputAndFaststart(t *testing.T) {
	config := testMediaConfig()
	for _, kind := range []string{mediaKindAudio, mediaKindVideo} {
		args := config.ffmpegArgs(kind, "mov", "/in/file", "/out/file")
		joined := strings.Join(args, " ")

		for _, want := range []string{
			"-protocol_whitelist file -f mov -i file:/in/file",
			"-movflags +faststart file:/out/file",
			"-map_metadata -1",
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("%s: args %q miss %q", kind, joined, want)
			}
		}
		if args[len(args)-1] != "file:/out/file" {
			t.Errorf("%s: output is not last: %q", kind, joined)
		}
	}
}

func TestQueueUploadedQueuesMediaOnly(t *testing.T) {
	repo, db := newTestRepo(t)
	publisher := &fakePublisher{}
	registry := NewRegistry(fakeProcessor{}, mediaProcessor{maxBytes: 1 << 20})

	// the service user differs from the owner: WebSocket uploads have no user on the context
	svc := newTestService(repo, registry, publisher, testUserID)
	audio := createStorage(t, db, otherUserID, "audio/mpeg", "talk.mp3")
	video := createStorage(t, db, otherUserID, "video/quicktime", "clip.mov")
	pdf := createStorage(t, db, otherUserID, "application/pdf", "report.pdf")
	exotic := createStorage(t, db, otherUserID, "audio/midi", "song.mid") // audio, but not accepted

	svc.QueueUploaded(newGinContext(), []models.Storages{audio, video, pdf, exotic})

	var jobs []models.FileManagements
	if err := db.Order("id").Find(&jobs).Error; err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 2 || len(publisher.ids()) != 2 {
		t.Fatalf("got %d jobs, %d published, want 2", len(jobs), len(publisher.ids()))
	}
	for i, storageModel := range []models.Storages{audio, video} {
		if jobs[i].StorageID != storageModel.ID || jobs[i].Action != ActionMediaTranscode || jobs[i].CreatedBy.Uint64() != otherUserID {
			t.Errorf("job %d = %+v", i, jobs[i])
		}
	}

	// nothing is queued when the action is not enabled
	svc = newTestService(repo, NewRegistry(fakeProcessor{}), publisher, testUserID)
	svc.QueueUploaded(newGinContext(), []models.Storages{createStorage(t, db, testUserID, "audio/mpeg", "b.mp3")})
	if len(publisher.ids()) != 2 {
		t.Errorf("queued without media_transcode registered")
	}
}

// discardingProcessor records Discard calls.
type discardingProcessor struct {
	fakeProcessor
	discarded *[]*Result
}

func (p discardingProcessor) Discard(_ context.Context, result *Result) {
	*p.discarded = append(*p.discarded, result)
}

func TestWorkerDiscardsResultWhenCancelledDuringProcessing(t *testing.T) {
	repo, db := newTestRepo(t)

	var id uint64
	var discarded []*Result
	registry := NewRegistry(discardingProcessor{discarded: &discarded, fakeProcessor: fakeProcessor{
		process: func(ctx context.Context, job Job) (*Result, error) {
			if _, err := newTestService(repo, NewRegistry(fakeProcessor{}), &fakePublisher{}, testUserID).Cancel(newGinContext(), id); err != nil {
				t.Errorf("cancel during processing: %v", err)
			}
			return &Result{Output: map[string]string{"storage_id": "99"}}, nil
		},
	}})

	id = createJob(t, repo, registry, createStorage(t, db, testUserID, "application/pdf", "report.pdf"))
	if err := newTestWorker(t, repo, registry, "pdf").Process(context.Background(), id); err != nil {
		t.Fatal(err)
	}

	if len(discarded) != 1 || discarded[0].Output["storage_id"] != "99" {
		t.Errorf("discarded = %v, want the dropped result", discarded)
	}
}

func TestWorkerKeepsResultWhenRecorded(t *testing.T) {
	repo, db := newTestRepo(t)

	var discarded []*Result
	registry := NewRegistry(discardingProcessor{discarded: &discarded})
	id := createJob(t, repo, registry, createStorage(t, db, testUserID, "application/pdf", "report.pdf"))
	if err := newTestWorker(t, repo, registry, "pdf").Process(context.Background(), id); err != nil {
		t.Fatal(err)
	}

	if len(discarded) != 0 || getStatus(t, db, id) != constant.FileManagementCompleted {
		t.Errorf("discarded = %v, status = %d", discarded, getStatus(t, db, id))
	}
}

func testMediaConfig() mediaConfig {
	return mediaConfig{
		ffmpegPath:        "ffmpeg",
		ffprobePath:       "ffprobe",
		audioBitrate:      "64k",
		audioChannels:     1,
		videoMaxHeight:    120,
		videoCRF:          28,
		videoPreset:       "ultrafast",
		videoAudioBitrate: "96k",
	}
}

func requireFFmpeg(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
}

// writeLocalUpload generates a test file with ffmpeg where the local driver expects an upload.
func writeLocalUpload(t *testing.T, storagePath, filename string, ffmpegInput ...string) {
	t.Helper()

	dir := filepath.Join(storagePath, "media", "2026/12/")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	args := append([]string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y"}, ffmpegInput...)
	args = append(args, filepath.Join(dir, filename))
	if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("generate %s: %v %s", filename, err, out)
	}
}

func TestMediaTranscodeEndToEnd(t *testing.T) {
	requireFFmpeg(t)

	storagePath := t.TempDir()
	t.Setenv("STORAGE_DRIVER", "local")
	t.Setenv("LOCAL_STORAGE_PATH", storagePath)

	writeLocalUpload(t, storagePath, "voice.wav", "-f", "lavfi", "-i", "sine=frequency=440:duration=1", "-ac", "2")
	writeLocalUpload(t, storagePath, "clip.avi",
		"-f", "lavfi", "-i", "testsrc=size=320x242:rate=10:duration=1",
		"-f", "lavfi", "-i", "sine=duration=1", "-c:v", "mpeg4", "-c:a", "mp2", "-shortest")
	writeLocalUpload(t, storagePath, "list.m3u8", "-f", "lavfi", "-i", "sine=duration=1", "-f", "hls")

	cases := []struct {
		filename, mime string
		wantKind       string // "" = must fail
		wantStreams    string
	}{
		{"voice.wav", "audio/wav", mediaKindAudio, "aac\n"},
		{"clip.avi", "video/x-msvideo", mediaKindVideo, "h264,158,120\naac\n"},
		// a playlist renamed as audio must never reach ffmpeg
		{"list.m3u8", "application/octet-stream", "", ""},
	}

	repo, db := newTestRepo(t)
	processor := mediaProcessor{config: testMediaConfig(), maxBytes: 50 << 20, timeout: 0, store: localMediaStore{repo: repo}}
	registry := NewRegistry(processor)
	worker := NewWorker(repo, registry)

	for _, c := range cases {
		source := models.Storages{
			Type: "media", Path: "2026/12/", Filename: c.filename, Mime: c.mime,
			OriginalFilename: c.filename, Status: constant.StatusActive, CreatedBy: testUserID,
		}
		if c.wantKind == "" {
			source.OriginalFilename = "list.mp3" // pass the extension check
		}
		if err := db.Create(&source).Error; err != nil {
			t.Fatal(err)
		}

		svc := newTestService(repo, registry, &fakePublisher{}, testUserID)
		svc.QueueUploaded(newGinContext(), []models.Storages{source})
		if c.wantKind == "" {
			// octet-stream is not queued on upload; create it by hand like a user would
			if _, _, err := svc.Create(newGinContext(), CreateFileManagementRequest{StorageID: source.ID.Uint64(), Action: ActionMediaTranscode}); err != nil {
				t.Fatalf("%s: create: %v", c.filename, err)
			}
		}

		var job models.FileManagements
		if err := db.Where("storage_id = ?", source.ID).First(&job).Error; err != nil {
			t.Fatalf("%s: job not queued: %v", c.filename, err)
		}
		if err := worker.Process(context.Background(), job.ID.Uint64()); err != nil {
			t.Fatalf("%s: process: %v", c.filename, err)
		}

		detail := getDetail(t, repo, registry, job.ID.Uint64())
		if c.wantKind == "" {
			if detail.Status != constant.FileManagementFailed || detail.Error == nil || detail.Error.Code != "unsupported_media" {
				t.Errorf("%s: status %d, error %+v, want unsupported_media", c.filename, detail.Status, detail.Error)
			}
			continue
		}

		output := detail.Meta[MetaGroupOutput][mediaOutputType]
		if detail.Status != constant.FileManagementCompleted || output["kind"] != c.wantKind {
			t.Fatalf("%s: status %d, error %+v, output %v", c.filename, detail.Status, detail.Error, output)
		}

		outputID, _ := strconv.ParseUint(output["storage_id"], 10, 64)
		converted, notFound, err := repo.GetStorage(context.Background(), outputID)
		if err != nil || notFound {
			t.Fatalf("%s: converted storage %d: %v", c.filename, outputID, err)
		}
		if converted.CreatedBy.Uint64() != testUserID || converted.Mime != output["mime"] ||
			converted.OriginalFilename != strings.TrimSuffix(c.filename, filepath.Ext(c.filename))+filepath.Ext(converted.Filename) {
			t.Errorf("%s: converted record %+v", c.filename, converted)
		}

		file, closeFile, err := storages.OpenStoredFile(*converted)
		if err != nil {
			t.Fatalf("%s: open converted: %v", c.filename, err)
		}
		content, _ := os.ReadFile(file.Name())
		closeFile()

		// faststart: the index (moov) must come before the media data (mdat)
		if moov, mdat := bytes.Index(content, []byte("moov")), bytes.Index(content, []byte("mdat")); moov < 0 || moov > mdat {
			t.Errorf("%s: moov at %d, mdat at %d, want moov first", c.filename, moov, mdat)
		}

		streams, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name,width,height",
			"-of", "csv=p=0", file.Name()).Output()
		if err != nil || string(streams) != c.wantStreams {
			t.Errorf("%s: streams %q (err %v), want %q", c.filename, streams, err, c.wantStreams)
		}
	}
}

func TestLocalMediaStoreDiscard(t *testing.T) {
	storagePath := t.TempDir()
	t.Setenv("LOCAL_STORAGE_PATH", storagePath)

	repo, _ := newTestRepo(t)
	store := localMediaStore{repo: repo}

	output := filepath.Join(t.TempDir(), "output.m4a")
	if err := os.WriteFile(output, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}

	saved, err := store.Save(context.Background(), models.Storages{Type: "media", OriginalFilename: "a.wav", CreatedBy: testUserID}, output, ".m4a", "audio/mp4")
	if err != nil {
		t.Fatal(err)
	}
	savedPath := filepath.Join(storagePath, "media", saved.Path, saved.Filename)
	if _, err := os.Stat(savedPath); err != nil {
		t.Fatalf("saved file missing: %v", err)
	}

	processor := mediaProcessor{store: store}
	processor.Discard(context.Background(), &Result{Output: map[string]string{"storage_id": saved.ID.String()}})

	if _, err := os.Stat(savedPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("file still exists after discard: %v", err)
	}
	if _, notFound, err := repo.GetStorage(context.Background(), saved.ID.Uint64()); err != nil || !notFound {
		t.Errorf("record still exists after discard: notFound %v, err %v", notFound, err)
	}
}

func TestMediaProcessorFromEnv(t *testing.T) {
	t.Setenv("FILE_MANAGEMENT_MEDIA_ENABLED", "true")
	t.Setenv("FILE_MANAGEMENT_MEDIA_MAX_MB", "7")

	for driver, want := range map[string]bool{"": true, "local": true, "s3": false, "gcs": false} {
		t.Setenv("STORAGE_DRIVER", driver)
		processor, ok := mediaProcessorFromEnv(nil)
		if ok != want {
			t.Errorf("driver %q: registered = %v, want %v", driver, ok, want)
		}
		if ok && processor.MaxFileBytes() != 7<<20 {
			t.Errorf("max bytes = %d", processor.MaxFileBytes())
		}
	}

	t.Setenv("STORAGE_DRIVER", "local")
	t.Setenv("FILE_MANAGEMENT_MEDIA_ENABLED", "")
	if _, ok := mediaProcessorFromEnv(nil); ok {
		t.Errorf("registered while disabled")
	}

	if !slices.Contains(mediaMimes, "audio/x-m4a") || !IsMediaMime("video/mp4") || IsMediaMime("application/pdf") {
		t.Errorf("media mime helpers")
	}
}

func TestLocalMediaStoreDerivedVisibility(t *testing.T) {
	t.Setenv("LOCAL_STORAGE_PATH", t.TempDir())
	repo, _ := newTestRepo(t)
	store := localMediaStore{repo: repo}
	token := "source-token"

	cases := map[string]string{
		constant.VisibilityPrivate:  constant.VisibilityPrivate,
		constant.VisibilityShared:   constant.VisibilityPrivate, // the share link belongs to the source only
		constant.VisibilityInternal: constant.VisibilityInternal,
		constant.VisibilityPublic:   constant.VisibilityPublic,
	}
	for source, want := range cases {
		output := filepath.Join(t.TempDir(), "output.m4a")
		if err := os.WriteFile(output, []byte("audio"), 0o644); err != nil {
			t.Fatal(err)
		}

		saved, err := store.Save(context.Background(), models.Storages{
			Type: "media", OriginalFilename: "a.wav", CreatedBy: testUserID, Visibility: source, ShareToken: &token,
		}, output, ".m4a", "audio/mp4")
		if err != nil {
			t.Fatal(err)
		}

		stored, _, err := repo.GetStorage(context.Background(), saved.ID.Uint64())
		if err != nil || stored.Visibility != want || stored.ShareToken != nil {
			t.Errorf("source %s: stored %+v, err %v, want visibility %s and no token", source, stored, err, want)
		}
	}
}

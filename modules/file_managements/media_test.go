package file_managements

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go-api/constant"
	"go-api/modules/models"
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

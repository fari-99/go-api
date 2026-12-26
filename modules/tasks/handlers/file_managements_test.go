package handlers

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fari-99/go-helper/rabbitmq"

	"go-api/constant"
	"go-api/modules/file_managements"
	"go-api/modules/models"
	"go-api/modules/storages"
)

// createJob creates a queued pdf_summary job through the service.
func createJob(t *testing.T, repo file_managements.Repository, registry *file_managements.Registry, storageModel models.Storages) uint64 {
	t.Helper()

	svc := newTestService(repo, registry)
	detail, _, err := svc.Create(newGinContext(), file_managements.CreateFileManagementRequest{
		StorageID: storageModel.ID.Uint64(),
		Action:    file_managements.ActionPdfSummary,
		Params:    map[string]any{"length": "short"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return detail.ID.Uint64()
}

func getDetail(t *testing.T, repo file_managements.Repository, registry *file_managements.Registry, id uint64) *file_managements.FileManagementDetail {
	t.Helper()

	detail, err := newTestService(repo, registry).GetDetail(newGinContext(), id)
	if err != nil {
		t.Fatal(err)
	}
	return detail
}

func TestWorkerCompletesJob(t *testing.T) {
	repo, db := newTestRepo(t)

	var gotJob file_managements.Job
	var gotContent string
	registry := file_managements.NewRegistry(fakeProcessor{process: func(ctx context.Context, job file_managements.Job) (*file_managements.Result, error) {
		gotJob = job
		content, _ := io.ReadAll(job.File)
		gotContent = string(content)
		return &file_managements.Result{
			Output:  map[string]string{"summary": "short text", "pages": "3"},
			Request: map[string]string{"endpoint": "/fake", "status_code": "200"},
		}, nil
	}})

	id := createJob(t, repo, registry, createStorage(t, db, testUserID, "application/pdf", "report.pdf"))
	worker := newTestWorker(t, repo, registry, "pdf bytes")

	// through the queue handler, with the payload as it arrives from JSON
	handler := (&BaseEventHandler{}).SetFileManagement(worker)
	handler.FileManagementHandler(rabbitmq.ConsumerHandlerData{
		EventType: constant.EventFileManagementProcess,
		Data:      map[string]interface{}{"file_management_id": float64(id)},
	})

	if gotContent != "pdf bytes" || !reflect.DeepEqual(gotJob.Params, map[string]string{"length": "short"}) {
		t.Errorf("job content %q params %v", gotContent, gotJob.Params)
	}

	detail := getDetail(t, repo, registry, id)
	if detail.Status != constant.FileManagementCompleted || detail.Attempt != 1 || detail.StartedAt == nil || detail.FinishedAt == nil {
		t.Errorf("detail = %+v", detail.FileManagementItem)
	}
	if got := detail.Meta[file_managements.MetaGroupOutput]["summary"]; !reflect.DeepEqual(got, map[string]string{"summary": "short text", "pages": "3"}) {
		t.Errorf("output meta = %v", got)
	}
	if _, ok := detail.Meta[file_managements.MetaGroupRequest]; ok {
		t.Error("request meta must not be returned to users")
	}
	if len(detail.AvailableEvents) != 0 || detail.Error != nil {
		t.Errorf("events %v error %+v", detail.AvailableEvents, detail.Error)
	}

	metas, _ := repo.GetMetas(context.Background(), id)
	if got := file_managements.MetaValues(metas, file_managements.MetaGroupRequest, file_managements.MetaTypeThirdParty); got["endpoint"] != "/fake" {
		t.Errorf("request meta = %v", got)
	}

	// a redelivered message is a no-op
	if err := worker.Process(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if detail := getDetail(t, repo, registry, id); detail.Attempt != 1 || detail.Status != constant.FileManagementCompleted {
		t.Errorf("after redelivery = %+v", detail.FileManagementItem)
	}
}

func TestWorkerFailureKeepsErrorPerAttempt(t *testing.T) {
	repo, db := newTestRepo(t)

	calls := 0
	registry := file_managements.NewRegistry(fakeProcessor{process: func(ctx context.Context, job file_managements.Job) (*file_managements.Result, error) {
		calls++
		if calls == 1 {
			return &file_managements.Result{Request: map[string]string{"status_code": "502"}},
				&file_managements.ProcessError{Code: "third_party_error", Message: "could not process", Internal: "HTTP 502: upstream secret"}
		}
		return nil, errors.New("plain error")
	}})

	id := createJob(t, repo, registry, createStorage(t, db, testUserID, "application/pdf", "report.pdf"))
	worker := newTestWorker(t, repo, registry, "pdf")

	if err := worker.Process(context.Background(), id); err != nil {
		t.Fatal(err)
	}

	detail := getDetail(t, repo, registry, id)
	if detail.Status != constant.FileManagementFailed || detail.Error == nil || detail.Error.Code != "third_party_error" || detail.Error.Message != "could not process" {
		t.Fatalf("detail = %+v error %+v", detail.FileManagementItem, detail.Error)
	}
	if !reflect.DeepEqual(detail.AvailableEvents, []string{file_managements.EventRetry}) {
		t.Errorf("available events = %v", detail.AvailableEvents)
	}

	// retry, fail again with a non ProcessError
	if _, err := newTestService(repo, registry).Retry(newGinContext(), id); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond) // updated_at decides the latest error
	if err := worker.Process(context.Background(), id); err != nil {
		t.Fatal(err)
	}

	detail = getDetail(t, repo, registry, id)
	if detail.Attempt != 2 || detail.Error == nil || detail.Error.Code != "internal_error" {
		t.Fatalf("after retry = %+v error %+v", detail.FileManagementItem, detail.Error)
	}

	metas, _ := repo.GetMetas(context.Background(), id)
	first := file_managements.MetaValues(metas, file_managements.MetaGroupError, file_managements.AttemptMetaType(1))
	if first["code"] != "third_party_error" || first["internal_message"] != "HTTP 502: upstream secret" {
		t.Errorf("attempt 1 error meta = %v", first)
	}
	if second := file_managements.MetaValues(metas, file_managements.MetaGroupError, file_managements.AttemptMetaType(2)); second["code"] != "internal_error" {
		t.Errorf("attempt 2 error meta = %v", second)
	}
}

func TestWorkerDropsResultWhenCancelledDuringProcessing(t *testing.T) {
	repo, db := newTestRepo(t)

	var id uint64
	registry := file_managements.NewRegistry(fakeProcessor{process: func(ctx context.Context, job file_managements.Job) (*file_managements.Result, error) {
		if _, err := newTestService(repo, file_managements.NewRegistry(fakeProcessor{})).Cancel(newGinContext(), id); err != nil {
			t.Errorf("cancel during processing: %v", err)
		}
		return &file_managements.Result{Output: map[string]string{"summary": "late"}}, nil
	}})

	id = createJob(t, repo, registry, createStorage(t, db, testUserID, "application/pdf", "report.pdf"))
	if err := newTestWorker(t, repo, registry, "pdf").Process(context.Background(), id); err != nil {
		t.Fatal(err)
	}

	detail := getDetail(t, repo, registry, id)
	if detail.Status != constant.FileManagementCancelled {
		t.Errorf("status = %d, want cancelled", detail.Status)
	}
	if _, ok := detail.Meta[file_managements.MetaGroupOutput]; ok {
		t.Errorf("late output was stored: %v", detail.Meta)
	}
}

func TestWorkerSkipsCancelledJob(t *testing.T) {
	repo, db := newTestRepo(t)

	called := false
	registry := file_managements.NewRegistry(fakeProcessor{process: func(ctx context.Context, job file_managements.Job) (*file_managements.Result, error) {
		called = true
		return &file_managements.Result{}, nil
	}})

	id := createJob(t, repo, registry, createStorage(t, db, testUserID, "application/pdf", "report.pdf"))
	if _, err := newTestService(repo, registry).Cancel(newGinContext(), id); err != nil {
		t.Fatal(err)
	}

	if err := newTestWorker(t, repo, registry, "pdf").Process(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if called || getStatus(t, db, id) != constant.FileManagementCancelled {
		t.Errorf("cancelled job was processed (called %v)", called)
	}

	// unknown ids are skipped too
	if err := newTestWorker(t, repo, registry, "pdf").Process(context.Background(), 999); err != nil {
		t.Error(err)
	}
}

func TestWorkerFailsUnavailableStorageAndLargeFile(t *testing.T) {
	repo, db := newTestRepo(t)
	registry := file_managements.NewRegistry(fakeProcessor{maxBytes: 4})

	storageModel := createStorage(t, db, testUserID, "application/pdf", "report.pdf")
	deletedID := createJob(t, repo, registry, storageModel)
	db.Model(&storageModel).Update("status", constant.StatusDeleted)

	if err := newTestWorker(t, repo, registry, "pdf").Process(context.Background(), deletedID); err != nil {
		t.Fatal(err)
	}
	if detail := getDetail(t, repo, registry, deletedID); detail.Error == nil || detail.Error.Code != "storage_unavailable" {
		t.Errorf("deleted storage error = %+v", detail.Error)
	}

	largeID := createJob(t, repo, registry, createStorage(t, db, testUserID, "application/pdf", "big.pdf"))
	if err := newTestWorker(t, repo, registry, "more than four bytes").Process(context.Background(), largeID); err != nil {
		t.Fatal(err)
	}
	if detail := getDetail(t, repo, registry, largeID); detail.Error == nil || detail.Error.Code != "file_too_large" {
		t.Errorf("large file error = %+v", detail.Error)
	}
}

func TestWorkerTimeout(t *testing.T) {
	repo, db := newTestRepo(t)
	registry := file_managements.NewRegistry(fakeProcessor{process: func(ctx context.Context, job file_managements.Job) (*file_managements.Result, error) {
		<-ctx.Done()
		return nil, &file_managements.ProcessError{Code: "third_party_timeout", Message: "too long", Internal: ctx.Err().Error()}
	}})

	id := createJob(t, repo, registry, createStorage(t, db, testUserID, "application/pdf", "report.pdf"))
	worker := newTestWorker(t, repo, registry, "pdf")
	worker.timeout = 20 * time.Millisecond

	if err := worker.Process(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if detail := getDetail(t, repo, registry, id); detail.Error == nil || detail.Error.Code != "third_party_timeout" {
		t.Errorf("error = %+v", detail.Error)
	}
}

// discardingProcessor records Discard calls.
type discardingProcessor struct {
	fakeProcessor
	discarded *[]*file_managements.Result
}

func (p discardingProcessor) Discard(_ context.Context, result *file_managements.Result) {
	*p.discarded = append(*p.discarded, result)
}

func TestWorkerDiscardsResultWhenCancelledDuringProcessing(t *testing.T) {
	repo, db := newTestRepo(t)

	var id uint64
	var discarded []*file_managements.Result
	registry := file_managements.NewRegistry(discardingProcessor{discarded: &discarded, fakeProcessor: fakeProcessor{
		process: func(ctx context.Context, job file_managements.Job) (*file_managements.Result, error) {
			if _, err := newTestService(repo, file_managements.NewRegistry(fakeProcessor{})).Cancel(newGinContext(), id); err != nil {
				t.Errorf("cancel during processing: %v", err)
			}
			return &file_managements.Result{Output: map[string]string{"storage_id": "99"}}, nil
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

	var discarded []*file_managements.Result
	registry := file_managements.NewRegistry(discardingProcessor{discarded: &discarded})
	id := createJob(t, repo, registry, createStorage(t, db, testUserID, "application/pdf", "report.pdf"))
	if err := newTestWorker(t, repo, registry, "pdf").Process(context.Background(), id); err != nil {
		t.Fatal(err)
	}

	if len(discarded) != 0 || getStatus(t, db, id) != constant.FileManagementCompleted {
		t.Errorf("discarded = %v, status = %d", discarded, getStatus(t, db, id))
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
	t.Setenv("FILE_PROCESSOR_BASE_URL", "")
	t.Setenv("FILE_MANAGEMENT_MEDIA_ENABLED", "true")
	t.Setenv("FILE_MANAGEMENT_MEDIA_MAX_MB", "50")
	t.Setenv("FILE_MANAGEMENT_MEDIA_VIDEO_MAX_HEIGHT", "120")
	t.Setenv("FILE_MANAGEMENT_MEDIA_VIDEO_CRF", "28")
	t.Setenv("FILE_MANAGEMENT_MEDIA_VIDEO_PRESET", "ultrafast")
	t.Setenv("FILE_MANAGEMENT_MEDIA_VIDEO_AUDIO_BITRATE", "96k")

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
		{"voice.wav", "audio/wav", "audio", "aac\n"},
		{"clip.avi", "video/x-msvideo", "video", "h264,158,120\naac\n"},
		// a playlist renamed as audio must never reach ffmpeg
		{"list.m3u8", "application/octet-stream", "", ""},
	}

	repo, db := newTestRepo(t)
	registry := file_managements.RegistryFromEnv(repo)
	worker := NewFileManagementWorker(repo, registry)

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

		svc := newTestService(repo, registry)
		svc.QueueUploaded(newGinContext(), []models.Storages{source})
		if c.wantKind == "" {
			// octet-stream is not queued on upload; create it by hand like a user would
			if _, _, err := svc.Create(newGinContext(), file_managements.CreateFileManagementRequest{StorageID: source.ID.Uint64(), Action: file_managements.ActionMediaTranscode}); err != nil {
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

		output := detail.Meta[file_managements.MetaGroupOutput]["media"]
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

		file, err := storages.OpenStoredFile(*converted)
		if err != nil {
			t.Fatalf("%s: open converted: %v", c.filename, err)
		}
		content, _ := os.ReadFile(file.Name())
		_ = file.Close()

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

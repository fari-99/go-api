package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"time"

	"github.com/fari-99/go-helper/rabbitmq"

	"go-api/constant"
	"go-api/modules/file_managements"
	"go-api/modules/models"
	"go-api/modules/storages"
)

// FileOpener opens the bytes of a storage record; the file must always be closed.
type FileOpener func(storageModel models.Storages) (*storages.StoredFile, error)

// FileManagementWorker processes queued jobs, see docs/prd/file-managements.md §5.7
type FileManagementWorker struct {
	repo     file_managements.Repository
	registry *file_managements.Registry
	openFile FileOpener
	timeout  time.Duration
}

func NewFileManagementWorker(repo file_managements.Repository, registry *file_managements.Registry) *FileManagementWorker {
	return &FileManagementWorker{
		repo:     repo,
		registry: registry,
		openFile: storages.OpenStoredFile,
		timeout:  file_managements.ProcessTimeout(),
	}
}

// FileManagementHandler is the RabbitMQ consumer handler. Errors are logged and the message is
// acked: a job that can't be processed is either marked failed or left for the user to cancel and
// retry.
func (base *BaseEventHandler) FileManagementHandler(body rabbitmq.ConsumerHandlerData) {
	if body.EventType != constant.EventFileManagementProcess {
		log.Printf("file managements: there is no event [%s], ignoring event...", body.EventType)
		return
	}

	var payload file_managements.QueuePayload
	dataMarshal, _ := json.Marshal(body.Data)
	if err := json.Unmarshal(dataMarshal, &payload); err != nil || payload.FileManagementID == 0 {
		log.Printf("file managements: invalid payload %s", dataMarshal)
		return
	}

	if err := base.FileManagement.Process(context.Background(), payload.FileManagementID); err != nil {
		log.Printf("file managements: error processing %d, err := %s", payload.FileManagementID, err.Error())
	}
}

// Process runs one job. A job that is no longer new (cancelled, deleted, taken by another
// worker) is skipped without error.
func (w *FileManagementWorker) Process(ctx context.Context, fileManagementID uint64) error {
	fileManagement, notFound, err := w.repo.GetDetail(ctx, fileManagementID)
	if err != nil {
		return err
	} else if notFound {
		log.Printf("file managements: %d not found, skipping", fileManagementID)
		return nil
	}

	to, err := file_managements.NextStatus(ctx, fileManagement.Status, file_managements.EventProcess)
	if err != nil {
		log.Printf("file managements: %d is not new (status %d), skipping", fileManagementID, fileManagement.Status)
		return nil
	}

	attempt := fileManagement.Attempt + 1
	err = w.repo.Transition(ctx, fileManagementID, fileManagement.Status, map[string]interface{}{
		"status":      to,
		"attempt":     attempt,
		"started_at":  time.Now(),
		"finished_at": nil,
	}, nil, file_managements.SystemActorID)
	if errors.Is(err, file_managements.ErrTransitionLost) {
		log.Printf("file managements: %d changed before processing, skipping", fileManagementID)
		return nil
	} else if err != nil {
		return err
	}

	fileManagement.Status = to
	fileManagement.Attempt = attempt

	result, processErr := w.run(ctx, *fileManagement)
	if processErr != nil {
		return w.finish(ctx, *fileManagement, file_managements.EventFail, result, processErr)
	}

	return w.finish(ctx, *fileManagement, file_managements.EventComplete, result, nil)
}

func (w *FileManagementWorker) run(ctx context.Context, fileManagement models.FileManagements) (*file_managements.Result, *file_managements.ProcessError) {
	processor, ok := w.registry.Get(fileManagement.Action)
	if !ok {
		return nil, &file_managements.ProcessError{Code: "action_not_available", Message: "action is not available"}
	}

	storageModel, notFound, err := w.repo.GetStorage(ctx, fileManagement.StorageID.Uint64())
	if err != nil {
		return nil, &file_managements.ProcessError{Code: "internal_error", Message: "failed to process the file", Internal: err.Error()}
	} else if notFound || storageModel.Status != constant.StatusActive {
		return nil, &file_managements.ProcessError{Code: "storage_unavailable", Message: "the file is no longer available"}
	}

	metas, err := w.repo.GetMetas(ctx, fileManagement.ID.Uint64())
	if err != nil {
		return nil, &file_managements.ProcessError{Code: "internal_error", Message: "failed to process the file", Internal: err.Error()}
	}

	file, err := w.openFile(*storageModel)
	if err != nil {
		return nil, &file_managements.ProcessError{Code: "storage_unavailable", Message: "the file is no longer available", Internal: err.Error()}
	}
	defer file.Close()

	stat, err := file.Stat()
	if err != nil {
		return nil, &file_managements.ProcessError{Code: "internal_error", Message: "failed to process the file", Internal: err.Error()}
	} else if stat.Size() > processor.MaxFileBytes() {
		return nil, &file_managements.ProcessError{
			Code:    "file_too_large",
			Message: fmt.Sprintf("the file is larger than %d MB", processor.MaxFileBytes()>>20),
		}
	}

	timeout := w.timeout
	if custom, ok := processor.(file_managements.TimeoutProvider); ok && custom.Timeout() > 0 {
		timeout = custom.Timeout()
	}

	processCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	filePath, err := filepath.Abs(file.Name())
	if err != nil {
		filePath = file.Name()
	}

	result, err := processor.Process(processCtx, file_managements.Job{
		FileManagement: fileManagement,
		Storage:        *storageModel,
		File:           file,
		FilePath:       filePath,
		Params:         file_managements.MetaValues(metas, file_managements.MetaGroupInput, file_managements.MetaTypeParams),
	})
	if err != nil {
		var processErr *file_managements.ProcessError
		if !errors.As(err, &processErr) {
			processErr = &file_managements.ProcessError{Code: "internal_error", Message: "failed to process the file", Internal: err.Error()}
		}
		return result, processErr
	}

	return result, nil
}

// finish writes the outcome. When the job is no longer on progress (cancelled meanwhile) the
// result is dropped.
func (w *FileManagementWorker) finish(ctx context.Context, fileManagement models.FileManagements, event string, result *file_managements.Result, processErr *file_managements.ProcessError) error {
	to, err := file_managements.NextStatus(ctx, fileManagement.Status, event)
	if err != nil {
		return err
	}

	id := fileManagement.ID.Uint64()
	var metas []models.FileManagementMeta
	if result != nil {
		metas = append(metas, file_managements.BuildMetas(id, file_managements.MetaGroupRequest, file_managements.MetaTypeThirdParty, result.Request, file_managements.SystemActorID)...)
	}

	if processErr != nil {
		metas = append(metas, file_managements.ErrorMetas(id, file_managements.AttemptMetaType(fileManagement.Attempt), processErr)...)
	} else if result != nil {
		processor, _ := w.registry.Get(fileManagement.Action)
		metas = append(metas, file_managements.BuildMetas(id, file_managements.MetaGroupOutput, processor.OutputType(), result.Output, file_managements.SystemActorID)...)
	}

	err = w.repo.Transition(ctx, id, fileManagement.Status, map[string]interface{}{
		"status":      to,
		"finished_at": time.Now(),
	}, metas, file_managements.SystemActorID)
	if err != nil && processErr == nil {
		// the result is not recorded, so undo what the processor created (ex: a converted file)
		processor, _ := w.registry.Get(fileManagement.Action)
		if discarder, ok := processor.(file_managements.ResultDiscarder); ok {
			discarder.Discard(ctx, result)
		}
	}

	if errors.Is(err, file_managements.ErrTransitionLost) {
		log.Printf("file managements: %d is no longer on progress, dropping the result", id)
		return nil
	} else if err != nil {
		return err
	}

	if processErr != nil {
		log.Printf("file managements: %d failed on attempt %d, err := %s", id, fileManagement.Attempt, processErr.Error())
	}

	return nil
}

package storages

import (
	"fmt"
	"mime/multipart"
	"os"
	"strings"

	paginator "github.com/dmitryburov/gorm-paginator"
	"github.com/fari-99/go-helper/storages"
	"github.com/gin-gonic/gin"

	"go-api/constant"
	"go-api/helpers"
	"go-api/modules/models"
)

type Service interface {
	GetDetail(ctx *gin.Context, storageID uint64) (storageModel *models.Storages, notFound bool, err error)
	Uploads(ctx *gin.Context, form *multipart.Form) ([]models.Storages, error)
	CreateStorage(ctx *gin.Context, storageModel models.Storages) (*models.Storages, error)
	GetList(ctx *gin.Context, page, limit int) ([]models.Storages, *paginator.Pagination, error)
	// OpenOwned opens the stored file of a storage record owned by the current user. The returned
	// close func must always be called; for S3/GCS it also removes the temp copy.
	OpenOwned(ctx *gin.Context, storageID uint64) (*models.Storages, *os.File, func(), error)
}

// UploadHook runs after storage records are saved by an upload (multipart or WebSocket), for
// example to queue post-upload processing. It must not fail the upload: log errors instead.
type UploadHook func(ctx *gin.Context, saved []models.Storages)

type service struct {
	repo  Repository
	hooks []UploadHook
}

func NewService(repo Repository, hooks ...UploadHook) Service {
	return service{repo: repo, hooks: hooks}
}

func (s service) runHooks(ctx *gin.Context, saved []models.Storages) {
	for _, hook := range s.hooks {
		hook(ctx, saved)
	}
}

func (s service) GetDetail(ctx *gin.Context, storageID uint64) (*models.Storages, bool, error) {
	return s.repo.GetDetail(ctx, storageID)
}

func (s service) CreateStorage(ctx *gin.Context, storageModel models.Storages) (*models.Storages, error) {
	results, err := s.repo.Create(ctx, []models.Storages{storageModel})
	if err != nil {
		return nil, err
	}

	if len(results) == 0 {
		return nil, fmt.Errorf("failed to save storage record")
	}

	s.runHooks(ctx, results)
	return &results[0], nil
}

func (s service) Uploads(ctx *gin.Context, form *multipart.Form) ([]models.Storages, error) {
	// checked before anything is written: the file type becomes a folder in the storage path
	fileTypes := form.Value["file_types"]
	if len(fileTypes) == 0 || !ValidFileType(fileTypes[0]) {
		return nil, ErrInvalidFileType
	}
	fileType := fileTypes[0]

	uuid, _ := ctx.Get("uuid")
	currentUser, _ := helpers.GetCurrentUser(ctx, uuid.(string))

	formFile := form.File

	var storageModels []models.Storages
	for _, files := range formFile {
		for _, file := range files {
			storageBase := newStorageBase(file, fileType)
			storageData, err := storageBase.UploadFiles()
			if err != nil {
				return nil, err
			}

			storageModel := models.Storages{
				Type:             storageData.Type,
				Path:             storageData.Path,
				Filename:         storageData.Filename,
				Mime:             storageData.Mime,
				OriginalFilename: storageData.OriginalFilename,
				Status:           constant.StatusActive,
				CreatedBy:        currentUser.ID,
			}

			storageModels = append(storageModels, storageModel)
		}
	}

	if len(storageModels) == 0 {
		return nil, fmt.Errorf("failed to upload your files, please try again")
	}

	results, err := s.repo.Create(ctx, storageModels)
	if err != nil {
		return nil, err
	}

	s.runHooks(ctx, results)
	return results, nil
}

// newStorageBase selects the storage backend from STORAGE_DRIVER (local|s3|gcs).
// Unset or unknown values fall back to local disk.
func newStorageBase(file *multipart.FileHeader, fileType string) *storages.StorageBase {
	storageBase := storages.NewStorageBase(file, fileType)

	switch strings.ToLower(os.Getenv("STORAGE_DRIVER")) {
	case "s3":
		storageBase.SetAwsS3(nil)
	case "gcs":
		storageBase.SetGoogleGCS(nil)
	}

	return storageBase
}

func (s service) currentUserID(ctx *gin.Context) (uint64, error) {
	uuid, _ := ctx.Get("uuid")
	uuidString, _ := uuid.(string)

	currentUser, err := helpers.GetCurrentUser(ctx, uuidString)
	if err != nil {
		return 0, err
	}

	return currentUser.ID.Uint64(), nil
}

func (s service) GetList(ctx *gin.Context, page, limit int) ([]models.Storages, *paginator.Pagination, error) {
	userID, err := s.currentUserID(ctx)
	if err != nil {
		return nil, nil, err
	}

	return s.repo.GetList(ctx, userID, page, limit)
}

var ErrStorageNotFound = fmt.Errorf("file not found")

func (s service) OpenOwned(ctx *gin.Context, storageID uint64) (*models.Storages, *os.File, func(), error) {
	userID, err := s.currentUserID(ctx)
	if err != nil {
		return nil, nil, nil, err
	}

	storageModel, notFound, err := s.repo.GetDetail(ctx, storageID)
	if err != nil {
		return nil, nil, nil, err
	}

	// someone else's file is reported as not found so ids can't be probed
	if notFound || storageModel.CreatedBy.Uint64() != userID || storageModel.Status != constant.StatusActive {
		return nil, nil, nil, ErrStorageNotFound
	}

	file, closeFile, err := OpenStoredFile(*storageModel)
	if err != nil {
		return nil, nil, nil, err
	}

	return storageModel, file, closeFile, nil
}

// OpenStoredFile opens the bytes of a storage record from the configured backend, for callers
// outside an HTTP request (ex: queue workers). The returned close func must be called; for S3/GCS
// it also removes the temp copy the download leaves behind.
func OpenStoredFile(storageModel models.Storages) (*os.File, func(), error) {
	file, err := newStorageBase(nil, "").GetFiles(storageModel.Type, storageModel.Path, storageModel.Filename)
	if err != nil {
		return nil, nil, err
	}

	driver := strings.ToLower(os.Getenv("STORAGE_DRIVER"))
	closeFile := func() {
		_ = file.Close()
		if driver == "s3" || driver == "gcs" {
			_ = os.Remove(file.Name())
		}
	}

	return file, closeFile, nil
}

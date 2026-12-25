package storages

import (
	"errors"
	"fmt"
	"io"
	"log"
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

// Every read below reports a record the caller may not read as ErrStorageNotFound, so ids can't
// be probed. The returned StoredFile must always be closed; for S3/GCS that also removes the temp copy.
type Service interface {
	// GetReadable returns an active record the current user may read: their own, internal or public.
	GetReadable(ctx *gin.Context, storageID uint64) (*models.Storages, error)
	OpenReadable(ctx *gin.Context, storageID uint64) (*models.Storages, *StoredFile, error)
	// GetPublic returns an active public record; no user is needed.
	GetPublic(ctx *gin.Context, storageID uint64) (*models.Storages, error)
	OpenPublic(ctx *gin.Context, storageID uint64) (*models.Storages, *StoredFile, error)
	// OpenShared opens an active shared record by its share token. The route requires a login.
	OpenShared(ctx *gin.Context, token string) (*models.Storages, *StoredFile, error)
	// Share creates a share link for a record owned by the current user (ErrNotShareable if its
	// file type can't be shared). Sharing a shared record returns its current token.
	Share(ctx *gin.Context, storageID uint64) (storageModel *models.Storages, token string, err error)
	// Unshare clears the share link of a record owned by the current user; old links stop working.
	Unshare(ctx *gin.Context, storageID uint64) (*models.Storages, error)
	// Uploads stores every file of the form. Each file is checked against the limits and its file
	// type's rule before anything is written; if any file fails, nothing is kept.
	Uploads(ctx *gin.Context, form *multipart.Form, limits multipartLimits) ([]models.Storages, error)
	CreateStorage(ctx *gin.Context, storageModel models.Storages) (*models.Storages, error)
	// GetList returns the current user's own records; visibility "" means all.
	GetList(ctx *gin.Context, visibility string, page, limit int) ([]models.Storages, *paginator.Pagination, error)
}

// UploadHook runs after storage records are saved by an upload (multipart or WebSocket), for
// example to queue post-upload processing. It must not fail the upload: log errors instead.
type UploadHook func(ctx *gin.Context, saved []models.Storages)

type service struct {
	repo  Repository
	hooks []UploadHook
	// userID returns the current user's id; tests replace it to skip the Redis session.
	userID func(ctx *gin.Context) (uint64, error)
}

func NewService(repo Repository, hooks ...UploadHook) Service {
	return service{repo: repo, hooks: hooks, userID: sessionUserID}
}

func (s service) runHooks(ctx *gin.Context, saved []models.Storages) {
	for _, hook := range s.hooks {
		hook(ctx, saved)
	}
}

func (s service) CreateStorage(ctx *gin.Context, storageModel models.Storages) (*models.Storages, error) {
	storageModel.OriginalFilename = SanitizeFilename(storageModel.OriginalFilename)
	if storageModel.Visibility == "" {
		storageModel.Visibility = constant.VisibilityPrivate
		if rule, ok := LookupFileType(storageModel.Type); ok {
			storageModel.Visibility = rule.Visibility
		}
	}
	storageModel.ShareToken = nil
	results, err := s.repo.Create(ctx, []models.Storages{storageModel})
	if err != nil {
		return nil, err
	}

	if len(results) == 0 {
		return nil, fmt.Errorf("failed to save storage record")
	}

	s.runHooks(ctx, results)
	withPublicIDs(results)
	return &results[0], nil
}

func (s service) Uploads(ctx *gin.Context, form *multipart.Form, limits multipartLimits) ([]models.Storages, error) {
	// checked before anything is written: the file type becomes a folder in the storage path
	fileTypes := form.Value["file_types"]
	if len(fileTypes) == 0 {
		return nil, ErrInvalidFileType
	}
	fileType := fileTypes[0]
	rule, ok := LookupFileType(fileType)
	if !ok {
		return nil, ErrInvalidFileType
	}

	var files []*multipart.FileHeader
	for _, headers := range form.File {
		files = append(files, headers...)
	}

	if len(files) == 0 {
		return nil, ErrNoFiles
	} else if len(files) > limits.MaxFiles {
		return nil, ErrTooManyFiles
	}

	// validate every file first, so a rejected file does not leave the earlier ones behind
	for _, file := range files {
		if err := checkUpload(file, limits.MaxFileBytes, rule); err != nil {
			return nil, err
		}
	}

	userID, err := s.currentUserID(ctx)
	if err != nil {
		return nil, err
	}

	var storageModels []models.Storages
	for _, file := range files {
		storageData, err := newStorageBase(file, fileType).UploadFiles()
		if err != nil {
			removeStoredFiles(storageModels)
			if errors.Is(err, storages.ErrImageTooLarge) {
				return nil, ErrFileTooLarge
			}
			log.Printf("storages: upload failed, err := %s", err.Error())
			return nil, errUploadFailed
		}

		storageModels = append(storageModels, models.Storages{
			Type:             storageData.Type,
			Path:             storageData.Path,
			Filename:         storageData.Filename,
			Mime:             storageData.Mime,
			OriginalFilename: SanitizeFilename(storageData.OriginalFilename),
			Status:           constant.StatusActive,
			CreatedBy:        models.IDType(userID),
			Visibility:       rule.Visibility,
		})
	}

	results, err := s.repo.Create(ctx, storageModels)
	if err != nil {
		removeStoredFiles(storageModels)
		return nil, err
	}

	s.runHooks(ctx, results)
	withPublicIDs(results)
	return results, nil
}

var errUploadFailed = errors.New("failed to upload your files, please try again")

// checkUpload rejects a file that is too large or whose sniffed type the file type does not accept.
func checkUpload(file *multipart.FileHeader, maxBytes int64, rule FileTypeRule) error {
	if file.Size > maxBytes {
		return ErrFileTooLarge
	} else if file.Size == 0 {
		return ErrNoFiles
	}

	opened, err := file.Open()
	if err != nil {
		return errUploadFailed
	}
	defer opened.Close()

	head := make([]byte, 3072)
	n, err := io.ReadFull(opened, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return errUploadFailed
	}

	if contentType, _ := storages.DetectContentType(head[:n], file.Filename); !rule.Accepts(contentType) {
		return ErrFileNotAllowed
	}
	return nil
}

// removeStoredFiles deletes the bytes of uploads that will not get a storage record. Only local
// disk can be cleaned up here; S3/GCS objects are logged so they can be removed by a bucket rule.
func removeStoredFiles(storageModels []models.Storages) {
	for _, storageModel := range storageModels {
		if !IsLocalDriver() {
			log.Printf("storages: orphan object left in bucket, %s/%s%s", storageModel.Type, storageModel.Path, storageModel.Filename)
			continue
		}

		if err := RemoveLocalFile(storageModel); err != nil {
			log.Printf("storages: failed to remove orphan file %s%s, err := %s", storageModel.Path, storageModel.Filename, err.Error())
		}
	}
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
	return s.userID(ctx)
}

func sessionUserID(ctx *gin.Context) (uint64, error) {
	uuid, _ := ctx.Get("uuid")
	uuidString, _ := uuid.(string)

	currentUser, err := helpers.GetCurrentUser(ctx, uuidString)
	if err != nil {
		return 0, err
	}

	return currentUser.ID.Uint64(), nil
}

func (s service) GetList(ctx *gin.Context, visibility string, page, limit int) ([]models.Storages, *paginator.Pagination, error) {
	userID, err := s.currentUserID(ctx)
	if err != nil {
		return nil, nil, err
	}

	items, pagination, err := s.repo.GetList(ctx, userID, visibility, page, limit)
	if err != nil {
		return nil, nil, err
	}

	withPublicIDs(items)
	return items, pagination, nil
}

var ErrStorageNotFound = fmt.Errorf("file not found")

// canRead reports whether userID may read the record through the logged-in routes. Shared records
// are not readable here without the token: only through OpenShared.
func canRead(storageModel *models.Storages, userID uint64) bool {
	if storageModel.Status != constant.StatusActive {
		return false
	} else if storageModel.CreatedBy.Uint64() == userID {
		return true
	}

	return storageModel.Visibility == constant.VisibilityInternal || storageModel.Visibility == constant.VisibilityPublic
}

func (s service) GetReadable(ctx *gin.Context, storageID uint64) (*models.Storages, error) {
	userID, err := s.currentUserID(ctx)
	if err != nil {
		return nil, err
	}

	storageModel, notFound, err := s.repo.GetDetail(ctx, storageID)
	if err != nil {
		return nil, err
	} else if notFound || !canRead(storageModel, userID) {
		return nil, ErrStorageNotFound
	}

	withPublicID(storageModel)
	return storageModel, nil
}

func (s service) OpenReadable(ctx *gin.Context, storageID uint64) (*models.Storages, *StoredFile, error) {
	return openRecord(s.GetReadable(ctx, storageID))
}

func (s service) GetPublic(ctx *gin.Context, storageID uint64) (*models.Storages, error) {
	storageModel, notFound, err := s.repo.GetDetail(ctx, storageID)
	if err != nil {
		return nil, err
	} else if notFound || storageModel.Status != constant.StatusActive || storageModel.Visibility != constant.VisibilityPublic {
		return nil, ErrStorageNotFound
	}

	withPublicID(storageModel)
	return storageModel, nil
}

func (s service) OpenPublic(ctx *gin.Context, storageID uint64) (*models.Storages, *StoredFile, error) {
	return openRecord(s.GetPublic(ctx, storageID))
}

func (s service) OpenShared(ctx *gin.Context, token string) (*models.Storages, *StoredFile, error) {
	if !validShareTokenFormat(token) {
		return nil, nil, ErrStorageNotFound
	}

	storageModel, notFound, err := s.repo.GetByShareToken(ctx, token)
	if err != nil {
		return nil, nil, err
	} else if notFound {
		return nil, nil, ErrStorageNotFound
	}

	return openRecord(storageModel, nil)
}

// getOwned returns an active record owned by the current user, or ErrStorageNotFound.
func (s service) getOwned(ctx *gin.Context, storageID uint64) (*models.Storages, error) {
	userID, err := s.currentUserID(ctx)
	if err != nil {
		return nil, err
	}

	storageModel, notFound, err := s.repo.GetDetail(ctx, storageID)
	if err != nil {
		return nil, err
	}

	// someone else's file is reported as not found so ids can't be probed
	if notFound || storageModel.CreatedBy.Uint64() != userID || storageModel.Status != constant.StatusActive {
		return nil, ErrStorageNotFound
	}

	return storageModel, nil
}

func (s service) Share(ctx *gin.Context, storageID uint64) (*models.Storages, string, error) {
	storageModel, err := s.getOwned(ctx, storageID)
	if err != nil {
		return nil, "", err
	}

	if storageModel.Visibility == constant.VisibilityShared && storageModel.ShareToken != nil {
		return storageModel, *storageModel.ShareToken, nil
	}

	// only a private record of a shareable type: the type decides, not the caller
	rule, ok := LookupFileType(storageModel.Type)
	if !ok || !rule.Shareable || storageModel.Visibility != constant.VisibilityPrivate {
		return nil, "", ErrNotShareable
	}

	token, err := newShareToken()
	if err != nil {
		return nil, "", err
	}

	if err = s.repo.UpdateShare(ctx, storageID, constant.VisibilityShared, &token); err != nil {
		return nil, "", err
	}

	storageModel.Visibility = constant.VisibilityShared
	storageModel.ShareToken = &token
	return storageModel, token, nil
}

func (s service) Unshare(ctx *gin.Context, storageID uint64) (*models.Storages, error) {
	storageModel, err := s.getOwned(ctx, storageID)
	if err != nil {
		return nil, err
	} else if storageModel.Visibility != constant.VisibilityShared {
		return storageModel, nil
	}

	if err = s.repo.UpdateShare(ctx, storageID, constant.VisibilityPrivate, nil); err != nil {
		return nil, err
	}

	storageModel.Visibility = constant.VisibilityPrivate
	storageModel.ShareToken = nil
	return storageModel, nil
}

func openRecord(storageModel *models.Storages, err error) (*models.Storages, *StoredFile, error) {
	if err != nil {
		return nil, nil, err
	}

	file, err := OpenStoredFile(*storageModel)
	if err != nil {
		return nil, nil, err
	}

	return storageModel, file, nil
}

// withPublicID fills in PublicID for a public record, so clients can build the no-login URLs.
func withPublicID(storageModel *models.Storages) {
	if storageModel.Visibility == constant.VisibilityPublic {
		storageModel.PublicID = SignPublicID(storageModel.ID.Uint64())
	}
}

func withPublicIDs(storageModels []models.Storages) {
	for i := range storageModels {
		withPublicID(&storageModels[i])
	}
}

// StoredFile is the opened bytes of a storage record. Close must always be called: for S3/GCS it
// also removes the temp copy the download leaves behind.
type StoredFile struct {
	*os.File
	removeOnClose bool
}

// Close closes the file and, for a downloaded temp copy, removes it.
func (f *StoredFile) Close() error {
	err := f.File.Close()
	if f.removeOnClose {
		_ = os.Remove(f.Name())
	}
	return err
}

// OpenStoredFile opens the bytes of a storage record from the configured backend, for callers
// outside an HTTP request (ex: queue workers).
func OpenStoredFile(storageModel models.Storages) (*StoredFile, error) {
	file, err := newStorageBase(nil, "").GetFiles(storageModel.Type, storageModel.Path, storageModel.Filename)
	if err != nil {
		return nil, err
	}

	driver := strings.ToLower(os.Getenv("STORAGE_DRIVER"))
	return &StoredFile{File: file, removeOnClose: driver == "s3" || driver == "gcs"}, nil
}

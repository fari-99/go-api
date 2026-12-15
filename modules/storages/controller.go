package storages

import (
	"bytes"
	"errors"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/fari-99/go-helper/crypts"
	"github.com/fari-99/go-helper/storages"
	"github.com/gin-gonic/gin"
	"github.com/nfnt/resize"

	"go-api/constant"
	"go-api/helpers"
)

type controller struct {
	service Service
	limits  multipartLimits
}

// DetailAction godoc
// @Summary      Get storage detail
// @Description  Only the owner can read a storage record; anyone else gets 404.
// @Tags         storages
// @Produce      json
// @Security     BearerAuth
// @Param        storageID  path  int  true  "Storage ID"
// @Success      200  {object}  helpers.Response
// @Failure      400  {object}  helpers.Response
// @Failure      404  {object}  helpers.Response
// @Router       /storages/{storageID} [get]
func (c controller) DetailAction(ctx *gin.Context) {
	storageID, err := strconv.ParseUint(ctx.Param("storageID"), 10, 64)
	if err != nil {
		helpers.NewResponse(ctx, http.StatusBadRequest, gin.H{"error_message": "storage id is not valid"})
		return
	}

	storageModel, err := c.service.GetOwned(ctx, storageID)
	if errors.Is(err, ErrStorageNotFound) {
		helpers.NewResponse(ctx, http.StatusNotFound, gin.H{"error_message": "storage id not found"})
		return
	} else if err != nil {
		helpers.NewResponse(ctx, http.StatusInternalServerError, gin.H{"error_message": "error getting storage data"})
		return
	}

	helpers.NewResponse(ctx, http.StatusOK, storageModel)
}

// ListAction godoc
// @Summary      List storages
// @Tags         storages
// @Produce      json
// @Security     BearerAuth
// @Param        page  query  int  false  "Page (default 1)"
// @Param        limit  query  int  false  "Page size (default 20)"
// @Success      200  {object}  helpers.Response
// @Failure      500  {object}  helpers.Response
// @Router       /storages [get]
func (c controller) ListAction(ctx *gin.Context) {
	page, _ := strconv.Atoi(ctx.DefaultQuery("page", "1"))
	limit, _ := strconv.Atoi(ctx.DefaultQuery("limit", "20"))
	if limit < 1 || limit > 100 {
		limit = 20
	}

	items, paginatorData, err := c.service.GetList(ctx, page, limit)
	if err != nil {
		helpers.NewResponse(ctx, http.StatusInternalServerError, gin.H{
			"error":         err.Error(),
			"error_message": "failed to list files",
		})
		return
	}

	helpers.NewResponse(ctx, http.StatusOK, gin.H{
		"paginator": paginatorData,
		"items":     items,
	})
}

// ContentAction streams the file with its stored MIME type. Range requests are supported, so
// audio/video can seek. Only the owner can read it. ?download=1 forces a download.
// ContentAction godoc
// @Summary      Get file content
// @Tags         storages
// @Produce      octet-stream
// @Security     BearerAuth
// @Param        storageID  path  int  true  "Storage ID"
// @Param        download  query  string  false  "1 to force download"
// @Success      200  {file}  file
// @Failure      400  {object}  helpers.Response
// @Failure      404  {object}  helpers.Response
// @Router       /storages/{storageID}/content [get]
func (c controller) ContentAction(ctx *gin.Context) {
	storageID, err := strconv.ParseUint(ctx.Param("storageID"), 10, 64)
	if err != nil {
		helpers.NewResponse(ctx, http.StatusBadRequest, gin.H{"message": "storageID is not valid"})
		return
	}

	storageModel, file, closeFile, err := c.service.OpenOwned(ctx, storageID)
	if errors.Is(err, ErrStorageNotFound) {
		helpers.NewResponse(ctx, http.StatusNotFound, gin.H{"message": "file not found"})
		return
	} else if err != nil {
		helpers.NewResponse(ctx, http.StatusInternalServerError, gin.H{"message": "failed to open file"})
		return
	}
	defer closeFile()

	stat, err := file.Stat()
	if err != nil {
		helpers.NewResponse(ctx, http.StatusInternalServerError, gin.H{"message": "failed to read file"})
		return
	}

	// only media is shown inline; anything else (html, text, ...) is always a download
	disposition := "attachment"
	if ctx.Query("download") != "1" && isInlineMime(storageModel.Mime) {
		disposition = "inline"
	}

	name := strings.NewReplacer("\"", "", "\r", "", "\n", "").Replace(storageModel.OriginalFilename)
	ctx.Header("Content-Type", storageModel.Mime)
	ctx.Header("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
	ctx.Header("X-Content-Type-Options", "nosniff")
	ctx.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	ctx.Header("Cache-Control", "private, max-age=300")
	http.ServeContent(ctx.Writer, ctx.Request, "", stat.ModTime(), file)
}

// UploadAction godoc
// @Summary      Upload files (multipart)
// @Description  Up to UPLOAD_MAX_FILES files (default 10) of at most UPLOAD_MAX_FILE_MB each (default 8).
// @Description  The type is sniffed from the content: images, PDF, plain text/CSV, Office Open XML,
// @Description  OpenDocument, audio and video are accepted, anything else is rejected with file_not_allowed.
// @Tags         storages
// @Accept       multipart/form-data
// @Produce      json
// @Security     BearerAuth
// @Param        file_types  formData  string  true  "Storage folder, 1-50 letters (a-z, A-Z), _ or -"
// @Success      200  {object}  helpers.Response
// @Failure      400  {object}  helpers.Response
// @Failure      413  {object}  helpers.Response
// @Router       /storages/upload [post]
func (c controller) UploadAction(ctx *gin.Context) {
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, c.limits.MaxBodyBytes())

	err := ctx.Request.ParseMultipartForm(8 << 20) // in-memory threshold; larger parts go to temp files
	if ctx.Request.MultipartForm != nil {
		defer func() { _ = ctx.Request.MultipartForm.RemoveAll() }()
	}

	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		helpers.NewResponse(ctx, http.StatusRequestEntityTooLarge, gin.H{
			"error":         "request_too_large",
			"error_message": "upload exceeds the maximum allowed size",
		})
		return
	} else if err != nil {
		helpers.NewResponse(ctx, http.StatusBadRequest, gin.H{
			"error":         "invalid_form",
			"error_message": "failed parsing multipart form, please try again",
		})
		return
	}

	storageModels, err := c.service.Uploads(ctx, ctx.Request.MultipartForm, c.limits)
	if err != nil {
		status, code := uploadErrorStatus(err)
		message := err.Error()
		if code == "upload_failed" {
			message = "failed upload files, please try again"
		}

		helpers.NewResponse(ctx, status, gin.H{
			"error":         code,
			"error_message": message,
		})
		return
	}

	helpers.NewResponse(ctx, http.StatusOK, gin.H{
		"message":  "success upload files",
		"storages": storageModels,
	})
}

// uploadErrorStatus maps an Uploads error to the HTTP status and error code for the client.
func uploadErrorStatus(err error) (int, string) {
	switch {
	case errors.Is(err, ErrInvalidFileType):
		return http.StatusBadRequest, "invalid_file_type"
	case errors.Is(err, ErrFileNotAllowed):
		return http.StatusBadRequest, "file_not_allowed"
	case errors.Is(err, ErrFileTooLarge):
		return http.StatusRequestEntityTooLarge, "file_too_large"
	case errors.Is(err, ErrTooManyFiles):
		return http.StatusBadRequest, "too_many_files"
	case errors.Is(err, ErrNoFiles):
		return http.StatusBadRequest, "no_files"
	default:
		return http.StatusBadRequest, "upload_failed"
	}
}

// GetImages godoc
// @Summary      Get resized image
// @Tags         storages
// @Produce      image/*
// @Param        storageID  path  string  true  "Encrypted storage ID"
// @Param        methodType  path  string  true  "Resize method (default resize)"
// @Param        imageSize  path  string  true  "WxH, e.g. 180x180"
// @Success      200  {file}  file
// @Failure      400  {object}  helpers.Response
// @Failure      404  {object}  helpers.Response
// @Router       /storages/{storageID}/{methodType}/{imageSize} [get]
func (c controller) GetImages(ctx *gin.Context) {
	methodType := helpers.ParamsDefault(ctx, "methodType", "resize")
	imageSize := helpers.ParamsDefault(ctx, "imageSize", "180x180")
	storageIDEncrypted, _ := ctx.Params.Get("storageID")

	width, height, isValid, err := storages.GetImageDimensions(imageSize)
	if err != nil || !isValid {
		helpers.NewResponse(ctx, http.StatusBadRequest, gin.H{"message": "image size is not supported"})
		return
	} else if methodType != "resize" && methodType != "thumb" {
		helpers.NewResponse(ctx, http.StatusBadRequest, gin.H{"message": "image method is not supported"})
		return
	}

	baseEncryption := crypts.NewEncryptionBase().SetUseRandomness(false, os.Getenv("KEY_RANDOM_IMAGE"))
	storageIDDecrypted, err := baseEncryption.Decrypt([]byte(storageIDEncrypted)) // empty passphrase, using default passphrase on env
	if err != nil {
		helpers.NewResponse(ctx, http.StatusBadRequest, gin.H{"message": "storageID is not valid"})
		return
	}

	storageID, _ := strconv.ParseUint(string(storageIDDecrypted), 10, 64)
	storageModel, notFound, err := c.service.GetDetail(ctx, storageID)
	if err != nil {
		helpers.NewResponse(ctx, http.StatusInternalServerError, gin.H{"message": "error get detail storage"})
		return
	} else if notFound || storageModel.Status != constant.StatusActive || !strings.HasPrefix(storageModel.Mime, "image/") {
		helpers.NewResponse(ctx, http.StatusNotFound, gin.H{"message": "file not found"})
		return
	}

	file, closeFile, err := OpenStoredFile(*storageModel)
	if err != nil {
		log.Printf("storages: open image %d failed, err := %s", storageID, err.Error())
		helpers.NewResponse(ctx, http.StatusNotFound, gin.H{"message": "file not found"})
		return
	}
	defer closeFile()

	// check the declared size before decoding: decoders allocate the full pixel buffer
	if err = storages.CheckImageDimensions(file); err != nil {
		helpers.NewResponse(ctx, http.StatusUnprocessableEntity, gin.H{"message": "image can not be resized"})
		return
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		helpers.NewResponse(ctx, http.StatusInternalServerError, gin.H{"message": "failed to read file"})
		return
	}

	img, format, err := image.Decode(file)
	if err != nil {
		helpers.NewResponse(ctx, http.StatusUnprocessableEntity, gin.H{"message": "image can not be resized"})
		return
	}

	var imageResult image.Image
	if methodType == "thumb" {
		imageResult = resize.Thumbnail(uint(width), uint(height), img, resize.NearestNeighbor)
	} else {
		imageResult = resize.Resize(uint(width), uint(height), img, resize.NearestNeighbor)
	}

	// encode in the decoded format, not the stored MIME: the bytes are what was actually read
	buf := new(bytes.Buffer)
	contentType := "image/" + format
	switch format {
	case "png":
		err = png.Encode(buf, imageResult)
	case "gif":
		err = gif.Encode(buf, imageResult, nil)
	default:
		contentType = "image/jpeg"
		err = jpeg.Encode(buf, imageResult, nil)
	}

	if err != nil {
		log.Printf("storages: encode image %d failed, err := %s", storageID, err.Error())
		helpers.NewResponse(ctx, http.StatusInternalServerError, gin.H{"message": "image failed to encode"})
		return
	}

	ctx.Header("Content-Type", contentType)
	ctx.Header("X-Content-Type-Options", "nosniff")
	ctx.Status(http.StatusOK)
	_, _ = io.Copy(ctx.Writer, buf)
}

func isInlineMime(mimeType string) bool {
	return strings.HasPrefix(mimeType, "image/") || strings.HasPrefix(mimeType, "video/") || strings.HasPrefix(mimeType, "audio/")
}

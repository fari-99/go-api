package invoices

import (
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/spf13/cast"

	"go-api/helpers"
	"go-api/helpers/pdfstore"
	"go-api/modules/middleware"
)

func errorResponse(ctx *gin.Context, err error) {
	var conflict StatusConflict
	var input InputError
	switch {
	case errors.Is(err, ErrNotFound):
		helpers.NewResponse(ctx, http.StatusNotFound, gin.H{"code": "not_found", "message": "File not found"})
	case errors.As(err, &conflict):
		helpers.NewResponse(ctx, http.StatusConflict, gin.H{"code": "status_conflict", "message": conflict.Message, "status": conflict.Status})
	case errors.As(err, &input):
		body := gin.H{"code": input.Code, "message": input.Message}
		for k, v := range input.Details {
			body[k] = v
		}
		status := http.StatusBadRequest
		if input.Code == "override_required" || input.Code == "amounts_missing" {
			status = http.StatusUnprocessableEntity
		}
		helpers.NewResponse(ctx, status, body)
	default:
		log.Printf("invoices: %v", err)
		helpers.NewResponse(ctx, http.StatusInternalServerError, gin.H{"code": "internal", "message": "Something went wrong"})
	}
}

func parseDate(v string) *time.Time {
	if v == "" {
		return nil
	}
	t, err := time.Parse("2006-01-02", v)
	if err != nil {
		return nil
	}
	return &t
}

func listFilter(ctx *gin.Context) ListFilter {
	return ListFilter{
		Status: ctx.Query("status"), From: parseDate(ctx.Query("from")), To: parseDate(ctx.Query("to")),
		Query: strings.TrimSpace(ctx.Query("q")), Page: cast.ToInt(ctx.Query("page")), PerPage: cast.ToInt(ctx.Query("per_page")),
	}
}

func readUpload(ctx *gin.Context) (*multipart.FileHeader, []byte, error) {
	header, err := ctx.FormFile("file")
	if err != nil {
		return nil, nil, InputError{Code: "file_required", Message: "Choose a PDF file to upload."}
	}
	if header.Size > maxUploadBytes() {
		return nil, nil, InputError{Code: "file_too_large", Message: fmt.Sprintf("The file is larger than %d MB.", maxUploadBytes()>>20)}
	}
	f, err := header.Open()
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxUploadBytes()+1))
	return header, data, err
}

func formBool(ctx *gin.Context, name string) bool {
	v := strings.ToLower(strings.TrimSpace(ctx.PostForm(name)))
	return v == "true" || v == "1" || v == "on" || v == "yes"
}

// --- portal --------------------------------------------------------------------

type portalController struct{ service *PortalService }

func (c portalController) List(ctx *gin.Context) {
	f := listFilter(ctx)
	items, total, err := c.service.List(ctx, middleware.AccountFromCtx(ctx), f)
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	f.normalize()
	helpers.NewResponse(ctx, http.StatusOK, gin.H{"items": items, "total": total, "page": f.Page, "per_page": f.PerPage})
}

func (c portalController) Upload(ctx *gin.Context) {
	header, data, err := readUpload(ctx)
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	idem := strings.TrimSpace(ctx.GetHeader("Idempotency-Key"))
	if len(idem) > 200 {
		idem = idem[:200]
	}
	account := middleware.AccountFromCtx(ctx)
	inv, created, err := c.service.Upload(ctx, account, header.Filename, data, formBool(ctx, "has_watermark"), idem)
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	status := http.StatusCreated
	if !created {
		status = http.StatusOK
	}
	helpers.NewResponse(ctx, status, gin.H{"id": inv.ID, "status": inv.Status})
}

func (c portalController) Detail(ctx *gin.Context) {
	d, err := c.service.Detail(ctx, middleware.AccountFromCtx(ctx), cast.ToUint64(ctx.Param("id")))
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	helpers.NewResponse(ctx, http.StatusOK, d)
}

func (c portalController) PDF(ctx *gin.Context) {
	doc, err := c.service.Document(ctx, middleware.AccountFromCtx(ctx), cast.ToUint64(ctx.Param("id")), cast.ToInt(ctx.Param("v")))
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	writePDF(ctx, c.service.Store, doc.StorageKey, doc.Filename)
}

func (c portalController) Resend(ctx *gin.Context) {
	var body struct {
		HasWatermark *bool `json:"has_watermark"`
	}
	_ = ctx.ShouldBindJSON(&body)
	inv, err := c.service.Resend(ctx, middleware.AccountFromCtx(ctx), cast.ToUint64(ctx.Param("id")), body.HasWatermark)
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	helpers.NewResponse(ctx, http.StatusOK, gin.H{"id": inv.ID, "status": inv.Status})
}

func (c portalController) Replace(ctx *gin.Context) {
	header, data, err := readUpload(ctx)
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	inv, err := c.service.Replace(ctx, middleware.AccountFromCtx(ctx), cast.ToUint64(ctx.Param("id")), header.Filename, data, formBool(ctx, "has_watermark"))
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	helpers.NewResponse(ctx, http.StatusOK, gin.H{"id": inv.ID, "status": inv.Status})
}

// writePDF streams a stored PDF inline; PDFs are only ever served through the
// permission-checked endpoints, never by the proxy (PRD §10.5).
func writePDF(ctx *gin.Context, store pdfstore.Store, key, filename string) {
	f, err := store.Open(key)
	if err != nil {
		log.Printf("invoices: cannot open %s: %v", key, err)
		helpers.NewResponse(ctx, http.StatusNotFound, gin.H{"code": "file_missing", "message": "The stored PDF could not be found"})
		return
	}
	defer f.Close()
	var modTime time.Time
	if st, err := f.Stat(); err == nil {
		modTime = st.ModTime()
	}
	ctx.Header("Content-Type", "application/pdf")
	ctx.Header("Content-Disposition", fmt.Sprintf("inline; filename*=UTF-8''%s", url.PathEscape(filename)))
	ctx.Header("Cache-Control", "private, no-store")
	ctx.Header("X-Content-Type-Options", "nosniff")
	http.ServeContent(ctx.Writer, ctx.Request, "", modTime, f)
}

// --- office --------------------------------------------------------------------

type officeController struct{ service *OfficeService }

func (c officeController) List(ctx *gin.Context) {
	f := OfficeFilter{ListFilter: listFilter(ctx), HospitalID: cast.ToUint64(ctx.Query("hospital_id")),
		Reason: ctx.Query("reason"), Sort: ctx.Query("sort")}
	items, total, err := c.service.List(ctx, f)
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	f.normalize()
	helpers.NewResponse(ctx, http.StatusOK, gin.H{"items": items, "total": total, "page": f.Page, "per_page": f.PerPage})
}

func (c officeController) Detail(ctx *gin.Context) {
	d, err := c.service.Detail(ctx, cast.ToUint64(ctx.Param("id")))
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	helpers.NewResponse(ctx, http.StatusOK, d)
}

func (c officeController) Candidates(ctx *gin.Context) {
	out, err := c.service.Candidates(ctx, cast.ToUint64(ctx.Param("id")))
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	helpers.NewResponse(ctx, http.StatusOK, out)
}

func (c officeController) PDF(ctx *gin.Context) {
	doc, err := c.service.Document(ctx, cast.ToUint64(ctx.Param("id")), cast.ToInt(ctx.Param("v")))
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	writePDF(ctx, c.service.Store, doc.StorageKey, doc.Filename)
}

func (c officeController) UpdateFields(ctx *gin.Context) {
	var body map[string]*string
	if err := ctx.ShouldBindJSON(&body); err != nil {
		errorResponse(ctx, InputError{Code: "invalid", Message: "send amounts as decimal strings, e.g. {\"total\": \"12500000.00\"}"})
		return
	}
	d, err := c.service.UpdateFields(ctx, middleware.AccountFromCtx(ctx), cast.ToUint64(ctx.Param("id")), body)
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	helpers.NewResponse(ctx, http.StatusOK, d)
}

func (c officeController) Confirm(ctx *gin.Context) {
	var body struct {
		OverrideNote string `json:"override_note"`
	}
	_ = ctx.ShouldBindJSON(&body)
	d, err := c.service.Confirm(ctx, middleware.AccountFromCtx(ctx), cast.ToUint64(ctx.Param("id")), body.OverrideNote)
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	helpers.NewResponse(ctx, http.StatusOK, d)
}

func (c officeController) Return(ctx *gin.Context) {
	var body struct {
		Category string `json:"category"`
		Message  string `json:"message"`
	}
	_ = ctx.ShouldBindJSON(&body)
	d, err := c.service.Return(ctx, middleware.AccountFromCtx(ctx), cast.ToUint64(ctx.Param("id")), body.Category, body.Message)
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	helpers.NewResponse(ctx, http.StatusOK, d)
}

func (c officeController) Reopen(ctx *gin.Context) {
	var body struct {
		Note string `json:"note"`
	}
	_ = ctx.ShouldBindJSON(&body)
	d, err := c.service.Reopen(ctx, middleware.AccountFromCtx(ctx), cast.ToUint64(ctx.Param("id")), body.Note)
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	helpers.NewResponse(ctx, http.StatusOK, d)
}

func (c officeController) Reprocess(ctx *gin.Context) {
	var body ReprocessInput
	if err := ctx.ShouldBindJSON(&body); err != nil {
		errorResponse(ctx, InputError{Code: "invalid", Message: err.Error()})
		return
	}
	results, err := c.service.Reprocess(ctx, middleware.AccountFromCtx(ctx), body)
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	helpers.NewResponse(ctx, http.StatusOK, gin.H{"results": results})
}

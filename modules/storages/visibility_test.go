package storages

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	paginator "github.com/dmitryburov/gorm-paginator"
	"github.com/gin-gonic/gin"

	"go-api/constant"
	"go-api/modules/models"
)

// memRepo is an in-memory Repository.
type memRepo struct {
	mu   sync.Mutex
	rows map[uint64]models.Storages
}

func (m *memRepo) GetDetail(_ *gin.Context, id uint64) (*models.Storages, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	row, ok := m.rows[id]
	if !ok {
		return nil, true, nil
	}
	return &row, false, nil
}

func (m *memRepo) Create(_ *gin.Context, rows []models.Storages) ([]models.Storages, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range rows {
		rows[i].ID = models.IDType(len(m.rows) + 1)
		m.rows[rows[i].ID.Uint64()] = rows[i]
	}
	return rows, nil
}

func (m *memRepo) GetList(_ *gin.Context, createdBy uint64, visibility string, _, _ int) ([]models.Storages, *paginator.Pagination, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []models.Storages
	for _, row := range m.rows {
		if row.CreatedBy.Uint64() == createdBy && (visibility == "" || row.Visibility == visibility) {
			out = append(out, row)
		}
	}
	return out, &paginator.Pagination{}, nil
}

func (m *memRepo) GetByShareToken(_ *gin.Context, token string) (*models.Storages, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, row := range m.rows {
		if row.ShareToken != nil && *row.ShareToken == token && row.Visibility == constant.VisibilityShared && row.Status == constant.StatusActive {
			return &row, false, nil
		}
	}
	return nil, true, nil
}

func (m *memRepo) UpdateShare(_ *gin.Context, id uint64, visibility string, token *string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	row := m.rows[id]
	row.Visibility, row.ShareToken = visibility, token
	m.rows[id] = row
	return nil
}

const (
	ownerID = 1
	otherID = 2
)

type visibilityFixture struct {
	repo   *memRepo
	router *gin.Engine
	user   uint64 // the logged-in user of the next request
	ids    map[string]uint64
}

// newVisibilityFixture stores one file per case, each on local disk, all owned by ownerID.
func newVisibilityFixture(t *testing.T) *visibilityFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)

	base := t.TempDir()
	t.Setenv("STORAGE_DRIVER", "local")
	t.Setenv("LOCAL_STORAGE_PATH", base)
	t.Setenv("KEY_RANDOM_IMAGE", "test-public-id-key")

	var img bytes.Buffer
	_ = png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 4, 4)))

	f := &visibilityFixture{repo: &memRepo{rows: map[uint64]models.Storages{}}, user: ownerID, ids: map[string]uint64{}}
	rows := []struct {
		name, fileType, visibility, mime string
		content                          []byte
		status                           int8
	}{
		{"document", "documents", constant.VisibilityPrivate, "application/pdf", []byte("%PDF-1.4"), constant.StatusActive},
		{"avatar", "avatars", constant.VisibilityInternal, "image/png", img.Bytes(), constant.StatusActive},
		{"product", "products", constant.VisibilityPublic, "image/png", img.Bytes(), constant.StatusActive},
		{"productPDF", "products", constant.VisibilityPublic, "application/pdf", []byte("%PDF-1.4"), constant.StatusActive},
		{"privateImage", "documents", constant.VisibilityPrivate, "image/png", img.Bytes(), constant.StatusActive},
		{"deletedProduct", "products", constant.VisibilityPublic, "image/png", img.Bytes(), constant.StatusDeleted},
		{"legacy", "docs", constant.VisibilityPrivate, "application/pdf", []byte("%PDF-1.4"), constant.StatusActive},
	}
	for i, row := range rows {
		filename := strconv.Itoa(i) + ".bin"
		dir := filepath.Join(base, row.fileType, "2026/12/18/")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, filename), row.content, 0o644); err != nil {
			t.Fatal(err)
		}

		id := uint64(i + 1)
		f.ids[row.name] = id
		f.repo.rows[id] = models.Storages{
			Base: models.Base{ID: models.IDType(id)}, Type: row.fileType, Path: "2026/12/18/", Filename: filename,
			Mime: row.mime, OriginalFilename: row.name, Status: row.status, CreatedBy: ownerID, Visibility: row.visibility,
		}
	}

	svc := service{repo: f.repo, userID: func(*gin.Context) (uint64, error) { return f.user, nil }}
	f.router = gin.New()
	NewRegistrator(f.router.Group(""), svc, func(*gin.Context) {}, nil)
	return f
}

func (f *visibilityFixture) do(method, target string, user uint64) *httptest.ResponseRecorder {
	f.user = user
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

func (f *visibilityFixture) path(name, suffix string) string {
	return "/storages/" + strconv.FormatUint(f.ids[name], 10) + suffix
}

func TestFileTypeRules(t *testing.T) {
	cases := []struct {
		fileType, mime string
		want           bool
	}{
		{"documents", "application/pdf", true},
		{"documents", "text/csv; charset=utf-8", true},
		{"documents", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", true},
		{"documents", "image/png", false},
		{"documents", "audio/mpeg", false},
		{"media", "video/mp4", true},
		{"media", "application/pdf", false},
		{"avatars", "image/jpeg", true},
		{"avatars", "application/pdf", false},
		{"logos", "image/webp", true},
		{"products", "video/mp4", false},
		{"attachments", "application/pdf", true},
		{"attachments", "audio/ogg", true},
		{"attachments", "text/html; charset=utf-8", false}, // still blocked globally
		{"logos", "image/svg+xml", false},
	}
	for _, c := range cases {
		rule, ok := LookupFileType(c.fileType)
		if !ok {
			t.Fatalf("missing rule %q", c.fileType)
		}
		if got := rule.Accepts(c.mime); got != c.want {
			t.Errorf("%s accepts %s = %v, want %v", c.fileType, c.mime, got, c.want)
		}
	}

	if _, ok := LookupFileType("docs"); ok {
		t.Error("unknown file type accepted")
	}

	want := map[string]string{
		"documents": constant.VisibilityPrivate, "attachments": constant.VisibilityPrivate, "media": constant.VisibilityPrivate,
		"avatars": constant.VisibilityInternal, "logos": constant.VisibilityPublic, "products": constant.VisibilityPublic,
	}
	for fileType, visibility := range want {
		if rule, _ := LookupFileType(fileType); rule.Visibility != visibility {
			t.Errorf("%s visibility = %s, want %s", fileType, rule.Visibility, visibility)
		}
	}
}

func TestDerivedVisibility(t *testing.T) {
	cases := map[string]string{
		constant.VisibilityPrivate: constant.VisibilityPrivate, constant.VisibilityShared: constant.VisibilityPrivate,
		constant.VisibilityInternal: constant.VisibilityInternal, constant.VisibilityPublic: constant.VisibilityPublic,
		"": constant.VisibilityPrivate,
	}
	for in, want := range cases {
		if got := DerivedVisibility(in); got != want {
			t.Errorf("DerivedVisibility(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPublicID(t *testing.T) {
	t.Setenv("KEY_RANDOM_IMAGE", "k1")
	id := SignPublicID(12345)
	if got, ok := ParsePublicID(id); !ok || got != 12345 {
		t.Fatalf("round trip = %d %v", got, ok)
	}

	forged := strconv.FormatUint(12346, 36) + id[strings.Index(id, "."):]
	for _, bad := range []string{"", "12345", "9ix", forged, id + "x", strings.Replace(id, ".", ".A", 1)} {
		if _, ok := ParsePublicID(bad); ok {
			t.Errorf("ParsePublicID(%q) accepted", bad)
		}
	}

	t.Setenv("KEY_RANDOM_IMAGE", "k2")
	if _, ok := ParsePublicID(id); ok {
		t.Error("id signed with another key accepted")
	}

	t.Setenv("KEY_RANDOM_IMAGE", "")
	if SignPublicID(1) != "" {
		t.Error("signed without a key")
	}
	if _, ok := ParsePublicID(id); ok {
		t.Error("parsed without a key")
	}
}

func TestDetailAndContentByVisibility(t *testing.T) {
	f := newVisibilityFixture(t)

	cases := []struct {
		name string
		user uint64
		want int
	}{
		{"document", ownerID, http.StatusOK},
		{"document", otherID, http.StatusNotFound},
		{"avatar", otherID, http.StatusOK},
		{"product", otherID, http.StatusOK},
		{"deletedProduct", ownerID, http.StatusNotFound},
		{"legacy", ownerID, http.StatusOK},
		{"legacy", otherID, http.StatusNotFound},
	}
	for _, c := range cases {
		for _, suffix := range []string{"", "/content"} {
			if code := f.do(http.MethodGet, f.path(c.name, suffix), c.user).Code; code != c.want {
				t.Errorf("%s%s as user %d = %d, want %d", c.name, suffix, c.user, code, c.want)
			}
		}
	}

	// public_id only on public records
	var body struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(f.do(http.MethodGet, f.path("product", ""), otherID).Body.Bytes(), &body)
	if body.Data["public_id"] != SignPublicID(f.ids["product"]) {
		t.Errorf("product detail = %s, want its public_id", f.do(http.MethodGet, f.path("product", ""), otherID).Body.String())
	}
	if rec := f.do(http.MethodGet, f.path("avatar", ""), otherID); strings.Contains(rec.Body.String(), "public_id") {
		t.Errorf("internal record carries public_id: %s", rec.Body.String())
	}
}

func TestPublicRoutes(t *testing.T) {
	f := newVisibilityFixture(t)
	public := func(name string) string { return SignPublicID(f.ids[name]) }

	rec := f.do(http.MethodGet, "/public/storages/"+public("product")+"/content", 0)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "public, max-age=86400" {
		t.Errorf("public content: %d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}

	// a valid signature does not open a record that is not public
	for _, target := range []string{
		"/public/storages/" + public("document") + "/content",
		"/public/storages/" + public("avatar") + "/content",
		"/public/storages/" + public("deletedProduct") + "/content",
		"/public/storages/" + strconv.FormatUint(f.ids["product"], 10) + "/content",
		"/storages/" + public("avatar") + "/resize/180x180",
		"/storages/" + public("privateImage") + "/resize/180x180",
		"/storages/" + public("productPDF") + "/resize/180x180",
		"/storages/garbage/resize/180x180",
	} {
		if code := f.do(http.MethodGet, target, 0).Code; code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", target, code)
		}
	}

	if rec := f.do(http.MethodGet, "/storages/"+public("product")+"/resize/180x180", 0); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" {
		t.Errorf("public resize = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

func TestShareFlow(t *testing.T) {
	f := newVisibilityFixture(t)

	if code := f.do(http.MethodPost, f.path("document", "/share"), otherID).Code; code != http.StatusNotFound {
		t.Errorf("share by another user = %d, want 404", code)
	}
	for _, name := range []string{"avatar", "product", "legacy"} {
		if rec := f.do(http.MethodPost, f.path(name, "/share"), ownerID); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "not_shareable") {
			t.Errorf("share %s = %d %s", name, rec.Code, rec.Body.String())
		}
	}

	rec := f.do(http.MethodPost, f.path("document", "/share"), ownerID)
	var body struct {
		Data struct {
			ShareToken string         `json:"share_token"`
			SharePath  string         `json:"share_path"`
			Storage    map[string]any `json:"storage"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK || len(body.Data.ShareToken) != shareTokenLen {
		t.Fatalf("share: %d %s", rec.Code, rec.Body.String())
	}
	if body.Data.Storage["visibility"] != constant.VisibilityShared {
		t.Errorf("visibility after share = %v", body.Data.Storage["visibility"])
	}
	token := body.Data.ShareToken

	// sharing again keeps the link
	again := f.do(http.MethodPost, f.path("document", "/share"), ownerID)
	if !strings.Contains(again.Body.String(), token) {
		t.Errorf("second share changed the token: %s", again.Body.String())
	}

	// the token never shows up outside the share response
	for _, target := range []string{f.path("document", ""), "/storages"} {
		if strings.Contains(f.do(http.MethodGet, target, ownerID).Body.String(), token) {
			t.Errorf("%s leaks the share token", target)
		}
	}

	if code := f.do(http.MethodGet, body.Data.SharePath, otherID).Code; code != http.StatusOK {
		t.Errorf("shared link as another user = %d, want 200", code)
	}
	// the numeric routes still don't open it for others
	if code := f.do(http.MethodGet, f.path("document", "/content"), otherID).Code; code != http.StatusNotFound {
		t.Errorf("shared record by id as another user = %d, want 404", code)
	}
	for _, bad := range []string{strings.Repeat("A", shareTokenLen), "short", token[:shareTokenLen-1] + "!"} {
		if code := f.do(http.MethodGet, "/shared/storages/"+bad+"/content", otherID).Code; code != http.StatusNotFound {
			t.Errorf("token %q = %d, want 404", bad, code)
		}
	}

	if code := f.do(http.MethodDelete, f.path("document", "/share"), otherID).Code; code != http.StatusNotFound {
		t.Errorf("unshare by another user = %d, want 404", code)
	}
	if rec := f.do(http.MethodDelete, f.path("document", "/share"), ownerID); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"visibility":"private"`) {
		t.Errorf("unshare: %d %s", rec.Code, rec.Body.String())
	}
	if code := f.do(http.MethodGet, body.Data.SharePath, otherID).Code; code != http.StatusNotFound {
		t.Errorf("revoked link = %d, want 404", code)
	}

	// a new share makes a new link
	rec = f.do(http.MethodPost, f.path("document", "/share"), ownerID)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), token) {
		t.Errorf("re-share reused the revoked token: %s", rec.Body.String())
	}
}

func TestSharedLinkNeedsLogin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	deny := func(ctx *gin.Context) { ctx.AbortWithStatus(http.StatusUnauthorized) }
	NewRegistrator(router.Group(""), &fakeService{}, deny, nil)

	for _, target := range []string{"/shared/storages/" + strings.Repeat("A", shareTokenLen) + "/content"} {
		if code := get(router, target, nil).Code; code != http.StatusUnauthorized {
			t.Errorf("%s without login = %d, want 401", target, code)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/storages/1/share", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("share without login = %d, want 401", rec.Code)
	}
}

func TestListVisibilityFilter(t *testing.T) {
	f := newVisibilityFixture(t)

	if code := f.do(http.MethodGet, "/storages?visibility=everyone", ownerID).Code; code != http.StatusBadRequest {
		t.Errorf("bad visibility = %d, want 400", code)
	}

	rec := f.do(http.MethodGet, "/storages?visibility=public", ownerID)
	var body struct {
		Data struct {
			Items []models.Storages `json:"items"`
		} `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if len(body.Data.Items) != 3 {
		t.Fatalf("public items = %d, want 3: %s", len(body.Data.Items), rec.Body.String())
	}
	for _, item := range body.Data.Items {
		if item.Visibility != constant.VisibilityPublic || item.PublicID == "" {
			t.Errorf("item %+v", item)
		}
	}
}

func TestCreateStorageDefaultsVisibilityFromType(t *testing.T) {
	repo := &memRepo{rows: map[uint64]models.Storages{}}
	svc := service{repo: repo, userID: func(*gin.Context) (uint64, error) { return ownerID, nil }}
	token := "leftover"

	cases := map[string]string{"products": constant.VisibilityPublic, "avatars": constant.VisibilityInternal, "documents": constant.VisibilityPrivate, "old": constant.VisibilityPrivate}
	for fileType, want := range cases {
		saved, err := svc.CreateStorage(nil, models.Storages{Type: fileType, Status: constant.StatusActive, ShareToken: &token})
		if err != nil {
			t.Fatal(err)
		}
		if saved.Visibility != want || saved.ShareToken != nil {
			t.Errorf("%s: visibility %q token %v, want %q and no token", fileType, saved.Visibility, saved.ShareToken, want)
		}
	}
}

package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/labstack/echo/v5"

	iauth "github.com/songtianlun/diarum/internal/auth"
	"github.com/songtianlun/diarum/internal/store"
)

// TestMediaLookupRoute 覆盖 GET /api/v1/media/lookup：存储图片、回收站中的
// 图片、外链图片与非法地址。
func TestMediaLookupRoute(t *testing.T) {
	s := newTestStore(t)
	user := newTestUser(t, s)
	other := newTestUser(t, s)
	e := echo.New()
	RegisterMediaRoutes(e, s, authMiddlewareFor(user), iauth.NewService(s))

	lookup := func(src string) (int, map[string]any) {
		t.Helper()
		path := "/api/v1/media/lookup?url=" + url.QueryEscape(src)
		rec := performRequest(t, e, http.MethodGet, path, nil, nil)
		if rec.Code != http.StatusOK {
			return rec.Code, nil
		}
		return rec.Code, decodeJSONBody(t, rec)
	}

	// 存储图片：一篇日记引用它。
	media, err := s.CreateMedia(user.ID, "photo.png", "Photo", "", nil)
	if err != nil {
		t.Fatalf("CreateMedia: %v", err)
	}
	storedSrc := "/api/v1/files/media/" + media.ID + "/photo.png"
	if _, _, err := s.UpsertDiary(user.ID, "2024-04-05", "![]("+storedSrc+")", nil, nil, nil, nil, nil, nil, nil, nil); err != nil {
		t.Fatalf("UpsertDiary: %v", err)
	}
	code, item := lookup(storedSrc)
	if code != http.StatusOK || item["kind"] != "media" || item["managed"] != true || item["id"] != media.ID {
		t.Fatalf("lookup stored = %d %+v", code, item)
	}
	expand, _ := item["expand"].(map[string]any)
	diaries, _ := expand["diary"].([]any)
	if len(diaries) != 1 {
		t.Fatalf("lookup stored linked diaries = %v", item["expand"])
	}

	// 别人的存储图片查不到。
	foreign, err := s.CreateMedia(other.ID, "other.png", "Other", "", nil)
	if err != nil {
		t.Fatalf("CreateMedia other: %v", err)
	}
	if code, _ := lookup("/api/v1/files/media/" + foreign.ID + "/other.png"); code != http.StatusNotFound {
		t.Fatalf("lookup another user's media = %d", code)
	}

	// 外链图片：日记引用它；地址取最早引用的日记日期。
	const externalSrc = "https://img.example.com/ext.png"
	if _, _, err := s.UpsertDiary(user.ID, "2024-04-06", "![]("+externalSrc+")", nil, nil, nil, nil, nil, nil, nil, nil); err != nil {
		t.Fatalf("UpsertDiary external: %v", err)
	}
	code, item = lookup(externalSrc)
	if code != http.StatusOK || item["kind"] != "external" || item["managed"] != false || item["url"] != externalSrc {
		t.Fatalf("lookup external = %d %+v", code, item)
	}
	if name, _ := item["name"].(string); name != "ext.png" {
		t.Fatalf("lookup external name = %v", item["name"])
	}
	if date, _ := item["date"].(string); len(date) < 10 || date[:10] != "2024-04-06" {
		t.Fatalf("lookup external date = %v", item["date"])
	}
	expand, _ = item["expand"].(map[string]any)
	diaries, _ = expand["diary"].([]any)
	if len(diaries) != 1 {
		t.Fatalf("lookup external linked diaries = %v", item["expand"])
	}

	// 还没保存的日记也能查外链图片，只是没有关联日记。
	code, item = lookup("https://img.example.com/unsaved.png")
	if code != http.StatusOK || item["managed"] != false || item["date"] != nil {
		t.Fatalf("lookup unsaved external = %d %+v", code, item)
	}
	if expand, _ = item["expand"].(map[string]any); expand != nil {
		t.Fatalf("lookup unsaved external expand = %v", expand)
	}

	// 空地址、data: 地址、非图片地址、不存在的存储地址都是 404。
	for _, src := range []string{
		"",
		"data:image/png;base64,AA",
		"blob:https://diarum.example/uuid",
		"https://example.com/page.html",
		"/api/v1/files/media/gone/gone.png",
	} {
		if code, _ := lookup(src); code != http.StatusNotFound {
			t.Fatalf("lookup %q = %d, want 404", src, code)
		}
	}

	// 移入回收站后查不到。
	if err := s.SoftDeleteMedia(media.ID, user.ID); err != nil {
		t.Fatalf("SoftDeleteMedia: %v", err)
	}
	if code, _ := lookup(storedSrc); code != http.StatusNotFound {
		t.Fatalf("lookup trashed = %d", code)
	}

	// 库关闭后是 500 而不是崩溃。
	s.DB.Close()
	for _, src := range []string{externalSrc, "https://img.example.com/unsaved.png"} {
		if code, _ := lookup(src); code != http.StatusInternalServerError {
			t.Fatalf("lookup %q on a closed store = %d", src, code)
		}
	}
}

// TestLookupGalleryItemShape 校验响应字段与图库详情面板依赖的 JSON 形状。
func TestLookupGalleryItemShape(t *testing.T) {
	s := newTestStore(t)
	user := newTestUser(t, s)

	media, err := s.CreateMedia(user.ID, "photo.png", "Photo", "alt", nil)
	if err != nil {
		t.Fatalf("CreateMedia: %v", err)
	}
	if _, _, err := s.UpsertDiary(user.ID, "2024-04-05", "![](/api/v1/files/media/"+media.ID+"/photo.png)", nil, nil, nil, nil, nil, nil, nil, nil); err != nil {
		t.Fatalf("UpsertDiary: %v", err)
	}
	item, err := s.LookupGalleryItem(user.ID, "/api/v1/files/media/"+media.ID+"/photo.png")
	if err != nil {
		t.Fatalf("LookupGalleryItem stored: %v", err)
	}
	raw, err := json.Marshal(item)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, key := range []string{"id", "file", "name", "kind", "managed", "created", "expand"} {
		if _, ok := payload[key]; !ok {
			t.Fatalf("stored lookup missing %q in %s", key, raw)
		}
	}
	if payload["kind"] != store.GalleryKindMedia {
		t.Fatalf("kind = %v", payload["kind"])
	}

	// 外链图片带 url 与外链名称，没有存储图片的字段要求。
	external, err := s.LookupGalleryItem(user.ID, "https://img.example.com/ext.png")
	if err != nil {
		t.Fatalf("LookupGalleryItem external: %v", err)
	}
	raw, err = json.Marshal(external)
	if err != nil {
		t.Fatalf("marshal external: %v", err)
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal external: %v", err)
	}
	for _, key := range []string{"kind", "managed", "url", "name"} {
		if _, ok := payload[key]; !ok {
			t.Fatalf("external lookup missing %q in %s", key, raw)
		}
	}
	if payload["kind"] != store.GalleryKindExternal || payload["managed"] != false {
		t.Fatalf("external kind/managed = %v/%v", payload["kind"], payload["managed"])
	}
}

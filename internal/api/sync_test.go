package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
)

func syncPost(t *testing.T, e *echo.Echo, path string, body any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	rec := performRequest(t, e, http.MethodPost, "/api/v1/sync/"+path, strings.NewReader(string(raw)), map[string]string{"Content-Type": "application/json"})
	return rec, decodeJSONBody(t, rec)
}

func TestSyncRoutes(t *testing.T) {
	s := newTestStore(t)
	user, other := newTestUser(t, s), newTestUser(t, s)
	e := echo.New()
	changes := 0
	RegisterSyncRoutes(e, s, authMiddlewareFor(user), func(string) { changes++ })
	if _, _, err := s.UpsertDiary(other.ID, "2026-01-01", "not yours", nil, nil, nil, nil, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}

	manifest := func(cursor string) map[string]any {
		return decodeJSONBody(t, performRequest(t, e, http.MethodGet, "/api/v1/sync/manifest?cursor="+cursor, nil, nil))
	}
	if got := manifest(""); len(got["entries"].([]any)) != 0 || got["unchanged"] != false {
		t.Fatalf("empty manifest = %#v", got)
	}

	// 创建，然后模拟"上次保存成功但响应丢失"的重复提交
	rec, body := syncPost(t, e, "push", map[string]any{
		"date": "2026-01-01", "base": "", "content": "a", "mood": 5,
		"mood_states": []string{"happy"}, "scenarios": []string{"travel"},
		"weather": "sunny", "city": "Shanghai", "temp_min": 1.5, "temp_max": 8.5,
		"tags": []string{"x", "y"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	entry := body["entry"].(map[string]any)
	v1 := entry["updated"].(string)
	if entry["content"] != "a" || entry["mood"].(float64) != 5 || entry["city"] != "Shanghai" {
		t.Fatalf("created entry = %#v", entry)
	}
	rec, body = syncPost(t, e, "push", map[string]any{
		"date": "2026-01-01", "base": "", "content": "a", "mood": 5,
		"mood_states": []string{"happy"}, "scenarios": []string{"travel"},
		"weather": "sunny", "city": "Shanghai", "temp_min": 1.5, "temp_max": 8.5,
		"tags": []string{"x", "y"},
	})
	if rec.Code != http.StatusOK || body["entry"].(map[string]any)["updated"] != v1 || changes != 1 {
		t.Fatalf("repeat = %d %#v changes=%d", rec.Code, body, changes)
	}

	first := manifest("")
	if len(first["entries"].([]any)) != 1 {
		t.Fatalf("manifest = %#v", first)
	}
	if again := manifest(first["cursor"].(string)); again["unchanged"] != true || again["entries"] != nil {
		t.Fatalf("unchanged manifest = %#v", again)
	}

	// base 过期被拒绝（返回当前条目，且不写入）
	for _, stale := range []map[string]any{
		{"date": "2026-01-01", "base": "", "content": "b"},
		{"date": "2026-01-01", "base": "2020-01-01 00:00:00.000Z", "deleted": true},
	} {
		rec, body = syncPost(t, e, "push", stale)
		if rec.Code != http.StatusConflict || body["entry"].(map[string]any)["content"] != "a" {
			t.Fatalf("stale push = %d %#v", rec.Code, body)
		}
	}
	// 编辑一篇服务器上不存在的日记：base 不匹配且无当前条目
	rec, body = syncPost(t, e, "push", map[string]any{"date": "2026-01-02", "base": v1, "content": "x"})
	if rec.Code != http.StatusConflict || body["entry"] != nil {
		t.Fatalf("push to missing = %d %#v", rec.Code, body)
	}

	rec, body = syncPost(t, e, "pull", map[string]any{"dates": []string{"2026-01-01", "2026-01-02"}})
	entries := body["entries"].([]any)
	if rec.Code != http.StatusOK || len(entries) != 1 || entries[0].(map[string]any)["mood"].(float64) != 5 {
		t.Fatalf("pull = %d %#v", rec.Code, body)
	}

	// 删除可重复，manifest 的 cursor 随之变化
	for range 2 {
		if rec, body = syncPost(t, e, "push", map[string]any{"date": "2026-01-01", "base": v1, "deleted": true}); rec.Code != http.StatusOK || body["entry"] != nil {
			t.Fatalf("delete = %d %#v", rec.Code, body)
		}
	}
	if changes != 2 {
		t.Fatalf("changes after delete = %d, want 2", changes)
	}
	if manifest(first["cursor"].(string))["unchanged"] != false {
		t.Fatal("cursor must change after a delete")
	}
	// 删除后若客户端仍用旧 base 提交，视为冲突（服务器上已不存在）
	rec, body = syncPost(t, e, "push", map[string]any{"date": "2026-01-01", "base": v1, "content": "late"})
	if rec.Code != http.StatusConflict || body["entry"] != nil {
		t.Fatalf("push after delete = %d %#v", rec.Code, body)
	}
	if diary, err := s.GetDiaryByDate(other.ID, "2026-01-01 00:00:00.000Z", "2026-01-01 23:59:59.999Z"); err != nil || diary.Content != "not yours" {
		t.Fatalf("other user's entry = %#v %v", diary, err)
	}
}

func TestSyncRoutesRejectBadInput(t *testing.T) {
	s := newTestStore(t)
	e := echo.New()
	RegisterSyncRoutes(e, s, authMiddlewareFor(newTestUser(t, s)), nil)

	if rec, _ := syncPost(t, e, "push", map[string]any{"date": "2026/01/01", "base": "", "content": "a"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad push date = %d", rec.Code)
	}
	if rec, _ := syncPost(t, e, "pull", map[string]any{"dates": []string{"2026-01-01", "nope"}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad pull date = %d", rec.Code)
	}
	dates := make([]string, maxSyncPull+1)
	for i := range dates {
		dates[i] = "2026-01-01"
	}
	if rec, _ := syncPost(t, e, "pull", map[string]any{"dates": dates}); rec.Code != http.StatusBadRequest {
		t.Fatalf("too many pull dates = %d", rec.Code)
	}
	rec := performRequest(t, e, http.MethodPost, "/api/v1/sync/push", strings.NewReader("{"), map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad json push = %d", rec.Code)
	}
}

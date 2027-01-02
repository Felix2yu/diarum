package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/labstack/echo/v5"

	iauth "github.com/songtianlun/diarum/internal/auth"
	"github.com/songtianlun/diarum/internal/imaging/exiftest"
	"github.com/songtianlun/diarum/internal/medialib"
	"github.com/songtianlun/diarum/internal/store"
)

func TestMediaMap(t *testing.T) {
	s := newTestStore(t)
	user := newTestUser(t, s)
	locator := medialib.NewLocator(s)
	e := echo.New()
	auth := authMiddlewareFor(user)
	RegisterMediaRoutes(e, s, auth, iauth.NewService(s))
	RegisterMediaMapRoutes(e, s, auth, locator)

	// 普通图片上传；上传钩子在后台读取位置。
	body, contentType := multipartRequestBody(t, "file", "photo.jpg", exiftest.JPEG(31.2304, 121.4737, "2024:05:01 10:20:30"), nil)
	rec := performRequest(t, e, http.MethodPost, "/api/v1/media", body, map[string]string{"Content-Type": contentType})
	if rec.Code != http.StatusOK {
		t.Fatalf("upload = %d %s", rec.Code, rec.Body.String())
	}
	var media store.Media
	if err := json.Unmarshal(rec.Body.Bytes(), &media); err != nil || media.ID == "" {
		t.Fatalf("upload body = %s %v", rec.Body.String(), err)
	}
	// 上传钩子是后台执行的，等它记录完位置。
	deadline := time.Now().Add(5 * time.Second)
	for {
		stats, err := s.LocationStats(user.ID)
		if err != nil {
			t.Fatalf("LocationStats: %v", err)
		}
		if stats.Located == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("location never recorded: %+v", stats)
		}
		time.Sleep(10 * time.Millisecond)
	}

	rec = performRequest(t, e, http.MethodGet, "/api/v1/media/map", nil, nil)
	var result struct {
		Points []store.MediaPoint
		Status mediaMapStatus
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("GET map = %d %s", rec.Code, rec.Body.String())
	}
	if len(result.Points) != 1 || result.Points[0].ID != media.ID || result.Points[0].Lat != 31.2304 || result.Points[0].Lng != 121.4737 {
		t.Fatalf("points = %+v", result.Points)
	}
	if result.Status.Total != 1 || result.Status.Located != 1 || result.Status.Running || !result.Status.AutoScan || !result.Status.Checkins {
		t.Fatalf("status = %+v", result.Status)
	}

	// 读不到的原件可以按请求立刻重试。
	if _, err := s.DB.Exec(`UPDATE media_locations SET status = 'failed', retry_at = '9999'`); err != nil {
		t.Fatal(err)
	}
	if rec = performRequest(t, e, http.MethodPost, "/api/v1/media/map/scan", nil, nil); rec.Code != http.StatusAccepted {
		t.Fatalf("POST scan = %d %s", rec.Code, rec.Body.String())
	}
	locator.Wait()
	rec = performRequest(t, e, http.MethodGet, "/api/v1/media/map/status", nil, nil)
	var status mediaMapStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil || status.Located != 1 || status.Failed != 0 {
		t.Fatalf("status = %s", rec.Body.String())
	}

	for _, key := range []string{store.SettingAutoLocate, store.SettingPhotoCheckins} {
		if err := s.SetSetting(user.ID, key, false, false); err != nil {
			t.Fatal(err)
		}
	}
	rec = performRequest(t, e, http.MethodGet, "/api/v1/media/map/status", nil, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil || status.AutoScan || status.Checkins {
		t.Fatalf("status with both settings off = %s", rec.Body.String())
	}

	s.DB.Close()
	for path, method := range map[string]string{"": http.MethodGet, "/status": http.MethodGet, "/scan": http.MethodPost} {
		if rec = performRequest(t, e, method, "/api/v1/media/map"+path, nil, nil); rec.Code != http.StatusInternalServerError {
			t.Errorf("%s %q on a closed store = %d", method, path, rec.Code)
		}
	}
}

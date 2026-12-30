package store

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/songtianlun/diarum/internal/imaging/exiftest"
)

// newStoredMedia 创建一条媒体记录并把原件写到本地存储（data 为 nil 时不写文件）。
func newStoredMedia(t *testing.T, s *Store, owner, file string, data []byte) *Media {
	t.Helper()
	media, err := s.CreateMedia(owner, file, file, "", nil)
	if err != nil {
		t.Fatalf("CreateMedia: %v", err)
	}
	if data != nil {
		if err := s.SaveUploadedFile(s.NewMediaFilePath(media.ID, file), bytes.NewReader(data)); err != nil {
			t.Fatalf("SaveUploadedFile: %v", err)
		}
	}
	return media
}

func locationStats(t *testing.T, s *Store, owner string) LocationStats {
	t.Helper()
	stats, err := s.LocationStats(owner)
	if err != nil {
		t.Fatalf("LocationStats: %v", err)
	}
	return stats
}

func dueIDs(t *testing.T, s *Store, owner string, at time.Time) []string {
	t.Helper()
	items, err := s.UnlocatedMedia(owner, at, 10)
	if err != nil {
		t.Fatalf("UnlocatedMedia: %v", err)
	}
	ids := []string{}
	for _, m := range items {
		ids = append(ids, m.ID)
	}
	return ids
}

func TestLocateMediaRecordsLocation(t *testing.T) {
	s := newTestStore(t)
	user := newTestUser(t, s)
	photo := newStoredMedia(t, s, user.ID, "photo.jpg", exiftest.JPEG(31.2304, 121.4737, "2024:05:01 10:20:30"))
	plain := newStoredMedia(t, s, user.ID, "plain.jpg", exiftest.PlainJPEG())
	// WebP 没有变体，但同样读取 EXIF。
	webp := newStoredMedia(t, s, user.ID, "photo.webp", exiftest.JPEG(-33.8568, 151.2153, ""))
	newStoredMedia(t, s, user.ID, "anim.gif", []byte("GIF89a"))
	missing := &Media{ID: "missing", File: "gone.webp", Owner: user.ID}
	// 上传钩子对每张新照片同步读取位置。
	for _, m := range []*Media{photo, plain, webp} {
		if err := s.LocateMedia(context.Background(), m); err != nil {
			t.Fatalf("LocateMedia(%s): %v", m.ID, err)
		}
	}
	if err := s.LocateMedia(context.Background(), missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}

	if stats := locationStats(t, s, user.ID); stats != (LocationStats{Total: 3, Located: 2, None: 1}) {
		t.Fatalf("stats = %+v", stats)
	}
	points, err := s.MediaPoints(user.ID)
	if err != nil || len(points) != 2 {
		t.Fatalf("points = %+v %v", points, err)
	}
	if ids := dueIDs(t, s, user.ID, time.Now().Add(time.Hour)); len(ids) != 0 {
		t.Fatalf("still due: %v", ids)
	}
}

func TestMediaPoints(t *testing.T) {
	s := newTestStore(t)
	user := newTestUser(t, s)
	var diaries []string
	for _, day := range []string{"2024-05-03", "2024-05-02"} {
		diary, _, err := s.UpsertDiary(user.ID, day, "<p>x</p>", nil, nil, nil, nil, nil, nil, nil, nil)
		if err != nil {
			t.Fatalf("UpsertDiary: %v", err)
		}
		diaries = append(diaries, diary.ID)
	}
	media, err := s.InsertImportedMedia(user.ID, "m1", "photo.jpg", "Photo", "", diaries)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveUploadedFile(s.NewMediaFilePath(media.ID, "photo.jpg"), bytes.NewReader(exiftest.JPEG(31.2304, 121.4737, "2024:05:01 10:20:30"))); err != nil {
		t.Fatal(err)
	}
	if err := s.LocateMedia(context.Background(), media); err != nil {
		t.Fatalf("LocateMedia: %v", err)
	}

	points, err := s.MediaPoints(user.ID)
	if err != nil || len(points) != 1 {
		t.Fatalf("points = %+v %v", points, err)
	}
	p := points[0]
	if p.ID != media.ID || p.Lat != 31.2304 || p.Lng != 121.4737 || p.Taken != "2024-05-01 10:20:30" {
		t.Fatalf("point = %+v", p)
	}
	// 时间线日期取最早的引用日记。
	if p.Date != "2024-05-02" {
		t.Fatalf("date = %q", p.Date)
	}
	if len(p.Diaries) != 2 || p.Diaries[0] != "2024-05-02" || p.Diaries[1] != "2024-05-03" {
		t.Fatalf("diaries = %v", p.Diaries)
	}
	locations, err := s.mediaLocations([]any{media.ID})
	if err != nil || len(locations) != 1 || *locations[media.ID] != (MediaLocation{Lat: 31.2304, Lng: 121.4737, Taken: "2024-05-01 10:20:30"}) {
		t.Fatalf("locations = %+v %v", locations, err)
	}
	if empty, err := s.mediaLocations(nil); err != nil || len(empty) != 0 {
		t.Fatalf("empty locations = %+v %v", empty, err)
	}

	// 没有位置的照片不上地图。
	newStoredMedia(t, s, user.ID, "plain.jpg", exiftest.PlainJPEG())
	if points, err = s.MediaPoints(user.ID); err != nil || len(points) != 1 {
		t.Fatalf("plain on the map: %+v %v", points, err)
	}
	// 其他用户看不到。
	if points, _ = s.MediaPoints("someone-else"); len(points) != 0 {
		t.Fatalf("leaked points: %+v", points)
	}
	// 回收站里的照片不上地图。
	if err := s.SoftDeleteMedia(media.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	if points, _ = s.MediaPoints(user.ID); len(points) != 0 {
		t.Fatalf("trashed photo on the map: %+v", points)
	}
	// 彻底删除时位置记录随之外键级联删除。
	if err := s.DeleteMedia(media.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM media_locations WHERE media = ?`, media.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("left = %d %v", left, err)
	}
}

func TestLocateFailureIsRetried(t *testing.T) {
	s := newTestStore(t)
	user := newTestUser(t, s)
	media, err := s.InsertImportedMedia(user.ID, "m1", "photo.jpg", "Photo", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if ids := dueIDs(t, s, user.ID, time.Now()); len(ids) != 0 {
		t.Fatalf("a photo still being uploaded is due: %v", ids)
	}
	later := time.Now().Add(5 * time.Minute)
	if ids := dueIDs(t, s, user.ID, later); len(ids) != 1 {
		t.Fatalf("due = %v", ids)
	}
	if err := s.LocateMedia(context.Background(), media); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}
	if stats := locationStats(t, s, user.ID); stats != (LocationStats{Total: 1, Failed: 1}) {
		t.Fatalf("stats = %+v", stats)
	}
	if ids := dueIDs(t, s, user.ID, later); len(ids) != 0 {
		t.Fatalf("due before the retry time: %v", ids)
	}
	if ids := dueIDs(t, s, user.ID, time.Now().Add(11*time.Minute)); len(ids) != 1 {
		t.Fatalf("not due after the retry time: %v", ids)
	}
	// Asking for a retry makes it due at once; the file is back by then.
	if err := s.RetryFailedLocations(user.ID); err != nil {
		t.Fatal(err)
	}
	if ids := dueIDs(t, s, user.ID, time.Now()); len(ids) != 1 {
		t.Fatalf("not due after asking: %v", ids)
	}
	if err := s.SaveUploadedFile(s.NewMediaFilePath("m1", "photo.jpg"), bytes.NewReader(exiftest.JPEG(1, 2, ""))); err != nil {
		t.Fatal(err)
	}
	if err := s.LocateMedia(context.Background(), media); err != nil {
		t.Fatal(err)
	}
	if stats := locationStats(t, s, user.ID); stats != (LocationStats{Total: 1, Located: 1}) {
		t.Fatalf("stats = %+v", stats)
	}

	for previous, want := range map[int]time.Duration{0: 10 * time.Minute, 1: 20 * time.Minute, 3: 80 * time.Minute, 50: 24 * time.Hour} {
		if got := locateRetryDelay(previous); got != want {
			t.Errorf("locateRetryDelay(%d) = %v", previous, got)
		}
	}
}

func TestLocateMediaGivesUpOnSilentStorage(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer server.Close()
	defer close(release)
	s := newTestStore(t)
	user := newTestUser(t, s)
	media, err := s.InsertImportedMedia(user.ID, "m1", "photo.jpg", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	// 本地没有原件时回落到旧版 S3；这里指向一个不应答的存储。
	s.LegacyS3 = &LegacyS3Config{Enabled: true, Bucket: "b", Region: "r", Endpoint: server.URL, AccessKey: "a", Secret: "s", ForcePathStyle: true}
	client, err := newS3Client(s.LegacyS3)
	if err != nil {
		t.Fatal(err)
	}
	s.legacyS3Client = client
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := s.LocateMedia(ctx, media); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if stats := locationStats(t, s, user.ID); stats.Failed != 1 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestMediaLocationDatabaseErrors(t *testing.T) {
	s := newTestStore(t)
	user := newTestUser(t, s)
	media := newStoredMedia(t, s, user.ID, "photo.jpg", exiftest.JPEG(1, 2, ""))
	s.DB.Close()
	if err := s.LocateMedia(context.Background(), media); !errors.Is(err, ErrLocateRecord) {
		t.Fatalf("err = %v", err)
	}
	if err := s.LocateMedia(context.Background(), &Media{ID: "none", File: "none.jpg"}); !errors.Is(err, ErrLocateRecord) {
		t.Fatalf("err = %v", err)
	}
	if _, err := s.MediaPoints(user.ID); err == nil {
		t.Fatal("MediaPoints should fail")
	}
	if _, err := s.mediaLocations([]any{media.ID}); err == nil {
		t.Fatal("mediaLocations should fail")
	}
	if _, err := s.LocationStats(user.ID); err == nil {
		t.Fatal("LocationStats should fail")
	}
	if err := s.RetryFailedLocations(user.ID); err == nil {
		t.Fatal("RetryFailedLocations should fail")
	}
}

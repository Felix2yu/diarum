package medialib

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/songtianlun/diarum/internal/imaging/exiftest"
	"github.com/songtianlun/diarum/internal/store"
)

// testEnv 是本包测试的最小环境：临时目录 store 加一个用户。
type testEnv struct {
	store *store.Store
	user  *store.User
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		_ = s.Close()
	})
	id, err := store.GenerateID()
	if err != nil {
		t.Fatalf("generate id: %v", err)
	}
	user, err := s.CreateUser("user_"+id, id+"@example.com", "hash")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	return &testEnv{store: s, user: user}
}

func newTestLocator(env *testEnv) *Locator {
	l := NewLocator(env.store)
	// Past the grace period of the photos the test adds.
	l.now = func() time.Time { return time.Now().Add(5 * time.Minute) }
	return l
}

func (env *testEnv) addPhoto(t *testing.T, id string, data []byte) {
	t.Helper()
	if _, err := env.store.InsertImportedMedia(env.user.ID, id, id+".jpg", id, "", nil); err != nil {
		t.Fatal(err)
	}
	if data == nil {
		return
	}
	if err := env.store.SaveUploadedFile(env.store.NewMediaFilePath(id, id+".jpg"), bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
}

func (env *testEnv) stats(t *testing.T) store.LocationStats {
	t.Helper()
	stats, err := env.store.LocationStats(env.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	return stats
}

func TestLocatorScansEverything(t *testing.T) {
	env := newTestEnv(t)
	for i := 0; i < locateBatch+5; i++ { // more than one batch
		env.addPhoto(t, fmt.Sprintf("p%03d", i), exiftest.JPEG(10, 20, ""))
	}
	env.addPhoto(t, "plain", exiftest.PlainJPEG())
	for i := 0; i < maxLocateFailures+1; i++ { // missing files do not end the run
		env.addPhoto(t, fmt.Sprintf("gone%d", i), nil)
	}
	l := newTestLocator(env)
	l.RunAll(context.Background())
	want := store.LocationStats{Total: locateBatch + 6 + maxLocateFailures + 1, Located: locateBatch + 5, None: 1, Failed: maxLocateFailures + 1}
	if got := env.stats(t); got != want {
		t.Fatalf("stats = %+v, want %+v", got, want)
	}
	if read, failed := l.RunUser(context.Background(), env.user.ID); read != 0 || failed != 0 {
		t.Fatalf("second run read %d, failed %d", read, failed)
	}
}

func TestLocatorAutoScanOff(t *testing.T) {
	env := newTestEnv(t)
	env.addPhoto(t, "p", exiftest.JPEG(10, 20, ""))
	if err := env.store.SetSetting(env.user.ID, store.SettingAutoLocate, false, false); err != nil {
		t.Fatal(err)
	}
	l := newTestLocator(env)
	l.RunAll(context.Background())
	if got := env.stats(t); got.Pending != 1 {
		t.Fatalf("scheduled run with the scan off: %+v", got)
	}
	// By hand it still works.
	if err := l.Request(context.Background(), env.user.ID); err != nil {
		t.Fatal(err)
	}
	l.Wait()
	if got := env.stats(t); got.Located != 1 {
		t.Fatalf("requested run with the scan off: %+v", got)
	}
}

func TestLocatorStopsWhenStorageIsDown(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer server.Close()
	env := newTestEnv(t)
	for i := 0; i < maxLocateFailures+3; i++ {
		env.addPhoto(t, fmt.Sprintf("p%d", i), nil)
	}
	// 本地没有原件时回落到用户配置的 S3；这里指向一个拒绝访问的存储。
	settings := map[string]any{
		"image_upload.s3.bucket":     "b",
		"image_upload.s3.region":     "r",
		"image_upload.s3.endpoint":   server.URL,
		"image_upload.s3.access_key": "a",
		"image_upload.s3.secret":     "s",
	}
	for key, value := range settings {
		if err := env.store.SetSetting(env.user.ID, key, value, false); err != nil {
			t.Fatal(err)
		}
	}
	newTestLocator(env).RunAll(context.Background())
	if got := env.stats(t); got.Failed != maxLocateFailures || got.Pending != 3 {
		t.Fatalf("stats = %+v", got)
	}
}

func TestLocatorStartAndRequest(t *testing.T) {
	env := newTestEnv(t)
	env.addPhoto(t, "a", exiftest.JPEG(1, 2, ""))
	l := newTestLocator(env)
	l.startDelay, l.interval = time.Millisecond, time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	l.Start(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for env.stats(t).Located != 1 {
		if time.Now().After(deadline) {
			t.Fatal("the scheduled run never happened")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	l.Wait()

	env.addPhoto(t, "b", nil)
	l.RunUser(context.Background(), env.user.ID)
	if got := env.stats(t); got.Failed != 1 {
		t.Fatalf("stats = %+v", got)
	}
	if err := env.store.SaveUploadedFile(env.store.NewMediaFilePath("b", "b.jpg"), bytes.NewReader(exiftest.JPEG(3, 4, ""))); err != nil {
		t.Fatal(err)
	}
	if err := l.Request(context.Background(), env.user.ID); err != nil {
		t.Fatal(err)
	}
	l.Wait()
	if got := env.stats(t); got.Located != 2 {
		t.Fatalf("stats = %+v", got)
	}

	// One run per user at a time.
	env.addPhoto(t, "c", exiftest.JPEG(5, 6, ""))
	l.running[env.user.ID] = true
	if err := l.Request(context.Background(), env.user.ID); err != nil {
		t.Fatal(err)
	}
	if read, _ := l.RunUser(context.Background(), env.user.ID); read != 0 || !l.Running(env.user.ID) {
		t.Fatalf("a second run started (read %d)", read)
	}
	delete(l.running, env.user.ID)

	// A stopped run leaves the rest for the next one.
	l.RunAll(ctx)
	if read, _ := l.RunUser(ctx, env.user.ID); read != 0 {
		t.Fatalf("read %d after the end", read)
	}

	env.store.DB.Close()
	l.RunAll(context.Background())
	l.RunUser(context.Background(), env.user.ID)
	if err := l.Request(context.Background(), env.user.ID); err == nil {
		t.Fatal("Request on a closed store should fail")
	}
}

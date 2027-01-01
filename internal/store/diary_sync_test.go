package store

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestListDiarySyncStates(t *testing.T) {
	s := newTestStore(t)
	user, other := newTestUser(t, s), newTestUser(t, s)
	if _, _, err := s.UpsertDiary(user.ID, "2026-01-01", "mine", nil, nil, nil, nil, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.UpsertDiary(other.ID, "2026-01-02", "not mine", nil, nil, nil, nil, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}

	states, err := s.ListDiarySyncStates(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 1 || states[0].Date != "2026-01-01" || states[0].ID == "" || states[0].Updated == "" {
		t.Fatalf("states = %+v", states)
	}
}

func TestSyncDiaryCreateRepeatUpdateConflict(t *testing.T) {
	s := newTestStore(t)
	user := newTestUser(t, s)

	payload := DiarySyncPayload{
		Content:    "hello",
		Mood:       3,
		MoodStates: []string{"calm"},
		Scenarios:  []string{"work"},
		Weather:    "sunny",
		City:       "Shanghai",
		TempMin:    1.5,
		TempMax:    9.5,
		Tags:       []string{"b", "a", " a "},
	}
	before, created, err := s.SyncDiary(user.ID, "2026-02-01", "", payload)
	if err != nil {
		t.Fatal(err)
	}
	if before != nil || created == nil {
		t.Fatalf("before=%v created=%v", before, created)
	}
	if created.Content != "hello" || created.Mood != 3 || created.City != "Shanghai" || created.TempMax != 9.5 {
		t.Fatalf("created = %+v", created)
	}
	if !slices.Equal(created.Tags, []string{"a", "b"}) {
		t.Fatalf("tags = %v", created.Tags)
	}

	// 重复提交相同内容（即便 base 过期）应成功且不写入
	before, repeated, err := s.SyncDiary(user.ID, "2026-02-01", "", payload)
	if err != nil || before != repeated || repeated.Updated != created.Updated {
		t.Fatalf("repeat err=%v before=%p repeated=%p updated=%s", err, before, repeated, repeated.Updated)
	}

	// base 不匹配时冲突，并返回当前条目
	_, conflictEntry, err := s.SyncDiary(user.ID, "2026-02-01", "2020-01-01 00:00:00.000Z", DiarySyncPayload{Content: "stale"})
	if !errors.Is(err, ErrDiarySyncConflict) || conflictEntry == nil || conflictEntry.Content != "hello" {
		t.Fatalf("conflict err=%v entry=%+v", err, conflictEntry)
	}

	// 以正确的 base 更新，内容与元数据都会落库
	time.Sleep(5 * time.Millisecond)
	next := payload
	next.Content = "updated"
	next.Mood = 5
	next.Tags = []string{"c"}
	base := created.Updated
	before, after, err := s.SyncDiary(user.ID, "2026-02-01", base, next)
	if err != nil {
		t.Fatal(err)
	}
	if before == nil || before.Updated != base || after == nil {
		t.Fatalf("before=%+v after=%+v", before, after)
	}
	if after.Content != "updated" || after.Mood != 5 || !slices.Equal(after.Tags, []string{"c"}) {
		t.Fatalf("after = %+v", after)
	}
	if after.Updated == base {
		t.Fatalf("updated should advance: %s", after.Updated)
	}

	// 旧 base 再次提交不同内容被拒绝
	stale := next
	stale.Content = "old-base-new-content"
	if _, _, err := s.SyncDiary(user.ID, "2026-02-01", base, stale); !errors.Is(err, ErrDiarySyncConflict) {
		t.Fatalf("stale update err = %v", err)
	}

	// 只有自己的数据可见/可改：其他用户同一天写入互不影响
	other := newTestUser(t, s)
	if _, _, err := s.SyncDiary(other.ID, "2026-02-01", "", payload); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetDiaryByDate(user.ID, "2026-02-01 00:00:00.000Z", "2026-02-01 23:59:59.999Z"); err != nil || got.Content != "updated" {
		t.Fatalf("user diary changed: %+v %v", got, err)
	}
}

func TestSyncDiarySyncsMediaLinks(t *testing.T) {
	s := newTestStore(t)
	user := newTestUser(t, s)
	media, err := s.CreateMedia(user.ID, "pic.png", "pic", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	content := "![pic](/api/v1/files/media/" + media.ID + "/pic.png)"
	_, diary, err := s.SyncDiary(user.ID, "2026-03-01", "", DiarySyncPayload{Content: content})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetMedia(media.ID, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got.Diary, diary.ID) {
		t.Fatalf("media diary links = %v, want %s", got.Diary, diary.ID)
	}

	// 清空正文后关联应被移除
	if _, _, err := s.SyncDiary(user.ID, "2026-03-01", diary.Updated, DiarySyncPayload{Content: "no image"}); err != nil {
		t.Fatal(err)
	}
	got, err = s.GetMedia(media.ID, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Diary) != 0 {
		t.Fatalf("media diary links after removal = %v", got.Diary)
	}
}

func TestSyncDeleteDiary(t *testing.T) {
	s := newTestStore(t)
	user, other := newTestUser(t, s), newTestUser(t, s)
	diary, _, err := s.UpsertDiary(user.ID, "2026-04-01", "keep", intPtr(4), nil, nil, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.UpsertDiary(other.ID, "2026-04-01", "other", nil, nil, nil, nil, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}

	// base 不匹配：冲突，不删除
	current, err := s.SyncDeleteDiary(user.ID, "2026-04-01", "bad-base")
	if !errors.Is(err, ErrDiarySyncConflict) || current == nil || current.Content != "keep" {
		t.Fatalf("conflict err=%v current=%+v", err, current)
	}
	if _, err := s.GetDiaryByDate(user.ID, "2026-04-01 00:00:00.000Z", "2026-04-01 23:59:59.999Z"); err != nil {
		t.Fatalf("diary should still exist: %v", err)
	}

	// 正确 base 删除成功；再次删除视为成功（nil, nil）
	deleted, err := s.SyncDeleteDiary(user.ID, "2026-04-01", diary.Updated)
	if err != nil || deleted == nil || deleted.ID != diary.ID {
		t.Fatalf("deleted=%+v err=%v", deleted, err)
	}
	if again, err := s.SyncDeleteDiary(user.ID, "2026-04-01", diary.Updated); err != nil || again != nil {
		t.Fatalf("repeat delete = %+v, %v", again, err)
	}
	// 其他用户的同一天日记不受影响
	if got, err := s.GetDiaryByDate(other.ID, "2026-04-01 00:00:00.000Z", "2026-04-01 23:59:59.999Z"); err != nil || got.Content != "other" {
		t.Fatalf("other user's diary = %+v %v", got, err)
	}
}

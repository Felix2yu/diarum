package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
)

// ErrDiarySyncConflict 表示同步客户端提交时基于的版本已经过期：
// 服务器上的日记在客户端上次拉取之后被修改过。
var ErrDiarySyncConflict = errors.New("diary changed since the given version")

// DiarySyncState 是一篇日记的版本标识（不含正文），用于同步客户端比对差异。
type DiarySyncState struct {
	ID      string `json:"id"`
	Date    string `json:"date"`
	Updated string `json:"updated"`
}

// DiarySyncPayload 是同步客户端推送的一篇日记的完整快照。
type DiarySyncPayload struct {
	Content    string   `json:"content"`
	Mood       int      `json:"mood"`
	MoodStates []string `json:"mood_states"`
	Scenarios  []string `json:"scenarios"`
	Weather    string   `json:"weather"`
	City       string   `json:"city"`
	TempMin    float64  `json:"temp_min"`
	TempMax    float64  `json:"temp_max"`
	Tags       []string `json:"tags"`
}

const diarySyncColumns = `content, content_updated, created, date, id, mood, mood_states, scenarios, owner, updated, weather, city, temp_min, temp_max, tags`

type rowQuerier interface {
	QueryRow(query string, args ...any) *sql.Row
}

func scanDiaryOnDate(q rowQuerier, owner, date string) (*Diary, error) {
	start, end := dayRange(date)
	diary, err := scanDiary(q.QueryRow(`SELECT `+diarySyncColumns+` FROM diaries WHERE date >= ? AND date <= ? AND owner = ? LIMIT 1`, start, end, owner))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return diary, err
}

// ListDiarySyncStates 返回用户全部日记的版本列表（按日期倒序）。
// 列表里没有的日期表示该日记已被删除。
func (s *Store) ListDiarySyncStates(owner string) ([]DiarySyncState, error) {
	rows, err := s.DB.Query(`SELECT id, date, updated FROM diaries WHERE owner = ? ORDER BY date DESC`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	states := make([]DiarySyncState, 0)
	for rows.Next() {
		var state DiarySyncState
		if err := rows.Scan(&state.ID, &state.Date, &state.Updated); err != nil {
			return nil, err
		}
		state.Date = DateOnly(state.Date)
		states = append(states, state)
	}
	return states, rows.Err()
}

func checkDiarySyncBase(current *Diary, base string) error {
	version := ""
	if current != nil {
		version = current.Updated
	}
	if version != base {
		return ErrDiarySyncConflict
	}
	return nil
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func normalizedSyncPayload(payload DiarySyncPayload) DiarySyncPayload {
	payload.MoodStates = nonNilStrings(payload.MoodStates)
	payload.Scenarios = nonNilStrings(payload.Scenarios)
	payload.Tags = normalizeTags(payload.Tags)
	return payload
}

func diaryMatchesSyncPayload(d *Diary, payload DiarySyncPayload) bool {
	return d.Content == payload.Content &&
		d.Mood == payload.Mood &&
		slices.Equal(nonNilStrings(d.MoodStates), payload.MoodStates) &&
		slices.Equal(nonNilStrings(d.Scenarios), payload.Scenarios) &&
		d.Weather == payload.Weather &&
		d.City == payload.City &&
		d.TempMin == payload.TempMin &&
		d.TempMax == payload.TempMax &&
		slices.Equal(normalizeTags(d.Tags), payload.Tags)
}

// SyncDiary 仅当日记当前版本仍为 base（客户端上次看到的 updated；空串表示客户端认为不存在）时保存。
// 版本不一致时不写入，返回 ErrDiarySyncConflict 与当前条目（已删除则为 nil）。
//
// 提交的状态与当前状态完全一致时视为成功（无论 base 是否过期），且不写入：
// 客户端上次保存成功但响应丢失时可以直接重试。
func (s *Store) SyncDiary(owner, date, base string, payload DiarySyncPayload) (before, after *Diary, err error) {
	payload = normalizedSyncPayload(payload)
	err = s.Transaction(context.Background(), func(tx *sql.Tx) error {
		current, err := scanDiaryOnDate(tx, owner, date)
		if err != nil {
			return err
		}
		if current != nil && diaryMatchesSyncPayload(current, payload) {
			before, after = current, current
			return nil
		}
		if err := checkDiarySyncBase(current, base); err != nil {
			before = current
			return err
		}
		now := nowString()
		if current == nil {
			id, err := GenerateID()
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO diaries(content, content_updated, created, date, id, mood, mood_states, scenarios, owner, updated, weather, city, temp_min, temp_max, tags) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				payload.Content, now, now, date+" 00:00:00.000Z", id, payload.Mood, encodeJSON(payload.MoodStates), encodeJSON(payload.Scenarios), owner, now, payload.Weather, payload.City, payload.TempMin, payload.TempMax, encodeJSON(payload.Tags)); err != nil {
				return err
			}
			if err := syncDiaryImagesTx(tx, owner, id, payload.Content); err != nil {
				return err
			}
			after, err = scanDiaryOnDate(tx, owner, date)
			return err
		}

		contentUpdated := current.ContentUpdated
		if payload.Content != current.Content {
			contentUpdated = now
		}
		if _, err := tx.Exec(`UPDATE diaries SET content = ?, content_updated = ?, mood = ?, mood_states = ?, scenarios = ?, weather = ?, city = ?, temp_min = ?, temp_max = ?, tags = ?, updated = ? WHERE id = ? AND owner = ?`,
			payload.Content, contentUpdated, payload.Mood, encodeJSON(payload.MoodStates), encodeJSON(payload.Scenarios), payload.Weather, payload.City, payload.TempMin, payload.TempMax, encodeJSON(payload.Tags), now, current.ID, owner); err != nil {
			return err
		}
		if payload.Content != current.Content {
			if err := syncDiaryImagesTx(tx, owner, current.ID, payload.Content); err != nil {
				return err
			}
		}
		before = current
		after, err = scanDiaryOnDate(tx, owner, date)
		return err
	})
	if err != nil {
		if errors.Is(err, ErrDiarySyncConflict) {
			return before, before, err
		}
		return nil, nil, err
	}
	return before, after, nil
}

// SyncDeleteDiary 仅当日记当前版本仍为 base 时删除。
// 已经不存在的条目视为已删除；版本不一致时返回 ErrDiarySyncConflict 与当前条目。
func (s *Store) SyncDeleteDiary(owner, date, base string) (*Diary, error) {
	var current *Diary
	err := s.Transaction(context.Background(), func(tx *sql.Tx) error {
		var err error
		current, err = scanDiaryOnDate(tx, owner, date)
		if err != nil || current == nil {
			return err
		}
		if err := checkDiarySyncBase(current, base); err != nil {
			return err
		}
		_, err = tx.Exec(`DELETE FROM diaries WHERE id = ? AND owner = ?`, current.ID, owner)
		return err
	})
	if err != nil {
		if errors.Is(err, ErrDiarySyncConflict) {
			return current, err
		}
		return nil, err
	}
	return current, nil
}

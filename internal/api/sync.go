package api

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/songtianlun/diarum/internal/auth"
	"github.com/songtianlun/diarum/internal/store"
)

const (
	syncDateLayout = "2006-01-02"
	// maxSyncPull 限制单次 pull 可请求的日期数。
	maxSyncPull = 100
)

// RegisterSyncRoutes 注册面向"本地保留完整副本"客户端（如原生 App）的同步端点：
// 比对版本清单（manifest）、按日期拉取（pull）、推回修改（push，带乐观并发）。
//
// 拉取只把日记复制到设备，不算查看单篇日记，因此不做浏览统计。
func RegisterSyncRoutes(e *echo.Echo, s *store.Store, authMiddleware echo.MiddlewareFunc, onDiaryChanged func(string)) {
	group := e.Group("/api/v1/sync", authMiddleware)

	// 所有日记的版本清单。cursor 代表整份清单，客户端回传相同 cursor 时不下发 entries。
	group.GET("/manifest", func(c *echo.Context) error {
		user := auth.CurrentUser(c)
		states, err := s.ListDiarySyncStates(user.ID)
		if err != nil {
			return serverError("Failed to list diaries", err)
		}
		hash := sha256.New()
		for _, state := range states {
			hash.Write([]byte(state.ID + "|" + state.Date + "|" + state.Updated + "\n"))
		}
		cursor := hex.EncodeToString(hash.Sum(nil)[:16])
		c.Response().Header().Set("Cache-Control", "no-store")
		if c.QueryParam("cursor") == cursor {
			return c.JSON(http.StatusOK, map[string]any{"cursor": cursor, "unchanged": true})
		}
		return c.JSON(http.StatusOK, map[string]any{"cursor": cursor, "unchanged": false, "entries": states})
	})

	// 按日期批量拉取日记（最多 maxSyncPull 个日期；没有日记的日期直接跳过）。
	group.POST("/pull", func(c *echo.Context) error {
		user := auth.CurrentUser(c)
		var body struct {
			Dates []string `json:"dates"`
		}
		if err := c.Bind(&body); err != nil {
			return badRequest("Invalid request body", err)
		}
		if len(body.Dates) > maxSyncPull {
			return badRequest("Too many dates in one request", nil)
		}
		entries := make([]map[string]any, 0, len(body.Dates))
		for _, date := range body.Dates {
			if _, err := time.Parse(syncDateLayout, date); err != nil {
				return badRequest("Invalid date format, expected YYYY-MM-DD", err)
			}
			start, end := date+" 00:00:00.000Z", date+" 23:59:59.999Z"
			diary, err := s.GetDiaryByDate(user.ID, start, end)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return serverError("Failed to read diary", err)
			}
			entries = append(entries, diaryResponse(diary, date, true))
		}
		return c.JSON(http.StatusOK, map[string]any{"entries": entries})
	})

	// 推送一篇日记（或删除它）：
	//   - base 为客户端上次看到的 updated；与服务器当前版本不一致时返回 409 与当前条目（已删除为 null）；
	//   - 与当前状态完全相同的重复提交直接成功，客户端响应丢失后可安全重试。
	group.POST("/push", func(c *echo.Context) error {
		user := auth.CurrentUser(c)
		var body struct {
			Date       string   `json:"date"`
			Base       string   `json:"base"`
			Deleted    bool     `json:"deleted"`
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
		if err := c.Bind(&body); err != nil {
			return badRequest("Invalid request body", err)
		}
		if _, err := time.Parse(syncDateLayout, body.Date); err != nil {
			return badRequest("Invalid date format, expected YYYY-MM-DD", err)
		}

		conflict := func(current *store.Diary) error {
			var entry any
			if current != nil {
				entry = diaryResponse(current, body.Date, true)
			}
			return c.JSON(http.StatusConflict, map[string]any{"message": "The entry changed on the server", "entry": entry})
		}

		if body.Deleted {
			deleted, err := s.SyncDeleteDiary(user.ID, body.Date, body.Base)
			if errors.Is(err, store.ErrDiarySyncConflict) {
				return conflict(deleted)
			}
			if err != nil {
				return serverError("Failed to delete diary", err)
			}
			if deleted != nil && onDiaryChanged != nil {
				onDiaryChanged(user.ID)
			}
			return c.JSON(http.StatusOK, map[string]any{"entry": nil})
		}

		payload := store.DiarySyncPayload{
			Content:    body.Content,
			Mood:       body.Mood,
			MoodStates: body.MoodStates,
			Scenarios:  body.Scenarios,
			Weather:    body.Weather,
			City:       body.City,
			TempMin:    body.TempMin,
			TempMax:    body.TempMax,
			Tags:       body.Tags,
		}
		before, diary, err := s.SyncDiary(user.ID, body.Date, body.Base, payload)
		if errors.Is(err, store.ErrDiarySyncConflict) {
			return conflict(diary)
		}
		if err != nil {
			return serverError("Failed to save diary", err)
		}
		if onDiaryChanged != nil && before != diary {
			onDiaryChanged(user.ID)
		}
		return c.JSON(http.StatusOK, map[string]any{"entry": diaryResponse(diary, body.Date, true)})
	})
}

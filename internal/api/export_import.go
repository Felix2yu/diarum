package api

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/songtianlun/diarum/internal/auth"
	"github.com/songtianlun/diarum/internal/config"
	"github.com/songtianlun/diarum/internal/embedding"
	"github.com/songtianlun/diarum/internal/logger"
	"github.com/songtianlun/diarum/internal/store"
)

const maxImportSize = 200 << 20
const maxSingleFileSize = 100 << 20

type ExportRequest struct {
	DateRange            string `json:"date_range"`
	StartDate            string `json:"start_date,omitempty"`
	EndDate              string `json:"end_date,omitempty"`
	IncludeDiaries       bool   `json:"include_diaries"`
	IncludeMedia         bool   `json:"include_media"`
	IncludeConversations bool   `json:"include_conversations"`
	IncludeAnalysis      bool   `json:"include_analysis"`
}

type exportData struct {
	Version       int                  `json:"version"`
	ExportedAt    string               `json:"exported_at"`
	Diaries       []exportDiary        `json:"diaries"`
	Media         []exportMedia        `json:"media"`
	Conversations []exportConversation `json:"conversations"`
	Analyses      []exportAnalysis     `json:"analyses,omitempty"`
}

type exportAnalysis struct {
	ID         string `json:"id"`
	Period     string `json:"period"`
	PeriodKey  string `json:"period_key,omitempty"`
	StartDate  string `json:"start_date"`
	EndDate    string `json:"end_date"`
	DiaryCount int    `json:"diary_count"`
	Summary    string `json:"summary"`
	Keywords   string `json:"keywords,omitempty"`
	Created    string `json:"created"`
}

type exportDiary struct {
	ID         string   `json:"id"`
	Date       string   `json:"date"`
	Content    string   `json:"content"`
	Mood       int      `json:"mood,omitempty"`
	MoodStates []string `json:"mood_states,omitempty"`
	Scenarios  []string `json:"scenarios,omitempty"`
	Weather    string   `json:"weather,omitempty"`
	City       string   `json:"city,omitempty"`
	TempMin    float64  `json:"temp_min,omitempty"`
	TempMax    float64  `json:"temp_max,omitempty"`
	Tags       []string `json:"tags,omitempty"`
}

type exportMedia struct {
	ID    string   `json:"id"`
	File  string   `json:"file"`
	Name  string   `json:"name,omitempty"`
	Alt   string   `json:"alt,omitempty"`
	Diary []string `json:"diary,omitempty"`
	Owner string   `json:"-"`
}

type exportConversation struct {
	ID       string          `json:"id"`
	Title    string          `json:"title"`
	Messages []exportMessage `json:"messages"`
}

type exportMessage struct {
	ID                string   `json:"id"`
	Role              string   `json:"role"`
	Content           string   `json:"content"`
	ReferencedDiaries []string `json:"referenced_diaries,omitempty"`
}

type exportStats struct {
	DateRangeType string             `json:"date_range_type"`
	StartDate     string             `json:"start_date"`
	EndDate       string             `json:"end_date"`
	Diaries       exportCountDetail  `json:"diaries"`
	Media         exportCountDetail  `json:"media"`
	Conversations exportCountDetail  `json:"conversations"`
	Messages      int                `json:"messages"`
	FailedItems   []exportFailedItem `json:"failed_items,omitempty"`
}

type exportCountDetail struct {
	TotalInSystem  int `json:"total_in_system"`
	ShouldExport   int `json:"should_export"`
	ActualExported int `json:"actual_exported"`
}

type exportFailedItem struct {
	Type   string `json:"type"`
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

type importStats struct {
	Diaries       importCounters      `json:"diaries"`
	DiaryDetails  []importDiaryDetail `json:"diary_details,omitempty"`
	Media         importCounters      `json:"media"`
	Conversations importCounters      `json:"conversations"`
	Analyses      importCounters      `json:"analyses"`
}

type importCounters struct {
	Total    int `json:"total"`
	Imported int `json:"imported"`
	Skipped  int `json:"skipped"`
	Failed   int `json:"failed"`
	Conflict int `json:"conflict"`
}

type importDiaryDetail struct {
	Date       string `json:"date"`
	Status     string `json:"status"`
	Reason     string `json:"reason,omitempty"`
	NewContent string `json:"new_content,omitempty"`
	NewMood    int    `json:"new_mood,omitempty"`
	NewWeather string `json:"new_weather,omitempty"`
	OldID      string `json:"old_id,omitempty"`
	OldContent string `json:"old_content,omitempty"`
	OldMood    int    `json:"old_mood,omitempty"`
	OldWeather string `json:"old_weather,omitempty"`
}

type resolveConflictRequest struct {
	Date    string `json:"date"`
	Action  string `json:"action"`
	Content string `json:"content,omitempty"`
	Mood    int    `json:"mood,omitempty"`
	Weather string `json:"weather,omitempty"`
}

type batchResolveItem struct {
	Date    string `json:"date"`
	Content string `json:"content,omitempty"`
	Mood    int    `json:"mood,omitempty"`
	Weather string `json:"weather,omitempty"`
}

type batchResolveRequest struct {
	Items  []batchResolveItem `json:"items"`
	Action string             `json:"action"`
}

func RegisterExportImportRoutes(e *echo.Echo, s *store.Store, authMiddleware echo.MiddlewareFunc, embeddingService *embedding.EmbeddingService) {
	group := e.Group("/api/v1", authMiddleware)
	group.POST("/export", func(c *echo.Context) error { return handleExport(c, s) })
	group.POST("/import", func(c *echo.Context) error { return handleImport(c, s, embeddingService) })
	group.POST("/import/resolve", func(c *echo.Context) error { return handleResolveConflict(c, s, embeddingService) })
	group.POST("/import/resolve-batch", func(c *echo.Context) error { return handleBatchResolveConflict(c, s, embeddingService) })
}

func handleExport(c *echo.Context, s *store.Store) error {
	userID := auth.CurrentUser(c).ID
	var req ExportRequest
	if err := c.Bind(&req); err != nil {
		req = ExportRequest{DateRange: "3m", IncludeDiaries: true, IncludeMedia: true, IncludeConversations: true}
	}
	if req.DateRange == "" {
		req.DateRange = "3m"
	}
	// 先流式写临时文件：统计信息要写进响应头，而整包 ZIP 留在内存会随数据量爆炸。
	tmp, err := os.CreateTemp("", "diarum-export-*.zip")
	if err != nil {
		return serverError("Failed to export", err)
	}
	defer func() {
		tmp.Close()
		os.Remove(tmp.Name())
	}()
	stats, err := WriteExportZip(s, userID, req, tmp)
	if err != nil {
		if isValidation(err) {
			return badRequest(err.Error(), nil)
		}
		return serverError("Failed to export", err)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return serverError("Failed to export", err)
	}
	statsJSON, _ := json.Marshal(stats)
	c.Response().Header().Set("Content-Type", "application/zip")
	c.Response().Header().Set("Content-Disposition", "attachment; filename=diarum_export.zip")
	c.Response().Header().Set("X-Export-Stats", string(statsJSON))
	c.Response().Header().Set("Access-Control-Expose-Headers", "X-Export-Stats")
	c.Response().WriteHeader(http.StatusOK)
	_, err = io.Copy(c.Response(), tmp)
	return err
}

// BuildExportZip 把导出包整份放进内存返回，供后台备份调度器与测试使用；
// HTTP 下载走 WriteExportZip 流式写盘/写响应。
func BuildExportZip(s *store.Store, userID string, req ExportRequest) (*bytes.Buffer, exportStats, error) {
	var buf bytes.Buffer
	stats, err := WriteExportZip(s, userID, req, &buf)
	return &buf, stats, err
}

// WriteExportZip 把用户的日记、媒体与对话打包成 ZIP 流式写入 w：
// 清单直接编码进 zip 条目，媒体文件边读边写，不再整份读入内存。
func WriteExportZip(s *store.Store, userID string, req ExportRequest, out io.Writer) (exportStats, error) {
	startDate, endDate, err := calculateDateRange(req)
	if err != nil {
		return exportStats{}, err
	}
	stats := exportStats{DateRangeType: req.DateRange, StartDate: startDate.Format(time.DateOnly), EndDate: endDate.Format(time.DateOnly), FailedItems: make([]exportFailedItem, 0)}

	// 日期条件下推到 SQL：只加载本次要导出的日记，避免全库载入后再在 Go 里过滤。
	startStr, endStr := startDate.Format(time.DateOnly), endDate.Format(time.DateOnly)
	allDiaries, _ := s.ListDiaries(userID, startStr, endStr, "-date", 0)
	allMedia, mediaTotal, _ := s.ListMedia(userID, 1, 1000000)
	allConversations, _ := s.ListConversations(userID, 1000000)
	stats.Diaries.TotalInSystem = s.CountDiaries(userID)
	stats.Media.TotalInSystem = mediaTotal
	stats.Conversations.TotalInSystem = len(allConversations)

	exportDiaries := make([]exportDiary, 0)
	if req.IncludeDiaries {
		for _, d := range allDiaries {
			date := store.DateOnly(d.Date)
			if isDateInRange(date, startDate, endDate) {
				exportDiaries = append(exportDiaries, exportDiary{ID: d.ID, Date: date, Content: d.Content, Mood: d.Mood, MoodStates: d.MoodStates, Scenarios: d.Scenarios, Weather: d.Weather, City: d.City, TempMin: d.TempMin, TempMax: d.TempMax, Tags: d.Tags})
			}
		}
	}
	stats.Diaries.ShouldExport = len(exportDiaries)
	stats.Diaries.ActualExported = len(exportDiaries)

	exportMediaList := make([]exportMedia, 0)
	if req.IncludeMedia {
		for _, m := range allMedia {
			if isDateInRange(store.DateOnly(m.Created), startDate, endDate) {
				exportMediaList = append(exportMediaList, exportMedia{ID: m.ID, File: m.File, Name: m.Name, Alt: m.Alt, Diary: m.Diary, Owner: m.Owner})
			}
		}
	}
	stats.Media.ShouldExport = len(exportMediaList)

	exportConvs := make([]exportConversation, 0)
	if req.IncludeConversations {
		for _, conv := range allConversations {
			if !isDateInRange(store.DateOnly(conv.Updated), startDate, endDate) {
				continue
			}
			messages, err := s.ListMessages(conv.ID, 0)
			if err != nil {
				stats.FailedItems = append(stats.FailedItems, exportFailedItem{Type: "conversation", ID: conv.ID, Reason: err.Error()})
				continue
			}
			msgs := make([]exportMessage, 0, len(messages))
			for _, msg := range messages {
				msgs = append(msgs, exportMessage{ID: msg.ID, Role: msg.Role, Content: msg.Content, ReferencedDiaries: msg.ReferencedDiaries})
			}
			stats.Messages += len(msgs)
			exportConvs = append(exportConvs, exportConversation{ID: conv.ID, Title: conv.Title, Messages: msgs})
		}
	}
	stats.Conversations.ShouldExport = len(exportConvs)
	stats.Conversations.ActualExported = len(exportConvs)

	exportAnalyses := make([]exportAnalysis, 0)
	if req.IncludeAnalysis {
		analyses, _ := s.ListSavedAnalyses(userID, "all", 1000)
		for _, a := range analyses {
			if isDateInRange(a.StartDate, startDate, endDate) || isDateInRange(a.EndDate, startDate, endDate) {
				exportAnalyses = append(exportAnalyses, exportAnalysis{
					ID: a.ID, Period: a.Period, PeriodKey: a.PeriodKey, StartDate: a.StartDate, EndDate: a.EndDate,
					DiaryCount: a.DiaryCount, Summary: a.Summary, Keywords: a.Keywords, Created: a.Created,
				})
			}
		}
	}

	zipWriter := zip.NewWriter(out)
	if w, err := zipWriter.Create("diarum_export.json"); err == nil {
		// 直接编码进 zip 条目，避免先 MarshalIndent 出一整份 string/[]byte。
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(exportData{Version: 1, ExportedAt: time.Now().UTC().Format(time.RFC3339), Diaries: exportDiaries, Media: exportMediaList, Conversations: exportConvs, Analyses: exportAnalyses})
	}
	for _, d := range exportDiaries {
		filename := d.Date + ".md"
		if w, err := zipWriter.Create("markdown/" + filename); err == nil {
			_, _ = io.WriteString(w, generateMarkdown(d))
		}
	}
	for _, a := range exportAnalyses {
		// 周/月/年报告用周期键命名（如 2026-W36.md），自定义分析保持日期区间命名
		filename := a.StartDate + "_" + a.EndDate + ".md"
		if a.PeriodKey != "" {
			filename = a.PeriodKey + ".md"
		} else if a.Keywords != "" {
			filename = a.StartDate + "_" + a.EndDate + "_" + a.Keywords + ".md"
		}
		if w, err := zipWriter.Create("analysis/" + filename); err == nil {
			_, _ = io.WriteString(w, generateAnalysisMarkdown(a))
		}
	}
	mediaExportedCount := 0
	for _, m := range exportMediaList {
		media := &store.Media{ID: m.ID, File: m.File, Owner: m.Owner}
		reader, err := s.OpenMediaFile(media)
		if err != nil {
			stats.FailedItems = append(stats.FailedItems, exportFailedItem{Type: "media", ID: m.ID, Reason: err.Error()})
			continue
		}
		w, err := zipWriter.Create("media/" + m.File)
		if err != nil {
			reader.Close()
			stats.FailedItems = append(stats.FailedItems, exportFailedItem{Type: "media", ID: m.ID, Reason: err.Error()})
			continue
		}
		if _, err := io.Copy(w, reader); err != nil {
			reader.Close()
			stats.FailedItems = append(stats.FailedItems, exportFailedItem{Type: "media", ID: m.ID, Reason: err.Error()})
			continue
		}
		reader.Close()
		mediaExportedCount++
	}
	stats.Media.ActualExported = mediaExportedCount
	if err := zipWriter.Close(); err != nil {
		return stats, err
	}
	return stats, nil
}

func handleImport(c *echo.Context, s *store.Store, embeddingService *embedding.EmbeddingService) error {
	userID := auth.CurrentUser(c).ID
	fh, err := c.FormFile("file")
	if err != nil {
		return badRequest("Missing upload file", err)
	}
	if fh.Size > maxImportSize {
		return badRequest("File too large (max 200MB)", nil)
	}

	// 检查文件扩展名
	filename := strings.ToLower(fh.Filename)
	isJSONFile := strings.HasSuffix(filename, ".json")
	isZIPFile := strings.HasSuffix(filename, ".zip")

	if !isJSONFile && !isZIPFile {
		return badRequest("Only .json and .zip files are supported", nil)
	}

	f, err := fh.Open()
	if err != nil {
		return badRequest("Failed to open upload", err)
	}
	defer f.Close()
	fileBytes, err := io.ReadAll(io.LimitReader(f, maxImportSize+1))
	if err != nil || int64(len(fileBytes)) > maxImportSize {
		return badRequest("Failed to read upload", err)
	}

	var data exportData
	mediaFiles := make(map[string][]byte)
	mdFiles := make(map[string][]byte)
	analysisFiles := make(map[string][]byte)

	if isJSONFile {
		// 直接解析JSON文件
		if err := json.Unmarshal(fileBytes, &data); err != nil {
			return badRequest("Failed to parse JSON file", err)
		}
	} else {
		// 解析ZIP文件
		zipReader, err := zip.NewReader(bytes.NewReader(fileBytes), int64(len(fileBytes)))
		if err != nil {
			return badRequest("Failed to read ZIP file", err)
		}
		var exportJSON []byte
		for _, zf := range zipReader.File {
			if !isValidZipPath(zf.Name) || zf.UncompressedSize64 > maxSingleFileSize {
				continue
			}
			rc, err := zf.Open()
			if err != nil {
				continue
			}
			data, err := io.ReadAll(io.LimitReader(rc, maxSingleFileSize+1))
			rc.Close()
			if err != nil || int64(len(data)) > maxSingleFileSize {
				continue
			}
			switch {
			case zf.Name == "diarum_export.json":
				exportJSON = data
			case strings.HasPrefix(zf.Name, "media/"):
				name := strings.TrimPrefix(zf.Name, "media/")
				if name != "" {
					mediaFiles[name] = data
				}
			case strings.HasPrefix(zf.Name, "analysis/"):
				name := strings.TrimPrefix(zf.Name, "analysis/")
				if name != "" {
					analysisFiles[name] = data
				}
			case strings.HasSuffix(zf.Name, ".md"):
				mdFiles[zf.Name] = data
			}
		}
		if exportJSON != nil {
			if err := json.Unmarshal(exportJSON, &data); err != nil {
				return badRequest("Failed to parse diarum_export.json", err)
			}
		} else if len(mdFiles) > 0 {
			diaries := make([]exportDiary, 0)
			for name, content := range mdFiles {
				diary := parseMarkdownFile(name, content)
				if diary != nil {
					diaries = append(diaries, *diary)
				}
			}
			if len(diaries) == 0 {
				return badRequest("No valid diary entries found in .md files", nil)
			}
			data = exportData{Version: 1, Diaries: diaries, Media: make([]exportMedia, 0), Conversations: make([]exportConversation, 0)}
		} else {
			return badRequest("ZIP missing diarum_export.json or .md files", nil)
		}
	}
	stats := importStats{Diaries: importCounters{Total: len(data.Diaries)}, Media: importCounters{Total: len(data.Media)}, Conversations: importCounters{Total: len(data.Conversations)}, Analyses: importCounters{Total: len(data.Analyses)}, DiaryDetails: make([]importDiaryDetail, 0)}
	diaryIDMap := make(map[string]string)
	for _, d := range data.Diaries {
		if d.Date == "" {
			stats.Diaries.Failed++
			stats.DiaryDetails = append(stats.DiaryDetails, importDiaryDetail{Date: d.Date, Status: "failed", Reason: "日期为空"})
			continue
		}
		if s.DiaryExistsByDate(userID, d.Date) {
			existing, _ := s.GetDiaryByDate(userID, d.Date+" 00:00:00.000Z", d.Date+" 23:59:59.999Z")
			detail := importDiaryDetail{Date: d.Date, Status: "conflict", NewContent: d.Content, NewMood: d.Mood, NewWeather: d.Weather}
			if existing != nil {
				detail.OldID = existing.ID
				detail.OldContent = existing.Content
				detail.OldMood = existing.Mood
				detail.OldWeather = existing.Weather
			}
			stats.Diaries.Conflict++
			stats.DiaryDetails = append(stats.DiaryDetails, detail)
			diaryIDMap[d.ID] = ""
			continue
		}
		diary, err := s.InsertImportedDiary(userID, "", d.Date, d.Content, d.Mood, d.MoodStates, d.Scenarios, d.Weather, d.Tags, d.City, d.TempMin, d.TempMax)
		if err != nil {
			stats.Diaries.Failed++
			stats.DiaryDetails = append(stats.DiaryDetails, importDiaryDetail{Date: d.Date, Status: "failed", Reason: err.Error()})
			continue
		}
		diaryIDMap[d.ID] = diary.ID
		stats.Diaries.Imported++
		stats.DiaryDetails = append(stats.DiaryDetails, importDiaryDetail{Date: d.Date, Status: "imported"})
	}
	for _, m := range data.Media {
		// 防御路径穿越：m.File 必须是纯文件名（无目录分隔符、无 ".."）
		if m.File == "" || m.File != filepath.Base(m.File) || strings.ContainsAny(m.File, "/\\") || strings.Contains(m.File, "..") {
			stats.Media.Failed++
			continue
		}
		fileBytes, ok := mediaFiles[m.File]
		if !ok {
			stats.Media.Failed++
			continue
		}
		if detected, allowed := config.IsAllowedMediaType(fileBytes); !allowed {
			logger.Warn("[Import] media file %s has disallowed MIME type: %s", m.File, detected)
			stats.Media.Failed++
			continue
		}
		newDiaryIDs := make([]string, 0)
		for _, oldID := range m.Diary {
			if newID := diaryIDMap[oldID]; newID != "" {
				newDiaryIDs = append(newDiaryIDs, newID)
			}
		}
		media, err := s.CreateMedia(userID, m.File, m.Name, m.Alt, newDiaryIDs)
		if err != nil {
			stats.Media.Failed++
			continue
		}
		if err := os.MkdirAll(filepath.Dir(s.NewMediaFilePath(media.ID, media.File)), 0o755); err != nil {
			stats.Media.Failed++
			continue
		}
		if err := os.WriteFile(s.NewMediaFilePath(media.ID, media.File), fileBytes, 0o600); err != nil {
			_ = s.DeleteMedia(media.ID, userID)
			stats.Media.Failed++
			continue
		}
		stats.Media.Imported++
	}
	for _, conv := range data.Conversations {
		convRecord, err := s.CreateConversation(userID, conv.Title)
		if err != nil {
			stats.Conversations.Failed++
			continue
		}
		for _, msg := range conv.Messages {
			refs := make([]string, 0)
			for _, oldID := range msg.ReferencedDiaries {
				if newID := diaryIDMap[oldID]; newID != "" {
					refs = append(refs, newID)
				}
			}
			_, _ = s.CreateMessage(userID, convRecord.ID, msg.Role, msg.Content, refs)
		}
		stats.Conversations.Imported++
	}
	for _, a := range data.Analyses {
		imported, err := importAnalysis(s, userID, a.Period, a.PeriodKey, a.StartDate, a.EndDate, a.DiaryCount, a.Summary, a.Keywords)
		if err != nil {
			stats.Analyses.Failed++
			continue
		}
		if imported {
			stats.Analyses.Imported++
		} else {
			stats.Analyses.Conflict++
		}
	}
	for _, content := range analysisFiles {
		a := parseAnalysisMarkdown(content)
		if a != nil {
			imported, err := importAnalysis(s, userID, a.Period, a.PeriodKey, a.StartDate, a.EndDate, a.DiaryCount, a.Summary, a.Keywords)
			if err != nil {
				stats.Analyses.Failed++
				continue
			}
			if imported {
				stats.Analyses.Imported++
			} else {
				stats.Analyses.Conflict++
			}
		}
	}
	if embeddingService != nil {
		configService := config.NewConfigService(s)
		enabled, _ := configService.GetBool(userID, "ai.enabled")
		if enabled {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
				defer cancel()
				_, _ = embeddingService.BuildIncrementalVectors(ctx, userID)
			}()
		}
	}
	return c.JSON(http.StatusOK, stats)
}

func handleResolveConflict(c *echo.Context, s *store.Store, embeddingService *embedding.EmbeddingService) error {
	userID := auth.CurrentUser(c).ID
	var req resolveConflictRequest
	if err := c.Bind(&req); err != nil {
		return badRequest("Invalid request", err)
	}
	if req.Date == "" || (req.Action != "keep_old" && req.Action != "replace") {
		return badRequest("date and valid action (keep_old|replace) required", nil)
	}
	if req.Action == "keep_old" {
		return c.JSON(http.StatusOK, map[string]string{"status": "kept"})
	}
	existing, _ := s.GetDiaryByDate(userID, req.Date+" 00:00:00.000Z", req.Date+" 23:59:59.999Z")
	if existing != nil {
		if err := s.DeleteDiary(existing.ID, userID); err != nil {
			return badRequest("Failed to delete old diary", err)
		}
	}
	diary, err := s.InsertImportedDiary(userID, "", req.Date, req.Content, req.Mood, nil, nil, req.Weather, nil, "", 0, 0)
	if err != nil {
		return badRequest("Failed to insert new diary", err)
	}
	if embeddingService != nil {
		configService := config.NewConfigService(s)
		enabled, _ := configService.GetBool(userID, "ai.enabled")
		if enabled {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
				defer cancel()
				_, _ = embeddingService.BuildIncrementalVectors(ctx, userID)
			}()
		}
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "replaced", "id": diary.ID})
}

func handleBatchResolveConflict(c *echo.Context, s *store.Store, embeddingService *embedding.EmbeddingService) error {
	userID := auth.CurrentUser(c).ID
	var req batchResolveRequest
	if err := c.Bind(&req); err != nil {
		return badRequest("Invalid request", err)
	}
	if req.Action != "keep_old" && req.Action != "replace" {
		return badRequest("valid action (keep_old|replace) required", nil)
	}
	if len(req.Items) == 0 {
		return badRequest("items list required", nil)
	}

	itemMap := make(map[string]batchResolveItem)
	for _, item := range req.Items {
		if item.Date != "" {
			itemMap[item.Date] = item
		}
	}

	resolved := 0
	failed := 0
	for date, item := range itemMap {
		if req.Action == "keep_old" {
			resolved++
			continue
		}
		existing, _ := s.GetDiaryByDate(userID, date+" 00:00:00.000Z", date+" 23:59:59.999Z")
		if existing != nil {
			if err := s.DeleteDiary(existing.ID, userID); err != nil {
				failed++
				continue
			}
		}
		_, err := s.InsertImportedDiary(userID, "", date, item.Content, item.Mood, nil, nil, item.Weather, nil, "", 0, 0)
		if err != nil {
			failed++
			continue
		}
		resolved++
	}

	if embeddingService != nil && req.Action == "replace" && resolved > 0 {
		configService := config.NewConfigService(s)
		enabled, _ := configService.GetBool(userID, "ai.enabled")
		if enabled {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
				defer cancel()
				_, _ = embeddingService.BuildIncrementalVectors(ctx, userID)
			}()
		}
	}

	return c.JSON(http.StatusOK, map[string]int{"resolved": resolved, "failed": failed})
}

func isValidZipPath(name string) bool {
	return !strings.Contains(name, "..") && !strings.HasPrefix(name, "/") && !strings.HasPrefix(name, "\\")
}

// importAnalysis saves a period analysis, returning true if it was newly
// created (no conflicting existing record) and false if it overwrote an
// existing one (conflict). On error the caller counts it as failed.
func importAnalysis(s *store.Store, userID string, period, periodKey, startDate, endDate string, diaryCount int, summary, keywords string) (bool, error) {
	existing, err := s.GetPeriodAnalysis(userID, period, periodKey, startDate, endDate, keywords)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	overwrote := existing != nil
	_, err = s.SavePeriodAnalysis(userID, period, periodKey, startDate, endDate, diaryCount, summary, "", "", keywords)
	if err != nil {
		return false, err
	}
	return !overwrote, nil
}

func parseAnalysisMarkdown(content []byte) *exportAnalysis {
	lines := strings.Split(string(content), "\n")
	a := &exportAnalysis{}
	summaryLines := make([]string, 0)
	inSummary := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "**Period:**") {
			a.Period = strings.TrimSpace(strings.TrimPrefix(trimmed, "**Period:**"))
		} else if strings.HasPrefix(trimmed, "**Period Key:**") {
			a.PeriodKey = strings.TrimSpace(strings.TrimPrefix(trimmed, "**Period Key:**"))
		} else if strings.HasPrefix(trimmed, "**Diary Count:**") {
			_, _ = fmt.Sscanf(strings.TrimSpace(strings.TrimPrefix(trimmed, "**Diary Count:**")), "%d", &a.DiaryCount)
		} else if strings.HasPrefix(trimmed, "**Keywords:**") {
			a.Keywords = strings.TrimSpace(strings.TrimPrefix(trimmed, "**Keywords:**"))
		} else if strings.HasPrefix(trimmed, "**Created:**") {
			a.Created = strings.TrimSpace(strings.TrimPrefix(trimmed, "**Created:**"))
		} else if strings.HasPrefix(trimmed, "# Analysis:") {
			parts := strings.SplitN(strings.TrimPrefix(trimmed, "# Analysis:"), "~", 2)
			if len(parts) == 2 {
				a.StartDate = strings.TrimSpace(parts[0])
				a.EndDate = strings.TrimSpace(parts[1])
			}
			inSummary = true
		} else if inSummary && trimmed != "" && !strings.HasPrefix(trimmed, "**") {
			summaryLines = append(summaryLines, line)
		}
	}
	a.Summary = strings.TrimSpace(strings.Join(summaryLines, "\n"))
	if a.StartDate == "" || a.EndDate == "" {
		return nil
	}
	return a
}

func parseMarkdownFile(name string, content []byte) *exportDiary {
	text := string(content)
	lines := strings.Split(text, "\n")

	var date string
	base := filepath.Base(name)
	ext := filepath.Ext(base)
	nameWithoutExt := strings.TrimSuffix(base, ext)
	parts := strings.SplitN(nameWithoutExt, "_", 2)
	candidate := strings.TrimSpace(parts[0])
	if len(candidate) == 10 {
		if _, err := time.Parse("2006-01-02", candidate); err == nil {
			date = candidate
		}
	}
	if date == "" {
		for _, line := range lines {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "# ") {
				datePart := strings.TrimSpace(strings.TrimPrefix(trimmed, "# "))
				if len(datePart) >= 10 {
					if _, err := time.Parse("2006-01-02", datePart[:10]); err == nil {
						date = datePart[:10]
						break
					}
				}
			}
		}
	}
	if date == "" {
		return nil
	}
	mood := 0
	weather := ""
	city := ""
	var tempMin, tempMax float64
	moodStates := make([]string, 0)
	scenarios := make([]string, 0)
	tags := make([]string, 0)
	contentLines := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "# ") {
			continue
		}
		if strings.HasPrefix(trimmed, "**心情：**") || strings.HasPrefix(trimmed, "**心情:**") || strings.HasPrefix(trimmed, "**Mood:**") || strings.HasPrefix(trimmed, "**mood:**") {
			val := trimmed
			for _, prefix := range []string{"**心情：**", "**心情:**", "**Mood:**", "**mood:**"} {
				if strings.HasPrefix(val, prefix) {
					val = strings.TrimSpace(strings.TrimPrefix(val, prefix))
					break
				}
			}
			mood = emojiToMoodInt(val)
			continue
		}
		if strings.HasPrefix(trimmed, "**心情状态：**") || strings.HasPrefix(trimmed, "**心情状态:**") || strings.HasPrefix(trimmed, "**MoodStates:**") || strings.HasPrefix(trimmed, "**mood_states:**") {
			val := trimmed
			for _, prefix := range []string{"**心情状态：**", "**心情状态:**", "**MoodStates:**", "**mood_states:**"} {
				if strings.HasPrefix(val, prefix) {
					val = strings.TrimSpace(strings.TrimPrefix(val, prefix))
					break
				}
			}
			if val != "" {
				for _, s := range strings.Split(val, ",") {
					s = strings.TrimSpace(s)
					if s != "" {
						moodStates = append(moodStates, s)
					}
				}
			}
			continue
		}
		if strings.HasPrefix(trimmed, "**情景：**") || strings.HasPrefix(trimmed, "**情景:**") || strings.HasPrefix(trimmed, "**Scenarios:**") || strings.HasPrefix(trimmed, "**scenarios:**") {
			val := trimmed
			for _, prefix := range []string{"**情景：**", "**情景:**", "**Scenarios:**", "**scenarios:**"} {
				if strings.HasPrefix(val, prefix) {
					val = strings.TrimSpace(strings.TrimPrefix(val, prefix))
					break
				}
			}
			if val != "" {
				for _, s := range strings.Split(val, ",") {
					s = strings.TrimSpace(s)
					if s != "" {
						scenarios = append(scenarios, s)
					}
				}
			}
			continue
		}
		if strings.HasPrefix(trimmed, "**天气：**") || strings.HasPrefix(trimmed, "**天气:**") || strings.HasPrefix(trimmed, "**Weather:**") || strings.HasPrefix(trimmed, "**weather:**") {
			val := trimmed
			for _, prefix := range []string{"**天气：**", "**天气:**", "**Weather:**", "**weather:**"} {
				if strings.HasPrefix(val, prefix) {
					val = strings.TrimSpace(strings.TrimPrefix(val, prefix))
					break
				}
			}
			weather = val
			continue
		}
		if strings.HasPrefix(trimmed, "**城市：**") || strings.HasPrefix(trimmed, "**城市:**") || strings.HasPrefix(trimmed, "**City:**") || strings.HasPrefix(trimmed, "**city:**") {
			val := trimmed
			for _, prefix := range []string{"**城市：**", "**城市:**", "**City:**", "**city:**"} {
				if strings.HasPrefix(val, prefix) {
					val = strings.TrimSpace(strings.TrimPrefix(val, prefix))
					break
				}
			}
			city = val
			continue
		}
		if strings.HasPrefix(trimmed, "**温度：**") || strings.HasPrefix(trimmed, "**温度:**") || strings.HasPrefix(trimmed, "**Temp:**") || strings.HasPrefix(trimmed, "**temp:**") {
			val := trimmed
			for _, prefix := range []string{"**温度：**", "**温度:**", "**Temp:**", "**temp:**"} {
				if strings.HasPrefix(val, prefix) {
					val = strings.TrimSpace(strings.TrimPrefix(val, prefix))
					break
				}
			}
			if val != "" {
				_, _ = fmt.Sscanf(val, "%f-%f", &tempMin, &tempMax)
			}
			continue
		}
		if strings.HasPrefix(trimmed, "**标签：**") || strings.HasPrefix(trimmed, "**标签:**") || strings.HasPrefix(trimmed, "**Tags:**") || strings.HasPrefix(trimmed, "**tags:**") {
			val := trimmed
			for _, prefix := range []string{"**标签：**", "**标签:**", "**Tags:**", "**tags:**"} {
				if strings.HasPrefix(val, prefix) {
					val = strings.TrimSpace(strings.TrimPrefix(val, prefix))
					break
				}
			}
			if val != "" {
				for _, s := range strings.Split(val, ",") {
					s = strings.TrimSpace(s)
					if s != "" {
						tags = append(tags, s)
					}
				}
			}
			continue
		}
		contentLines = append(contentLines, line)
	}
	content = []byte(strings.TrimSpace(strings.Join(contentLines, "\n")))
	return &exportDiary{Date: date, Content: string(content), Mood: mood, MoodStates: moodStates, Scenarios: scenarios, Weather: weather, City: city, TempMin: tempMin, TempMax: tempMax, Tags: tags}
}

func generateMarkdown(d exportDiary) string {
	var sb strings.Builder
	sb.WriteString("# " + d.Date + "\n\n")
	if d.Mood != 0 {
		sb.WriteString("**心情：** " + store.MoodToEmoji(d.Mood) + "\n")
	}
	if len(d.MoodStates) > 0 {
		sb.WriteString("**心情状态：** " + strings.Join(d.MoodStates, ", ") + "\n")
	}
	if len(d.Scenarios) > 0 {
		sb.WriteString("**情景：** " + strings.Join(d.Scenarios, ", ") + "\n")
	}
	if d.Weather != "" {
		sb.WriteString("**天气：** " + d.Weather + "\n")
	}
	if d.City != "" {
		sb.WriteString("**城市：** " + d.City + "\n")
	}
	if d.TempMin != 0 || d.TempMax != 0 {
		sb.WriteString(fmt.Sprintf("**温度：** %.0f-%.0f\n", d.TempMin, d.TempMax))
	}
	if len(d.Tags) > 0 {
		sb.WriteString("**标签：** " + strings.Join(d.Tags, ", ") + "\n")
	}
	if d.Mood != 0 || d.Weather != "" || len(d.MoodStates) > 0 || len(d.Scenarios) > 0 || len(d.Tags) > 0 {
		sb.WriteString("\n")
	}
	sb.WriteString(d.Content)
	return sb.String()
}

func generateAnalysisMarkdown(a exportAnalysis) string {
	var sb strings.Builder
	sb.WriteString("# Analysis: " + a.StartDate + " ~ " + a.EndDate + "\n\n")
	sb.WriteString("**Period:** " + a.Period + "\n")
	if a.PeriodKey != "" {
		sb.WriteString("**Period Key:** " + a.PeriodKey + "\n")
	}
	sb.WriteString("**Diary Count:** " + fmt.Sprintf("%d", a.DiaryCount) + "\n")
	if a.Keywords != "" {
		sb.WriteString("**Keywords:** " + a.Keywords + "\n")
	}
	sb.WriteString("**Created:** " + a.Created + "\n\n")
	sb.WriteString(a.Summary)
	return sb.String()
}

func calculateDateRange(req ExportRequest) (time.Time, time.Time, error) {
	now := time.Now().UTC()
	endDate := now
	switch req.DateRange {
	case "1m":
		return now.AddDate(0, -1, 0), endDate, nil
	case "3m":
		return now.AddDate(0, -3, 0), endDate, nil
	case "6m":
		return now.AddDate(0, -6, 0), endDate, nil
	case "1y":
		return now.AddDate(-1, 0, 0), endDate, nil
	case "all":
		return time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC), endDate, nil
	case "custom":
		if req.StartDate == "" || req.EndDate == "" {
			return time.Time{}, time.Time{}, validationf("start_date and end_date are required for custom date range")
		}
		start, err := time.Parse("2006-01-02", req.StartDate)
		if err != nil {
			return time.Time{}, time.Time{}, validationf("invalid start_date format, expected YYYY-MM-DD")
		}
		end, err := time.Parse("2006-01-02", req.EndDate)
		if err != nil {
			return time.Time{}, time.Time{}, validationf("invalid end_date format, expected YYYY-MM-DD")
		}
		if start.After(end) {
			return time.Time{}, time.Time{}, validationf("start_date cannot be after end_date")
		}
		return start, end.Add(24*time.Hour - time.Second), nil
	default:
		return now.AddDate(0, -3, 0), endDate, nil
	}
}

func isDateInRange(dateStr string, start, end time.Time) bool {
	if dateStr == "" {
		return false
	}
	date, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		return false
	}
	return !date.Before(start) && !date.After(end)
}

func emojiToMoodInt(emoji string) int {
	switch emoji {
	case "😞":
		return 1
	case "😔":
		return 2
	case "😐":
		return 3
	case "😊":
		return 4
	case "🤩":
		return 5
	default:
		return 0
	}
}

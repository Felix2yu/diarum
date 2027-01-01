package api

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/labstack/echo/v5"

	"github.com/songtianlun/diarum/internal/auth"
	"github.com/songtianlun/diarum/internal/geocode"
	"github.com/songtianlun/diarum/internal/logger"
	"github.com/songtianlun/diarum/internal/store"
)

const (
	checkinNameMaxRunes    = 100
	checkinNoteMaxRunes    = 2000
	checkinAddressMaxRunes = 500
	checkinTimeLayout      = "2006-01-02 15:04:05"
	checkinDateLayout      = "2006-01-02"
)

type checkinRequest struct {
	// Lat 与 Lng 为 WGS84 坐标，必填。
	Lat *float64 `json:"lat"`
	Lng *float64 `json:"lng"`
	// Time 是当地钟面时间。省略时新打卡取服务器当前时间，已有打卡保留原时间。
	Time string `json:"time"`
	Name string `json:"name"`
	Note string `json:"note"`
	// Address 是地图服务返回的地点名称。省略时，位置未变的已有打卡保留原地址。
	Address *string `json:"address"`
}

// RegisterCheckinRoutes 提供打卡接口：手工记录的地点，与带定位的照片合并列出。
func RegisterCheckinRoutes(e *echo.Echo, s *store.Store, authMiddleware echo.MiddlewareFunc, geocoder *geocode.Geocoder) {
	group := e.Group("/api/v1/checkins", authMiddleware)

	// ?start= 与 ?end=（YYYY-MM-DD，含边界）筛选日期；?source= "manual" 或 "photo" 只保留一种来源。
	group.GET("", func(c *echo.Context) error {
		start, end := c.QueryParam("start"), c.QueryParam("end")
		for _, date := range []string{start, end} {
			if _, err := time.Parse(checkinDateLayout, date); date != "" && err != nil {
				return badRequest("start and end must be YYYY-MM-DD", nil)
			}
		}
		source := c.QueryParam("source")
		if source != "" && source != store.CheckinManual && source != store.CheckinPhoto {
			return badRequest("source must be manual or photo", nil)
		}
		points, err := s.ListCheckinPoints(auth.CurrentUser(c).ID, start, end)
		if err != nil {
			return serverError("Failed to list check-ins", err)
		}
		checkins := make([]store.CheckinPoint, 0, len(points))
		for _, point := range points {
			if source == "" || point.Source == source {
				checkins = append(checkins, point)
			}
		}
		return c.JSON(http.StatusOK, map[string]any{"checkins": checkins})
	})

	// 查询 lat/lng 处的地点名称，无人知晓时返回空字段；lang 为应答语言。
	// 使用 POST 是因为 URL 会进入访问日志。
	group.POST("/place", func(c *echo.Context) error {
		var body struct {
			Lat  *float64 `json:"lat"`
			Lng  *float64 `json:"lng"`
			Lang string   `json:"lang"`
		}
		if err := c.Bind(&body); err != nil {
			return badRequest("Invalid request body", err)
		}
		if body.Lat == nil || body.Lng == nil || !validCoordinates(*body.Lat, *body.Lng) {
			return badRequest("lat and lng must be coordinates", nil)
		}
		place, err := geocoder.Reverse(c.Request().Context(), *body.Lat, *body.Lng, body.Lang)
		if err != nil {
			// 日志里不出现坐标。
			logger.Warn("[checkins] address look-up failed: %v", withoutURL(err))
			return echo.NewHTTPError(http.StatusBadGateway, "Failed to look up the address")
		}
		return c.JSON(http.StatusOK, place)
	})

	group.POST("", func(c *echo.Context) error {
		checkin, _, err := bindCheckin(c)
		if err != nil {
			return err
		}
		if checkin.Time == "" {
			checkin.Time = time.Now().Format(checkinTimeLayout)
		}
		return saveCheckin(c, s, checkin)
	})

	group.GET("/:id", func(c *echo.Context) error {
		checkin, err := s.GetCheckin(auth.CurrentUser(c).ID, c.Param("id"))
		if err != nil {
			return checkinError(err, "Failed to load check-in")
		}
		return c.JSON(http.StatusOK, checkinResponse(checkin))
	})

	group.PUT("/:id", func(c *echo.Context) error {
		checkin, hasAddress, err := bindCheckin(c)
		if err != nil {
			return err
		}
		checkin.ID = c.Param("id")
		if checkin.Time == "" || !hasAddress {
			current, err := s.GetCheckin(checkin.Owner, checkin.ID)
			if err != nil {
				return checkinError(err, "Failed to load check-in")
			}
			if checkin.Time == "" {
				checkin.Time = current.Time
			}
			if !hasAddress && checkin.Lat == current.Lat && checkin.Lng == current.Lng {
				checkin.Address = current.Address
			}
		}
		return saveCheckin(c, s, checkin)
	})

	group.DELETE("/:id", func(c *echo.Context) error {
		if err := s.DeleteCheckin(auth.CurrentUser(c).ID, c.Param("id")); err != nil {
			return checkinError(err, "Failed to delete check-in")
		}
		return c.NoContent(http.StatusNoContent)
	})
}

func saveCheckin(c *echo.Context, s *store.Store, checkin *store.Checkin) error {
	saved, err := s.SaveCheckin(checkin)
	if err != nil {
		return checkinError(err, "Failed to save check-in")
	}
	return c.JSON(http.StatusOK, checkinResponse(saved))
}

func checkinResponse(checkin *store.Checkin) store.CheckinPoint {
	return store.CheckinPoint{Checkin: *checkin, Source: store.CheckinManual}
}

// withoutURL 去掉错误里携带的请求地址（连同坐标）。
func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

func validCoordinates(lat, lng float64) bool {
	return lat >= -90 && lat <= 90 && lng >= -180 && lng <= 180
}

// bindCheckin 同时返回请求里是否带上了地址。
func bindCheckin(c *echo.Context) (*store.Checkin, bool, error) {
	var body checkinRequest
	if err := c.Bind(&body); err != nil {
		return nil, false, badRequest("Invalid request body", err)
	}
	if body.Lat == nil || body.Lng == nil {
		return nil, false, badRequest("lat and lng are required", nil)
	}
	if !validCoordinates(*body.Lat, *body.Lng) {
		return nil, false, badRequest("lat or lng is out of range", nil)
	}
	at, ok := parseCheckinTime(body.Time)
	if !ok {
		return nil, false, badRequest("time must be YYYY-MM-DD HH:MM:SS", nil)
	}
	name, note := strings.TrimSpace(body.Name), strings.TrimSpace(body.Note)
	if utf8.RuneCountInString(name) > checkinNameMaxRunes {
		return nil, false, badRequest("name is too long", nil)
	}
	if utf8.RuneCountInString(note) > checkinNoteMaxRunes {
		return nil, false, badRequest("note is too long", nil)
	}
	address := ""
	if body.Address != nil {
		address = strings.TrimSpace(*body.Address)
	}
	if utf8.RuneCountInString(address) > checkinAddressMaxRunes {
		return nil, false, badRequest("address is too long", nil)
	}
	return &store.Checkin{Owner: auth.CurrentUser(c).ID, Lat: *body.Lat, Lng: *body.Lng, Time: at, Name: name, Address: address, Note: note}, body.Address != nil, nil
}

// parseCheckinTime 规范化本地时间，兼容 <input type="datetime-local"> 的写法；空值保持为空。
func parseCheckinTime(value string) (string, bool) {
	value = strings.Replace(strings.TrimSpace(value), "T", " ", 1)
	if value == "" {
		return "", true
	}
	for _, layout := range []string{checkinTimeLayout, "2006-01-02 15:04"} {
		if at, err := time.Parse(layout, value); err == nil {
			return at.Format(checkinTimeLayout), true
		}
	}
	return "", false
}

func checkinError(err error, message string) error {
	if errors.Is(err, store.ErrNotFound) {
		return notFound("Check-in not found")
	}
	return serverError(message, err)
}

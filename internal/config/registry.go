package config

import (
	"errors"
	"math"

	"github.com/songtianlun/diarum/internal/store"
)

// AI 请求超时范围（秒）。
const (
	DefaultAIRequestTimeoutSeconds = 300
	MinAIRequestTimeoutSeconds     = 30
	MaxAIRequestTimeoutSeconds     = 3600
)

// ErrInvalidValue is returned when a value is outside the range allowed by the registry.
var ErrInvalidValue = errors.New("invalid configuration value")

// ConfigMeta defines metadata for a configuration item
type ConfigMeta struct {
	Type      string // "string", "bool", "int", "float", "json"
	Default   any
	Encrypted bool
	// Min 和 Max 在 Max 非零时约束 "int" 取值范围。
	Min int
	Max int
}

// ConfigRegistry defines all available configuration items
var ConfigRegistry = map[string]ConfigMeta{
	// API settings
	"api.token":   {Type: "string", Default: "", Encrypted: false},
	"api.enabled": {Type: "bool", Default: false, Encrypted: false},

	// Memos webhook sync settings
	"memos.enabled":       {Type: "bool", Default: false, Encrypted: false},
	"memos.webhook_token": {Type: "string", Default: "", Encrypted: true},
	"memos.base_url":      {Type: "string", Default: "", Encrypted: false},

	// AI settings (unified API key and base URL)
	"ai.enabled":                 {Type: "bool", Default: false, Encrypted: false},
	"ai.api_key":                 {Type: "string", Default: "", Encrypted: true},
	"ai.base_url":                {Type: "string", Default: "", Encrypted: false},
	"ai.chat_model":              {Type: "string", Default: "", Encrypted: false},
	"ai.embedding_model":         {Type: "string", Default: "", Encrypted: false},
	"ai.request_timeout_seconds": {Type: "int", Default: DefaultAIRequestTimeoutSeconds, Encrypted: false, Min: MinAIRequestTimeoutSeconds, Max: MaxAIRequestTimeoutSeconds},
	"ai.vectors_built_at":        {Type: "string", Default: "", Encrypted: false},
	"ai.analysis_system_prompt":  {Type: "string", Default: "", Encrypted: false},
	"ai.analysis_user_prefix":    {Type: "string", Default: "", Encrypted: false},
	"ai.speech.provider":         {Type: "string", Default: "none", Encrypted: false},
	"ai.speech.base_url":         {Type: "string", Default: "", Encrypted: false},
	"ai.speech.api_key":          {Type: "string", Default: "", Encrypted: true},
	"ai.speech.model":            {Type: "string", Default: "whisper-1", Encrypted: false},
	"ai.speech.language":         {Type: "string", Default: "zh", Encrypted: false},

	// 照片位置与照片打卡
	// 后台读取已存照片的拍摄位置。
	store.SettingAutoLocate: {Type: "bool", Default: true, Encrypted: false},
	// 带定位的照片自动计入打卡。
	store.SettingPhotoCheckins: {Type: "bool", Default: true, Encrypted: false},

	// Chevereto image hosting settings
	"chevereto.enabled":  {Type: "bool", Default: false, Encrypted: false},
	"chevereto.domain":   {Type: "string", Default: "", Encrypted: false},
	"chevereto.api_key":  {Type: "string", Default: "", Encrypted: true},
	"chevereto.album_id": {Type: "string", Default: "", Encrypted: false},

	// Image upload storage settings
	"image_upload.provider":            {Type: "string", Default: "local", Encrypted: false},
	"image_upload.local.path":          {Type: "string", Default: "", Encrypted: false},
	"image_upload.s3.bucket":           {Type: "string", Default: "", Encrypted: false},
	"image_upload.s3.region":           {Type: "string", Default: "", Encrypted: false},
	"image_upload.s3.endpoint":         {Type: "string", Default: "", Encrypted: false},
	"image_upload.s3.access_key":       {Type: "string", Default: "", Encrypted: true},
	"image_upload.s3.secret":           {Type: "string", Default: "", Encrypted: true},
	"image_upload.s3.force_path_style": {Type: "bool", Default: false, Encrypted: false},

	// Diary editor presets (deprecated - kept for backward compatibility)
	"diary.weather_options": {Type: "json", Default: []string{"☀️", "⛅", "☁️", "🌧️", "⛈️", "🌫️", "❄️", "🌬️"}, Encrypted: false},

	// Weather service settings
	"weather.enabled":         {Type: "bool", Default: false, Encrypted: false},
	"weather.default_city":    {Type: "string", Default: "", Encrypted: false},
	"weather.auto_fetch":      {Type: "bool", Default: false, Encrypted: false},
	"weather.auto_fetch_time": {Type: "string", Default: "20:00", Encrypted: false},

	// App preferences
	"app.default_view": {Type: "string", Default: "diary", Encrypted: false},

	// Auto backup settings
	"backup.enabled":        {Type: "bool", Default: false, Encrypted: false},
	"backup.frequency":      {Type: "string", Default: "daily", Encrypted: false},
	"backup.time":           {Type: "string", Default: "00:00", Encrypted: false},
	"backup.day_of_week":    {Type: "int", Default: 1, Encrypted: false},
	"backup.day_of_month":   {Type: "int", Default: 1, Encrypted: false},
	"backup.retention_days": {Type: "int", Default: 90, Encrypted: false},
	"backup.upload_s3":      {Type: "bool", Default: false, Encrypted: false},

	// 日记版本管理
	"diary.version_retention_days": {Type: "int", Default: 30, Encrypted: false},

	// Web push reminder notifications
	"webpush.enabled": {Type: "bool", Default: false, Encrypted: false},
	"webpush.time":    {Type: "string", Default: "21:00", Encrypted: false},
	"webpush.tz":      {Type: "string", Default: "", Encrypted: false},
	"webpush.message": {Type: "string", Default: "该写今天的日记啦 ✍️", Encrypted: false},
}

// GetConfigMeta returns the metadata for a configuration key
func GetConfigMeta(key string) (ConfigMeta, bool) {
	meta, ok := ConfigRegistry[key]
	return meta, ok
}

// IsEncrypted checks if a configuration key should be encrypted
func IsEncrypted(key string) bool {
	if meta, ok := ConfigRegistry[key]; ok {
		return meta.Encrypted
	}
	return false
}

// GetDefault returns the default value for a configuration key
func GetDefault(key string) any {
	if meta, ok := ConfigRegistry[key]; ok {
		return meta.Default
	}
	return nil
}

// ValidateValue checks a value against the bounds declared in the registry.
func ValidateValue(key string, value any) error {
	meta, ok := ConfigRegistry[key]
	if !ok || meta.Type != "int" || meta.Max == 0 {
		return nil
	}
	var number float64
	switch v := value.(type) {
	case float64:
		number = v
	case int:
		number = float64(v)
	default:
		return ErrInvalidValue
	}
	if number != math.Trunc(number) || number < float64(meta.Min) || number > float64(meta.Max) {
		return ErrInvalidValue
	}
	return nil
}

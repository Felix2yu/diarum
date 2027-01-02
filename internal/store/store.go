package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	aws "github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	awstypes "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/songtianlun/diarum/internal/logger"

	_ "modernc.org/sqlite"
)

const (
	DatabaseName             = "diarum.db"
	LegacyDatabaseName       = "data.db"
	DefaultMediaCollectionID = "media"
)

var ErrNotFound = sql.ErrNoRows

// ErrAPIDisabled is returned when the API is disabled for a user
var ErrAPIDisabled = errors.New("api disabled")

type Store struct {
	DB                *sql.DB
	DataDir           string
	MediaCollectionID string
	AuthSecret        []byte
	LegacyS3          *LegacyS3Config
	legacyS3Client    *awss3.Client
}

type LegacyS3Config struct {
	Enabled        bool   `json:"enabled"`
	Bucket         string `json:"bucket"`
	Region         string `json:"region"`
	Endpoint       string `json:"endpoint"`
	AccessKey      string `json:"accessKey"`
	Secret         string `json:"secret"`
	ForcePathStyle bool   `json:"forcePathStyle"`
}

type User struct {
	ID                     string `json:"id"`
	Username               string `json:"username"`
	Email                  string `json:"email"`
	EmailVisibility        bool   `json:"emailVisibility"`
	Name                   string `json:"name"`
	Avatar                 string `json:"avatar"`
	PasswordHash           string `json:"-"`
	TokenKey               string `json:"-"`
	Verified               bool   `json:"verified"`
	LastLoginAlertSentAt   string `json:"lastLoginAlertSentAt"`
	LastResetSentAt        string `json:"lastResetSentAt"`
	LastVerificationSentAt string `json:"lastVerificationSentAt"`
	Created                string `json:"created"`
	Updated                string `json:"updated"`
}

type Diary struct {
	ID             string   `json:"id"`
	Date           string   `json:"date"`
	Content        string   `json:"content"`
	ContentUpdated string   `json:"content_updated"` // 仅 content 真正变化时刷新，metadata 变更不影响
	Mood           int      `json:"mood"`
	MoodStates     []string `json:"mood_states"`
	Scenarios      []string `json:"scenarios"`
	Weather        string   `json:"weather"`
	City           string   `json:"city"`
	TempMin        float64  `json:"temp_min"`
	TempMax        float64  `json:"temp_max"`
	Owner          string   `json:"owner"`
	Tags           []string `json:"tags"`
	Created        string   `json:"created"`
	Updated        string   `json:"updated"`
}

// DiaryPatch describes a partial update to a diary. Nil fields mean "do not change".
type DiaryPatch struct {
	Content       *string   `json:"content,omitempty"`
	Mood          *int      `json:"mood,omitempty"`
	MoodStates    *[]string `json:"mood_states,omitempty"`
	Scenarios     *[]string `json:"scenarios,omitempty"`
	Weather       *string   `json:"weather,omitempty"`
	City          *string   `json:"city,omitempty"`
	TempMin       *float64  `json:"temp_min,omitempty"`
	TempMax       *float64  `json:"temp_max,omitempty"`
	Tags          *[]string `json:"tags,omitempty"`
	TagsOp        string    `json:"tags_op,omitempty"`        // replace | merge | remove (used when Tags != nil)
	ContentFormat string    `json:"content_format,omitempty"` // text | html (how to interpret Content); default text
}

// DiaryFilter selects diaries for listing with combined filters and pagination.
type DiaryFilter struct {
	DateStart string // YYYY-MM-DD inclusive
	DateEnd   string // YYYY-MM-DD inclusive
	Tag       string
	Scenario  string
	Query     string
	Mood      int // 0 = any
	Limit     int
	Offset    int
	Order     string // "date" ascending, "-date" (default) descending
}

// BatchTargets locates diaries for a batch operation. Resolution order:
// IDs > DateRange > Tag > Scenario > Query. Empty targets => no-op.
type BatchTargets struct {
	IDs       []string   `json:"ids,omitempty"`
	DateRange *DateRange `json:"date_range,omitempty"`
	Tag       string     `json:"tag,omitempty"`
	Scenario  string     `json:"scenario,omitempty"`
	Query     string     `json:"query,omitempty"`
}

// DateRange is an inclusive YYYY-MM-DD range.
type DateRange struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// BatchOpts controls batch operation behaviour.
type BatchOpts struct {
	DryRun          bool   `json:"dry_run,omitempty"`
	ContinueOnError bool   `json:"continue_on_error,omitempty"`
	TagsOp          string `json:"tags_op,omitempty"`
	ContentFormat   string `json:"content_format,omitempty"`
}

// BatchResult reports the outcome of a single item in a batch operation.
type BatchResult struct {
	ID     string `json:"id"`
	Status string `json:"status"` // ok | skipped | error
	Error  string `json:"error,omitempty"`
}

// DiaryCreateInput is one item for BatchCreateDiaries. Date is required
// (YYYY-MM-DD); all other fields are optional and default to zero values.
// Field semantics mirror DiaryPatch (TagsOp/ContentFormat included), so the
// same patch model drives both batch updates and batch creates.
type DiaryCreateInput struct {
	Date          string    `json:"date"`
	Content       *string   `json:"content,omitempty"`
	Mood          *int      `json:"mood,omitempty"`
	MoodStates    *[]string `json:"mood_states,omitempty"`
	Scenarios     *[]string `json:"scenarios,omitempty"`
	Weather       *string   `json:"weather,omitempty"`
	City          *string   `json:"city,omitempty"`
	TempMin       *float64  `json:"temp_min,omitempty"`
	TempMax       *float64  `json:"temp_max,omitempty"`
	Tags          *[]string `json:"tags,omitempty"`
	TagsOp        string    `json:"tags_op,omitempty"`        // replace | merge | remove
	ContentFormat string    `json:"content_format,omitempty"` // text | html
}

// MoodToEmoji converts a numeric mood value (1-5) to its display emoji.
// Returns empty string for 0 or out-of-range values.
func MoodToEmoji(mood int) string {
	switch mood {
	case 1:
		return "😞"
	case 2:
		return "😔"
	case 3:
		return "😐"
	case 4:
		return "😊"
	case 5:
		return "🤩"
	default:
		return ""
	}
}

type Media struct {
	ID        string   `json:"id"`
	File      string   `json:"file"`
	Name      string   `json:"name"`
	Alt       string   `json:"alt"`
	Diary     []string `json:"diary"`
	Owner     string   `json:"owner"`
	Created   string   `json:"created"`
	Updated   string   `json:"updated"`
	DeletedAt string   `json:"deleted_at"`
}

type Conversation struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Owner   string `json:"owner"`
	Created string `json:"created"`
	Updated string `json:"updated"`
}

type Message struct {
	ID                string   `json:"id"`
	Conversation      string   `json:"conversation"`
	Role              string   `json:"role"`
	Content           string   `json:"content"`
	ReferencedDiaries []string `json:"referenced_diaries"`
	Owner             string   `json:"owner"`
	Created           string   `json:"created"`
	Updated           string   `json:"updated"`
}

type MediaExpand struct {
	Diary []Diary `json:"diary,omitempty"`
}

type MediaWithExpand struct {
	Media
	Expand *MediaExpand `json:"expand,omitempty"`
}

func Open(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}

	newPath := filepath.Join(dataDir, DatabaseName)
	oldPath := filepath.Join(dataDir, LegacyDatabaseName)
	newExists := fileExists(newPath)
	oldExists := fileExists(oldPath)

	if !newExists {
		tempPath := filepath.Join(dataDir, DatabaseName+".tmp")
		_ = os.Remove(tempPath)

		db, err := openSQLite(tempPath)
		if err != nil {
			return nil, err
		}
		if err := createSchema(db); err != nil {
			db.Close()
			_ = os.Remove(tempPath)
			return nil, err
		}
		if oldExists {
			logger.Info("[Store] legacy database detected, starting migration: source=%s target=%s", oldPath, newPath)
			backupDir, err := backupLegacyData(dataDir, oldPath)
			if err != nil {
				logger.Error("[Store] legacy database backup failed: source=%s err=%v", oldPath, err)
				db.Close()
				_ = os.Remove(tempPath)
				return nil, err
			}
			logger.Info("[Store] legacy database backup completed: path=%s", backupDir)
			if err := migrateLegacyData(db, oldPath); err != nil {
				logger.Error("[Store] legacy database migration failed: source=%s target=%s err=%v", oldPath, newPath, err)
				db.Close()
				_ = os.Remove(tempPath)
				return nil, err
			}
			logger.Info("[Store] legacy database migration completed: source=%s target=%s", oldPath, newPath)
		}
		if err := ensureRuntimeMetadata(db, dataDir, oldPath); err != nil {
			db.Close()
			_ = os.Remove(tempPath)
			return nil, err
		}
		if err := db.Close(); err != nil {
			_ = os.Remove(tempPath)
			return nil, err
		}
		if err := os.Rename(tempPath, newPath); err != nil {
			_ = os.Remove(tempPath)
			return nil, err
		}
	}

	db, err := openSQLite(newPath)
	if err != nil {
		return nil, err
	}
	if err := createSchema(db); err != nil {
		db.Close()
		return nil, err
	}
	if err := ensureRuntimeMetadata(db, dataDir, oldPath); err != nil {
		db.Close()
		return nil, err
	}

	mediaCollectionID, _ := getMeta(db, "legacy.media_collection_id")
	if mediaCollectionID == "" {
		mediaCollectionID = DefaultMediaCollectionID
	}
	authSecretHex, _ := getMeta(db, "auth.secret")
	authSecret, err := hex.DecodeString(authSecretHex)
	if err != nil || len(authSecret) == 0 {
		authSecret = []byte(authSecretHex)
	}
	legacyS3, _ := getLegacyS3Config(db)
	appStore := &Store{
		DB:                db,
		DataDir:           dataDir,
		MediaCollectionID: mediaCollectionID,
		AuthSecret:        authSecret,
		LegacyS3:          legacyS3,
	}
	if err := appStore.initLegacyS3Client(); err != nil {
		logger.Warn("[Store] legacy S3 client init failed: %v", err)
	}

	return appStore, nil
}

func openSQLite(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func createSchema(db *sql.DB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS migration_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS users (
			avatar TEXT DEFAULT '' NOT NULL,
			created TEXT NOT NULL,
			email TEXT DEFAULT '' NOT NULL,
			emailVisibility BOOLEAN DEFAULT FALSE NOT NULL,
			id TEXT PRIMARY KEY NOT NULL,
			lastLoginAlertSentAt TEXT DEFAULT '' NOT NULL,
			lastResetSentAt TEXT DEFAULT '' NOT NULL,
			lastVerificationSentAt TEXT DEFAULT '' NOT NULL,
			name TEXT DEFAULT '' NOT NULL,
			passwordHash TEXT NOT NULL,
			tokenKey TEXT NOT NULL,
			updated TEXT NOT NULL,
			username TEXT NOT NULL,
			verified BOOLEAN DEFAULT FALSE NOT NULL
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_users_username ON users(username)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email ON users(email) WHERE email != ''`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_users_tokenKey ON users(tokenKey)`,
		`CREATE TABLE IF NOT EXISTS diaries (
			content TEXT DEFAULT '' NOT NULL,
			created TEXT NOT NULL,
			date TEXT DEFAULT '' NOT NULL,
			id TEXT PRIMARY KEY NOT NULL,
			mood TEXT DEFAULT '' NOT NULL,
			owner TEXT DEFAULT '' NOT NULL,
			updated TEXT NOT NULL,
			weather TEXT DEFAULT '' NOT NULL,
			tags JSON DEFAULT '[]' NOT NULL,
			FOREIGN KEY(owner) REFERENCES users(id) ON DELETE CASCADE
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_diaries_date_owner ON diaries(date, owner)`,
		`CREATE INDEX IF NOT EXISTS idx_diaries_owner_date ON diaries(owner, date)`,
		`CREATE TABLE IF NOT EXISTS tags (
			created TEXT NOT NULL,
			id TEXT PRIMARY KEY NOT NULL,
			name TEXT DEFAULT '' NOT NULL,
			owner TEXT DEFAULT '' NOT NULL,
			updated TEXT NOT NULL,
			FOREIGN KEY(owner) REFERENCES users(id) ON DELETE CASCADE
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_tags_name_owner ON tags(name, owner)`,
		`CREATE TABLE IF NOT EXISTS media (
			alt TEXT DEFAULT '' NOT NULL,
			created TEXT NOT NULL,
			file TEXT DEFAULT '' NOT NULL,
			id TEXT PRIMARY KEY NOT NULL,
			name TEXT DEFAULT '' NOT NULL,
			owner TEXT DEFAULT '' NOT NULL,
			updated TEXT NOT NULL,
			diary JSON DEFAULT '[]' NOT NULL,
			deleted_at TEXT DEFAULT '' NOT NULL,
			FOREIGN KEY(owner) REFERENCES users(id) ON DELETE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_media_owner_created ON media(owner, created)`,
		// diary_images: 日记正文中实际引用的媒体，保存日记时按正文 URL 同步重建。
		`CREATE TABLE IF NOT EXISTS diary_images (
			diary_id TEXT NOT NULL,
			media_id TEXT NOT NULL,
			created TEXT NOT NULL,
			PRIMARY KEY (diary_id, media_id),
			FOREIGN KEY(diary_id) REFERENCES diaries(id) ON DELETE CASCADE,
			FOREIGN KEY(media_id) REFERENCES media(id) ON DELETE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_diary_images_media ON diary_images(media_id)`,
		`CREATE TABLE IF NOT EXISTS user_settings (
			created TEXT NOT NULL,
			encrypted BOOLEAN DEFAULT FALSE NOT NULL,
			id TEXT PRIMARY KEY NOT NULL,
			key TEXT DEFAULT '' NOT NULL,
			updated TEXT NOT NULL,
			user TEXT DEFAULT '' NOT NULL,
			value JSON DEFAULT NULL,
			FOREIGN KEY(user) REFERENCES users(id) ON DELETE CASCADE
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_user_settings_user_key ON user_settings(user, key)`,
		`CREATE INDEX IF NOT EXISTS idx_user_settings_key ON user_settings(key)`,
		`CREATE TABLE IF NOT EXISTS ai_conversations (
			created TEXT NOT NULL,
			id TEXT PRIMARY KEY NOT NULL,
			owner TEXT DEFAULT '' NOT NULL,
			title TEXT DEFAULT '' NOT NULL,
			updated TEXT NOT NULL,
			FOREIGN KEY(owner) REFERENCES users(id) ON DELETE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_ai_conversations_owner ON ai_conversations(owner)`,
		`CREATE INDEX IF NOT EXISTS idx_ai_conversations_updated ON ai_conversations(updated)`,
		`CREATE TABLE IF NOT EXISTS ai_messages (
			content TEXT DEFAULT '' NOT NULL,
			conversation TEXT DEFAULT '' NOT NULL,
			created TEXT NOT NULL,
			id TEXT PRIMARY KEY NOT NULL,
			owner TEXT DEFAULT '' NOT NULL,
			referenced_diaries JSON DEFAULT NULL,
			role TEXT DEFAULT '' NOT NULL,
			updated TEXT NOT NULL,
			FOREIGN KEY(owner) REFERENCES users(id) ON DELETE CASCADE,
			FOREIGN KEY(conversation) REFERENCES ai_conversations(id) ON DELETE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_ai_messages_conversation ON ai_messages(conversation)`,
		`CREATE INDEX IF NOT EXISTS idx_ai_messages_owner ON ai_messages(owner)`,
		`CREATE TABLE IF NOT EXISTS period_analyses (
			id TEXT PRIMARY KEY NOT NULL,
			owner TEXT DEFAULT '' NOT NULL,
			period TEXT DEFAULT '' NOT NULL,
			period_key TEXT DEFAULT '' NOT NULL,
			start_date TEXT DEFAULT '' NOT NULL,
			end_date TEXT DEFAULT '' NOT NULL,
			diary_count INTEGER DEFAULT 0 NOT NULL,
			summary TEXT DEFAULT '' NOT NULL,
			system_prompt TEXT DEFAULT '' NOT NULL,
			user_prefix TEXT DEFAULT '' NOT NULL,
			keywords TEXT DEFAULT '' NOT NULL,
			created TEXT NOT NULL,
			updated TEXT NOT NULL,
			FOREIGN KEY(owner) REFERENCES users(id) ON DELETE CASCADE
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_period_analyses_owner_period ON period_analyses(owner, period, period_key, start_date, end_date, keywords)`,
		`CREATE INDEX IF NOT EXISTS idx_period_analyses_owner ON period_analyses(owner)`,
		`CREATE TABLE IF NOT EXISTS backups (
			id TEXT PRIMARY KEY NOT NULL,
			owner TEXT DEFAULT '' NOT NULL,
			filename TEXT DEFAULT '' NOT NULL,
			filepath TEXT DEFAULT '' NOT NULL,
			size INTEGER DEFAULT 0 NOT NULL,
			s3_key TEXT DEFAULT '' NOT NULL,
			created TEXT NOT NULL,
			FOREIGN KEY(owner) REFERENCES users(id) ON DELETE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_backups_owner ON backups(owner, created DESC)`,
		`CREATE TABLE IF NOT EXISTS push_subscriptions (
			id TEXT PRIMARY KEY NOT NULL,
			owner TEXT DEFAULT '' NOT NULL,
			endpoint TEXT DEFAULT '' NOT NULL,
			p256dh TEXT DEFAULT '' NOT NULL,
			auth TEXT DEFAULT '' NOT NULL,
			created TEXT NOT NULL,
			updated TEXT NOT NULL,
			FOREIGN KEY(owner) REFERENCES users(id) ON DELETE CASCADE
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_push_subscriptions_owner_endpoint ON push_subscriptions(owner, endpoint)`,
		`CREATE INDEX IF NOT EXISTS idx_push_subscriptions_owner ON push_subscriptions(owner)`,
		`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES(1, datetime('now'))`,
	}
	// 照片位置记录随媒体表一并建立，见 media_location.go。
	for _, statement := range append(statements, mediaLocationSchema...) {
		if _, err := db.Exec(statement); err != nil {
			return err
		}
	}

	// ---- Migration v2: mood TEXT -> INTEGER ----
	{
		var currentVersion int
		_ = db.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&currentVersion)
		if currentVersion < 2 {
			// Map old emoji mood values to numeric: 😞=1, 😔=2, 😐=3, 😊=4, 🤩=5
			emojiToMood := map[string]int{
				"😞": 1, "😔": 2, "😐": 3, "😊": 4, "🤩": 5,
				// Legacy mappings from old configurable mood options
				"😌": 4, "🥳": 5, "💪": 5, "🤔": 3, "😴": 2, "😤": 1,
			}
			rows, err := db.Query(`SELECT id, mood FROM diaries WHERE mood != ''`)
			if err == nil {
				defer rows.Close()
				type moodUpdate struct {
					id   string
					mood int
				}
				var updates []moodUpdate
				for rows.Next() {
					var id, moodStr string
					if err := rows.Scan(&id, &moodStr); err != nil {
						continue
					}
					if m, ok := emojiToMood[moodStr]; ok {
						updates = append(updates, moodUpdate{id: id, mood: m})
					}
				}
				rows.Close()
				for _, u := range updates {
					_, _ = db.Exec(`UPDATE diaries SET mood = ? WHERE id = ?`, u.mood, u.id)
				}
			}
			// Recreate diaries table with INTEGER mood
			if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS diaries_new (
				content TEXT DEFAULT '' NOT NULL,
				created TEXT NOT NULL,
				date TEXT DEFAULT '' NOT NULL,
				id TEXT PRIMARY KEY NOT NULL,
				mood INTEGER DEFAULT 0 NOT NULL,
				owner TEXT DEFAULT '' NOT NULL,
				updated TEXT NOT NULL,
				weather TEXT DEFAULT '' NOT NULL,
				tags JSON DEFAULT '[]' NOT NULL,
				FOREIGN KEY(owner) REFERENCES users(id) ON DELETE CASCADE
			)`); err == nil {
				_, _ = db.Exec(`INSERT OR REPLACE INTO diaries_new(content, created, date, id, mood, owner, updated, weather, tags)
					SELECT content, created, date, id, CAST(CASE WHEN mood = '' THEN '0' ELSE mood END AS INTEGER), owner, updated, weather, tags FROM diaries`)
				_, _ = db.Exec(`DROP TABLE diaries`)
				_, _ = db.Exec(`ALTER TABLE diaries_new RENAME TO diaries`)
				_, _ = db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_diaries_date_owner ON diaries(date, owner)`)
				_, _ = db.Exec(`CREATE INDEX IF NOT EXISTS idx_diaries_owner_date ON diaries(owner, date)`)
			}
			_, _ = db.Exec(`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES(2, datetime('now'))`)
			logger.Info("[Store] migration v2 completed: mood TEXT -> INTEGER")
		}
	}

	// ---- Migration v3: add mood_states column ----
	{
		var currentVersion int
		_ = db.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&currentVersion)
		if currentVersion < 3 {
			var hasMoodStates bool
			_ = db.QueryRow(`SELECT 1 FROM pragma_table_info('diaries') WHERE name = 'mood_states'`).Scan(&hasMoodStates)
			if !hasMoodStates {
				if _, err := db.Exec(`ALTER TABLE diaries ADD COLUMN mood_states JSON DEFAULT '[]' NOT NULL`); err != nil {
					logger.Warn("[Store] failed to add mood_states column to diaries: %v", err)
				} else {
					logger.Info("[Store] diaries: added mood_states column")
				}
			}
			_, _ = db.Exec(`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES(3, datetime('now'))`)
			logger.Info("[Store] migration v3 completed: added mood_states column")
		}
	}

	// ---- Migration v4: add scenarios column ----
	{
		var currentVersion int
		_ = db.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&currentVersion)
		if currentVersion < 4 {
			var hasScenarios bool
			_ = db.QueryRow(`SELECT 1 FROM pragma_table_info('diaries') WHERE name = 'scenarios'`).Scan(&hasScenarios)
			if !hasScenarios {
				if _, err := db.Exec(`ALTER TABLE diaries ADD COLUMN scenarios JSON DEFAULT '[]' NOT NULL`); err != nil {
					logger.Warn("[Store] failed to add scenarios column to diaries: %v", err)
				} else {
					logger.Info("[Store] diaries: added scenarios column")
				}
			}
			_, _ = db.Exec(`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES(4, datetime('now'))`)
			logger.Info("[Store] migration v4 completed: added scenarios column")
		}
	}

	// ---- Migration v5: add city and temperature columns ----
	{
		var currentVersion int
		_ = db.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&currentVersion)
		if currentVersion < 5 {
			var hasCity bool
			_ = db.QueryRow(`SELECT 1 FROM pragma_table_info('diaries') WHERE name = 'city'`).Scan(&hasCity)
			if !hasCity {
				if _, err := db.Exec(`ALTER TABLE diaries ADD COLUMN city TEXT DEFAULT '' NOT NULL`); err != nil {
					logger.Warn("[Store] failed to add city column to diaries: %v", err)
				} else {
					logger.Info("[Store] diaries: added city column")
				}
			}
			var hasTempMin bool
			_ = db.QueryRow(`SELECT 1 FROM pragma_table_info('diaries') WHERE name = 'temp_min'`).Scan(&hasTempMin)
			if !hasTempMin {
				if _, err := db.Exec(`ALTER TABLE diaries ADD COLUMN temp_min REAL DEFAULT 0 NOT NULL`); err != nil {
					logger.Warn("[Store] failed to add temp_min column to diaries: %v", err)
				} else {
					logger.Info("[Store] diaries: added temp_min column")
				}
			}
			var hasTempMax bool
			_ = db.QueryRow(`SELECT 1 FROM pragma_table_info('diaries') WHERE name = 'temp_max'`).Scan(&hasTempMax)
			if !hasTempMax {
				if _, err := db.Exec(`ALTER TABLE diaries ADD COLUMN temp_max REAL DEFAULT 0 NOT NULL`); err != nil {
					logger.Warn("[Store] failed to add temp_max column to diaries: %v", err)
				} else {
					logger.Info("[Store] diaries: added temp_max column")
				}
			}
			_, _ = db.Exec(`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES(5, datetime('now'))`)
			logger.Info("[Store] migration v5 completed: added city and temperature columns")
		}
	}

	// ---- Migration v6: add content_updated column ----
	// 仅 content 真正变化时刷新，避免 metadata (weather/mood/tags/...) 变更导致向量重建
	{
		var currentVersion int
		_ = db.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&currentVersion)
		if currentVersion < 6 {
			var hasContentUpdated bool
			_ = db.QueryRow(`SELECT 1 FROM pragma_table_info('diaries') WHERE name = 'content_updated'`).Scan(&hasContentUpdated)
			if !hasContentUpdated {
				if _, err := db.Exec(`ALTER TABLE diaries ADD COLUMN content_updated TEXT DEFAULT '' NOT NULL`); err != nil {
					logger.Warn("[Store] failed to add content_updated column to diaries: %v", err)
				} else {
					// 回填：旧数据没有 content_updated，用 updated 作为初始值
					if _, err := db.Exec(`UPDATE diaries SET content_updated = updated WHERE content_updated = ''`); err != nil {
						logger.Warn("[Store] failed to backfill content_updated: %v", err)
					}
					logger.Info("[Store] diaries: added content_updated column")
				}
			}
			_, _ = db.Exec(`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES(6, datetime('now'))`)
			logger.Info("[Store] migration v6 completed: added content_updated column")
		}
	}

	// ---- Migration v7: diary_versions table ----
	// 日记版本管理：编辑会话首次保存前的旧内容快照，按保留期过期清理
	{
		var currentVersion int
		_ = db.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&currentVersion)
		if currentVersion < 7 {
			_, _ = db.Exec(`CREATE TABLE IF NOT EXISTS diary_versions (
				id TEXT PRIMARY KEY NOT NULL,
				owner TEXT NOT NULL,
				diary_id TEXT NOT NULL,
				date TEXT DEFAULT '' NOT NULL,
				edit_session_id TEXT NOT NULL,
				content TEXT DEFAULT '' NOT NULL,
				mood INTEGER DEFAULT 0 NOT NULL,
				mood_states JSON DEFAULT '[]' NOT NULL,
				scenarios JSON DEFAULT '[]' NOT NULL,
				weather TEXT DEFAULT '' NOT NULL,
				city TEXT DEFAULT '' NOT NULL,
				temp_min REAL DEFAULT 0 NOT NULL,
				temp_max REAL DEFAULT 0 NOT NULL,
				tags JSON DEFAULT '[]' NOT NULL,
				created TEXT NOT NULL,
				FOREIGN KEY(owner) REFERENCES users(id) ON DELETE CASCADE,
				FOREIGN KEY(diary_id) REFERENCES diaries(id) ON DELETE CASCADE
			)`)
			_, _ = db.Exec(`CREATE INDEX IF NOT EXISTS idx_diary_versions_lookup ON diary_versions(owner, diary_id, created)`)
			// 同一编辑会话只记一个版本
			_, _ = db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_diary_versions_session ON diary_versions(diary_id, edit_session_id)`)
			_, _ = db.Exec(`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES(7, datetime('now'))`)
			logger.Info("[Store] migration v7 completed: added diary_versions table")
		}
	}

	// ---- Migration v8: media soft delete ----
	// 媒体删除改为软删除，deleted_at 非空表示已移入回收站。
	{
		var currentVersion int
		_ = db.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&currentVersion)
		if currentVersion < 8 {
			var hasDeletedAt bool
			_ = db.QueryRow(`SELECT 1 FROM pragma_table_info('media') WHERE name = 'deleted_at'`).Scan(&hasDeletedAt)
			if !hasDeletedAt {
				_, _ = db.Exec(`ALTER TABLE media ADD COLUMN deleted_at TEXT DEFAULT '' NOT NULL`)
			}
			_, _ = db.Exec(`CREATE INDEX IF NOT EXISTS idx_media_owner_deleted_created ON media(owner, deleted_at, created)`)
			_, _ = db.Exec(`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES(8, datetime('now'))`)
			logger.Info("[Store] migration v8 completed: added media deleted_at column")
		}
	}

	// ---- Migration v9: diary_images 关联表 ----
	// 媒体与日记的关联不再依赖 media.diary JSON，改由正文中的媒体 URL 推导。
	// 老数据从 media.diary 与日记正文两处回填，保证升级后已有关联不丢。
	{
		var currentVersion int
		_ = db.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&currentVersion)
		if currentVersion < 9 {
			if err := backfillDiaryImages(db); err != nil {
				logger.Warn("[Store] diary_images backfill failed: %v", err)
			}
			_, _ = db.Exec(`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES(9, datetime('now'))`)
			logger.Info("[Store] migration v9 completed: added diary_images table")
		}
	}

	// ---- Migration v10: 打卡表 ----
	{
		var currentVersion int
		_ = db.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&currentVersion)
		if currentVersion < 10 {
			if err := migrateCheckinSchema(db); err != nil {
				return err
			}
			_, _ = db.Exec(`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES(10, datetime('now'))`)
			logger.Info("[Store] migration v10 completed: added checkins table")
		}
	}

	// period_analyses：v2 起改为按周期键（period_key，如 2026-W36 / 2026-09 / 2026）存储，
	// 与旧的"时间区间"存储不兼容，检测到旧表时直接重建（旧周期总结数据不迁移）。
	{
		var hasPeriodKey bool
		_ = db.QueryRow(`SELECT 1 FROM pragma_table_info('period_analyses') WHERE name = 'period_key'`).Scan(&hasPeriodKey)
		if !hasPeriodKey {
			if _, err := db.Exec(`DROP TABLE IF EXISTS period_analyses`); err == nil {
				_, _ = db.Exec(`CREATE TABLE IF NOT EXISTS period_analyses (
					id TEXT PRIMARY KEY NOT NULL,
					owner TEXT DEFAULT '' NOT NULL,
					period TEXT DEFAULT '' NOT NULL,
					period_key TEXT DEFAULT '' NOT NULL,
					start_date TEXT DEFAULT '' NOT NULL,
					end_date TEXT DEFAULT '' NOT NULL,
					diary_count INTEGER DEFAULT 0 NOT NULL,
					summary TEXT DEFAULT '' NOT NULL,
					system_prompt TEXT DEFAULT '' NOT NULL,
					user_prefix TEXT DEFAULT '' NOT NULL,
					keywords TEXT DEFAULT '' NOT NULL,
					created TEXT NOT NULL,
					updated TEXT NOT NULL,
					FOREIGN KEY(owner) REFERENCES users(id) ON DELETE CASCADE
				)`)
				_, _ = db.Exec(`DROP INDEX IF EXISTS idx_period_analyses_owner_period`)
				_, _ = db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_period_analyses_owner_period ON period_analyses(owner, period, period_key, start_date, end_date, keywords)`)
				_, _ = db.Exec(`CREATE INDEX IF NOT EXISTS idx_period_analyses_owner ON period_analyses(owner)`)
				logger.Info("[Store] period_analyses: rebuilt with period_key schema (legacy range-keyed rows dropped)")
			} else {
				logger.Warn("[Store] failed to rebuild period_analyses with period_key schema: %v", err)
			}
		}
	}

	// 重建唯一索引（使其包含 period_key）：旧索引若存在，先 drop 再重建
	{
		var idxSQL string
		_ = db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'index' AND name = 'idx_period_analyses_owner_period'`).Scan(&idxSQL)
		if idxSQL != "" && !strings.Contains(idxSQL, "period_key") {
			if _, err := db.Exec(`DROP INDEX idx_period_analyses_owner_period`); err == nil {
				_, _ = db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_period_analyses_owner_period ON period_analyses(owner, period, period_key, start_date, end_date, keywords)`)
			}
		}
	}

	// 实例级设置与节假日缓存（幂等迁移）
	if err := migrateSystemSettingsSchema(db); err != nil {
		return err
	}
	if err := migrateHolidaySchema(db); err != nil {
		return err
	}

	return nil
}

func migrateLegacyData(db *sql.DB, oldPath string) error {
	if !isLegacyDataDB(oldPath) {
		logger.Warn("[Store] legacy migration skipped: source is not a legacy database: path=%s", oldPath)
		return nil
	}

	quotedPath := strings.ReplaceAll(oldPath, "'", "''")
	if _, err := db.Exec("ATTACH DATABASE '" + quotedPath + "' AS legacy"); err != nil {
		return fmt.Errorf("attach legacy database: %w", err)
	}
	defer func() { _, _ = db.Exec("DETACH DATABASE legacy") }()

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	copyStatements := []struct {
		table     string
		statement string
	}{
		{"users", `INSERT OR IGNORE INTO users(avatar, created, email, emailVisibility, id, lastLoginAlertSentAt, lastResetSentAt, lastVerificationSentAt, name, passwordHash, tokenKey, updated, username, verified)
		 SELECT avatar, created, email, emailVisibility, id, lastLoginAlertSentAt, lastResetSentAt, lastVerificationSentAt, name, passwordHash, tokenKey, updated, username, verified FROM legacy.users`,
		},
		{"diaries", `INSERT OR IGNORE INTO diaries(content, created, date, id, mood, owner, updated, weather, tags)
		 SELECT content, created, date, id, mood, owner, updated, weather, COALESCE(tags, '[]') FROM legacy.diaries`,
		},
		{"tags", `INSERT OR IGNORE INTO tags(created, id, name, owner, updated)
		 SELECT created, id, name, owner, updated FROM legacy.tags`,
		},
		{"media", `INSERT OR IGNORE INTO media(alt, created, file, id, name, owner, updated, diary)
		 SELECT alt, created, file, id, name, owner, updated, COALESCE(diary, '[]') FROM legacy.media`,
		},
		{"user_settings", `INSERT OR IGNORE INTO user_settings(created, encrypted, id, key, updated, user, value)
		 SELECT created, encrypted, id, key, updated, user, value FROM legacy.user_settings`,
		},
		{"ai_conversations", `INSERT OR IGNORE INTO ai_conversations(created, id, owner, title, updated)
		 SELECT created, id, owner, title, updated FROM legacy.ai_conversations`,
		},
		{"ai_messages", `INSERT OR IGNORE INTO ai_messages(content, conversation, created, id, owner, referenced_diaries, role, updated)
		 SELECT content, conversation, created, id, owner, referenced_diaries, role, updated FROM legacy.ai_messages`,
		},
	}
	totalCopied := int64(0)
	for _, copyStatement := range copyStatements {
		result, err := tx.Exec(copyStatement.statement)
		if err != nil {
			if isMissingLegacyTableError(err) {
				logger.Warn("[Store] legacy migration skipped table: table=%s err=%v", copyStatement.table, err)
				continue
			}
			return fmt.Errorf("copy legacy %s: %w", copyStatement.table, err)
		}
		rowsCopied, _ := result.RowsAffected()
		totalCopied += rowsCopied
		logger.Info("[Store] legacy migration copied rows: table=%s rows=%d", copyStatement.table, rowsCopied)
	}

	mediaCollectionID := lookupLegacyCollectionID(tx, "media")
	if mediaCollectionID == "" {
		mediaCollectionID = DefaultMediaCollectionID
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO migration_meta(key, value) VALUES('legacy.media_collection_id', ?)`, mediaCollectionID); err != nil {
		return err
	}
	legacyS3, err := loadLegacyS3ConfigFromAttachedDB(tx)
	if err != nil {
		logger.Warn("[Store] failed to load legacy S3 settings during migration: %v", err)
	} else if legacyS3 != nil {
		legacyS3JSON, marshalErr := json.Marshal(legacyS3)
		if marshalErr == nil {
			if _, err := tx.Exec(`INSERT OR REPLACE INTO migration_meta(key, value) VALUES('legacy.s3', ?)`, string(legacyS3JSON)); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO migration_meta(key, value) VALUES('migration.source', 'legacy')`); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO migration_meta(key, value) VALUES('migration.completed_at', ?)`, nowString()); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit legacy migration: %w", err)
	}
	// 老库在 createSchema 阶段已记录 v9（此时还没有数据），复制完成后再回填一次关联。
	if err := backfillDiaryImages(db); err != nil {
		logger.Warn("[Store] failed to backfill diary_images after legacy migration: %v", err)
	}
	logger.Info("[Store] legacy migration committed: rows=%d mediaCollectionID=%s", totalCopied, mediaCollectionID)
	return nil
}

func lookupLegacyCollectionID(tx *sql.Tx, name string) string {
	var id string
	_ = tx.QueryRow(`SELECT id FROM legacy._collections WHERE name = ?`, name).Scan(&id)
	return id
}

func isMissingLegacyTableError(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") || strings.Contains(msg, "no such column")
}

// mediaURLPattern 匹配媒体文件访问 URL（/api/v1/files/media/<id>/<file>），
// 用于从日记正文推导出媒体关联。
var mediaURLPattern = regexp.MustCompile(`/api/v1/files/media/([A-Za-z0-9]+)/`)

// extractMediaIDs 返回正文中出现的媒体 ID（去重，保持首次出现顺序）。
func extractMediaIDs(content string) []string {
	if !strings.Contains(content, "/api/v1/files/media/") {
		return nil
	}
	matches := mediaURLPattern.FindAllStringSubmatch(content, -1)
	ids := make([]string, 0, len(matches))
	seen := make(map[string]struct{}, len(matches))
	for _, match := range matches {
		id := match[1]
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}

// backfillDiaryImages 把旧的 media.diary JSON 关系与日记正文中的媒体 URL
// 回填进 diary_images（幂等，可重复执行）。
func backfillDiaryImages(db *sql.DB) error {
	type mediaRef struct {
		mediaID string
		diaryID string
		owner   string
		created string
	}
	refs := make([]mediaRef, 0)

	rows, err := db.Query(`SELECT id, owner, created, diary FROM media WHERE diary != '' AND diary != '[]' AND diary != 'null'`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var mediaID, owner, created, raw string
		if err := rows.Scan(&mediaID, &owner, &created, &raw); err != nil {
			rows.Close()
			return err
		}
		for _, diaryID := range decodeStringSlice(raw) {
			refs = append(refs, mediaRef{mediaID: mediaID, diaryID: diaryID, owner: owner, created: created})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	rows, err = db.Query(`SELECT id, owner, created, content FROM diaries`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var diaryID, owner, created, content string
		if err := rows.Scan(&diaryID, &owner, &created, &content); err != nil {
			rows.Close()
			return err
		}
		for _, mediaID := range extractMediaIDs(content) {
			refs = append(refs, mediaRef{mediaID: mediaID, diaryID: diaryID, owner: owner, created: created})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	if len(refs) == 0 {
		return nil
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const insertRef = `INSERT OR IGNORE INTO diary_images(diary_id, media_id, created)
		SELECT d.id, m.id, ? FROM diaries d JOIN media m ON m.id = ?
		WHERE d.id = ? AND d.owner = ? AND m.owner = d.owner`
	for _, ref := range refs {
		if _, err := tx.Exec(insertRef, ref.created, ref.mediaID, ref.diaryID, ref.owner); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func ensureRuntimeMetadata(db *sql.DB, dataDir, oldPath string) error {
	secret, _ := getMeta(db, "auth.secret")
	if secret == "" {
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return err
		}
		if err := setMeta(db, "auth.secret", hex.EncodeToString(raw)); err != nil {
			return err
		}
	}
	mediaCollectionID, _ := getMeta(db, "legacy.media_collection_id")
	if mediaCollectionID == "" && fileExists(oldPath) && isLegacyDataDB(oldPath) {
		legacy, err := openSQLite(oldPath)
		if err == nil {
			var id string
			if scanErr := legacy.QueryRow(`SELECT id FROM _collections WHERE name = 'media'`).Scan(&id); scanErr == nil && id != "" {
				_ = setMeta(db, "legacy.media_collection_id", id)
			}
			legacy.Close()
		}
	}
	mediaCollectionID, _ = getMeta(db, "legacy.media_collection_id")
	if mediaCollectionID == "" {
		return setMeta(db, "legacy.media_collection_id", DefaultMediaCollectionID)
	}
	legacyS3Raw, _ := getMeta(db, "legacy.s3")
	if legacyS3Raw == "" && fileExists(oldPath) && isLegacyDataDB(oldPath) {
		legacyS3, err := loadLegacyS3ConfigFromPath(oldPath)
		if err == nil && legacyS3 != nil {
			if payload, marshalErr := json.Marshal(legacyS3); marshalErr == nil {
				_ = setMeta(db, "legacy.s3", string(payload))
			}
		}
	}
	legacyS3, err := getLegacyS3Config(db)
	if err != nil {
		return err
	}
	return ensureImageUploadSettings(db, dataDir, legacyS3)
}

func ensureImageUploadSettings(db *sql.DB, dataDir string, legacyS3 *LegacyS3Config) error {
	rows, err := db.Query(`SELECT id FROM users`)
	if err != nil {
		return err
	}
	userIDs := make([]string, 0)
	for rows.Next() {
		var userID string
		if err := rows.Scan(&userID); err != nil {
			rows.Close()
			return err
		}
		userIDs = append(userIDs, userID)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	defaultLocalPath := filepath.Join(dataDir, "storage", DefaultMediaCollectionID)
	for _, userID := range userIDs {
		if err := insertUserSettingIfMissing(db, userID, "image_upload.local.path", defaultLocalPath, false); err != nil {
			return err
		}
		if legacyS3 != nil {
			if err := insertUserSettingIfMissing(db, userID, "image_upload.s3.bucket", legacyS3.Bucket, false); err != nil {
				return err
			}
			if err := insertUserSettingIfMissing(db, userID, "image_upload.s3.region", legacyS3.Region, false); err != nil {
				return err
			}
			if err := insertUserSettingIfMissing(db, userID, "image_upload.s3.endpoint", legacyS3.Endpoint, false); err != nil {
				return err
			}
			if err := insertUserSettingIfMissing(db, userID, "image_upload.s3.access_key", legacyS3.AccessKey, true); err != nil {
				return err
			}
			if err := insertUserSettingIfMissing(db, userID, "image_upload.s3.secret", legacyS3.Secret, true); err != nil {
				return err
			}
			if err := insertUserSettingIfMissing(db, userID, "image_upload.s3.force_path_style", legacyS3.ForcePathStyle, false); err != nil {
				return err
			}
		}

		provider, err := getUserSettingRaw(db, userID, "image_upload.provider")
		if err != nil {
			return err
		}
		if settingHasValue(provider) {
			continue
		}

		selectedProvider := "local"
		if userSettingBoolValue(db, userID, "chevereto.enabled") || (userSettingStringValue(db, userID, "chevereto.domain") != "" && userSettingStringValue(db, userID, "chevereto.api_key") != "") {
			selectedProvider = "chevereto"
		} else if legacyS3 != nil {
			selectedProvider = "s3"
		}

		if err := insertUserSettingIfMissing(db, userID, "image_upload.provider", selectedProvider, false); err != nil {
			return err
		}
	}

	return nil
}

func insertUserSettingIfMissing(db *sql.DB, userID, key string, value any, encrypted bool) error {
	raw, err := getUserSettingRaw(db, userID, key)
	if err != nil {
		return err
	}
	if settingHasValue(raw) {
		return nil
	}
	id, err := GenerateID()
	if err != nil {
		return err
	}
	now := nowString()
	_, err = db.Exec(`INSERT OR IGNORE INTO user_settings(created, encrypted, id, key, updated, user, value) VALUES(?, ?, ?, ?, ?, ?, ?)`, now, encrypted, id, key, now, userID, encodeJSON(value))
	return err
}

func getUserSettingRaw(db *sql.DB, userID, key string) (string, error) {
	var raw sql.NullString
	err := db.QueryRow(`SELECT value FROM user_settings WHERE user = ? AND key = ?`, userID, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !raw.Valid {
		return "", nil
	}
	return raw.String, nil
}

func settingHasValue(raw string) bool {
	if strings.TrimSpace(raw) == "" || raw == "null" {
		return false
	}
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return strings.TrimSpace(raw) != ""
	}
	switch typed := value.(type) {
	case nil:
		return false
	case string:
		return strings.TrimSpace(typed) != ""
	default:
		return true
	}
}

func userSettingStringValue(db *sql.DB, userID, key string) string {
	raw, err := getUserSettingRaw(db, userID, key)
	if err != nil || strings.TrimSpace(raw) == "" || raw == "null" {
		return ""
	}
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return raw
	}
	return anyToString(value)
}

func userSettingBoolValue(db *sql.DB, userID, key string) bool {
	raw, err := getUserSettingRaw(db, userID, key)
	if err != nil || strings.TrimSpace(raw) == "" || raw == "null" {
		return false
	}
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return false
	}
	return anyToBool(value)
}

func loadLegacyS3ConfigFromAttachedDB(tx *sql.Tx) (*LegacyS3Config, error) {
	var raw string
	err := tx.QueryRow(`SELECT value FROM legacy._params WHERE key = 'settings'`).Scan(&raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return parseLegacyS3Config(raw)
}

func loadLegacyS3ConfigFromPath(path string) (*LegacyS3Config, error) {
	db, err := openSQLite(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	var raw string
	err = db.QueryRow(`SELECT value FROM _params WHERE key = 'settings'`).Scan(&raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return parseLegacyS3Config(raw)
}

func parseLegacyS3Config(raw string) (*LegacyS3Config, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var settings struct {
		S3 LegacyS3Config `json:"s3"`
	}
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		return nil, err
	}
	if !settings.S3.Enabled {
		return nil, nil
	}
	if settings.S3.Bucket == "" || settings.S3.Region == "" || settings.S3.AccessKey == "" || settings.S3.Secret == "" {
		return nil, nil
	}
	return &settings.S3, nil
}

func getLegacyS3Config(db *sql.DB) (*LegacyS3Config, error) {
	raw, err := getMeta(db, "legacy.s3")
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil, err
	}
	var cfg LegacyS3Config
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, err
	}
	if !cfg.Enabled || cfg.Bucket == "" {
		return nil, nil
	}
	return &cfg, nil
}

func backupLegacyData(dataDir, oldPath string) (string, error) {
	backupDir := filepath.Join(dataDir, "backups", "pre-native-migration-"+time.Now().UTC().Format("20060102-150405"))
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return "", err
	}
	if err := copyFile(oldPath, filepath.Join(backupDir, LegacyDatabaseName)); err != nil {
		return "", err
	}
	logsPath := filepath.Join(dataDir, "logs.db")
	if fileExists(logsPath) {
		_ = copyFile(logsPath, filepath.Join(backupDir, "logs.db"))
	}
	return backupDir, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func isLegacyDataDB(path string) bool {
	db, err := openSQLite(path)
	if err != nil {
		return false
	}
	defer db.Close()
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name IN ('_collections', '_migrations')`).Scan(&count); err != nil {
		return false
	}
	return count > 0
}

func getMeta(db *sql.DB, key string) (string, error) {
	var value string
	err := db.QueryRow(`SELECT value FROM migration_meta WHERE key = ?`, key).Scan(&value)
	return value, err
}

func setMeta(db *sql.DB, key, value string) error {
	_, err := db.Exec(`INSERT INTO migration_meta(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func nowString() string {
	return time.Now().UTC().Format("2006-01-02 15:04:05.000Z")
}

func GenerateID() (string, error) {
	buf := make([]byte, 7)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "r" + hex.EncodeToString(buf), nil
}

func GenerateTokenKey() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func encodeJSON(value any) string {
	if value == nil {
		return "null"
	}
	bytes, err := json.Marshal(value)
	if err != nil {
		return "null"
	}
	return string(bytes)
}

func decodeStringSlice(raw string) []string {
	if raw == "" || raw == "null" {
		return []string{}
	}
	var values []string
	if err := json.Unmarshal([]byte(raw), &values); err == nil {
		return values
	}
	var single string
	if err := json.Unmarshal([]byte(raw), &single); err == nil && single != "" {
		return []string{single}
	}
	return []string{}
}

func (s *Store) Close() error {
	if s == nil || s.DB == nil {
		return nil
	}
	return s.DB.Close()
}

func (s *Store) Transaction(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) GetUserByID(id string) (*User, error) {
	return scanUser(s.DB.QueryRow(`SELECT avatar, created, email, emailVisibility, id, lastLoginAlertSentAt, lastResetSentAt, lastVerificationSentAt, name, passwordHash, tokenKey, updated, username, verified FROM users WHERE id = ?`, id))
}

func (s *Store) GetUserByIdentity(identity string) (*User, error) {
	identity = strings.TrimSpace(identity)
	return scanUser(s.DB.QueryRow(`SELECT avatar, created, email, emailVisibility, id, lastLoginAlertSentAt, lastResetSentAt, lastVerificationSentAt, name, passwordHash, tokenKey, updated, username, verified FROM users WHERE username = ? OR email = ? LIMIT 1`, identity, identity))
}

func (s *Store) CreateUser(username, email, passwordHash string) (*User, error) {
	id, err := GenerateID()
	if err != nil {
		return nil, err
	}
	tokenKey, err := GenerateTokenKey()
	if err != nil {
		return nil, err
	}
	now := nowString()
	_, err = s.DB.Exec(`INSERT INTO users(avatar, created, email, emailVisibility, id, lastLoginAlertSentAt, lastResetSentAt, lastVerificationSentAt, name, passwordHash, tokenKey, updated, username, verified) VALUES('', ?, ?, false, ?, '', '', '', '', ?, ?, ?, ?, false)`, now, email, id, passwordHash, tokenKey, now, username)
	if err != nil {
		return nil, err
	}
	return s.GetUserByID(id)
}

func scanUser(row interface{ Scan(dest ...any) error }) (*User, error) {
	user := &User{}
	err := row.Scan(&user.Avatar, &user.Created, &user.Email, &user.EmailVisibility, &user.ID, &user.LastLoginAlertSentAt, &user.LastResetSentAt, &user.LastVerificationSentAt, &user.Name, &user.PasswordHash, &user.TokenKey, &user.Updated, &user.Username, &user.Verified)
	if err != nil {
		return nil, err
	}
	return user, nil
}

func (s *Store) UpsertDiary(owner, date, content string, mood *int, moodStates *[]string, scenarios *[]string, tags *[]string, weather *string, city *string, tempMin, tempMax *float64) (*Diary, bool, error) {
	return s.UpsertDiaryWithSession(owner, date, content, mood, moodStates, scenarios, tags, weather, city, tempMin, tempMax, "")
}

// UpsertDiaryWithSession 与 UpsertDiary 相同，但 editSessionID 非空且正文发生变化时，
// 会在覆盖前把旧内容快照为一个版本（同一编辑会话只记一次）。
// 仅编辑页保存应传入会话 ID；memos/MCP/导入等其他写入口传空，不产生版本。
func (s *Store) UpsertDiaryWithSession(owner, date, content string, mood *int, moodStates *[]string, scenarios *[]string, tags *[]string, weather *string, city *string, tempMin, tempMax *float64, editSessionID string) (*Diary, bool, error) {
	start, end := dayRange(date)
	existing, err := s.GetDiaryByDate(owner, start, end)
	if err == nil && existing != nil {
		m := existing.Mood
		if mood != nil {
			m = *mood
		}
		ms := existing.MoodStates
		if moodStates != nil {
			ms = *moodStates
		}
		sc := existing.Scenarios
		if scenarios != nil {
			sc = *scenarios
		}
		tg := existing.Tags
		if tags != nil {
			tg = *tags
		}
		w := existing.Weather
		if weather != nil {
			w = *weather
		}
		c := existing.City
		if city != nil {
			c = *city
		}
		tmin, tmax := existing.TempMin, existing.TempMax
		if tempMin != nil {
			tmin = *tempMin
		}
		if tempMax != nil {
			tmax = *tempMax
		}
		now := nowString()
		// content_updated 仅在 content 真正变化时刷新，metadata 变更不影响
		contentUpdated := existing.ContentUpdated
		if content != existing.Content {
			contentUpdated = now
			// 编辑会话首次修改正文前快照旧内容（同会话由唯一索引去重）；失败不阻断保存
			if editSessionID != "" {
				if verr := s.recordDiaryVersion(existing, editSessionID); verr != nil {
					logger.Warn("[Store] failed to record diary version: %v", verr)
				}
			}
		}
		_, err := s.DB.Exec(`UPDATE diaries SET content = ?, content_updated = ?, mood = ?, mood_states = ?, scenarios = ?, weather = ?, city = ?, temp_min = ?, temp_max = ?, tags = ?, updated = ? WHERE id = ? AND owner = ?`, content, contentUpdated, m, encodeJSON(ms), encodeJSON(sc), w, c, tmin, tmax, encodeJSON(normalizeTags(tg)), now, existing.ID, owner)
		if err != nil {
			return nil, false, err
		}
		// 正文变化时同步媒体关联；失败只记录，不阻断保存
		if content != existing.Content {
			if serr := s.SyncDiaryImages(owner, existing.ID, content); serr != nil {
				logger.Warn("[Store] failed to sync diary images: %v", serr)
			}
		}
		diary, err := s.GetDiaryByID(existing.ID)
		return diary, false, err
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}
	m := 0
	if mood != nil {
		m = *mood
	}
	ms := []string{}
	if moodStates != nil {
		ms = *moodStates
	}
	sc := []string{}
	if scenarios != nil {
		sc = *scenarios
	}
	tg := []string{}
	if tags != nil {
		tg = *tags
	}
	w := ""
	if weather != nil {
		w = *weather
	}
	c := ""
	if city != nil {
		c = *city
	}
	var tmin, tmax float64
	if tempMin != nil {
		tmin = *tempMin
	}
	if tempMax != nil {
		tmax = *tempMax
	}
	id, err := GenerateID()
	if err != nil {
		return nil, false, err
	}
	now := nowString()
	_, err = s.DB.Exec(`INSERT INTO diaries(content, content_updated, created, date, id, mood, mood_states, scenarios, owner, updated, weather, city, temp_min, temp_max, tags) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, content, now, now, date+" 00:00:00.000Z", id, m, encodeJSON(ms), encodeJSON(sc), owner, now, w, c, tmin, tmax, encodeJSON(normalizeTags(tg)))
	if err != nil {
		return nil, true, err
	}
	if serr := s.SyncDiaryImages(owner, id, content); serr != nil {
		logger.Warn("[Store] failed to sync diary images: %v", serr)
	}
	diary, err := s.GetDiaryByID(id)
	return diary, true, err
}

// UpsertDiaryWeather updates only weather fields of an existing diary,
// or creates a new entry with empty content. Content is never overwritten.
func (s *Store) UpsertDiaryWeather(owner, date, weather, city string, tempMin, tempMax float64) (*Diary, error) {
	start, end := dayRange(date)
	existing, err := s.GetDiaryByDate(owner, start, end)
	if err == nil && existing != nil {
		now := nowString()
		_, err := s.DB.Exec(`UPDATE diaries SET weather = ?, city = ?, temp_min = ?, temp_max = ?, updated = ? WHERE id = ? AND owner = ?`, weather, city, tempMin, tempMax, now, existing.ID, owner)
		if err != nil {
			return nil, err
		}
		return s.GetDiaryByID(existing.ID)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	id, err := GenerateID()
	if err != nil {
		return nil, err
	}
	now := nowString()
	_, err = s.DB.Exec(`INSERT INTO diaries(content, content_updated, created, date, id, mood, mood_states, scenarios, owner, updated, weather, city, temp_min, temp_max, tags) VALUES('', ?, ?, ?, ?, 0, '[]', '[]', ?, ?, ?, ?, ?, ?, '[]')`, now, now, date+" 00:00:00.000Z", id, owner, now, weather, city, tempMin, tempMax)
	if err != nil {
		return nil, err
	}
	return s.GetDiaryByID(id)
}

func (s *Store) GetDiaryByDate(owner, start, end string) (*Diary, error) {
	return scanDiary(s.DB.QueryRow(`SELECT content, content_updated, created, date, id, mood, mood_states, scenarios, owner, updated, weather, city, temp_min, temp_max, tags FROM diaries WHERE date >= ? AND date <= ? AND owner = ? LIMIT 1`, start, end, owner))
}

// GetDiariesByMonthDay returns diaries from previous years that share the
// same month-and-day as the provided YYYY-MM-DD date, but exclude the provided
// date itself so only "往年今日" entries are returned.
func (s *Store) GetDiariesByMonthDay(owner, dateStr string) ([]*Diary, error) {
	if len(dateStr) < 10 {
		return []*Diary{}, nil
	}
	monthDay := dateStr[5:10] // MM-DD
	rows, err := s.DB.Query(
		`SELECT content, content_updated, created, date, id, mood, mood_states, scenarios, owner, updated, weather, city, temp_min, temp_max, tags
		 FROM diaries
		 WHERE owner = ? AND substr(date, 6, 5) = ? AND substr(date, 1, 10) != ?
		 ORDER BY date DESC`,
		owner, monthDay, dateStr,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanDiaries(rows)
}

// GetRandomDiary returns a single random diary from the user's collection that
// has non-trivial content (at least one of content, mood, weather populated
// or has tags). Passing a non-empty excludeDate avoids returning the same-day
// entry on successive calls (例如, 今日日期被排除).
func (s *Store) GetRandomDiary(owner, excludeDate string) (*Diary, error) {
	where := "WHERE owner = ?"
	args := []any{owner}
	if excludeDate != "" && len(excludeDate) >= 10 {
		where += " AND substr(date, 1, 10) != ?"
		args = append(args, excludeDate[:10])
	}
	// 偏好有内容的日记： content 非空 或 mood 非空 或 weather 非空 或 tags != '[]'
	where += " AND (trim(content) != '' OR mood != 0 OR trim(weather) != '' OR tags != '[]')"
	// SQLite 的 RANDOM() 返回 -9223372036854775808 到 9223372036854775807，取一条
	rows, err := s.DB.Query(
		`SELECT content, content_updated, created, date, id, mood, mood_states, scenarios, owner, updated, weather, city, temp_min, temp_max, tags
		 FROM diaries `+where+`
		 ORDER BY RANDOM() LIMIT 1`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	diaries, err := scanDiaries(rows)
	if err != nil {
		return nil, err
	}
	if len(diaries) == 0 {
		return nil, sql.ErrNoRows
	}
	return diaries[0], nil
}

func (s *Store) GetDiaryByID(id string) (*Diary, error) {
	return scanDiary(s.DB.QueryRow(`SELECT content, content_updated, created, date, id, mood, mood_states, scenarios, owner, updated, weather, city, temp_min, temp_max, tags FROM diaries WHERE id = ?`, id))
}

func (s *Store) DeleteDiary(id, owner string) error {
	result, err := s.DB.Exec(`DELETE FROM diaries WHERE id = ? AND owner = ?`, id, owner)
	if err != nil {
		return err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// applyDiaryPatch returns a copy of existing with the provided fields overwritten.
// Nil pointer fields are left unchanged. tags_op controls how Tags are merged.
func applyDiaryPatch(existing *Diary, p DiaryPatch) *Diary {
	d := *existing
	if p.Content != nil {
		content := *p.Content
		if p.ContentFormat == "html" {
			content = plainToHTML(content)
		}
		if content != existing.Content {
			d.ContentUpdated = nowString()
		}
		d.Content = content
	}
	if p.Mood != nil {
		d.Mood = *p.Mood
	}
	if p.MoodStates != nil {
		d.MoodStates = *p.MoodStates
	}
	if p.Scenarios != nil {
		d.Scenarios = *p.Scenarios
	}
	if p.Weather != nil {
		d.Weather = *p.Weather
	}
	if p.City != nil {
		d.City = *p.City
	}
	if p.TempMin != nil {
		d.TempMin = *p.TempMin
	}
	if p.TempMax != nil {
		d.TempMax = *p.TempMax
	}
	if p.Tags != nil {
		op := p.TagsOp
		if op == "" {
			op = "replace"
		}
		switch op {
		case "merge":
			merged := append([]string{}, existing.Tags...)
			merged = append(merged, *p.Tags...)
			d.Tags = normalizeTags(merged)
		case "remove":
			removeSet := make(map[string]struct{}, len(*p.Tags))
			for _, t := range *p.Tags {
				removeSet[strings.TrimSpace(t)] = struct{}{}
			}
			kept := make([]string, 0, len(existing.Tags))
			for _, t := range existing.Tags {
				if _, drop := removeSet[t]; !drop {
					kept = append(kept, t)
				}
			}
			d.Tags = normalizeTags(kept)
		default: // replace
			d.Tags = normalizeTags(*p.Tags)
		}
	}
	return &d
}

// plainToHTML converts plain text into simple HTML: blank-line separated blocks
// become <p>, single newlines become <br>.
func plainToHTML(s string) string {
	s = strings.Trim(s, "\n")
	if s == "" {
		return ""
	}
	blocks := strings.Split(s, "\n\n")
	var b strings.Builder
	for _, blk := range blocks {
		blk = strings.TrimSpace(blk)
		if blk == "" {
			continue
		}
		escaped := html.EscapeString(blk)
		escaped = strings.ReplaceAll(escaped, "\n", "<br>\n")
		b.WriteString("<p>")
		b.WriteString(escaped)
		b.WriteString("</p>\n")
	}
	return b.String()
}

// UpdateDiaryByID applies a partial patch to a single diary owned by owner.
func (s *Store) UpdateDiaryByID(id, owner string, p DiaryPatch) (*Diary, error) {
	existing, err := s.GetDiaryByID(id)
	if err != nil {
		return nil, err
	}
	if existing.Owner != owner {
		return nil, sql.ErrNoRows
	}
	updated := applyDiaryPatch(existing, p)
	now := nowString()
	if _, err := s.DB.Exec(`UPDATE diaries SET content = ?, content_updated = ?, mood = ?, mood_states = ?, scenarios = ?, weather = ?, city = ?, temp_min = ?, temp_max = ?, tags = ?, updated = ? WHERE id = ? AND owner = ?`,
		updated.Content, updated.ContentUpdated, updated.Mood, encodeJSON(updated.MoodStates), encodeJSON(updated.Scenarios), updated.Weather, updated.City, updated.TempMin, updated.TempMax, encodeJSON(normalizeTags(updated.Tags)), now, id, owner); err != nil {
		return nil, err
	}
	if updated.Content != existing.Content {
		if serr := s.SyncDiaryImages(owner, id, updated.Content); serr != nil {
			logger.Warn("[Store] failed to sync diary images: %v", serr)
		}
	}
	return s.GetDiaryByID(id)
}

// resolveBatchTargets expands a BatchTargets selector into a de-duplicated,
// owner-scoped list of diary IDs.
func (s *Store) resolveBatchTargets(owner string, t BatchTargets) ([]string, error) {
	seen := make(map[string]struct{})
	ids := make([]string, 0)
	add := func(found []string) {
		for _, id := range found {
			if _, ok := seen[id]; !ok {
				seen[id] = struct{}{}
				ids = append(ids, id)
			}
		}
	}
	if len(t.IDs) > 0 {
		for _, id := range t.IDs {
			id = strings.TrimSpace(id)
			if id != "" {
				if _, ok := seen[id]; !ok {
					seen[id] = struct{}{}
					ids = append(ids, id)
				}
			}
		}
		return ids, nil
	}
	if t.DateRange != nil {
		start := strings.TrimSpace(t.DateRange.Start) + " 00:00:00.000Z"
		end := strings.TrimSpace(t.DateRange.End) + " 23:59:59.999Z"
		found, err := s.ListDiaryIDs(owner, start, end)
		if err != nil {
			return nil, err
		}
		add(found)
		return ids, nil
	}
	if t.Tag != "" {
		found, err := s.ListDiaryIDsByTag(owner, t.Tag)
		if err != nil {
			return nil, err
		}
		add(found)
		return ids, nil
	}
	if t.Scenario != "" {
		found, err := s.SearchDiaryIDs(owner, "", t.Scenario, 10000)
		if err != nil {
			return nil, err
		}
		add(found)
		return ids, nil
	}
	if t.Query != "" {
		found, err := s.SearchDiaryIDs(owner, t.Query, "", 10000)
		if err != nil {
			return nil, err
		}
		add(found)
		return ids, nil
	}
	return ids, nil
}

// queryIDs 执行只返回 id 列的查询，避免为拿到 ID 而把正文一起读进内存。
func (s *Store) queryIDs(query string, args ...any) ([]string, error) {
	rows, err := s.DB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ListDiaryIDs 返回日期范围内（start/end 可为空）的日记 ID，供批量操作解析目标用。
func (s *Store) ListDiaryIDs(owner, start, end string) ([]string, error) {
	query := `SELECT id FROM diaries WHERE owner = ?`
	args := []any{owner}
	if start != "" {
		query += ` AND date >= ?`
		args = append(args, start)
	}
	if end != "" {
		query += ` AND date <= ?`
		args = append(args, end)
	}
	query += ` ORDER BY date DESC`
	return s.queryIDs(query, args...)
}

// SearchDiaryIDs 与 SearchDiaries 条件一致，但只查 ID 列。
func (s *Store) SearchDiaryIDs(owner, query, scenario string, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 50
	}
	where := "WHERE owner = ?"
	args := []any{owner}
	if query != "" {
		searchPattern := "%" + query + "%"
		where += " AND (content LIKE ? OR tags LIKE ?)"
		args = append(args, searchPattern, searchPattern)
	}
	if scenario != "" {
		where += " AND scenarios LIKE ?"
		args = append(args, "%\""+scenario+"\"%")
	}
	args = append(args, limit)
	return s.queryIDs(`SELECT id FROM diaries `+where+` ORDER BY date DESC LIMIT ?`, args...)
}

// ListDiaryIDsByTag 返回带指定标签的日记 ID。
func (s *Store) ListDiaryIDsByTag(owner, tag string) ([]string, error) {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return []string{}, nil
	}
	return s.queryIDs(`SELECT d.id FROM diaries d, json_each(d.tags) j WHERE d.owner = ? AND j.value = ? ORDER BY d.date DESC`, owner, tag)
}

// BatchUpdateDiaries applies one patch to many diaries in a single transaction.
// DryRun resolves the targets and returns ok/skipped without writing.
// ContinueOnError records a per-item error and proceeds instead of aborting.
func (s *Store) BatchUpdateDiaries(owner string, t BatchTargets, p DiaryPatch, o BatchOpts) ([]BatchResult, error) {
	if o.TagsOp != "" {
		p.TagsOp = o.TagsOp
	}
	if o.ContentFormat != "" {
		p.ContentFormat = o.ContentFormat
	}
	ids, err := s.resolveBatchTargets(owner, t)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return []BatchResult{}, nil
	}
	if o.DryRun {
		results := make([]BatchResult, 0, len(ids))
		for _, id := range ids {
			results = append(results, BatchResult{ID: id, Status: "ok"})
		}
		return results, nil
	}

	results := make([]BatchResult, 0, len(ids))
	tx, err := s.DB.BeginTx(context.Background(), nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var firstErr error
	for _, id := range ids {
		row := tx.QueryRow(`SELECT content, content_updated, created, date, id, mood, mood_states, scenarios, owner, updated, weather, city, temp_min, temp_max, tags FROM diaries WHERE id = ? AND owner = ?`, id, owner)
		existing, err := scanDiary(row)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				results = append(results, BatchResult{ID: id, Status: "skipped"})
				continue
			}
			if !o.ContinueOnError {
				firstErr = err
				break
			}
			results = append(results, BatchResult{ID: id, Status: "error", Error: err.Error()})
			continue
		}
		updated := applyDiaryPatch(existing, p)
		if _, err := tx.Exec(`UPDATE diaries SET content = ?, content_updated = ?, mood = ?, mood_states = ?, scenarios = ?, weather = ?, city = ?, temp_min = ?, temp_max = ?, tags = ?, updated = ? WHERE id = ? AND owner = ?`,
			updated.Content, updated.ContentUpdated, updated.Mood, encodeJSON(updated.MoodStates), encodeJSON(updated.Scenarios), updated.Weather, updated.City, updated.TempMin, updated.TempMax, encodeJSON(normalizeTags(updated.Tags)), nowString(), id, owner); err != nil {
			if !o.ContinueOnError {
				firstErr = err
				break
			}
			results = append(results, BatchResult{ID: id, Status: "error", Error: err.Error()})
			continue
		}
		if updated.Content != existing.Content {
			if serr := syncDiaryImagesTx(tx, owner, id, updated.Content); serr != nil {
				if !o.ContinueOnError {
					firstErr = serr
					break
				}
				results = append(results, BatchResult{ID: id, Status: "error", Error: serr.Error()})
				continue
			}
		}
		results = append(results, BatchResult{ID: id, Status: "ok"})
	}

	if firstErr != nil {
		_ = tx.Rollback()
		return nil, firstErr
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return results, nil
}

// BatchDeleteDiaries deletes many diaries in a single transaction, scoped to owner.
func (s *Store) BatchDeleteDiaries(owner string, ids []string) ([]BatchResult, error) {
	results := make([]BatchResult, 0, len(ids))
	tx, err := s.DB.BeginTx(context.Background(), nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var firstErr error
	for _, id := range ids {
		res, err := tx.Exec(`DELETE FROM diaries WHERE id = ? AND owner = ?`, id, owner)
		if err != nil {
			firstErr = err
			break
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			results = append(results, BatchResult{ID: id, Status: "skipped"})
		} else {
			results = append(results, BatchResult{ID: id, Status: "ok"})
		}
	}
	if firstErr != nil {
		_ = tx.Rollback()
		return nil, firstErr
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return results, nil
}

// BatchCreateDiaries inserts many diaries in a single transaction. The
// diaries table enforces UNIQUE(date, owner), so this is create-with-skip:
// an item whose date already has an entry is reported as "skipped" and left
// untouched — use BatchUpdateDiaries to modify existing entries. Each item
// must carry a YYYY-MM-DD date. Use opts.DryRun to validate and preview
// conflicts without writing; opts.ContinueOnError records a per-item error
// and proceeds instead of aborting the whole transaction.
func (s *Store) BatchCreateDiaries(owner string, items []DiaryCreateInput, opts BatchOpts) ([]BatchResult, error) {
	if len(items) == 0 {
		return []BatchResult{}, nil
	}
	for i := range items {
		date := strings.TrimSpace(items[i].Date)
		if _, err := time.Parse("2006-01-02", date); err != nil {
			return nil, fmt.Errorf("item %d: date must be YYYY-MM-DD, got %q", i, items[i].Date)
		}
		if items[i].Mood != nil && (*items[i].Mood < 0 || *items[i].Mood > 5) {
			return nil, fmt.Errorf("item %d: mood must be between 0 and 5", i)
		}
		if items[i].ContentFormat != "" && items[i].ContentFormat != "text" && items[i].ContentFormat != "html" {
			return nil, fmt.Errorf("item %d: content_format must be 'text' or 'html'", i)
		}
		if items[i].TagsOp != "" && items[i].TagsOp != "replace" && items[i].TagsOp != "merge" && items[i].TagsOp != "remove" {
			return nil, fmt.Errorf("item %d: tags_op must be 'replace', 'merge' or 'remove'", i)
		}
	}
	existingID := func(tx *sql.Tx, date string) string {
		var id string
		var err error
		if tx != nil {
			err = tx.QueryRow(`SELECT id FROM diaries WHERE date = ? AND owner = ?`, date+" 00:00:00.000Z", owner).Scan(&id)
		} else {
			err = s.DB.QueryRow(`SELECT id FROM diaries WHERE date = ? AND owner = ?`, date+" 00:00:00.000Z", owner).Scan(&id)
		}
		if err != nil {
			return ""
		}
		return id
	}
	if opts.DryRun {
		results := make([]BatchResult, 0, len(items))
		for _, it := range items {
			date := strings.TrimSpace(it.Date)
			if id := existingID(nil, date); id != "" {
				results = append(results, BatchResult{ID: id, Status: "skipped"})
			} else {
				results = append(results, BatchResult{ID: date, Status: "ok"})
			}
		}
		return results, nil
	}

	results := make([]BatchResult, 0, len(items))
	err := s.Transaction(context.Background(), func(tx *sql.Tx) error {
		for i, it := range items {
			date := strings.TrimSpace(it.Date)
			if id := existingID(tx, date); id != "" {
				results = append(results, BatchResult{ID: id, Status: "skipped"})
				continue
			}
			base := &Diary{Date: date + " 00:00:00.000Z", Owner: owner}
			d := applyDiaryPatch(base, DiaryPatch{
				Content:       it.Content,
				Mood:          it.Mood,
				MoodStates:    it.MoodStates,
				Scenarios:     it.Scenarios,
				Weather:       it.Weather,
				City:          it.City,
				TempMin:       it.TempMin,
				TempMax:       it.TempMax,
				Tags:          it.Tags,
				TagsOp:        it.TagsOp,
				ContentFormat: it.ContentFormat,
			})
			id, err := GenerateID()
			if err != nil {
				return err
			}
			now := nowString()
			if _, err := tx.Exec(`INSERT INTO diaries(content, content_updated, created, date, id, mood, mood_states, scenarios, owner, updated, weather, city, temp_min, temp_max, tags) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				d.Content, now, now, d.Date, id, d.Mood, encodeJSON(d.MoodStates), encodeJSON(d.Scenarios), owner, now, d.Weather, d.City, d.TempMin, d.TempMax, encodeJSON(normalizeTags(d.Tags))); err != nil {
				if !opts.ContinueOnError {
					return fmt.Errorf("item %d (%s): %w", i, date, err)
				}
				results = append(results, BatchResult{ID: date, Status: "error", Error: err.Error()})
				continue
			}
			results = append(results, BatchResult{ID: id, Status: "ok"})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}
func (s *Store) ListDiariesFiltered(owner string, f DiaryFilter) ([]*Diary, error) {
	where := "WHERE owner = ?"
	args := []any{owner}
	if f.DateStart != "" {
		where += " AND date >= ?"
		args = append(args, f.DateStart+" 00:00:00.000Z")
	}
	if f.DateEnd != "" {
		where += " AND date <= ?"
		args = append(args, f.DateEnd+" 23:59:59.999Z")
	}
	if f.Tag != "" {
		where += " AND tags LIKE ?"
		args = append(args, "%\""+f.Tag+"\"%")
	}
	if f.Scenario != "" {
		where += " AND scenarios LIKE ?"
		args = append(args, "%\""+f.Scenario+"\"%")
	}
	if f.Query != "" {
		where += " AND (content LIKE ? OR tags LIKE ?)"
		args = append(args, "%"+f.Query+"%", "%"+f.Query+"%")
	}
	if f.Mood > 0 {
		where += " AND mood = ?"
		args = append(args, f.Mood)
	}
	order := "date DESC"
	switch f.Order {
	case "date":
		order = "date ASC"
	case "-date", "":
		order = "date DESC"
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	args = append(args, limit, f.Offset)
	rows, err := s.DB.Query(
		`SELECT content, content_updated, created, date, id, mood, mood_states, scenarios, owner, updated, weather, city, temp_min, temp_max, tags
		 FROM diaries `+where+` ORDER BY `+order+` LIMIT ? OFFSET ?`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanDiaries(rows)
}

func (s *Store) ListDiaries(owner, start, end, order string, limit int) ([]*Diary, error) {
	query := `SELECT content, content_updated, created, date, id, mood, mood_states, scenarios, owner, updated, weather, city, temp_min, temp_max, tags FROM diaries WHERE owner = ?`
	args := []any{owner}
	if start != "" {
		query += ` AND date >= ?`
		args = append(args, start)
	}
	if end != "" {
		query += ` AND date <= ?`
		args = append(args, end)
	}
	if order == "created" {
		query += ` ORDER BY created ASC`
	} else if order == "updated" {
		query += ` ORDER BY updated DESC`
	} else {
		query += ` ORDER BY date DESC`
	}
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.DB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanDiaries(rows)
}

func (s *Store) SearchDiaries(owner, query string, scenario string, limit int) ([]*Diary, error) {
	if limit <= 0 {
		limit = 50
	}
	where := "WHERE owner = ?"
	args := []any{owner}
	if query != "" {
		searchPattern := "%" + query + "%"
		where += " AND (content LIKE ? OR tags LIKE ?)"
		args = append(args, searchPattern, searchPattern)
	}
	if scenario != "" {
		where += " AND scenarios LIKE ?"
		args = append(args, "%\""+scenario+"\"%")
	}
	args = append(args, limit)
	rows, err := s.DB.Query(
		`SELECT content, content_updated, created, date, id, mood, mood_states, scenarios, owner, updated, weather, city, temp_min, temp_max, tags
		 FROM diaries `+where+` ORDER BY date DESC LIMIT ?`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanDiaries(rows)
}

func (s *Store) FilterDiaries(owner string, mood int, scenario string, limit int) ([]*Diary, error) {
	if limit <= 0 {
		limit = 100
	}
	where := "WHERE owner = ?"
	args := []any{owner}
	if mood > 0 {
		where += " AND mood = ?"
		args = append(args, mood)
	}
	if scenario != "" {
		where += " AND scenarios LIKE ?"
		args = append(args, "%\""+scenario+"\"%")
	}
	args = append(args, limit)
	rows, err := s.DB.Query(
		`SELECT content, content_updated, created, date, id, mood, mood_states, scenarios, owner, updated, weather, city, temp_min, temp_max, tags
		 FROM diaries `+where+` ORDER BY date DESC LIMIT ?`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanDiaries(rows)
}

func (s *Store) CountDiaries(owner string) int {
	var total int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM diaries WHERE owner = ?`, owner).Scan(&total)
	return total
}

func scanDiary(row interface{ Scan(dest ...any) error }) (*Diary, error) {
	diary := &Diary{}
	var tagsRaw string
	var moodStatesRaw string
	var scenariosRaw string
	var moodVal int
	err := row.Scan(&diary.Content, &diary.ContentUpdated, &diary.Created, &diary.Date, &diary.ID, &moodVal, &moodStatesRaw, &scenariosRaw, &diary.Owner, &diary.Updated, &diary.Weather, &diary.City, &diary.TempMin, &diary.TempMax, &tagsRaw)
	if err != nil {
		return nil, err
	}
	diary.Mood = moodVal
	diary.MoodStates = decodeStringSlice(moodStatesRaw)
	diary.Scenarios = decodeStringSlice(scenariosRaw)
	diary.Tags = decodeStringSlice(tagsRaw)
	return diary, nil
}

func scanDiaries(rows *sql.Rows) ([]*Diary, error) {
	items := make([]*Diary, 0)
	for rows.Next() {
		item, err := scanDiary(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// normalizeTags cleans tag input: trim whitespace, remove empty duplicates, lowercase optional (kept as-is for user freedom).
func normalizeTags(tags []string) []string {
	trimmed := make([]string, 0, len(tags))
	for _, t := range tags {
		if t = strings.TrimSpace(t); t != "" {
			trimmed = append(trimmed, t)
		}
	}
	slices.Sort(trimmed)
	return slices.Compact(trimmed)
}

// TagCount represents a distinct tag and how many times it appears in a user's diary collection.
type TagCount struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

// ListTagCounts returns tag frequency across all of a user's diaries.
func (s *Store) ListTagCounts(owner string) ([]*TagCount, error) {
	rows, err := s.DB.Query(`SELECT tags FROM diaries WHERE owner = ?`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	counts := map[string]int{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		for _, t := range decodeStringSlice(raw) {
			counts[t]++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	result := make([]*TagCount, 0, len(counts))
	for tag, count := range counts {
		result = append(result, &TagCount{Tag: tag, Count: count})
	}
	// Sort: higher count first, then alphabetical
	slices.SortFunc(result, func(a, b *TagCount) int {
		if a.Count != b.Count {
			return b.Count - a.Count
		}
		return strings.Compare(a.Tag, b.Tag)
	})
	return result, nil
}

// ListDiariesByTag returns all diaries containing a specific tag for a user.
func (s *Store) ListDiariesByTag(owner, tag string) ([]*Diary, error) {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return []*Diary{}, nil
	}
	rows, err := s.DB.Query(
		`SELECT d.content, d.content_updated, d.created, d.date, d.id, d.mood, d.mood_states, d.scenarios, d.owner, d.updated, d.weather, d.city, d.temp_min, d.temp_max, d.tags
		 FROM diaries d, json_each(d.tags) j
		 WHERE d.owner = ? AND j.value = ?
		 ORDER BY d.date DESC`, owner, tag)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanDiaries(rows)
}

func dayRange(date string) (string, string) {
	return date + " 00:00:00.000Z", date + " 23:59:59.999Z"
}

func DateOnly(dateTime string) string {
	if len(dateTime) >= 10 {
		return dateTime[:10]
	}
	return dateTime
}

// PeriodAnalysis represents a saved AI analysis for a calendar period.
// Week/month/year reports are addressed by `period_key` (e.g. "2026-W36",
// "2026-09", "2026"); `start_date`/`end_date` hold the derived date range.
// Custom analyses keep period_key empty and are addressed by the raw date
// range plus keywords.
type PeriodAnalysis struct {
	ID           string `json:"id"`
	Owner        string `json:"owner"`
	Period       string `json:"period"`
	PeriodKey    string `json:"period_key"`
	StartDate    string `json:"start_date"`
	EndDate      string `json:"end_date"`
	DiaryCount   int    `json:"diary_count"`
	Summary      string `json:"summary"`
	SystemPrompt string `json:"system_prompt"`
	UserPrefix   string `json:"user_prefix"`
	Keywords     string `json:"keywords"`
	Created      string `json:"created"`
	Updated      string `json:"updated"`
}

// GetPeriodAnalysis retrieves the saved analysis for a calendar period (by
// period_key) or a custom range (start/end/keywords, period_key empty).
func (s *Store) GetPeriodAnalysis(owner, period, periodKey, startDate, endDate, keywords string) (*PeriodAnalysis, error) {
	row := s.DB.QueryRow(`SELECT id, owner, period, COALESCE(period_key, ''), start_date, end_date, diary_count, summary, system_prompt, user_prefix, COALESCE(keywords, ''), created, updated FROM period_analyses WHERE owner = ? AND period = ? AND COALESCE(period_key, '') = ? AND start_date = ? AND end_date = ? AND COALESCE(keywords, '') = ? LIMIT 1`, owner, period, periodKey, startDate, endDate, keywords)
	a := &PeriodAnalysis{}
	err := row.Scan(&a.ID, &a.Owner, &a.Period, &a.PeriodKey, &a.StartDate, &a.EndDate, &a.DiaryCount, &a.Summary, &a.SystemPrompt, &a.UserPrefix, &a.Keywords, &a.Created, &a.Updated)
	if err != nil {
		return nil, err
	}
	return a, nil
}

// SavePeriodAnalysis creates or updates the analysis record. Week/month/year
// reports are keyed on (owner, period, period_key); custom analyses on
// (owner, 'custom', start_date, end_date, keywords).
func (s *Store) SavePeriodAnalysis(owner, period, periodKey, startDate, endDate string, diaryCount int, summary, systemPrompt, userPrefix, keywords string) (*PeriodAnalysis, error) {
	now := nowString()
	// Try to update an existing record first
	res, err := s.DB.Exec(`UPDATE period_analyses SET diary_count = ?, summary = ?, system_prompt = ?, user_prefix = ?, keywords = ?, updated = ? WHERE owner = ? AND period = ? AND COALESCE(period_key, '') = ? AND start_date = ? AND end_date = ? AND COALESCE(keywords, '') = ?`, diaryCount, summary, systemPrompt, userPrefix, keywords, now, owner, period, periodKey, startDate, endDate, keywords)
	if err != nil {
		return nil, err
	}
	affected, _ := res.RowsAffected()
	if affected > 0 {
		return s.GetPeriodAnalysis(owner, period, periodKey, startDate, endDate, keywords)
	}
	// No existing row; create a new one
	id, err := GenerateID()
	if err != nil {
		return nil, err
	}
	_, err = s.DB.Exec(`INSERT INTO period_analyses(id, owner, period, period_key, start_date, end_date, diary_count, summary, system_prompt, user_prefix, keywords, created, updated) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, owner, period, periodKey, startDate, endDate, diaryCount, summary, systemPrompt, userPrefix, keywords, now, now)
	if err != nil {
		return nil, err
	}
	return s.GetPeriodAnalysis(owner, period, periodKey, startDate, endDate, keywords)
}

// ListSavedAnalyses returns saved analyses for a user, filtered by period (week|month|year|custom|all|empty).
func (s *Store) ListSavedAnalyses(owner, period string, limit int) ([]*PeriodAnalysis, error) {
	if limit <= 0 {
		limit = 200
	}
	var (
		rows *sql.Rows
		err  error
	)
	if period == "" || period == "all" {
		rows, err = s.DB.Query(`SELECT id, owner, period, COALESCE(period_key, ''), start_date, end_date, diary_count, summary, system_prompt, user_prefix, COALESCE(keywords, ''), created, updated FROM period_analyses WHERE owner = ? ORDER BY start_date DESC, updated DESC LIMIT ?`, owner, limit)
	} else {
		rows, err = s.DB.Query(`SELECT id, owner, period, COALESCE(period_key, ''), start_date, end_date, diary_count, summary, system_prompt, user_prefix, COALESCE(keywords, ''), created, updated FROM period_analyses WHERE owner = ? AND period = ? ORDER BY start_date DESC, updated DESC LIMIT ?`, owner, period, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]*PeriodAnalysis, 0)
	for rows.Next() {
		a := &PeriodAnalysis{}
		if err := rows.Scan(&a.ID, &a.Owner, &a.Period, &a.PeriodKey, &a.StartDate, &a.EndDate, &a.DiaryCount, &a.Summary, &a.SystemPrompt, &a.UserPrefix, &a.Keywords, &a.Created, &a.Updated); err != nil {
			return nil, err
		}
		items = append(items, a)
	}
	return items, rows.Err()
}

func (s *Store) GetSetting(userID, key string) (any, error) {
	var raw sql.NullString
	err := s.DB.QueryRow(`SELECT value FROM user_settings WHERE user = ? AND key = ?`, userID, key).Scan(&raw)
	if err != nil {
		return nil, err
	}
	if !raw.Valid || raw.String == "" || raw.String == "null" {
		return nil, nil
	}
	var value any
	if err := json.Unmarshal([]byte(raw.String), &value); err != nil {
		return raw.String, nil
	}
	return value, nil
}

// enabledSetting 读取默认开启的开关：未设置或被关闭时才为 false。
func (s *Store) enabledSetting(userID, key string) (bool, error) {
	value, err := s.GetSetting(userID, key)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	return value != false, nil
}

func (s *Store) SetSetting(userID, key string, value any, encrypted bool) error {
	id, err := GenerateID()
	if err != nil {
		return err
	}
	now := nowString()
	raw := encodeJSON(value)
	_, err = s.DB.Exec(`INSERT INTO user_settings(created, encrypted, id, key, updated, user, value) VALUES(?, ?, ?, ?, ?, ?, ?) ON CONFLICT(user, key) DO UPDATE SET value = excluded.value, encrypted = excluded.encrypted, updated = excluded.updated`, now, encrypted, id, key, now, userID, raw)
	return err
}

func (s *Store) DeleteSetting(userID, key string) error {
	_, err := s.DB.Exec(`DELETE FROM user_settings WHERE user = ? AND key = ?`, userID, key)
	return err
}

func (s *Store) GetSettings(userID string) (map[string]any, error) {
	rows, err := s.DB.Query(`SELECT key, value FROM user_settings WHERE user = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]any)
	for rows.Next() {
		var key string
		var raw sql.NullString
		if err := rows.Scan(&key, &raw); err != nil {
			return nil, err
		}
		if !raw.Valid || raw.String == "" || raw.String == "null" {
			result[key] = nil
			continue
		}
		var value any
		if err := json.Unmarshal([]byte(raw.String), &value); err != nil {
			result[key] = raw.String
		} else {
			result[key] = value
		}
	}
	return result, rows.Err()
}

func (s *Store) ValidateAPIToken(token string) (string, error) {
	var userID string
	var enabledRaw sql.NullString
	err := s.DB.QueryRow(`
		SELECT t.user, e.value
		FROM user_settings t
		LEFT JOIN user_settings e ON e.user = t.user AND e.key = 'api.enabled'
		WHERE t.key = 'api.token'
		  AND (
		    t.value = ? OR
		    t.value = '"' || ? || '"' OR
		    t.value = json_quote(?)
		  )
		LIMIT 1
	`, token, token, token).Scan(&userID, &enabledRaw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	var enabled bool
	if enabledRaw.Valid {
		_ = json.Unmarshal([]byte(enabledRaw.String), &enabled)
	}
	if !enabled {
		return "", ErrAPIDisabled
	}
	return userID, nil
}

type mediaListMode int

const (
	mediaListActive mediaListMode = iota
	mediaListTrashed
	mediaListUnreferenced
)

// MediaTrashRetention 是回收站媒体的保留时长，超时后由后台任务永久删除。
const MediaTrashRetention = 30 * 24 * time.Hour

func (s *Store) ListMedia(owner string, page, perPage int) ([]MediaWithExpand, int, error) {
	return s.listMedia(owner, page, perPage, mediaListActive)
}

func (s *Store) ListTrashedMedia(owner string, page, perPage int) ([]MediaWithExpand, int, error) {
	return s.listMedia(owner, page, perPage, mediaListTrashed)
}

// ListUnreferencedMedia 返回媒体库中没有任何日记正文引用的媒体，供清理使用。
func (s *Store) ListUnreferencedMedia(owner string, page, perPage int) ([]MediaWithExpand, int, error) {
	return s.listMedia(owner, page, perPage, mediaListUnreferenced)
}

func (s *Store) listMedia(owner string, page, perPage int, mode mediaListMode) ([]MediaWithExpand, int, error) {
	page = max(page, 1)
	if perPage <= 0 {
		perPage = 50
	}
	filter := `m.owner = ? AND m.deleted_at = ''`
	order := `m.created DESC`
	switch mode {
	case mediaListTrashed:
		filter = `m.owner = ? AND m.deleted_at != ''`
		order = `m.deleted_at DESC`
	case mediaListUnreferenced:
		filter = `m.owner = ? AND m.deleted_at = '' AND NOT EXISTS (SELECT 1 FROM diary_images di WHERE di.media_id = m.id)`
	}
	var total int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM media m WHERE `+filter, owner).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.DB.Query(`SELECT m.alt, m.created, m.file, m.id, m.name, m.owner, m.updated, m.deleted_at FROM media m WHERE `+filter+` ORDER BY `+order+` LIMIT ? OFFSET ?`, owner, perPage, (page-1)*perPage)
	if err != nil {
		return nil, 0, err
	}
	items := make([]MediaWithExpand, 0)
	mediaIDs := make([]string, 0)
	for rows.Next() {
		media, err := scanMedia(rows)
		if err != nil {
			rows.Close()
			return nil, 0, err
		}
		items = append(items, MediaWithExpand{Media: *media})
		mediaIDs = append(mediaIDs, media.ID)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, 0, err
	}
	rows.Close()

	// 未引用模式下关联必然为空，跳过查询
	if mode != mediaListUnreferenced {
		diaryIDsByMedia, err := s.mediaDiaryIDs(owner, mediaIDs)
		if err != nil {
			return nil, 0, err
		}
		for i := range items {
			items[i].Diary = diaryIDsByMedia[items[i].ID]
		}
	}

	diaryIDs := make(map[string]struct{})
	for i := range items {
		for _, diaryID := range items[i].Diary {
			diaryIDs[diaryID] = struct{}{}
		}
	}

	diariesByID := make(map[string]Diary, len(diaryIDs))
	if len(diaryIDs) > 0 {
		ids := make([]string, 0, len(diaryIDs))
		for id := range diaryIDs {
			ids = append(ids, id)
		}
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
		args := make([]any, 0, len(ids)+1)
		args = append(args, owner)
		for _, id := range ids {
			args = append(args, id)
		}
		rows, err := s.DB.Query(`SELECT content, content_updated, created, date, id, mood, mood_states, scenarios, owner, updated, weather, city, temp_min, temp_max, tags
			FROM diaries WHERE owner = ? AND id IN (`+placeholders+`)`, args...)
		if err != nil {
			return nil, 0, err
		}
		defer rows.Close()
		scanned, err := scanDiaries(rows)
		if err != nil {
			return nil, 0, err
		}
		for _, d := range scanned {
			diariesByID[d.ID] = *d
		}
	}

	for i := range items {
		if len(items[i].Diary) == 0 {
			continue
		}
		diaries := make([]Diary, 0, len(items[i].Diary))
		for _, diaryID := range items[i].Diary {
			if diary, ok := diariesByID[diaryID]; ok {
				diaries = append(diaries, diary)
			}
		}
		items[i].Expand = &MediaExpand{Diary: diaries}
	}

	return items, total, nil
}

// mediaDiaryIDs 批量查询媒体被哪些日记引用（仅返回同一 owner 的关联）。
func (s *Store) mediaDiaryIDs(owner string, mediaIDs []string) (map[string][]string, error) {
	result := make(map[string][]string, len(mediaIDs))
	if len(mediaIDs) == 0 {
		return result, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(mediaIDs)), ",")
	args := make([]any, 0, len(mediaIDs)+1)
	args = append(args, owner)
	for _, id := range mediaIDs {
		args = append(args, id)
	}
	rows, err := s.DB.Query(`SELECT di.media_id, di.diary_id FROM diary_images di
		JOIN diaries d ON d.id = di.diary_id
		WHERE d.owner = ? AND di.media_id IN (`+placeholders+`)
		ORDER BY di.created`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var mediaID, diaryID string
		if err := rows.Scan(&mediaID, &diaryID); err != nil {
			return nil, err
		}
		result[mediaID] = append(result[mediaID], diaryID)
	}
	return result, rows.Err()
}

func (s *Store) GetMedia(id, owner string) (*Media, error) {
	media, err := scanMedia(s.DB.QueryRow(`SELECT alt, created, file, id, name, owner, updated, deleted_at FROM media WHERE id = ?`, id))
	if err != nil {
		return nil, err
	}
	if owner != "" && media.Owner != owner {
		return nil, sql.ErrNoRows
	}
	diaryIDs, err := s.mediaDiaryIDs(media.Owner, []string{media.ID})
	if err != nil {
		return nil, err
	}
	if ids := diaryIDs[media.ID]; len(ids) > 0 {
		media.Diary = ids
	} else {
		media.Diary = []string{}
	}
	return media, nil
}

func (s *Store) CreateMedia(owner, file, name, alt string, diary []string) (*Media, error) {
	id, err := GenerateID()
	if err != nil {
		return nil, err
	}
	return s.InsertImportedMedia(owner, id, file, name, alt, diary)
}

const insertMediaDiaryLink = `INSERT OR IGNORE INTO diary_images(diary_id, media_id, created)
	SELECT d.id, ?, ? FROM diaries d WHERE d.id = ? AND d.owner = ?`

func insertMediaDiaryLinks(tx *sql.Tx, owner, mediaID string, diaryIDs []string, created string) error {
	for _, diaryID := range diaryIDs {
		if _, err := tx.Exec(insertMediaDiaryLink, mediaID, created, diaryID, owner); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) InsertImportedMedia(owner, id, file, name, alt string, diary []string) (*Media, error) {
	if id == "" {
		return nil, fmt.Errorf("media id is required")
	}
	now := nowString()
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO media(alt, created, file, id, name, owner, updated, diary) VALUES(?, ?, ?, ?, ?, ?, ?, '[]')`, alt, now, file, id, name, owner, now); err != nil {
		return nil, err
	}
	if err := insertMediaDiaryLinks(tx, owner, id, diary, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetMedia(id, owner)
}

func (s *Store) DeleteMedia(id, owner string) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`DELETE FROM media WHERE id = ? AND owner = ?`, id, owner)
	if err != nil {
		return err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return sql.ErrNoRows
	}
	// 外键级联已删除关联，这里兜底外键未生效的旧库
	if _, err := tx.Exec(`DELETE FROM diary_images WHERE media_id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// SyncDiaryImages 按日记正文中的媒体 URL 重建 diary_images 关联。
func (s *Store) SyncDiaryImages(owner, diaryID, content string) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := syncDiaryImagesTx(tx, owner, diaryID, content); err != nil {
		return err
	}
	return tx.Commit()
}

// syncDiaryImagesTx 在给定事务内按正文重建关联：多余的删除、新出现的补齐。
func syncDiaryImagesTx(tx *sql.Tx, owner, diaryID, content string) error {
	mediaIDs := extractMediaIDs(content)
	if len(mediaIDs) == 0 {
		_, err := tx.Exec(`DELETE FROM diary_images WHERE diary_id = ?`, diaryID)
		return err
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(mediaIDs)), ",")
	args := make([]any, 0, len(mediaIDs)+1)
	args = append(args, diaryID)
	for _, mediaID := range mediaIDs {
		args = append(args, mediaID)
	}
	if _, err := tx.Exec(`DELETE FROM diary_images WHERE diary_id = ? AND media_id NOT IN (`+placeholders+`)`, args...); err != nil {
		return err
	}
	now := nowString()
	for _, mediaID := range mediaIDs {
		if _, err := tx.Exec(insertMediaDiaryLink, mediaID, now, diaryID, owner); err != nil {
			return err
		}
	}
	return nil
}

// SoftDeleteMedia 将媒体移入回收站，保留文件以便恢复。
func (s *Store) SoftDeleteMedia(id, owner string) error {
	now := nowString()
	result, err := s.DB.Exec(`UPDATE media SET deleted_at = ?, updated = ? WHERE id = ? AND owner = ? AND deleted_at = ''`, now, now, id, owner)
	if err != nil {
		return err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// RestoreMedia 从回收站恢复媒体。
func (s *Store) RestoreMedia(id, owner string) error {
	result, err := s.DB.Exec(`UPDATE media SET deleted_at = '', updated = ? WHERE id = ? AND owner = ? AND deleted_at != ''`, nowString(), id, owner)
	if err != nil {
		return err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// SoftDeleteUnreferencedMedia 把所有未被任何日记正文引用的媒体移入回收站，返回数量。
func (s *Store) SoftDeleteUnreferencedMedia(owner string) (int, error) {
	now := nowString()
	result, err := s.DB.Exec(`UPDATE media SET deleted_at = ?, updated = ?
		WHERE owner = ? AND deleted_at = ''
		AND NOT EXISTS (SELECT 1 FROM diary_images di WHERE di.media_id = media.id)`, now, now, owner)
	if err != nil {
		return 0, err
	}
	affected, _ := result.RowsAffected()
	return int(affected), nil
}

// ListAllTrashedMedia 返回回收站中的全部媒体，用于清空回收站。
func (s *Store) ListAllTrashedMedia(owner string) ([]Media, error) {
	rows, err := s.DB.Query(`SELECT alt, created, file, id, name, owner, updated, deleted_at FROM media WHERE owner = ? AND deleted_at != '' ORDER BY deleted_at DESC`, owner)
	if err != nil {
		return nil, err
	}
	items := make([]Media, 0)
	mediaIDs := make([]string, 0)
	for rows.Next() {
		media, err := scanMedia(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, *media)
		mediaIDs = append(mediaIDs, media.ID)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	diaryIDsByMedia, err := s.mediaDiaryIDs(owner, mediaIDs)
	if err != nil {
		return nil, err
	}
	for i := range items {
		items[i].Diary = diaryIDsByMedia[items[i].ID]
	}
	return items, nil
}

// ListTrashedMediaBefore 返回回收站中删除时间不晚于 before 的媒体，用于过期清理。
func (s *Store) ListTrashedMediaBefore(owner, before string) ([]Media, error) {
	rows, err := s.DB.Query(`SELECT alt, created, file, id, name, owner, updated, deleted_at FROM media WHERE owner = ? AND deleted_at != '' AND deleted_at <= ? ORDER BY deleted_at`, owner, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]Media, 0)
	for rows.Next() {
		media, err := scanMedia(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, *media)
	}
	return items, rows.Err()
}

func scanMedia(row interface{ Scan(dest ...any) error }) (*Media, error) {
	media := &Media{}
	err := row.Scan(&media.Alt, &media.Created, &media.File, &media.ID, &media.Name, &media.Owner, &media.Updated, &media.DeletedAt)
	if err != nil {
		return nil, err
	}
	media.Diary = []string{}
	return media, nil
}

func (s *Store) MediaFilePath(media *Media) string {
	candidates := s.mediaFileCandidates(media)
	for _, candidate := range candidates {
		if fileExists(candidate) {
			return candidate
		}
	}
	return candidates[0]
}

func (s *Store) DefaultLocalMediaDir() string {
	return filepath.Join(s.DataDir, "storage", DefaultMediaCollectionID)
}

func (s *Store) mediaFileCandidates(media *Media) []string {
	candidates := []string{
		filepath.Join(s.DataDir, "storage", s.MediaCollectionID, media.ID, media.File),
		filepath.Join(s.DataDir, "storage", DefaultMediaCollectionID, media.ID, media.File),
	}
	if media.Owner != "" {
		candidates = append([]string{filepath.Join(s.userLocalMediaDir(media.Owner), media.ID, media.File)}, candidates...)
	}
	return uniqueStrings(candidates)
}

func (s *Store) mediaObjectKeys(media *Media) []string {
	return []string{
		strings.Join([]string{s.MediaCollectionID, media.ID, media.File}, "/"),
		strings.Join([]string{DefaultMediaCollectionID, media.ID, media.File}, "/"),
	}
}

func (s *Store) NewMediaFilePath(mediaID, filename string) string {
	return filepath.Join(s.DataDir, "storage", DefaultMediaCollectionID, mediaID, filename)
}

func (s *Store) userLocalMediaDir(userID string) string {
	if strings.TrimSpace(userID) == "" {
		return s.DefaultLocalMediaDir()
	}
	value, err := s.GetSetting(userID, "image_upload.local.path")
	if err != nil {
		return s.DefaultLocalMediaDir()
	}
	path := strings.TrimSpace(anyToString(value))
	if path == "" {
		return s.DefaultLocalMediaDir()
	}
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(s.DataDir, path)
}

func (s *Store) imageUploadProvider(userID string) string {
	provider := strings.ToLower(strings.TrimSpace(s.userStringSetting(userID, "image_upload.provider")))
	switch provider {
	case "local", "s3", "chevereto":
		return provider
	default:
		if s.userBoolSetting(userID, "chevereto.enabled") {
			return "chevereto"
		}
		return "local"
	}
}

func (s *Store) userS3Config(userID string) *LegacyS3Config {
	if strings.TrimSpace(userID) == "" {
		return nil
	}
	cfg := &LegacyS3Config{
		Enabled:        true,
		Bucket:         strings.TrimSpace(s.userStringSetting(userID, "image_upload.s3.bucket")),
		Region:         strings.TrimSpace(s.userStringSetting(userID, "image_upload.s3.region")),
		Endpoint:       strings.TrimSpace(s.userStringSetting(userID, "image_upload.s3.endpoint")),
		AccessKey:      strings.TrimSpace(s.userStringSetting(userID, "image_upload.s3.access_key")),
		Secret:         strings.TrimSpace(s.userStringSetting(userID, "image_upload.s3.secret")),
		ForcePathStyle: s.userBoolSetting(userID, "image_upload.s3.force_path_style"),
	}
	if cfg.Bucket == "" || cfg.Region == "" || cfg.AccessKey == "" || cfg.Secret == "" {
		return nil
	}
	return cfg
}

func (s *Store) userStringSetting(userID, key string) string {
	value, err := s.GetSetting(userID, key)
	if err != nil {
		return ""
	}
	return anyToString(value)
}

func (s *Store) userBoolSetting(userID, key string) bool {
	value, err := s.GetSetting(userID, key)
	if err != nil {
		return false
	}
	return anyToBool(value)
}

func anyToString(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case fmt.Stringer:
		return typed.String()
	default:
		return fmt.Sprint(typed)
	}
}

func anyToBool(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		return strings.EqualFold(strings.TrimSpace(typed), "true")
	case float64:
		return typed != 0
	case int:
		return typed != 0
	default:
		return false
	}
}

func uniqueStrings(values []string) []string {
	filtered := make([]string, 0, len(values))
	for _, v := range values {
		if v != "" {
			filtered = append(filtered, v)
		}
	}
	slices.Sort(filtered)
	return slices.Compact(filtered)
}

func (s *Store) ListConversations(owner string, limit int) ([]*Conversation, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.DB.Query(`SELECT created, id, owner, title, updated FROM ai_conversations WHERE owner = ? ORDER BY updated DESC LIMIT ?`, owner, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]*Conversation, 0)
	for rows.Next() {
		item := &Conversation{}
		if err := rows.Scan(&item.Created, &item.ID, &item.Owner, &item.Title, &item.Updated); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) GetConversation(id, owner string) (*Conversation, error) {
	item := &Conversation{}
	err := s.DB.QueryRow(`SELECT created, id, owner, title, updated FROM ai_conversations WHERE id = ?`, id).Scan(&item.Created, &item.ID, &item.Owner, &item.Title, &item.Updated)
	if err != nil {
		return nil, err
	}
	if owner != "" && item.Owner != owner {
		return nil, sql.ErrNoRows
	}
	return item, nil
}

func (s *Store) CreateConversation(owner, title string) (*Conversation, error) {
	id, err := GenerateID()
	if err != nil {
		return nil, err
	}
	return s.InsertImportedConversation(owner, id, title)
}

func (s *Store) InsertImportedConversation(owner, id, title string) (*Conversation, error) {
	if id == "" {
		return nil, fmt.Errorf("conversation id is required")
	}
	now := nowString()
	_, err := s.DB.Exec(`INSERT INTO ai_conversations(created, id, owner, title, updated) VALUES(?, ?, ?, ?, ?)`, now, id, owner, title, now)
	if err != nil {
		return nil, err
	}
	return s.GetConversation(id, owner)
}

func (s *Store) UpdateConversationTitle(id, owner, title string) (*Conversation, error) {
	_, err := s.DB.Exec(`UPDATE ai_conversations SET title = ?, updated = ? WHERE id = ? AND owner = ?`, title, nowString(), id, owner)
	if err != nil {
		return nil, err
	}
	return s.GetConversation(id, owner)
}

func (s *Store) DeleteConversation(id, owner string) error {
	result, err := s.DB.Exec(`DELETE FROM ai_conversations WHERE id = ? AND owner = ?`, id, owner)
	if err != nil {
		return err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) ListMessages(conversationID string, limit int) ([]*Message, error) {
	query := `SELECT content, conversation, created, id, owner, referenced_diaries, role, updated FROM ai_messages WHERE conversation = ? ORDER BY created ASC`
	args := []any{conversationID}
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.DB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]*Message, 0)
	for rows.Next() {
		item, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) CountMessages(conversationID string) (int, error) {
	var total int
	err := s.DB.QueryRow(`SELECT COUNT(*) FROM ai_messages WHERE conversation = ?`, conversationID).Scan(&total)
	return total, err
}

func (s *Store) CreateMessage(owner, conversationID, role, content string, referenced []string) (*Message, error) {
	id, err := GenerateID()
	if err != nil {
		return nil, err
	}
	return s.InsertImportedMessage(owner, id, conversationID, role, content, referenced)
}

func (s *Store) InsertImportedMessage(owner, id, conversationID, role, content string, referenced []string) (*Message, error) {
	if id == "" {
		return nil, fmt.Errorf("message id is required")
	}
	now := nowString()
	_, err := s.DB.Exec(`INSERT INTO ai_messages(content, conversation, created, id, owner, referenced_diaries, role, updated) VALUES(?, ?, ?, ?, ?, ?, ?, ?)`, content, conversationID, now, id, owner, encodeJSON(referenced), role, now)
	if err != nil {
		return nil, err
	}
	return &Message{
		ID:                id,
		Conversation:      conversationID,
		Role:              role,
		Content:           content,
		ReferencedDiaries: referenced,
		Owner:             owner,
		Created:           now,
		Updated:           now,
	}, nil
}

func scanMessage(row interface{ Scan(dest ...any) error }) (*Message, error) {
	var refs sql.NullString
	msg := &Message{}
	err := row.Scan(&msg.Content, &msg.Conversation, &msg.Created, &msg.ID, &msg.Owner, &refs, &msg.Role, &msg.Updated)
	if err != nil {
		return nil, err
	}
	if refs.Valid {
		msg.ReferencedDiaries = decodeStringSlice(refs.String)
	}
	return msg, nil
}

func (s *Store) InsertImportedDiary(owner, id, date, content string, mood int, moodStates []string, scenarios []string, weather string, tags []string, city string, tempMin, tempMax float64) (*Diary, error) {
	if id == "" {
		var err error
		id, err = GenerateID()
		if err != nil {
			return nil, err
		}
	}
	now := nowString()
	_, err := s.DB.Exec(`INSERT INTO diaries(content, content_updated, created, date, id, mood, mood_states, scenarios, owner, updated, weather, city, temp_min, temp_max, tags) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, content, now, now, date+" 00:00:00.000Z", id, mood, encodeJSON(moodStates), encodeJSON(scenarios), owner, now, weather, city, tempMin, tempMax, encodeJSON(normalizeTags(tags)))
	if err != nil {
		return nil, err
	}
	if serr := s.SyncDiaryImages(owner, id, content); serr != nil {
		logger.Warn("[Store] failed to sync diary images: %v", serr)
	}
	return s.GetDiaryByID(id)
}

func (s *Store) DiaryExistsByDate(owner, date string) bool {
	start, end := dayRange(date)
	_, err := s.GetDiaryByDate(owner, start, end)
	return err == nil
}

func (s *Store) SaveUploadedFile(dst string, reader io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, reader)
	return err
}

func (s *Store) SaveUploadedMedia(media *Media, reader io.Reader) error {
	if media == nil {
		return fmt.Errorf("media is required")
	}
	provider := s.imageUploadProvider(media.Owner)
	if provider == "s3" {
		cfg := s.userS3Config(media.Owner)
		if cfg == nil {
			return fmt.Errorf("s3 settings are incomplete")
		}
		return s.saveMediaToS3(cfg, media, reader)
	}
	if provider == "chevereto" {
		return fmt.Errorf("chevereto uploads must use the chevereto upload endpoint")
	}
	return s.SaveUploadedFile(filepath.Join(s.userLocalMediaDir(media.Owner), media.ID, media.File), reader)
}

func newS3Client(cfg *LegacyS3Config) (*awss3.Client, error) {
	if cfg == nil || !cfg.Enabled {
		return nil, nil
	}
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint != "" && !strings.Contains(endpoint, "://") {
		endpoint = "https://" + endpoint
	}
	awsCfg, err := awsconfig.LoadDefaultConfig(
		context.Background(),
		awsconfig.WithRegion(cfg.Region),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(cfg.AccessKey, cfg.Secret, "")),
	)
	if err != nil {
		return nil, err
	}
	return awss3.NewFromConfig(awsCfg, func(o *awss3.Options) {
		o.UsePathStyle = cfg.ForcePathStyle
		if endpoint != "" {
			o.BaseEndpoint = aws.String(endpoint)
		}
	}), nil
}

func (s *Store) saveMediaToS3(cfg *LegacyS3Config, media *Media, reader io.Reader) error {
	client, err := newS3Client(cfg)
	if err != nil {
		return err
	}
	_, err = client.PutObject(context.Background(), &awss3.PutObjectInput{
		Bucket: aws.String(cfg.Bucket),
		Key:    aws.String(strings.Join([]string{DefaultMediaCollectionID, media.ID, media.File}, "/")),
		Body:   reader,
	})
	return err
}

func (s *Store) initLegacyS3Client() error {
	client, err := newS3Client(s.LegacyS3)
	if err != nil {
		return err
	}
	s.legacyS3Client = client
	return nil
}

func (s *Store) OpenMediaFile(media *Media) (io.ReadCloser, error) {
	for _, candidate := range s.mediaFileCandidates(media) {
		if !fileExists(candidate) {
			continue
		}
		file, err := os.Open(candidate)
		if err == nil {
			return file, nil
		}
	}
	if media != nil && media.Owner != "" {
		if cfg := s.userS3Config(media.Owner); cfg != nil {
			client, err := newS3Client(cfg)
			if err != nil {
				return nil, err
			}
			reader, err := s.openMediaFromS3(client, cfg, media)
			if err == nil {
				return reader, nil
			}
			if !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
		}
	}
	if s.legacyS3Client == nil || s.LegacyS3 == nil {
		return nil, os.ErrNotExist
	}
	return s.openMediaFromS3(s.legacyS3Client, s.LegacyS3, media)
}

func (s *Store) DeleteMediaFile(media *Media) error {
	var firstErr error
	for _, candidate := range s.mediaFileCandidates(media) {
		if !fileExists(candidate) {
			continue
		}
		if err := os.Remove(candidate); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if media != nil && media.Owner != "" {
		if cfg := s.userS3Config(media.Owner); cfg != nil {
			client, err := newS3Client(cfg)
			if err != nil {
				return err
			}
			if err := s.deleteMediaFromS3(client, cfg, media); err != nil && firstErr == nil && !errors.Is(err, os.ErrNotExist) {
				firstErr = err
			}
		}
	}
	if s.legacyS3Client != nil && s.LegacyS3 != nil {
		if err := s.deleteMediaFromS3(s.legacyS3Client, s.LegacyS3, media); err != nil && firstErr == nil && !errors.Is(err, os.ErrNotExist) {
			firstErr = err
		}
	}
	return firstErr
}

func (s *Store) openMediaFromS3(client *awss3.Client, cfg *LegacyS3Config, media *Media) (io.ReadCloser, error) {
	if client == nil || cfg == nil {
		return nil, os.ErrNotExist
	}
	var lastErr error
	for _, key := range s.mediaObjectKeys(media) {
		result, err := client.GetObject(context.Background(), &awss3.GetObjectInput{
			Bucket: aws.String(cfg.Bucket),
			Key:    aws.String(key),
		})
		if err == nil {
			return result.Body, nil
		}
		// 单次失败就换下一个候选 key；NoSuchKey 也不例外，循环自然继续。
		lastErr = err
	}
	if lastErr != nil {
		if _, ok := errors.AsType[*awstypes.NoSuchKey](lastErr); ok {
			return nil, os.ErrNotExist
		}
		return nil, lastErr
	}
	return nil, os.ErrNotExist
}

func (s *Store) deleteMediaFromS3(client *awss3.Client, cfg *LegacyS3Config, media *Media) error {
	if client == nil || cfg == nil {
		return nil
	}
	var firstErr error
	for _, key := range s.mediaObjectKeys(media) {
		_, err := client.DeleteObject(context.Background(), &awss3.DeleteObjectInput{
			Bucket: aws.String(cfg.Bucket),
			Key:    aws.String(key),
		})
		if err == nil {
			continue
		}
		if _, ok := errors.AsType[*awstypes.NoSuchKey](err); ok {
			continue
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func SafeFilename(name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	name = strings.ReplaceAll(name, "\x00", "")
	if name == "." || name == "" {
		return "upload"
	}
	return name
}

func TotalPages(total, perPage int) int {
	if perPage <= 0 {
		return 0
	}
	return (total + perPage - 1) / perPage
}

// Backup represents a backup record
type Backup struct {
	ID       string `json:"id"`
	Owner    string `json:"owner"`
	Filename string `json:"filename"`
	Filepath string `json:"filepath"`
	Size     int64  `json:"size"`
	S3Key    string `json:"s3_key"`
	Created  string `json:"created"`
}

// CreateBackup inserts a new backup record
func (s *Store) CreateBackup(owner, filename, filepath string, size int64, s3Key string) (*Backup, error) {
	id, err := GenerateID()
	if err != nil {
		return nil, err
	}
	now := nowString()
	_, err = s.DB.Exec(`INSERT INTO backups(id, owner, filename, filepath, size, s3_key, created) VALUES(?, ?, ?, ?, ?, ?, ?)`, id, owner, filename, filepath, size, s3Key, now)
	if err != nil {
		return nil, err
	}
	return &Backup{ID: id, Owner: owner, Filename: filename, Filepath: filepath, Size: size, S3Key: s3Key, Created: now}, nil
}

// ListBackups returns paginated backup records for a user
func (s *Store) ListBackups(owner string, page, perPage int) ([]*Backup, int, error) {
	var total int
	err := s.DB.QueryRow(`SELECT COUNT(*) FROM backups WHERE owner = ?`, owner).Scan(&total)
	if err != nil {
		return nil, 0, err
	}
	if perPage <= 0 {
		perPage = 20
	}
	offset := (page - 1) * perPage
	rows, err := s.DB.Query(`SELECT id, owner, filename, filepath, size, s3_key, created FROM backups WHERE owner = ? ORDER BY created DESC LIMIT ? OFFSET ?`, owner, perPage, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var backups []*Backup
	for rows.Next() {
		b := &Backup{}
		if err := rows.Scan(&b.ID, &b.Owner, &b.Filename, &b.Filepath, &b.Size, &b.S3Key, &b.Created); err != nil {
			return nil, 0, err
		}
		backups = append(backups, b)
	}
	return backups, total, nil
}

// GetBackupByID returns a single backup record
func (s *Store) GetBackupByID(id string) (*Backup, error) {
	b := &Backup{}
	err := s.DB.QueryRow(`SELECT id, owner, filename, filepath, size, s3_key, created FROM backups WHERE id = ?`, id).Scan(&b.ID, &b.Owner, &b.Filename, &b.Filepath, &b.Size, &b.S3Key, &b.Created)
	if err != nil {
		return nil, err
	}
	return b, nil
}

// DeleteBackup removes a backup record and its file
func (s *Store) DeleteBackup(id, owner string) error {
	result, err := s.DB.Exec(`DELETE FROM backups WHERE id = ? AND owner = ?`, id, owner)
	if err != nil {
		return err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// CleanupOldBackups removes backup records older than retentionDays and returns
// the removed records (including their S3 keys) so callers can delete the files.
func (s *Store) CleanupOldBackups(owner string, retentionDays int) ([]Backup, error) {
	if retentionDays <= 0 {
		return nil, nil
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays).Format("2006-01-02T15:04:05.000Z")
	rows, err := s.DB.Query(`SELECT id, owner, filename, filepath, size, s3_key, created FROM backups WHERE owner = ? AND created < ?`, owner, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var removed []Backup
	for rows.Next() {
		var b Backup
		if err := rows.Scan(&b.ID, &b.Owner, &b.Filename, &b.Filepath, &b.Size, &b.S3Key, &b.Created); err != nil {
			continue
		}
		removed = append(removed, b)
	}
	if len(removed) > 0 {
		_, err = s.DB.Exec(`DELETE FROM backups WHERE owner = ? AND created < ?`, owner, cutoff)
		if err != nil {
			return nil, err
		}
	}
	return removed, nil
}

// DeleteObjectFromS3 deletes a single object from a user's S3 bucket. It is a
// no-op when the user has no S3 configured or the key is empty.
func (s *Store) DeleteObjectFromS3(userID, key string) error {
	if key == "" {
		return nil
	}
	cfg := s.userS3Config(userID)
	if cfg == nil {
		return nil
	}
	client, err := newS3Client(cfg)
	if err != nil {
		return err
	}
	if client == nil {
		return nil
	}
	_, err = client.DeleteObject(context.Background(), &awss3.DeleteObjectInput{
		Bucket: aws.String(cfg.Bucket),
		Key:    aws.String(key),
	})
	if _, ok := errors.AsType[*awstypes.NoSuchKey](err); ok {
		return nil
	}
	return err
}

// ListUsers returns all users (for scheduler initialization)
func (s *Store) ListUsers() ([]*User, error) {
	rows, err := s.DB.Query(`SELECT avatar, created, email, emailVisibility, id, lastLoginAlertSentAt, lastResetSentAt, lastVerificationSentAt, name, passwordHash, tokenKey, updated, username, verified FROM users`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var users []*User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			continue
		}
		users = append(users, u)
	}
	return users, nil
}

// UserS3Config returns the S3 configuration for a user (exported)
func (s *Store) UserS3Config(userID string) *LegacyS3Config {
	return s.userS3Config(userID)
}

// UploadToS3 uploads data to a user's S3 bucket
func (s *Store) UploadToS3(userID, key string, data []byte) error {
	cfg := s.userS3Config(userID)
	if cfg == nil {
		return fmt.Errorf("S3 not configured for user %s", userID)
	}
	client, err := newS3Client(cfg)
	if err != nil {
		return err
	}
	_, err = client.PutObject(context.Background(), &awss3.PutObjectInput{
		Bucket: aws.String(cfg.Bucket),
		Key:    aws.String(key),
		Body:   bytes.NewReader(data),
	})
	return err
}

// PushSubscription represents a browser push subscription for web push notifications.
type PushSubscription struct {
	ID       string `json:"id"`
	Owner    string `json:"owner"`
	Endpoint string `json:"endpoint"`
	P256dh   string `json:"p256dh"`
	Auth     string `json:"auth"`
	Created  string `json:"created"`
	Updated  string `json:"updated"`
}

// SavePushSubscription stores (or replaces) a push subscription for a user.
func (s *Store) SavePushSubscription(userID, endpoint, p256dh, auth string) error {
	id, err := GenerateID()
	if err != nil {
		return err
	}
	ts := nowString()
	_, err = s.DB.Exec(`
		INSERT INTO push_subscriptions(id, owner, endpoint, p256dh, auth, created, updated)
		VALUES(?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(owner, endpoint) DO UPDATE SET p256dh = excluded.p256dh, auth = excluded.auth, updated = excluded.updated`,
		id, userID, endpoint, p256dh, auth, ts, ts)
	return err
}

// ListPushSubscriptions returns all push subscriptions for a user.
func (s *Store) ListPushSubscriptions(userID string) ([]PushSubscription, error) {
	rows, err := s.DB.Query(`SELECT id, owner, endpoint, p256dh, auth, created, updated FROM push_subscriptions WHERE owner = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var subs []PushSubscription
	for rows.Next() {
		var sub PushSubscription
		if err := rows.Scan(&sub.ID, &sub.Owner, &sub.Endpoint, &sub.P256dh, &sub.Auth, &sub.Created, &sub.Updated); err != nil {
			continue
		}
		subs = append(subs, sub)
	}
	return subs, rows.Err()
}

// DeletePushSubscription removes a push subscription for a user by endpoint.
func (s *Store) DeletePushSubscription(userID, endpoint string) error {
	_, err := s.DB.Exec(`DELETE FROM push_subscriptions WHERE owner = ? AND endpoint = ?`, userID, endpoint)
	return err
}

// HasDiaryContent reports whether a diary with non-empty content exists for the
// given owner and date. Used to skip reminder notifications when the day's diary
// has already been written.
func (s *Store) HasDiaryContent(owner, date string) (bool, error) {
	datePrefix := date + " "
	var count int
	err := s.DB.QueryRow(`SELECT COUNT(*) FROM diaries WHERE owner = ? AND date LIKE ? AND content != ''`, owner, datePrefix+"%").Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// GetVAPIDKey returns a stored VAPID key (public or private) by name.
func (s *Store) GetVAPIDKey(name string) (string, error) {
	return getMeta(s.DB, "webpush."+name)
}

// SetVAPIDKey stores a VAPID key (public or private) by name.
func (s *Store) SetVAPIDKey(name, value string) error {
	return setMeta(s.DB, "webpush."+name, value)
}

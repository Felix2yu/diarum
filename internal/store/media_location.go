package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/songtianlun/diarum/internal/imaging"
)

// Where the location scan of a photo stands. A photo without a record has not
// been looked at yet.
const (
	mediaLocated     = "located"
	mediaNoLocation  = "none"
	mediaLocateError = "failed"
)

const (
	// locateTimeout bounds reading one original, so storage that stopped
	// answering cannot stall the scan.
	locateTimeout = time.Minute
	// locateGrace leaves alone photos whose upload may still be running; the
	// upload records their location itself.
	locateGrace = 2 * time.Minute
	// Photos that could not be read are tried again after 10 minutes, then
	// at growing intervals, at most a day apart.
	locateRetryMin = 10 * time.Minute
	locateRetryMax = 24 * time.Hour
)

// timeLayout is how media timestamps are stored; they sort as strings.
const timeLayout = "2006-01-02 15:04:05.000Z"

// maxLocateSourceBytes bounds how much of an original is read for its
// metadata (uploads are capped at 50MB).
const maxLocateSourceBytes = 64 << 20

// mediaLocationColumns are the media columns read back by queryMedia; keep in
// step with scanMedia.
const mediaLocationColumns = `alt, created, file, id, name, owner, updated, deleted_at`

// SettingAutoLocate is whether the background scan reads the locations of a
// user's photos (on unless turned off). Uploads and scans started by hand read
// them either way.
const SettingAutoLocate = "media.auto_locate"

// ErrLocateRecord is returned when a scan result could not be saved, as
// opposed to a photo that could not be read.
var ErrLocateRecord = errors.New("saving photo location failed")

// mediaLocationSchema keeps photo locations apart from the media table: they
// are derived from the files and can be rebuilt at any time.
var mediaLocationSchema = []string{
	`CREATE TABLE IF NOT EXISTS media_locations (
		media TEXT PRIMARY KEY NOT NULL,
		status TEXT NOT NULL,
		lat REAL DEFAULT 0 NOT NULL,
		lng REAL DEFAULT 0 NOT NULL,
		taken TEXT DEFAULT '' NOT NULL,
		attempts INTEGER DEFAULT 0 NOT NULL,
		retry_at TEXT DEFAULT '' NOT NULL,
		checked TEXT NOT NULL,
		FOREIGN KEY(media) REFERENCES media(id) ON DELETE CASCADE
	)`,
	`CREATE INDEX IF NOT EXISTS idx_media_locations_status ON media_locations(status, retry_at)`,
}

// locatableMedia limits a query on media (m) to stored photos that can carry
// EXIF; keep in step with imaging.HasMetadata.
const locatableMedia = `m.deleted_at = '' AND (lower(m.file) LIKE '%.jpg' OR lower(m.file) LIKE '%.jpeg' OR lower(m.file) LIKE '%.png' OR lower(m.file) LIKE '%.webp')`

// queryMedia runs a media query and reads every row before returning, so the
// single database connection is free again for the caller.
func (s *Store) queryMedia(query string, args ...any) ([]*Media, error) {
	rows, err := s.DB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]*Media, 0)
	for rows.Next() {
		media, err := scanMedia(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, media)
	}
	return items, rows.Err()
}

// placeholders builds the ? list of an IN clause of n entries.
func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// UnlocatedMedia returns up to limit photos of owner whose location is still
// to be read: ones never looked at, then failed ones due for another try.
func (s *Store) UnlocatedMedia(owner string, now time.Time, limit int) ([]*Media, error) {
	return s.queryMedia(`SELECT `+mediaLocationColumns+` FROM media WHERE id IN (
			SELECT m.id FROM media m LEFT JOIN media_locations l ON l.media = m.id
			WHERE m.owner = ? AND `+locatableMedia+` AND (
				(l.media IS NULL AND m.created < ?) OR (l.status = '`+mediaLocateError+`' AND l.retry_at <= ?))
			ORDER BY l.media IS NOT NULL, m.created DESC LIMIT ?
		)`, owner, now.Add(-locateGrace).UTC().Format(timeLayout), now.UTC().Format(timeLayout), limit)
}

// AutoLocate reports whether the background scan covers owner's photos.
func (s *Store) AutoLocate(owner string) (bool, error) {
	return s.enabledSetting(owner, SettingAutoLocate)
}

// LocateMedia reads where a photo was taken from its stored original and
// records the outcome. When the original cannot be read the error is
// returned and the photo becomes due again later.
func (s *Store) LocateMedia(ctx context.Context, media *Media) error {
	meta, err := s.readMediaMetadata(ctx, media)
	if err != nil {
		if recordErr := s.recordLocateFailure(media.ID, time.Now()); recordErr != nil {
			return fmt.Errorf("%w: %v", ErrLocateRecord, recordErr)
		}
		return err
	}
	if err := s.recordMediaLocation(media.ID, meta); err != nil {
		return fmt.Errorf("%w: %v", ErrLocateRecord, err)
	}
	return nil
}

// readMediaMetadata opens and reads media, giving up after locateTimeout or
// when ctx ends even if the storage never answers.
func (s *Store) readMediaMetadata(ctx context.Context, media *Media) (imaging.Metadata, error) {
	ctx, cancel := context.WithTimeout(ctx, locateTimeout)
	defer cancel()
	type outcome struct {
		meta imaging.Metadata
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		// A file that trips the parser must not take the server down with it.
		defer func() {
			if r := recover(); r != nil {
				done <- outcome{err: fmt.Errorf("reading metadata panicked: %v", r)}
			}
		}()
		reader, err := s.OpenMediaFile(media)
		if err != nil {
			done <- outcome{err: fmt.Errorf("open original: %w", err)}
			return
		}
		defer reader.Close()
		// Closing the reader ends a read that hangs.
		stop := context.AfterFunc(ctx, func() { _ = reader.Close() })
		defer stop()
		meta, err := imaging.ReadMetadata(io.LimitReader(reader, maxLocateSourceBytes))
		if err != nil {
			err = fmt.Errorf("read original: %w", err)
		}
		done <- outcome{meta: meta, err: err}
	}()
	select {
	case result := <-done:
		return result.meta, result.err
	case <-ctx.Done():
		return imaging.Metadata{}, ctx.Err()
	}
}

func (s *Store) recordMediaLocation(id string, meta imaging.Metadata) error {
	status := mediaNoLocation
	if meta.HasLocation {
		status = mediaLocated
	}
	// Selecting from media skips a photo deleted while it was being read.
	_, err := s.DB.Exec(`INSERT OR REPLACE INTO media_locations(media, status, lat, lng, taken, checked)
		SELECT id, ?, ?, ?, ?, ? FROM media WHERE id = ?`, status, meta.Lat, meta.Lng, meta.Taken, nowString(), id)
	return err
}

func (s *Store) recordLocateFailure(id string, now time.Time) error {
	var attempts int
	err := s.DB.QueryRow(`SELECT attempts FROM media_locations WHERE media = ?`, id).Scan(&attempts)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	retryAt := now.Add(locateRetryDelay(attempts)).UTC().Format(timeLayout)
	_, err = s.DB.Exec(`INSERT OR REPLACE INTO media_locations(media, status, attempts, retry_at, checked)
		SELECT id, ?, ?, ?, ? FROM media WHERE id = ?`, mediaLocateError, attempts+1, retryAt, nowString(), id)
	return err
}

// locateRetryDelay is how long to wait after a failure, given how many came
// before it.
func locateRetryDelay(previous int) time.Duration {
	delay := locateRetryMin
	for ; previous > 0 && delay < locateRetryMax; previous-- {
		delay *= 2
	}
	return min(delay, locateRetryMax)
}

// RetryFailedLocations makes owner's unreadable photos due again right away.
func (s *Store) RetryFailedLocations(owner string) error {
	_, err := s.DB.Exec(`UPDATE media_locations SET retry_at = '', attempts = 0
		WHERE status = ? AND media IN (SELECT id FROM media WHERE owner = ?)`, mediaLocateError, owner)
	return err
}

// MediaOwners returns the users that have images, in or out of the trash.
func (s *Store) MediaOwners() ([]string, error) {
	rows, err := s.DB.Query(`SELECT DISTINCT owner FROM media WHERE owner != '' ORDER BY owner`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	owners := make([]string, 0)
	for rows.Next() {
		var owner string
		if err := rows.Scan(&owner); err != nil {
			return nil, err
		}
		owners = append(owners, owner)
	}
	return owners, rows.Err()
}

// MediaPoint is a photo on the map.
type MediaPoint struct {
	ID   string  `json:"id"`
	File string  `json:"file"`
	Name string  `json:"name"`
	Lat  float64 `json:"lat"`
	Lng  float64 `json:"lng"`
	// Date is the photo's day on the timeline: the earliest entry that uses
	// it ("" until an entry does); Taken the camera's local time and Created
	// the upload time.
	Date    string `json:"date"`
	Taken   string `json:"taken"`
	Created string `json:"created"`
	// Diaries are the days of the entries the photo is linked to.
	Diaries []string `json:"diaries"`
}

// mediaDayExpr is a photo's timeline day: the earliest entry that uses it,
// "" until one does.
const mediaDayExpr = `COALESCE((SELECT substr(MIN(d.date), 1, 10) FROM diary_images di
			JOIN diaries d ON d.id = di.diary_id AND d.owner = m.owner
			WHERE di.media_id = m.id), '')`

// mediaDiariesExpr lists the days of the entries a photo is linked to.
const mediaDiariesExpr = `COALESCE((SELECT json_group_array(substr(d.date, 1, 10)) FROM diary_images di
			JOIN diaries d ON d.id = di.diary_id AND d.owner = m.owner
			WHERE di.media_id = m.id), '[]')`

// MediaPoints returns every located photo of owner outside the trash, newest
// first.
func (s *Store) MediaPoints(owner string) ([]MediaPoint, error) {
	rows, err := s.DB.Query(`SELECT id, file, name, lat, lng, day, taken, created, diaries FROM (
			SELECT m.id AS id, m.file AS file, m.name AS name, l.lat AS lat, l.lng AS lng,
				`+mediaDayExpr+` AS day, l.taken AS taken, m.created AS created,
				`+mediaDiariesExpr+` AS diaries
			FROM media m JOIN media_locations l ON l.media = m.id
			WHERE m.owner = ? AND m.deleted_at = '' AND l.status = ?
		) ORDER BY COALESCE(NULLIF(day, ''), NULLIF(taken, ''), created) DESC, id DESC`, owner, mediaLocated)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	points := make([]MediaPoint, 0)
	for rows.Next() {
		var p MediaPoint
		var diaries string
		if err := rows.Scan(&p.ID, &p.File, &p.Name, &p.Lat, &p.Lng, &p.Date, &p.Taken, &p.Created, &diaries); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(diaries), &p.Diaries); err != nil {
			return nil, err
		}
		slices.Sort(p.Diaries)
		p.Diaries = slices.Compact(p.Diaries)
		points = append(points, p)
	}
	return points, rows.Err()
}

// MediaLocation is where and when a photo was taken.
type MediaLocation struct {
	Lat float64 `json:"lat"`
	Lng float64 `json:"lng"`
	// Taken is the camera's local time; "" if unknown.
	Taken string `json:"taken"`
}

// mediaLocations returns the known locations among the given media, by ID.
func (s *Store) mediaLocations(ids []any) (map[string]*MediaLocation, error) {
	locations := make(map[string]*MediaLocation)
	if len(ids) == 0 {
		return locations, nil
	}
	rows, err := s.DB.Query(`SELECT media, lat, lng, taken FROM media_locations WHERE status = ? AND media IN (`+placeholders(len(ids))+`)`,
		append([]any{mediaLocated}, ids...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var location MediaLocation
		if err := rows.Scan(&id, &location.Lat, &location.Lng, &location.Taken); err != nil {
			return nil, err
		}
		locations[id] = &location
	}
	return locations, rows.Err()
}

// LocationStats counts how far the location scan of a user's photos is.
type LocationStats struct {
	// Total is the photos that can carry a location at all.
	Total   int `json:"total"`
	Located int `json:"located"`
	// None is the photos that were read and have no location.
	None int `json:"none"`
	// Failed is the photos that could not be read; they are tried again.
	Failed  int `json:"failed"`
	Pending int `json:"pending"`
}

// LocationStats returns the location scan counts of owner.
func (s *Store) LocationStats(owner string) (LocationStats, error) {
	var stats LocationStats
	rows, err := s.DB.Query(`SELECT COALESCE(l.status, ''), COUNT(*) FROM media m LEFT JOIN media_locations l ON l.media = m.id
		WHERE m.owner = ? AND `+locatableMedia+` GROUP BY 1`, owner)
	if err != nil {
		return stats, err
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return stats, err
		}
		stats.Total += count
		switch status {
		case mediaLocated:
			stats.Located = count
		case mediaNoLocation:
			stats.None = count
		case mediaLocateError:
			stats.Failed = count
		default:
			stats.Pending = count
		}
	}
	return stats, rows.Err()
}

package store

import (
	"database/sql"
	"sort"
)

// 打卡（check-ins）记录用户某个时刻在某个地点。带定位信息的照片同样算打卡，
// 但它们由媒体库推导（见 MediaPoints），不写入 checkins 表。

// Checkin 是用户手工记录的一个地点。
type Checkin struct {
	ID    string `json:"id"`
	Owner string `json:"owner"`
	// Lat 与 Lng 为 WGS84 坐标。
	Lat float64 `json:"lat"`
	Lng float64 `json:"lng"`
	// Time 是当地钟面时间（"2006-01-02 15:04:05"），与照片的 Taken 一致。
	Time string `json:"time"`
	// Date 是 Time 的日期，即打卡所属的日记日。
	Date string `json:"date"`
	Name string `json:"name"`
	// Address 是地图服务返回的地点名称；未知时为空。
	Address string `json:"address"`
	Note    string `json:"note"`
	Created string `json:"created"`
	Updated string `json:"updated"`
}

// SettingPhotoCheckins is whether located photos count as check-ins (on unless
// turned off). As nothing is stored for them, it works for old photos as well.
const SettingPhotoCheckins = "checkins.from_photos"

// 打卡点来源。
const (
	CheckinManual = "manual"
	CheckinPhoto  = "photo"
)

// CheckinPoint 是任意一个打卡点：手工记录的，或带定位的照片。
type CheckinPoint struct {
	Checkin
	Source string `json:"source"`
	// Photo 仅在 Source 为 CheckinPhoto 时非空，此时 ID 为媒体 ID。
	Photo *MediaPoint `json:"photo,omitempty"`
}

func migrateCheckinSchema(db *sql.DB) error {
	for _, statement := range []string{
		`CREATE TABLE IF NOT EXISTS checkins (
			address TEXT DEFAULT '' NOT NULL,
			created TEXT NOT NULL,
			id TEXT PRIMARY KEY NOT NULL,
			lat REAL NOT NULL,
			lng REAL NOT NULL,
			name TEXT DEFAULT '' NOT NULL,
			note TEXT DEFAULT '' NOT NULL,
			owner TEXT NOT NULL,
			time TEXT NOT NULL,
			updated TEXT NOT NULL,
			FOREIGN KEY(owner) REFERENCES users(id) ON DELETE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_checkins_owner_time ON checkins(owner, time)`,
	} {
		if _, err := db.Exec(statement); err != nil {
			return err
		}
	}
	return nil
}

const checkinColumns = `id, owner, lat, lng, time, substr(time, 1, 10), name, address, note, created, updated`

func scanCheckin(row interface{ Scan(dest ...any) error }) (*Checkin, error) {
	c := &Checkin{}
	if err := row.Scan(&c.ID, &c.Owner, &c.Lat, &c.Lng, &c.Time, &c.Date, &c.Name, &c.Address, &c.Note, &c.Created, &c.Updated); err != nil {
		return nil, err
	}
	return c, nil
}

// ListCheckins 返回 owner 从 start 到 end（YYYY-MM-DD，含边界）的手工打卡，最新在前。
// 边界为空表示该侧不限。
func (s *Store) ListCheckins(owner, start, end string) ([]*Checkin, error) {
	rows, err := s.DB.Query(`SELECT `+checkinColumns+` FROM checkins
		WHERE owner = ? AND (? = '' OR substr(time, 1, 10) >= ?) AND (? = '' OR substr(time, 1, 10) <= ?)
		ORDER BY time DESC, id DESC`, owner, start, start, end, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	checkins := make([]*Checkin, 0)
	for rows.Next() {
		c, err := scanCheckin(rows)
		if err != nil {
			return nil, err
		}
		checkins = append(checkins, c)
	}
	return checkins, rows.Err()
}

// PhotoCheckins 报告 owner 带定位的照片是否计入打卡。
func (s *Store) PhotoCheckins(owner string) (bool, error) {
	return s.enabledSetting(owner, SettingPhotoCheckins)
}

// ListCheckinPoints 返回 owner 从 start 到 end 的打卡点（含带定位的照片），最新在前。
// 用户关闭照片打卡后不再返回照片。
func (s *Store) ListCheckinPoints(owner, start, end string) ([]CheckinPoint, error) {
	manual, err := s.ListCheckins(owner, start, end)
	if err != nil {
		return nil, err
	}
	withPhotos, err := s.PhotoCheckins(owner)
	if err != nil {
		return nil, err
	}
	var photos []MediaPoint
	if withPhotos {
		if photos, err = s.MediaPoints(owner); err != nil {
			return nil, err
		}
	}
	points := make([]CheckinPoint, 0, len(manual)+len(photos))
	for _, c := range manual {
		points = append(points, CheckinPoint{Checkin: *c, Source: CheckinManual})
	}
	for i := range photos {
		p := &photos[i]
		// 照片的日期与地图上一致：优先所属日记日，其次拍摄日，最后上传日。
		date := p.Date
		if date == "" {
			date = DateOnly(p.Taken)
		}
		if date == "" {
			date = DateOnly(p.Created)
		}
		if (start != "" && date < start) || (end != "" && date > end) {
			continue
		}
		points = append(points, CheckinPoint{
			Checkin: Checkin{ID: p.ID, Owner: owner, Lat: p.Lat, Lng: p.Lng, Time: p.Taken, Date: date, Created: p.Created, Updated: p.Created},
			Source:  CheckinPhoto,
			Photo:   p,
		})
	}
	sort.SliceStable(points, func(i, j int) bool {
		if points[i].Date != points[j].Date {
			return points[i].Date > points[j].Date
		}
		return points[i].Time > points[j].Time
	})
	return points, nil
}

// GetCheckin 返回 owner 的一条手工打卡，不存在时返回 ErrNotFound。
func (s *Store) GetCheckin(owner, id string) (*Checkin, error) {
	return scanCheckin(s.DB.QueryRow(`SELECT `+checkinColumns+` FROM checkins WHERE owner = ? AND id = ?`, owner, id))
}

// SaveCheckin 在 ID 为空时新建打卡，否则更新；日期与时间戳由数据库/服务端填充。
func (s *Store) SaveCheckin(c *Checkin) (*Checkin, error) {
	now := nowString()
	id := c.ID
	if id == "" {
		var err error
		if id, err = GenerateID(); err != nil {
			return nil, err
		}
		if _, err := s.DB.Exec(`INSERT INTO checkins(id, owner, lat, lng, time, name, address, note, created, updated) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, c.Owner, c.Lat, c.Lng, c.Time, c.Name, c.Address, c.Note, now, now); err != nil {
			return nil, err
		}
	} else {
		result, err := s.DB.Exec(`UPDATE checkins SET lat = ?, lng = ?, time = ?, name = ?, address = ?, note = ?, updated = ? WHERE owner = ? AND id = ?`,
			c.Lat, c.Lng, c.Time, c.Name, c.Address, c.Note, now, c.Owner, id)
		if err != nil {
			return nil, err
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return nil, ErrNotFound
		}
	}
	return s.GetCheckin(c.Owner, id)
}

// DeleteCheckin 删除 owner 的一条手工打卡。
func (s *Store) DeleteCheckin(owner, id string) error {
	result, err := s.DB.Exec(`DELETE FROM checkins WHERE owner = ? AND id = ?`, owner, id)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

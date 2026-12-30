package store

import (
	"database/sql"
	"html"
	"net/url"
	"strings"
)

// 图库时间线条目的类型：media 是 Diarum 存储的图片，external 是日记正文
// 引用的外链图片（例如 Chevereto）。
const (
	GalleryKindMedia    = "media"
	GalleryKindExternal = "external"
)

// MediaLookup 是按地址在日记正文中查到的图库视角：存储图片带关联日记与
// 拍摄位置（已入回收站的查不到），外链图片带引用它的日记——即使展示它的
// 日记还没保存也会返回。
type MediaLookup struct {
	MediaWithExpand
	// Kind 为 "media" 或 "external"。
	Kind string `json:"kind"`
	// Managed 表示图片存放在 Diarum，可以移入回收站；外链图片只能从正文移除。
	Managed bool `json:"managed"`
	// URL 仅外链图片有：日记正文中的原始地址。
	URL string `json:"url,omitempty"`
	// Date 仅外链图片有：最早引用它的日记当天（"2006-01-02 00:00:00.000Z"），
	// 没有日记引用时为空。
	Date string `json:"date,omitempty"`
	// Location 是存储图片的拍摄位置，未知时缺省。
	Location *MediaLocation `json:"location,omitempty"`
}

// externalImageExtensions 是可作为外链图片引用的路径扩展名。
var externalImageExtensions = []string{".jpg", ".jpeg", ".png", ".gif", ".webp", ".avif", ".svg", ".bmp"}

// LookupGalleryItem 返回按地址在 owner 日记正文中查到的图库详情。
// 存储图片的地址匹配 /api/v1/files/media/<id>/...；其余 http(s) 且以图片
// 扩展名结尾的地址按外链图片处理。空地址、data:/blob: 地址、已入回收站或
// 不存在的存储图片返回 sql.ErrNoRows。
func (s *Store) LookupGalleryItem(owner, rawURL string) (*MediaLookup, error) {
	src := strings.TrimSpace(rawURL)
	lower := strings.ToLower(src)
	if src == "" || strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "blob:") {
		return nil, sql.ErrNoRows
	}
	if match := mediaURLPattern.FindStringSubmatch(src); match != nil {
		return s.lookupStoredMedia(owner, match[1])
	}
	if !isExternalImageURL(src) {
		return nil, sql.ErrNoRows
	}
	diaries, err := s.externalImageDiaries(owner, src)
	if err != nil {
		return nil, err
	}
	item := &MediaLookup{
		MediaWithExpand: MediaWithExpand{
			Media: Media{Name: externalImageName(src), Owner: owner},
		},
		Kind:    GalleryKindExternal,
		Managed: false,
		URL:     src,
	}
	if len(diaries) > 0 {
		item.Expand = &MediaExpand{Diary: diaries}
		day := diaries[0].Date
		if len(day) >= 10 {
			day = day[:10]
		}
		item.Date = day + " 00:00:00.000Z"
		item.Created = item.Date
	}
	return item, nil
}

// lookupStoredMedia 返回存储图片的图库详情；图片不存在、不属于 owner 或
// 已在回收站时返回 sql.ErrNoRows。
func (s *Store) lookupStoredMedia(owner, id string) (*MediaLookup, error) {
	media, err := scanMedia(s.DB.QueryRow(
		`SELECT alt, created, file, id, name, owner, updated, deleted_at FROM media
		WHERE id = ? AND owner = ? AND deleted_at = ''`, id, owner))
	if err != nil {
		return nil, err
	}
	diaryIDs, err := s.mediaDiaryIDs(owner, []string{id})
	if err != nil {
		return nil, err
	}
	linked := diaryIDs[id]
	if len(linked) > 0 {
		media.Diary = linked
	}
	locations, err := s.mediaLocations([]any{id})
	if err != nil {
		return nil, err
	}
	item := &MediaLookup{
		MediaWithExpand: MediaWithExpand{Media: *media},
		Kind:            GalleryKindMedia,
		Managed:         true,
		Location:        locations[id],
	}
	if len(linked) > 0 {
		diaries, err := s.diariesByIDs(owner, linked)
		if err != nil {
			return nil, err
		}
		item.Expand = &MediaExpand{Diary: diaries}
	}
	return item, nil
}

// diariesByIDs 按给定顺序返回同一 owner 的日记，只带 id、date、owner
// 三个字段——详情面板只用它们渲染关联日记。
func (s *Store) diariesByIDs(owner string, ids []string) ([]Diary, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, 0, len(ids)+1)
	args = append(args, owner)
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.DB.Query(`SELECT id, date FROM diaries WHERE owner = ? AND id IN (`+placeholders+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := make(map[string]Diary, len(ids))
	for rows.Next() {
		var diary Diary
		if err := rows.Scan(&diary.ID, &diary.Date); err != nil {
			return nil, err
		}
		diary.Owner = owner
		byID[diary.ID] = diary
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	diaries := make([]Diary, 0, len(ids))
	for _, id := range ids {
		if diary, ok := byID[id]; ok {
			diaries = append(diaries, diary)
		}
	}
	return diaries, nil
}

// externalImageDiaries 返回正文引用了该外链图片的日记，按日期升序。
// 本地 diary_images 只记录存储媒体，外链图片需要按正文内容匹配。
func (s *Store) externalImageDiaries(owner, src string) ([]Diary, error) {
	rows, err := s.DB.Query(`SELECT id, date, content FROM diaries
		WHERE owner = ? AND content LIKE ? ESCAPE '\' ORDER BY date ASC`,
		owner, "%"+likeEscape(src)+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	diaries := make([]Diary, 0)
	for rows.Next() {
		var id, date, content string
		if err := rows.Scan(&id, &date, &content); err != nil {
			return nil, err
		}
		// 正文里的 HTML 属性可能把 URL 中的 & 转义成 &amp;。
		if strings.Contains(content, src) || strings.Contains(html.UnescapeString(content), src) {
			diaries = append(diaries, Diary{ID: id, Date: date, Owner: owner})
		}
	}
	return diaries, rows.Err()
}

// isExternalImageURL 判断地址是否是 http(s) 且路径以图片扩展名结尾的外链。
func isExternalImageURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return false
	}
	path := strings.ToLower(parsed.Path)
	for _, ext := range externalImageExtensions {
		if strings.HasSuffix(path, ext) {
			return true
		}
	}
	return false
}

// externalImageName 是外链图片的可读名称：地址的文件名。
func externalImageName(raw string) string {
	name := raw
	if i := strings.IndexAny(name, "?#"); i >= 0 {
		name = name[:i]
	}
	name = strings.TrimRight(name, "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	if name == "" {
		return raw
	}
	return name
}

// likeEscape 转义 LIKE 模式中的通配符，配合 ESCAPE '\' 使用。
func likeEscape(raw string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(raw)
}

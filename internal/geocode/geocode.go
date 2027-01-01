// Package geocode 为地点命名：通过 Nominatim 服务（https://nominatim.org）把坐标转换为地址。
package geocode

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultURL 是 OpenStreetMap 的公共服务器：无需账号，要求每秒最多一次请求，
// 并且必须告知是哪个应用在查询。
const DefaultURL = "https://nominatim.openstreetmap.org/reverse"

const (
	userAgent   = "Diarum-Checkins/1.0"
	timeout     = 6 * time.Second
	minInterval = time.Second
	cacheLimit  = 1000
)

// Place 是某个坐标已知的信息，两个字段都可能为空。
type Place struct {
	// Name 是建筑、商户或街道名称，不含其余地址。
	Name    string `json:"name"`
	Address string `json:"address"`
}

// Geocoder 逐个查询地点并记住结果。
type Geocoder struct {
	endpoint string
	client   *http.Client
	interval time.Duration

	// turn 由正在进行的请求持有。
	turn chan struct{}
	last time.Time

	mu    sync.Mutex
	cache map[string]Place
}

// New 创建 Nominatim 反向地理编码器。设置为空表示使用 DefaultURL，"off" 表示关闭查询。
func New(setting string) (*Geocoder, error) {
	setting = strings.TrimSpace(setting)
	g := &Geocoder{client: &http.Client{Timeout: timeout}, interval: minInterval, turn: make(chan struct{}, 1), cache: map[string]Place{}}
	if strings.EqualFold(setting, "off") {
		return g, nil
	}
	if setting == "" {
		setting = DefaultURL
	}
	parsed, err := url.Parse(setting)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("geocoder must be an http(s) URL or \"off\", not %q", setting)
	}
	g.endpoint = setting
	return g, nil
}

// Reverse 返回 WGS84 坐标处的地点名称；language 为 Accept-Language 值。
// 关闭时返回空 Place。
func (g *Geocoder) Reverse(ctx context.Context, lat, lng float64, language string) (Place, error) {
	if g == nil || g.endpoint == "" {
		return Place{}, nil
	}
	// 五位小数约为米级，比任何手机定位都精细。
	latText, lngText := strconv.FormatFloat(lat, 'f', 5, 64), strconv.FormatFloat(lng, 'f', 5, 64)
	key := latText + "," + lngText + "," + language
	if place, ok := g.cached(key); ok {
		return place, nil
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case g.turn <- struct{}{}:
		defer func() { <-g.turn }()
	case <-ctx.Done():
		return Place{}, ctx.Err()
	}
	select {
	case <-time.After(time.Until(g.last.Add(g.interval))):
	case <-ctx.Done():
		return Place{}, ctx.Err()
	}
	defer func() { g.last = time.Now() }()

	place, err := g.fetch(ctx, latText, lngText, language)
	if err != nil {
		return Place{}, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.cache) >= cacheLimit {
		clear(g.cache)
	}
	g.cache[key] = place
	return place, nil
}

func (g *Geocoder) cached(key string) (Place, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	place, ok := g.cache[key]
	return place, ok
}

func (g *Geocoder) fetch(ctx context.Context, lat, lng, language string) (Place, error) {
	target, err := url.Parse(g.endpoint)
	if err != nil {
		return Place{}, err
	}
	query := target.Query()
	query.Set("format", "jsonv2")
	query.Set("zoom", "18")
	query.Set("lat", lat)
	query.Set("lon", lng)
	target.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return Place{}, err
	}
	req.Header.Set("User-Agent", userAgent)
	if language != "" {
		req.Header.Set("Accept-Language", language)
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return Place{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Place{}, fmt.Errorf("geocoder answered %s", resp.Status)
	}
	// 公海上返回的是 "error" 字段，也就没有地点。
	var body struct {
		Name        string `json:"name"`
		DisplayName string `json:"display_name"`
		Address     struct {
			Postcode    string `json:"postcode"`
			CountryCode string `json:"country_code"`
		} `json:"address"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return Place{}, err
	}
	return Place{Name: body.Name, Address: formatAddress(body.DisplayName, body.Address.Postcode, body.Address.CountryCode, language)}, nil
}

// formatAddress 按中文习惯从国家写到建筑；Nominatim 的地址顺序正好相反。
func formatAddress(display, postcode, country, language string) string {
	if !strings.HasPrefix(strings.ToLower(language), "zh") {
		return display
	}
	switch country {
	case "cn", "hk", "mo", "tw":
	default:
		return display
	}
	var out strings.Builder
	parts := strings.Split(display, ", ")
	for i := len(parts) - 1; i >= 0; i-- {
		if parts[i] != postcode {
			out.WriteString(parts[i])
		}
	}
	return out.String()
}

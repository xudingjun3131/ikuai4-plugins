package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
)

// liveVodCache 缓存当前生效的点播配置原始字节与直播列表，减少对上游的重复请求，
// 并在上游临时抖动时用旧缓存兜底（stale）。
type fetchCacheItem struct {
	body        []byte
	contentType string
	at          time.Time
}

type liveVodCache struct {
	mu      sync.Mutex
	vodTTL  time.Duration
	liveTTL time.Duration
	vod     map[string]*fetchCacheItem
	live    map[string]*fetchCacheItem
}

func newLiveVodCache() *liveVodCache {
	return &liveVodCache{
		vodTTL:  5 * time.Minute,
		liveTTL: 3 * time.Minute,
		vod:     map[string]*fetchCacheItem{},
		live:    map[string]*fetchCacheItem{},
	}
}

func (fc *liveVodCache) Clear() {
	fc.mu.Lock()
	fc.vod = map[string]*fetchCacheItem{}
	fc.live = map[string]*fetchCacheItem{}
	fc.mu.Unlock()
}

func (fc *liveVodCache) GetVod(ctx context.Context, src *Source) (body []byte, stale bool, err error) {
	fc.mu.Lock()
	item := fc.vod[src.ID]
	if item != nil && time.Since(item.at) < fc.vodTTL {
		b := append([]byte(nil), item.body...)
		fc.mu.Unlock()
		return b, false, nil
	}
	fc.mu.Unlock()

	cctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	res, ferr := fetchURL(cctx, src.URL, vodFetchLimit)
	if ferr == nil && len(res.Body) > 0 {
		fc.mu.Lock()
		fc.vod[src.ID] = &fetchCacheItem{body: res.Body, contentType: res.ContentType, at: time.Now()}
		fc.mu.Unlock()
		return res.Body, false, nil
	}
	if ferr == nil {
		ferr = errors.New("点播配置内容为空")
	}
	fc.mu.Lock()
	old := fc.vod[src.ID]
	fc.mu.Unlock()
	if old != nil {
		logf("点播源 %s 拉取失败(%v)，回退到缓存(%.0fs 前)", src.Name, ferr, time.Since(old.at).Seconds())
		return old.body, true, nil
	}
	return nil, false, ferr
}

func (fc *liveVodCache) GetLive(ctx context.Context, src *Source) (body []byte, contentType string, stale bool, err error) {
	fc.mu.Lock()
	item := fc.live[src.ID]
	if item != nil && time.Since(item.at) < fc.liveTTL {
		b := append([]byte(nil), item.body...)
		ct := item.contentType
		fc.mu.Unlock()
		return b, ct, false, nil
	}
	fc.mu.Unlock()

	cctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	res, ferr := fetchURL(cctx, src.URL, liveFetchLimit)
	if ferr == nil && len(res.Body) > 0 {
		fc.mu.Lock()
		fc.live[src.ID] = &fetchCacheItem{body: res.Body, contentType: res.ContentType, at: time.Now()}
		fc.mu.Unlock()
		return res.Body, res.ContentType, false, nil
	}
	if ferr == nil {
		ferr = errors.New("直播内容为空")
	}
	fc.mu.Lock()
	old := fc.live[src.ID]
	fc.mu.Unlock()
	if old != nil {
		logf("直播源 %s 拉取失败(%v)，回退到缓存(%.0fs 前)", src.Name, ferr, time.Since(old.at).Seconds())
		return old.body, old.contentType, true, nil
	}
	return nil, "", false, ferr
}

// resolveRef 把 TVBox 配置中的相对引用补全为绝对地址。
// 支持 "url;md5;xxx" 形式（分号后的校验后缀原样保留）。
func resolveRef(ref, base string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ref
	}
	urlPart, suffix := ref, ""
	if i := strings.Index(ref, ";"); i >= 0 {
		urlPart, suffix = ref[:i], ref[i:]
	}
	low := strings.ToLower(urlPart)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "data:") {
		return ref
	}
	// 仅处理路径样式（含 "/" 或以 ./ ../ 开头），其余原样返回
	if !strings.Contains(urlPart, "/") && !strings.HasPrefix(urlPart, ".") {
		return ref
	}
	bu, err := url.Parse(base)
	if err != nil {
		return ref
	}
	ru, err := url.Parse(strings.TrimPrefix(urlPart, "./"))
	if err != nil {
		return ref
	}
	return bu.ResolveReference(ru).String() + suffix
}

// buildTVBoxConfig 以生效点播配置为骨架，合并当前直播代理入口，产出 TVBox 可用配置。
func buildTVBoxConfig(raw []byte, cfgURL, liveName, liveURL string) ([]byte, error) {
	cleaned := cleanJSONText(raw)
	if cleaned == "" {
		return nil, errors.New("点播配置不是合法 JSON")
	}
	dec := json.NewDecoder(strings.NewReader(cleaned))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("点播配置解析失败: %v", err)
	}
	if s, ok := m["spider"].(string); ok {
		m["spider"] = resolveRef(s, cfgURL)
	}
	for _, k := range []string{"wallpaper", "logo"} {
		if s, ok := m[k].(string); ok && s != "" {
			m[k] = resolveRef(s, cfgURL)
		}
	}
	if liveURL != "" {
		name := liveName
		if name == "" {
			name = "聚合直播"
		}
		m["lives"] = []any{
			map[string]any{
				"group":      "live",
				"name":       name,
				"type":       json.Number("0"),
				"url":        liveURL,
				"playerType": json.Number("1"),
			},
		}
	} else if arr, ok := m["lives"].([]any); ok {
		for _, it := range arr {
			if obj, ok := it.(map[string]any); ok {
				if u, ok := obj["url"].(string); ok {
					obj["url"] = resolveRef(u, cfgURL)
				}
			}
		}
	}
	return json.Marshal(m)
}

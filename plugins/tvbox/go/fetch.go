package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// TVBox 主流客户端默认 UA；部分站点按 UA 区分返回（okhttp 为 TVBox 惯例）。
const fetchUA = "okhttp/3.15"

var httpClient = &http.Client{
	Timeout: 15 * time.Second,
	Transport: &http.Transport{
		Proxy: nil, // 直连，不走环境代理（路由器上本来也没有）
		DialContext: (&net.Dialer{
			Timeout:   8 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       30 * time.Second,
		TLSClientConfig:       &tls.Config{InsecureSkipVerify: true},
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 8 {
			return fmt.Errorf("重定向次数过多")
		}
		return nil
	},
}

type fetchResult struct {
	Status      int
	Body        []byte
	Truncated   bool
	ContentType string
	FinalURL    string
}

// normalizeFetchURL 处理非 ASCII 主机名（中文域名）并校验 scheme。
func normalizeFetchURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("不支持的协议: %s", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("缺少主机名")
	}
	u.Host = idnaHost(u.Host)
	return u.String(), nil
}

// fetchURL 抓取远程内容，最多读取 limit 字节（超过则截断并标记）。
func fetchURL(ctx context.Context, rawurl string, limit int64) (fetchResult, error) {
	var res fetchResult
	norm, err := normalizeFetchURL(rawurl)
	if err != nil {
		return res, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, norm, nil)
	if err != nil {
		return res, err
	}
	req.Header.Set("User-Agent", fetchUA)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := httpClient.Do(req)
	if err != nil {
		return res, err
	}
	defer resp.Body.Close()
	res.Status = resp.StatusCode
	res.ContentType = resp.Header.Get("Content-Type")
	if resp.Request != nil && resp.Request.URL != nil {
		res.FinalURL = resp.Request.URL.String()
	} else {
		res.FinalURL = norm
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return res, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	buf, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return res, err
	}
	if int64(len(buf)) > limit {
		res.Truncated = true
		buf = buf[:limit]
	}
	res.Body = buf
	return res, nil
}

package api

import (
	"encoding/json"
	"net/http"

	"github.com/GitterBois/runhooks/internal/gitsync"
)

// [groups-git-sync] 需求组从 Git 仓库同步的 REST 入口。
//
//	GET  /api/groups/git-sync      读取配置(密钥不回传, 只给是否已设置标记)
//	PUT  /api/groups/git-sync      保存配置(密钥字段留空 = 保持原值)
//	POST /api/groups/git-sync/run  立即拉取仓库并同步需求组与脚本

// groupGitSyncHandler: GET 读配置 / PUT 存配置。
func groupGitSyncHandler(s *gitsync.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s == nil {
			http.Error(w, "git sync unavailable", http.StatusServiceUnavailable)
			return
		}
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, map[string]any{"config": s.View()})
		case http.MethodPut:
			var in gitsync.Input
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
				http.Error(w, "invalid json", http.StatusBadRequest)
				return
			}
			v, err := s.SetConfig(in)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"config": v})
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}

// groupGitSyncRunHandler: 立即执行一次同步, 返回结果摘要(latest view 一起带回)。
func groupGitSyncRunHandler(s *gitsync.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s == nil {
			http.Error(w, "git sync unavailable", http.StatusServiceUnavailable)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		res, err := s.Sync(r.Context())
		if err != nil {
			http.Error(w, "同步失败: "+err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"result": res, "config": s.View()})
	}
}

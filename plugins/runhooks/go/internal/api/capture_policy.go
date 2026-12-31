package api

import (
	"encoding/json"
	"net/http"

	"github.com/GitterBois/runhooks/internal/capture"
)

func capturePolicyHandler(p *capture.Policy) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if p == nil {
			http.Error(w, "capture policy unavailable", http.StatusServiceUnavailable)
			return
		}
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, map[string]any{
				"config": p.Get(), "known_devices": p.KnownDevices(),
				"filtering": "record-only; forwarding is not blocked",
				"semantics": "device AND rule AND subscription AND domain; values within one dimension are ORed; empty=any; domain_mode=only limits recorded hosts",
			})
		case http.MethodPut:
			var cfg capture.Config
			if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
				http.Error(w, "invalid json", http.StatusBadRequest)
				return
			}
			out, err := p.Set(cfg)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": out})
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}

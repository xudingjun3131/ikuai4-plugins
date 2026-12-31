package api

import (
	"net/http"

	"github.com/GitterBois/runhooks/internal/capture"
)

// devicesHandler 暴露「当前生效的观测设备」的权威清单。
//
// [devices-source] 历史上所有设备视图(顶部统计/设备星图/终端画像)都由浏览器
// 从 /api/flows 按 clientAddr 聚合，而 flows 是内存态历史流：清空、引擎重启、
// 或记录条件(device AND rule AND domain)未命中都会让设备数变 0；反过来任何
// 第三方 IP 的一条流又会被算成「一个设备」。这里把设备提升为配置层一等数据，
// 数据源只取 capture policy，flows 仅用于会话/字节统计。
func devicesHandler(p *capture.Policy) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if p == nil {
			http.Error(w, "capture policy unavailable", http.StatusServiceUnavailable)
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		cfg := p.Get()
		known := p.KnownDevices()
		selected := cfg.Devices
		scope := "selected"
		if len(selected) == 0 {
			// 空=全部设备：以已登记设备表(devices.json)为权威清单，
			// 不再引入 ARP 在线设备，避免跳板机被算成观测目标。
			scope = "all"
			selected = known
		}
		type entry struct {
			IP       string `json:"ip"`
			MAC      string `json:"mac,omitempty"`
			Name     string `json:"name,omitempty"`
			Selected bool   `json:"selected"`
			Known    bool   `json:"known"`
		}
		knownSet := map[string]bool{}
		for _, d := range known {
			knownSet[d.IP+"|"+d.MAC] = true
		}
		items := make([]entry, 0, len(selected))
		for _, d := range selected {
			items = append(items, entry{
				IP: d.IP, MAC: d.MAC, Name: d.Name,
				Selected: scope == "selected",
				Known:    knownSet[d.IP+"|"+d.MAC],
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"devices":       items,
			"device_count":  len(items),
			"scope":         scope,
			"enabled":       cfg.Enabled,
			"known_devices": known,
			"source":        "capture_policy",
		})
	}
}

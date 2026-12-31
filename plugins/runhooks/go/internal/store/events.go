package store

import "sync"

const (
	EventFlowAdded     = "flow.added"
	EventFlowUpdated   = "flow.updated"
	EventCleared       = "cleared"
	EventCapturePaused = "capture_paused"
	// [devices-source] 配置层设备清单变化时通知前端重拉权威设备列表。
	// 设备不再由 /api/flows 的历史流聚合推断，清空流/重启都不会让它消失。
	EventDevicesChanged = "devices.changed"
)

// Event is a store mutation notification (SSE payload source).
type Event struct {
	Type   string
	Flow   *Flow
	Paused *bool
}

// EventHandler is called without the store lock; keep it non-blocking.
type EventHandler func(Event)

// Subscribe registers h; returned func unsubscribes (idempotent).
func (s *Store) Subscribe(h EventHandler) (unsubscribe func()) {
	if h == nil {
		return func() {}
	}
	id := s.subSeq.Add(1)
	s.subMu.Lock()
	if s.subs == nil {
		s.subs = make(map[uint64]EventHandler)
	}
	s.subs[id] = h
	s.subMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			s.subMu.Lock()
			delete(s.subs, id)
			s.subMu.Unlock()
		})
	}
}

// Publish 让非 store 组件(capture policy / 需求组)在同一条 SSE 总线上广播
// 配置类事件; 与 publish 语义一致，仅包一层导出。
func (s *Store) Publish(ev Event) { s.publish(ev) }

func (s *Store) publish(ev Event) {
	s.subMu.RLock()
	if len(s.subs) == 0 {
		s.subMu.RUnlock()
		return
	}
	handlers := make([]EventHandler, 0, len(s.subs))
	for _, h := range s.subs {
		handlers = append(handlers, h)
	}
	s.subMu.RUnlock()
	for _, h := range handlers {
		h(ev)
	}
}

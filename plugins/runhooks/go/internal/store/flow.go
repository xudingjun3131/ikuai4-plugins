package store

import "time"

// FlowID is a branded capture flow identifier.
type FlowID string

// State is the lifecycle of a captured flow.
type State string

const (
	StatePending State = "pending"
	StateActive  State = "active"
	StateDone    State = "done"
	StateError   State = "error"
)

// Message is a captured HTTP request or response (frozen contract).
type Message struct {
	Method    string
	URL       string
	Proto     string
	Status    int // response only; 0 for request
	Headers   map[string][]string
	Body      []byte
	Truncated bool
	Size      int64
}

// WSFrame is one captured WebSocket data/control frame (todo 22).
type WSFrame struct {
	Dir       string // c2s | s2c
	Opcode    int    // RFC6455 opcode
	Len       int64  // full payload length
	Payload   []byte // capped capture
	Truncated bool
	At        time.Time
}

// DeviceAttribution identifies the LAN endpoint associated with a flow.
type DeviceAttribution struct {
	IP   string `json:"ip"`
	MAC  string `json:"mac,omitempty"`
	Name string `json:"name,omitempty"`
}

// FlowAttribution records why a flow was selected: device, rewrite rules and subscriptions.
// Empty slices are normalized to [] by the capture policy for JSON clients.
type FlowAttribution struct {
	Device          DeviceAttribution `json:"device"`
	RuleIDs         []string          `json:"rule_ids"`
	SubscriptionIDs []string          `json:"subscription_ids"`
}

// Flow is one captured request/response exchange (frozen contract).
type Flow struct {
	ID             FlowID
	State          State
	StartedAt      time.Time
	DoneAt         time.Time // zero until terminal
	ClientAddr     string
	Scheme         string
	Protocol       string // e.g. HTTP/1.1, HTTP/2.0, websocket
	Request        Message
	Response       Message
	Error          string
	Tags           []string
	WSFrames       []WSFrame
	HighlightColor string
	HighlightLabel string
	JA3            string          // TLS 客户端指纹(md5), 仅透明路径可算
	DstIP          string          // 目标 IP(连接层范围匹配用)
	Domain         string          // 目标域名: 从 HTTP Host 头 / TLS SNI / CONNECT 主机名取到的最佳值; 透明路径 URL 是 IP 时靠它显示域名
	Attribution    FlowAttribution `json:"attribution"` // 设备/规则/订阅归属(条件抓包与 MCP 查询用)
}

type CondOp string

const (
	CondAND CondOp = "and"
	CondOR  CondOp = "or"
)

// Cond is one multi-condition search clause (field: host|method|status|q|path|header|tag|protocol|scheme).
type Cond struct {
	Field string
	Op    string // eq|contains|neq; empty defaults by field
	Value string
}

// Filter selects flows for List. Host/Method/Status/Q/RespType always AND; Conds use Op (default and).
type Filter struct {
	Host           string
	Method         string
	Status         int
	Q              string
	RespType       string // 响应内容类型分类，见 resp_type.go
	Device         string // 设备 IP/MAC/名称(大小写不敏感)
	RuleID         string // 命中的引擎规则 ID
	SubscriptionID string // 命中的订阅 ID
	Op             CondOp
	Conds          []Cond
}

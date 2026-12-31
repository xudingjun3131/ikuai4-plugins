package api

import (
	"encoding/base64"
	"time"

	"github.com/GitterBois/runhooks/internal/store"
)

// flowsResponse is GET /api/flows JSON body (frozen contract).
// [perf-defect P1-1] Total 供分页用; 空壳阶段先声明让回归测试可编译。
type flowsResponse struct {
	Flows []flowDTO `json:"flows"`
	Total int       `json:"total,omitempty"`
}

// flowDTO is the JSON shape for one captured flow.
type flowDTO struct {
	ID             string                `json:"id"`
	State          string                `json:"state"`
	StartedAt      time.Time             `json:"startedAt"`
	DoneAt         *time.Time            `json:"doneAt,omitempty"`
	ClientAddr     string                `json:"clientAddr,omitempty"`
	Scheme         string                `json:"scheme,omitempty"`
	Protocol       string                `json:"protocol,omitempty"`
	Request        messageDTO            `json:"request"`
	Response       messageDTO            `json:"response"`
	Error          string                `json:"error,omitempty"`
	Tags           []string              `json:"tags,omitempty"`
	WSFrames       []wsFrameDTO          `json:"wsFrames,omitempty"`
	HighlightColor string                `json:"highlightColor,omitempty"`
	HighlightLabel string                `json:"highlightLabel,omitempty"`
	Domain         string                `json:"domain,omitempty"`
	Attribution    store.FlowAttribution `json:"attribution"`
}

// wsFrameDTO is one captured WebSocket frame in API JSON.
type wsFrameDTO struct {
	Dir       string    `json:"dir"`
	Opcode    int       `json:"opcode"`
	Len       int64     `json:"len"`
	Payload   string    `json:"payload,omitempty"` // base64
	Truncated bool      `json:"truncated,omitempty"`
	At        time.Time `json:"at"`
}

// messageDTO is request or response in API JSON.
// Body is base64 of raw captured bytes; BodyDisplay is optional gunzipped text for UI.
type messageDTO struct {
	Method      string              `json:"method,omitempty"`
	URL         string              `json:"url,omitempty"`
	Proto       string              `json:"proto,omitempty"`
	Status      int                 `json:"status,omitempty"`
	Headers     map[string][]string `json:"headers,omitempty"`
	Body        string              `json:"body,omitempty"` // base64
	BodyDisplay string              `json:"bodyDisplay,omitempty"`
	Truncated   bool                `json:"truncated,omitempty"`
	Size        int64               `json:"size,omitempty"`
}

func flowToDTO(f store.Flow) flowDTO {
	return flowToDTOEx(f, true)
}

// flowToSummaryDTO [perf-defect P1-1] 列表与 SSE 增量用: 元数据全保留,
// 但剔除 Body(base64)/BodyDisplay(解压+编码转换)/WSFrames —— 这三项在
// 5000 条规模下会把单次列表响应撑到 GB 级, 且每个 SSE 订阅者独立 marshal。
// 详情端点仍用 flowToDTO(includeBody=true), 由前端按需拉 /api/flows/<id>。
func flowToSummaryDTO(f store.Flow) flowDTO {
	return flowToDTOEx(f, false)
}

func flowToDTOEx(f store.Flow, includeBody bool) flowDTO {
	attribution := f.Attribution
	if attribution.RuleIDs == nil {
		attribution.RuleIDs = []string{}
	}
	if attribution.SubscriptionIDs == nil {
		attribution.SubscriptionIDs = []string{}
	}
	dto := flowDTO{
		ID:             string(f.ID),
		State:          string(f.State),
		StartedAt:      f.StartedAt,
		ClientAddr:     f.ClientAddr,
		Scheme:         f.Scheme,
		Protocol:       f.Protocol,
		Request:        messageToDTOEx(f.Request, includeBody),
		Response:       messageToDTOEx(f.Response, includeBody),
		Error:          f.Error,
		Tags:           f.Tags,
		HighlightColor: f.HighlightColor,
		HighlightLabel: f.HighlightLabel,
		Domain:         f.Domain,
		Attribution:    attribution,
	}
	if !f.DoneAt.IsZero() {
		t := f.DoneAt
		dto.DoneAt = &t
	}
	if includeBody && len(f.WSFrames) > 0 {
		dto.WSFrames = make([]wsFrameDTO, len(f.WSFrames))
		for i, fr := range f.WSFrames {
			dto.WSFrames[i] = wsFrameDTO{
				Dir:       fr.Dir,
				Opcode:    fr.Opcode,
				Len:       fr.Len,
				Truncated: fr.Truncated,
				At:        fr.At,
			}
			if len(fr.Payload) > 0 {
				dto.WSFrames[i].Payload = base64.StdEncoding.EncodeToString(fr.Payload)
			}
		}
	}
	return dto
}

func messageToDTO(m store.Message) messageDTO {
	return messageToDTOEx(m, true)
}

func messageToDTOEx(m store.Message, includeBody bool) messageDTO {
	dto := messageDTO{
		Method:    m.Method,
		URL:       m.URL,
		Proto:     m.Proto,
		Status:    m.Status,
		Headers:   m.Headers,
		Truncated: m.Truncated,
		Size:      m.Size,
	}
	if includeBody && len(m.Body) > 0 {
		dto.Body = base64.StdEncoding.EncodeToString(m.Body)
		dto.BodyDisplay = bodyDisplay(m.Headers, m.Body)
	}
	return dto
}

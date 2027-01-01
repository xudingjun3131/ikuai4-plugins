package protocol

import (
	"net/http"

	"github.com/GitterBois/runhooks/internal/proxy"
)

// adapter 把原生协议注册表挂进引擎的 ProxyHooks 槽位。
type adapter struct{ reg *Registry }

func NewProxyHooks(reg *Registry) proxy.ProxyHooks { return &adapter{reg: reg} }

func (a *adapter) OnRequest(req *http.Request) (*http.Request, *http.Response, proxy.RequestAction) {
	if a == nil || a.reg == nil {
		return req, nil, proxy.RequestContinue
	}
	nreq, resp, action := a.reg.OnRequest(req)
	return nreq, resp, proxy.RequestAction(action)
}

func (a *adapter) OnResponse(resp *http.Response) (*http.Response, proxy.ResponseAction) {
	if a == nil || a.reg == nil {
		return resp, proxy.ResponseContinue
	}
	nresp, action := a.reg.OnResponse(resp)
	return nresp, proxy.ResponseAction(action)
}

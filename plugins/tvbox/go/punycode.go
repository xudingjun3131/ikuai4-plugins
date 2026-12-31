package main

import (
	"strings"
	"unicode"
)

// RFC 3492 punycode 编码器（仅需编码，无外部依赖）。
// 目的：目录里存在中文域名（如 http://影视仓.com/），Go 的 net/http 要求
// 主机名为 ASCII，发请求前需把非 ASCII 标签转成 xn-- 形式。

const (
	pcBase        = 36
	pcTMin        = 1
	pcTMax        = 26
	pcSkew        = 38
	pcDamp        = 700
	pcInitialBias = 72
	pcInitialN    = 128
)

func pcAdapt(delta, numPoints int, firstTime bool) int {
	if firstTime {
		delta /= pcDamp
	} else {
		delta /= 2
	}
	delta += delta / numPoints
	k := 0
	for delta > ((pcBase-pcTMin)*pcTMax)/2 {
		delta /= pcBase - pcTMin
		k += pcBase
	}
	return k + (pcBase-pcTMin+1)*delta/(delta+pcSkew)
}

func pcEncodeDigit(d int) byte {
	if d < 26 {
		return byte('a' + d)
	}
	return byte('0' + d - 26)
}

// punycodeEncode 编码单个域名标签（不含 xn-- 前缀）。
func punycodeEncode(label string) string {
	runes := []rune(strings.ToLower(label))
	var out []byte
	basic := 0
	for _, r := range runes {
		if r < 0x80 {
			out = append(out, byte(r))
			basic++
		}
	}
	h := basic
	if basic > 0 {
		out = append(out, '-')
	}
	n := pcInitialN
	delta := 0
	bias := pcInitialBias
	for h < len(runes) {
		m := 0x7fffffff
		for _, r := range runes {
			if int(r) >= n && int(r) < m {
				m = int(r)
			}
		}
		delta += (m - n) * (h + 1)
		n = m
		for _, r := range runes {
			c := int(r)
			if c < n {
				delta++
			}
			if c == n {
				q := delta
				for k := pcBase; ; k += pcBase {
					t := k - bias
					if t < pcTMin {
						t = pcTMin
					} else if t > pcTMax {
						t = pcTMax
					}
					if q < t {
						break
					}
					out = append(out, pcEncodeDigit(t+(q-t)%(pcBase-t)))
					q = (q - t) / (pcBase - t)
				}
				out = append(out, pcEncodeDigit(q))
				bias = pcAdapt(delta, h+1, h == basic)
				delta = 0
				h++
			}
		}
		delta++
		n++
	}
	return string(out)
}

func isASCIIHost(s string) bool {
	for _, r := range s {
		if r > unicode.MaxASCII {
			return false
		}
	}
	return true
}

// idnaHost 把主机名（可含端口）转成 ASCII 兼容形式。
func idnaHost(host string) string {
	hostPart, port := host, ""
	if i := strings.LastIndex(host, ":"); i >= 0 && !strings.Contains(host[i+1:], "]") {
		hostPart, port = host[:i], host[i:]
	}
	if isASCIIHost(hostPart) {
		return host
	}
	labels := strings.Split(hostPart, ".")
	for i, l := range labels {
		if !isASCIIHost(l) {
			labels[i] = "xn--" + punycodeEncode(l)
		}
	}
	return strings.Join(labels, ".") + port
}

package main

// AF_PACKET 旁路抓包。不依赖 NFQUEUE / connbytes / libnetfilter_queue，
// 因此不需要 iKuai 固件缺的 libxt_connbytes.so，也不改防火墙规则。

import (
	"fmt"
	"net"
	"sync"
	"syscall"
)

const (
	packetHost     = 0 // PACKET_HOST：入站
	packetOutgoing = 4 // PACKET_OUTGOING：出站
)

type Capture struct {
	mu      sync.Mutex
	fds     []int
	onFrame func(frame []byte, pkttype uint8, ifindex int)
	closed  bool
}

func NewCapture(onFrame func([]byte, uint8, int)) *Capture {
	return &Capture{onFrame: onFrame}
}

// Interfaces 返回本机可用以太网接口（排除 lo、无 MAC 的虚拟口）。
func Interfaces() []string {
	var out []string
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, i := range ifaces {
		if i.Flags&net.FlagLoopback != 0 || len(i.HardwareAddr) != 6 {
			continue
		}
		out = append(out, i.Name)
	}
	return out
}

func ifindexByName(name string) (int, error) {
	i, err := net.InterfaceByName(name)
	if err != nil {
		return 0, err
	}
	return i.Index, nil
}

// Open 打开 AF_PACKET SOCK_RAW。names 为空或含 "all" 时用一个未绑定 socket 收全部接口。
func (c *Capture) Open(names []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = false
	all := len(names) == 0
	for _, n := range names {
		if n == "all" || n == "" {
			all = true
		}
	}
	if all {
		fd, err := openRaw(0)
		if err != nil {
			return err
		}
		c.fds = append(c.fds, fd)
		return nil
	}
	for _, n := range names {
		idx, err := ifindexByName(n)
		if err != nil {
			c.Close()
			return fmt.Errorf("接口 %q 不存在: %w", n, err)
		}
		fd, err := openRaw(idx)
		if err != nil {
			c.Close()
			return fmt.Errorf("接口 %q 打开失败: %w", n, err)
		}
		c.fds = append(c.fds, fd)
	}
	return nil
}

func openRaw(idx int) (int, error) {
	fd, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW, int(htons(syscall.ETH_P_ALL)))
	if err != nil {
		return -1, fmt.Errorf("socket(AF_PACKET,SOCK_RAW): %w (需要 root / CAP_NET_RAW)", err)
	}
	// 1MB 接收缓冲，对齐上游 SO_RCVBUFFORCE 1MB
	_ = syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_RCVBUF, 1<<20)
	if err := syscall.Bind(fd, &syscall.SockaddrLinklayer{
		Protocol: htons(syscall.ETH_P_ALL),
		Ifindex:  idx,
	}); err != nil {
		syscall.Close(fd)
		return -1, fmt.Errorf("bind(AF_PACKET): %w", err)
	}
	return fd, nil
}

// Send 用同一个 AF_PACKET fd 把完整以太网帧发到指定接口。
// AF_PACKET 发送可以指定任意 ifindex，多接口场景无需为每个口单独建发送 socket。
func (c *Capture) Send(frame []byte, ifindex int) error {
	c.mu.Lock()
	fd := -1
	if len(c.fds) > 0 {
		fd = c.fds[0]
	}
	c.mu.Unlock()
	if fd < 0 {
		return fmt.Errorf("抓包 socket 未打开")
	}
	return c.SendFrame(fd, frame, ifindex)
}

// SendFrame 从同一 AF_PACKET fd 发出完整以太网帧。
func (c *Capture) SendFrame(fd int, frame []byte, ifindex int) error {
	var et uint16
	if len(frame) >= 14 {
		et = uint16(frame[12])<<8 | uint16(frame[13])
	}
	var addr [8]byte
	if len(frame) >= 6 {
		copy(addr[:6], frame[0:6]) // 目的 MAC
	}
	return syscall.Sendto(fd, frame, 0, &syscall.SockaddrLinklayer{
		Protocol: htons(et),
		Ifindex:  ifindex,
		Halen:    6,
		Addr:     addr,
	})
}

// Run 阻塞收包，直到 Close。每个 fd 一个 goroutine。
func (c *Capture) Run() {
	c.mu.Lock()
	fds := append([]int(nil), c.fds...)
	c.mu.Unlock()
	var wg sync.WaitGroup
	for _, fd := range fds {
		wg.Add(1)
		go func(fd int) {
			defer wg.Done()
			buf := make([]byte, 65535)
			for {
				n, from, err := syscall.Recvfrom(fd, buf, 0)
				if err != nil {
					c.mu.Lock()
					closed := c.closed
					c.mu.Unlock()
					if closed {
						return
					}
					if err == syscall.EINTR || err == syscall.EAGAIN || err == syscall.ENOBUFS {
						continue
					}
					return
				}
				if n < 14 {
					continue
				}
				idx, pkt := 0, uint8(packetHost)
				if ll, ok := from.(*syscall.SockaddrLinklayer); ok {
					idx = ll.Ifindex
					pkt = ll.Pkttype
				}
				frame := make([]byte, n)
				copy(frame, buf[:n])
				c.onFrame(frame, pkt, idx)
			}
		}(fd)
	}
	wg.Wait()
}

func (c *Capture) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	for _, fd := range c.fds {
		_ = syscall.Close(fd)
	}
	c.fds = nil
}

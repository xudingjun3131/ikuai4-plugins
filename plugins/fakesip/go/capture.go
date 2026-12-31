package main

// AF_PACKET 旁路抓包。不依赖 NFQUEUE / connbytes / libnetfilter_queue，
// 因此不需要 iKuai 固件缺的 libxt_connbytes.so，也不改防火墙规则。

import (
	"errors"
	"fmt"
	"net"
	"sync"
	"syscall"
)

const (
	packetHost     = 0 // PACKET_HOST：入站
	packetOutgoing = 4 // PACKET_OUTGOING：出站
)

type captureOps struct {
	lookup func(string) (int, error)
	open   func(int) (int, error)
	close  func(int) error
	recv   func(int, []byte) (int, int, uint8, error)
}

type Capture struct {
	mu      sync.Mutex
	fds     []int
	onFrame func(frame []byte, pkttype uint8, ifindex int)
	onError func(error)
	closed  bool
	ops     captureOps
}

func NewCapture(onFrame func([]byte, uint8, int)) *Capture {
	return &Capture{
		onFrame: onFrame,
		ops: captureOps{
			lookup: ifindexByName,
			open:   openRaw,
			close:  closeFD,
			recv:   recvFrame,
		},
	}
}

func (c *Capture) setErrorHandler(onError func(error)) {
	c.mu.Lock()
	c.onError = onError
	c.mu.Unlock()
}

func (c *Capture) reportError(err error) {
	c.mu.Lock()
	onError := c.onError
	c.mu.Unlock()
	if onError != nil {
		onError(err)
	}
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
	if len(c.fds) != 0 {
		c.closeLocked()
	}
	c.closed = false
	all := len(names) == 0
	for _, n := range names {
		if n == "all" || n == "" {
			all = true
		}
	}
	if all {
		fd, err := c.ops.open(0)
		if err != nil {
			c.closeLocked()
			return err
		}
		c.fds = append(c.fds, fd)
		return nil
	}
	for _, n := range names {
		idx, err := c.ops.lookup(n)
		if err != nil {
			c.closeLocked()
			return fmt.Errorf("接口 %q 不存在: %w", n, err)
		}
		fd, err := c.ops.open(idx)
		if err != nil {
			c.closeLocked()
			return fmt.Errorf("接口 %q 打开失败: %w", n, err)
		}
		c.fds = append(c.fds, fd)
	}
	return nil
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
	return sendFrame(fd, frame, ifindex)
}

// Run 阻塞收包，直到 Close 或不可恢复的收包错误。每个 fd 一个 goroutine。
func (c *Capture) Run() error {
	c.mu.Lock()
	fds := append([]int(nil), c.fds...)
	closed := c.closed
	c.mu.Unlock()
	if len(fds) == 0 {
		if closed {
			return nil
		}
		err := fmt.Errorf("抓包数据面退出: 没有可读取的 socket")
		c.reportError(err)
		return err
	}

	errCh := make(chan error, len(fds))
	for _, fd := range fds {
		go func(fd int) {
			errCh <- c.receive(fd)
		}(fd)
	}
	var firstErr error
	for range fds {
		if err := <-errCh; err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		return fmt.Errorf("抓包数据面退出: %w", firstErr)
	}
	return nil
}

func (c *Capture) receive(fd int) error {
	buf := make([]byte, 65535)
	for {
		n, idx, pkt, err := c.ops.recv(fd, buf)
		if err != nil {
			if c.isClosed() {
				return nil
			}
			if errors.Is(err, syscall.EINTR) || errors.Is(err, syscall.EAGAIN) {
				continue
			}
			if errors.Is(err, syscall.ENOBUFS) {
				c.reportError(fmt.Errorf("抓包 ENOBUFS：接收缓冲区溢出，可能丢包 (fd=%d): %w", fd, err))
				continue
			}
			recvErr := fmt.Errorf("收包异常 (fd=%d): %w", fd, err)
			c.reportError(recvErr)
			// 任一接口不可恢复地失败时，关闭其余 fd，避免其它收包 goroutine 永久阻塞。
			c.Close()
			return recvErr
		}
		if n < 14 {
			continue
		}
		frame := make([]byte, n)
		copy(frame, buf[:n])
		if c.onFrame != nil {
			c.onFrame(frame, pkt, idx)
		}
	}
}

func (c *Capture) isClosed() bool {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	return closed
}

func (c *Capture) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closeLocked()
}

// closeLocked 清理全部 fd；调用方必须持有 c.mu。
func (c *Capture) closeLocked() {
	if c.closed && len(c.fds) == 0 {
		return
	}
	c.closed = true
	for _, fd := range c.fds {
		_ = c.ops.close(fd)
	}
	c.fds = nil
}

//go:build !linux

package main

import "errors"

var errAFPacketUnsupported = errors.New("AF_PACKET 仅支持 Linux")

func openRaw(int) (int, error) {
	return -1, errAFPacketUnsupported
}

func closeFD(int) error {
	// 非 Linux 平台不会成功创建 AF_PACKET fd。
	return nil
}

func sendFrame(int, []byte, int) error {
	return errAFPacketUnsupported
}

func recvFrame(int, []byte) (n, ifindex int, pkttype uint8, err error) {
	return 0, 0, 0, errAFPacketUnsupported
}

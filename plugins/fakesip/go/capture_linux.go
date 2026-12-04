//go:build linux

package main

import (
	"fmt"
	"syscall"
)

func openRaw(idx int) (int, error) {
	fd, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW, int(htons(syscall.ETH_P_ALL)))
	if err != nil {
		return -1, fmt.Errorf("socket(AF_PACKET,SOCK_RAW): %w (需要 root / CAP_NET_RAW)", err)
	}
	// 1MB 接收缓冲，对齐上游 SO_RCVBUFFORCE 1MB。
	_ = syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_RCVBUF, 1<<20)
	if err := syscall.Bind(fd, &syscall.SockaddrLinklayer{
		Protocol: htons(syscall.ETH_P_ALL),
		Ifindex:  idx,
	}); err != nil {
		_ = syscall.Close(fd)
		return -1, fmt.Errorf("bind(AF_PACKET): %w", err)
	}
	return fd, nil
}

func closeFD(fd int) error {
	return syscall.Close(fd)
}

func sendFrame(fd int, frame []byte, ifindex int) error {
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

func recvFrame(fd int, buf []byte) (n, ifindex int, pkttype uint8, err error) {
	n, from, err := syscall.Recvfrom(fd, buf, 0)
	if err != nil {
		return 0, 0, 0, err
	}
	if ll, ok := from.(*syscall.SockaddrLinklayer); ok {
		ifindex = ll.Ifindex
		pkttype = ll.Pkttype
	} else {
		pkttype = packetHost
	}
	return n, ifindex, pkttype, nil
}

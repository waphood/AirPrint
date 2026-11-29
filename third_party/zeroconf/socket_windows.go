package zeroconf

import (
	"context"
	"net"
	"strconv"
	"syscall"
)

func listenMulticastUDP(network string, addr *net.UDPAddr) (*net.UDPConn, error) {
	config := net.ListenConfig{Control: func(_, _ string, raw syscall.RawConn) error {
		var optionErr error
		err := raw.Control(func(fd uintptr) {
			optionErr = syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
		})
		if err != nil {
			return err
		}
		return optionErr
	}}
	conn, err := config.ListenPacket(context.Background(), network, ":"+strconv.Itoa(addr.Port))
	if err != nil {
		return nil, err
	}
	return conn.(*net.UDPConn), nil
}

//go:build !windows

package zeroconf

import "net"

func listenMulticastUDP(network string, addr *net.UDPAddr) (*net.UDPConn, error) {
	return net.ListenUDP(network, addr)
}

package main

import (
	"context"
	"fmt"
	"net"
	"time"
)

const (
	magicPacketRepeats = 3
	magicPacketGap     = 100 * time.Millisecond
)

// MagicPacket builds a Wake-on-LAN magic packet: six 0xFF bytes followed by
// the MAC address sixteen times.
func MagicPacket(mac net.HardwareAddr) ([]byte, error) {
	if len(mac) != 6 {
		return nil, fmt.Errorf("magic packet needs a 48-bit MAC address, got %d bytes", len(mac))
	}
	packet := make([]byte, 6+16*6)
	for i := 0; i < 6; i++ {
		packet[i] = 0xFF
	}
	for i := 0; i < 16; i++ {
		copy(packet[6+i*6:], mac)
	}
	return packet, nil
}

// SendMagicPacket sends the magic packet for mac to addr (host:port) over
// UDP, a few times, since a single datagram can get lost. Go enables
// SO_BROADCAST on UDP sockets, so addr may be a broadcast address.
func SendMagicPacket(mac net.HardwareAddr, addr string) error {
	packet, err := MagicPacket(mac)
	if err != nil {
		return err
	}
	raddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", addr, err)
	}
	conn, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		return fmt.Errorf("open socket to %s: %w", addr, err)
	}
	defer conn.Close()

	for i := 0; i < magicPacketRepeats; i++ {
		if i > 0 {
			time.Sleep(magicPacketGap)
		}
		if err := conn.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
			return err
		}
		if _, err := conn.Write(packet); err != nil {
			return fmt.Errorf("send to %s: %w", addr, err)
		}
	}
	return nil
}

// ProbeTCP reports whether a TCP connection to addr can be opened within
// timeout. For an RDP host this means the machine is up and the Remote
// Desktop service listens.
func ProbeTCP(ctx context.Context, addr string, timeout time.Duration) bool {
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

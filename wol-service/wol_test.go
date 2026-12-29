package main

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"
)

func TestMagicPacket(t *testing.T) {
	mac, _ := net.ParseMAC("01:23:45:67:89:ab")
	p, err := MagicPacket(mac)
	if err != nil {
		t.Fatal(err)
	}
	if len(p) != 102 {
		t.Fatalf("len = %d, want 102", len(p))
	}
	if !bytes.Equal(p[:6], bytes.Repeat([]byte{0xFF}, 6)) {
		t.Errorf("header = % x", p[:6])
	}
	for i := 0; i < 16; i++ {
		if got := p[6+i*6 : 12+i*6]; !bytes.Equal(got, mac) {
			t.Fatalf("repetition %d = % x", i, got)
		}
	}
}

func TestMagicPacketRejectsLongMAC(t *testing.T) {
	mac, _ := net.ParseMAC("00:00:00:00:fe:80:00:00")
	if _, err := MagicPacket(mac); err == nil {
		t.Fatal("expected an error for an EUI-64 address")
	}
}

func TestSendMagicPacket(t *testing.T) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	mac, _ := net.ParseMAC("aa:bb:cc:dd:ee:ff")
	if err := SendMagicPacket(mac, conn.LocalAddr().String()); err != nil {
		t.Fatal(err)
	}

	want, _ := MagicPacket(mac)
	buf := make([]byte, 1500)
	for i := 0; i < magicPacketRepeats; i++ {
		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			t.Fatalf("packet %d: %v", i, err)
		}
		if !bytes.Equal(buf[:n], want) {
			t.Fatalf("packet %d differs", i)
		}
	}
}

func TestProbeTCP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()

	if !ProbeTCP(context.Background(), addr, time.Second) {
		t.Error("open port reported as down")
	}
	ln.Close()
	if ProbeTCP(context.Background(), addr, 500*time.Millisecond) {
		t.Error("closed port reported as up")
	}
}

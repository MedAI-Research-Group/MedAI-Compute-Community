package service

import (
	"bufio"
	"bytes"
	"testing"
)

func TestSharedAddressForwardingProtocol(t *testing.T) {
	for _, example := range []struct {
		name  string
		input []byte
		tls   bool
	}{
		{"web", []byte("GET / HTTP/1.1\r\n"), false},
		{"ssh", []byte("SSH-2.0-test\r\n"), false},
		{"TLS record", []byte{0x16, 0x03, 0x01}, true},
	} {
		t.Run(example.name, func(t *testing.T) {
			reader := bufio.NewReader(bytes.NewReader(example.input))
			if got := forwardedTLS(reader); got != example.tls {
				t.Fatalf("TLS = %v, want %v", got, example.tls)
			}
			if first, err := reader.ReadByte(); err != nil || first != example.input[0] {
				t.Fatalf("protocol detection consumed forwarded bytes: %x, %v", first, err)
			}
		})
	}
}

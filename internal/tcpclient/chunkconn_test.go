package tcpclient

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"io"
	"math/big"
	"net"
	"testing"
	"time"
)

func selfSignedCert(t *testing.T) tls.Certificate {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "pod"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// recordProxy is a TCP proxy to upstream that reports the length field of every TLS application
// data record the client sends.
func recordProxy(t *testing.T, upstream string, sizes chan<- int) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		up, err := net.Dial("tcp", upstream)
		if err != nil {
			return
		}
		defer up.Close()
		go io.Copy(c, up)
		var hdr [5]byte
		for {
			if _, err := io.ReadFull(c, hdr[:]); err != nil {
				return
			}
			n := int(binary.BigEndian.Uint16(hdr[3:5]))
			body := make([]byte, n)
			if _, err := io.ReadFull(c, body); err != nil {
				return
			}
			if hdr[0] == 23 {
				sizes <- n
			}
			up.Write(hdr[:])
			up.Write(body)
		}
	}()
	return ln.Addr().String()
}

func TestChunkedConnRecordSize(t *testing.T) {
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{selfSignedCert(t)}})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan []byte, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		b, _ := io.ReadAll(c)
		got <- b
	}()
	sizes := make(chan int, 4096)
	addr := recordProxy(t, ln.Addr().String(), sizes)

	raw, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	tc := tls.Client(raw, &tls.Config{InsecureSkipVerify: true})
	if err := tc.Handshake(); err != nil {
		t.Fatal(err)
	}
	conn := newChunkedConn(tc)
	data := make([]byte, 50*1024+7)
	rand.Read(data)
	if n, err := conn.Write(data); err != nil || n != len(data) {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if n, err := io.Copy(conn, bytes.NewReader(data)); err != nil || n != int64(len(data)) {
		t.Fatalf("Copy = %d, %v", n, err)
	}
	if _, ok := net.Conn(conn).(connState); !ok {
		t.Fatal("no ConnectionState")
	}
	conn.CloseWrite()
	var recv []byte
	select {
	case recv = <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("server timeout")
	}
	conn.Close()
	if !bytes.Equal(recv, append(append([]byte{}, data...), data...)) {
		t.Fatalf("data mismatch: got %d bytes", len(recv))
	}
	close(sizes)
	// Record length = plaintext + AEAD overhead (TLS 1.3: type byte + 16 tag; TLS 1.2 GCM: 8 + 16).
	const overhead = 32
	count := 0
	for n := range sizes {
		count++
		if n > maxTLSWrite+overhead {
			t.Errorf("record length %d exceeds %d plaintext + overhead", n, maxTLSWrite)
		}
	}
	if count < 2*len(data)/maxTLSWrite {
		t.Errorf("only %d records for %d bytes", count, 2*len(data))
	}
}

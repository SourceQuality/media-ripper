package tlsutil

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestSelfSigned(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	names := []string{"localhost", "127.0.0.1", "ripper", "ripper.example.ts.net", "100.64.0.10"}
	c1, err := SelfSigned(dir, names, names, now)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(c1.Certificate[0])
	for _, n := range names {
		if err := leaf.VerifyHostname(n); err != nil {
			t.Errorf("does not cover %s: %v", n, err)
		}
	}
	if leaf.NotAfter.Sub(now) > 825*24*time.Hour {
		t.Fatalf("lifetime %v exceeds what Apple accepts", leaf.NotAfter.Sub(now))
	}
	// Reused while valid and covering.
	c2, _ := SelfSigned(dir, names, names, now.Add(time.Hour))
	if Fingerprint(c2) != Fingerprint(c1) {
		t.Fatal("certificate remade without reason")
	}
	// A new address of the machine (a container bridge) is not a reason.
	if c, _ := SelfSigned(dir, append(names, "172.17.0.1"), names, now); Fingerprint(c) != Fingerprint(c1) {
		t.Fatal("remade for an optional address")
	}
	// Remade for a new required name, and when about to expire.
	c3, _ := SelfSigned(dir, names, append(names, "ripper.example"), now)
	if Fingerprint(c3) == Fingerprint(c1) {
		t.Fatal("new name not covered")
	}
	if leaf, _ := x509.ParseCertificate(c3.Certificate[0]); leaf.VerifyHostname("100.64.0.10") != nil {
		t.Fatal("a remade certificate must still cover the addresses")
	}
	c4, _ := SelfSigned(dir, names, names, now.Add(Lifetime-Renew+time.Hour))
	if Fingerprint(c4) == Fingerprint(c3) {
		t.Fatal("not renewed before expiry")
	}
	if !strings.Contains(Fingerprint(c1), ":") || len(Fingerprint(c1)) != 95 {
		t.Fatalf("fingerprint %q", Fingerprint(c1))
	}
}

// One port: TLS works, plain HTTP is redirected to https.
func TestSplitServesBoth(t *testing.T) {
	cert, err := SelfSigned(t.TempDir(), []string{"localhost", "127.0.0.1"}, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	tlsL, plainL := Split(l)
	defer l.Close()
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "secure") })
	go (&http.Server{Handler: app}).Serve(tls.NewListener(tlsL, &tls.Config{Certificates: []tls.Certificate{cert}}))
	go (&http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://"+r.Host+r.URL.RequestURI(), http.StatusPermanentRedirect)
	})}).Serve(plainL)
	addr := l.Addr().String()

	plain := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := plain.Get("http://" + addr + "/history.html")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 308 || resp.Header.Get("Location") != "https://"+addr+"/history.html" {
		t.Fatalf("plain: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	pool := x509.NewCertPool()
	leaf, _ := x509.ParseCertificate(cert.Certificate[0])
	pool.AddCert(leaf)
	secure := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	resp, err = secure.Get("https://" + addr + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "secure" || resp.TLS == nil {
		t.Fatalf("tls: %q", body)
	}
}

// flakyListener cannot accept the first connections.
type flakyListener struct {
	net.Listener
	fails atomic.Int32
}

func (l *flakyListener) Accept() (net.Conn, error) {
	if l.fails.Add(-1) >= 0 {
		return nil, &net.OpError{Op: "accept", Err: os.NewSyscallError("accept4", syscall.EMFILE)}
	}
	return l.Listener.Accept()
}

func TestSplitOutlastsAcceptErrors(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	flaky := &flakyListener{Listener: inner}
	flaky.fails.Store(2)
	_, plainL := Split(flaky)
	go func() {
		if c, err := net.Dial("tcp", inner.Addr().String()); err == nil {
			defer c.Close()
			_, _ = c.Write([]byte("GET / HTTP/1.1\r\n"))
		}
	}()
	c, err := plainL.Accept()
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if err := plainL.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := plainL.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("after closing: %v", err)
	}
}

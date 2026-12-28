package tunnel

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"log"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
	"github.com/hashicorp/yamux"
)

type syncLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func captureLogs(t *testing.T) *syncLogBuffer {
	t.Helper()
	var buf syncLogBuffer
	prevWriter := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() {
		log.SetOutput(prevWriter)
	})
	return &buf
}

func newPipeYamuxPair(t *testing.T) (*yamux.Session, *yamux.Session) {
	t.Helper()
	c1, c2 := net.Pipe()
	srvCfg := yamux.DefaultConfig()
	srvCfg.EnableKeepAlive = false
	cliCfg := yamux.DefaultConfig()
	cliCfg.EnableKeepAlive = false
	srvSess, err := yamux.Server(c1, srvCfg)
	if err != nil {
		_ = c1.Close()
		_ = c2.Close()
		t.Fatalf("yamux.Server failed: %v", err)
	}
	cliSess, err := yamux.Client(c2, cliCfg)
	if err != nil {
		_ = srvSess.Close()
		_ = c2.Close()
		t.Fatalf("yamux.Client failed: %v", err)
	}
	t.Cleanup(func() {
		_ = srvSess.Close()
		_ = cliSess.Close()
	})
	return srvSess, cliSess
}

func TestCertRotation_ImmediateOnConnect(t *testing.T) {
	if DefaultCertCheckInterval != 12*time.Hour {
		t.Fatalf("DefaultCertCheckInterval = %v, want 12h", DefaultCertCheckInterval)
	}
	logs := captureLogs(t)
	sess, _ := newPipeYamuxPair(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var rotated atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		runCertRotationLoop(
			ctx,
			sess,
			CoreTarget{Name: "primary", CertFile: "node.crt"},
			time.Hour,
			30*24*time.Hour,
			func(string, time.Duration) (bool, time.Time, error) {
				return true, time.Now().Add(time.Hour), nil
			},
			func(*yamux.Session, CoreTarget) (time.Time, error) {
				rotated.Add(1)
				cancel()
				return time.Now().Add(365 * 24 * time.Hour).UTC(), nil
			},
		)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for immediate rotation loop exit")
	}
	if rotated.Load() != 1 {
		t.Fatalf("expected 1 immediate rotation, got %d", rotated.Load())
	}
	if !strings.Contains(logs.String(), "rotated mTLS client certificate") {
		t.Fatalf("expected rotation log line, got %q", logs.String())
	}
}

func TestCertRotation_PeriodicTickAndRecovery(t *testing.T) {
	logs := captureLogs(t)
	sess, _ := newPipeYamuxPair(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var checks atomic.Int32
	var rotates atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		runCertRotationLoop(
			ctx,
			sess,
			CoreTarget{Name: "periodic", CertFile: "node.crt"},
			2*time.Millisecond,
			30*24*time.Hour,
			func(string, time.Duration) (bool, time.Time, error) {
				n := checks.Add(1)
				if n == 1 {
					return false, time.Now().Add(60 * 24 * time.Hour), nil
				}
				return true, time.Now().Add(time.Hour), nil
			},
			func(*yamux.Session, CoreTarget) (time.Time, error) {
				if rotates.Add(1) == 1 {
					return time.Time{}, errors.New("temporary rotate boom")
				}
				cancel()
				return time.Now().Add(365 * 24 * time.Hour).UTC(), nil
			},
		)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for periodic rotation recovery")
	}
	if checks.Load() < 3 || rotates.Load() != 2 {
		t.Fatalf("expected >=3 checks and 2 rotate attempts, got checks=%d rotates=%d", checks.Load(), rotates.Load())
	}
	out := logs.String()
	if !strings.Contains(out, "warning:") || !strings.Contains(out, "temporary rotate boom") {
		t.Fatalf("expected rotate warning log, got %q", out)
	}
	if !strings.Contains(out, "rotated mTLS client certificate") {
		t.Fatalf("expected recovered rotation log, got %q", out)
	}
}

func TestCertRotation_CheckErrorLogged(t *testing.T) {
	logs := captureLogs(t)
	sess, _ := newPipeYamuxPair(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var rotated atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		runCertRotationLoop(
			ctx,
			sess,
			CoreTarget{Name: "errcheck", CertFile: "missing.crt"},
			time.Hour,
			30*24*time.Hour,
			func(string, time.Duration) (bool, time.Time, error) {
				cancel()
				return false, time.Time{}, errors.New("stat cert failed")
			},
			func(*yamux.Session, CoreTarget) (time.Time, error) {
				rotated.Add(1)
				return time.Time{}, nil
			},
		)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for check-error exit")
	}
	if rotated.Load() != 0 {
		t.Fatalf("expected rotateFn not to be called on check error, got %d", rotated.Load())
	}
	out := logs.String()
	if !strings.Contains(out, "warning:") || !strings.Contains(out, "stat cert failed") {
		t.Fatalf("expected check error warning log, got %q", out)
	}
}

func TestCertRotation_ShutdownAndGuards(t *testing.T) {
	sess, _ := newPipeYamuxPair(t)

	// Already canceled context exits immediately without calling checkFn.
	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	called := false
	runCertRotationLoop(canceledCtx, sess, CoreTarget{}, time.Millisecond, 0, func(string, time.Duration) (bool, time.Time, error) {
		called = true
		return false, time.Time{}, nil
	}, nil)
	if called {
		t.Fatal("checkFn must not run when context is already canceled")
	}

	// Nil session exits immediately.
	runCertRotationLoop(context.Background(), nil, CoreTarget{}, 0, 0, func(string, time.Duration) (bool, time.Time, error) {
		called = true
		return false, time.Time{}, nil
	}, nil)
	if called {
		t.Fatal("checkFn must not run when session is nil")
	}

	// Closing session stops the loop even while ctx stays active.
	done := make(chan struct{})
	firstCheck := make(chan struct{})
	go func() {
		defer close(done)
		runCertRotationLoop(
			context.Background(),
			sess,
			CoreTarget{Name: "closewatch"},
			time.Hour,
			0,
			func(string, time.Duration) (bool, time.Time, error) {
				close(firstCheck)
				return false, time.Now().Add(60 * 24 * time.Hour), nil
			},
			nil,
		)
	}()

	select {
	case <-firstCheck:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for initial check")
	}
	_ = sess.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("expected loop to exit when yamux session closes")
	}
}

func TestCertRotationLoopForTarget_EndToEnd(t *testing.T) {
	logs := captureLogs(t)
	tmpDir := t.TempDir()
	_, caCert, caPriv, tlsLis, _ := createTestPKIAndTLSListener(t)
	_ = tlsLis.Close()

	cliDER, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: big.NewInt(77),
		Subject:      pkix.Name{CommonName: "renew-loop-node"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(2 * time.Hour),
	}, caCert, caCert.PublicKey, caPriv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(caPriv)
	if err != nil {
		t.Fatal(err)
	}
	certFile := filepath.Join(tmpDir, "node.crt")
	keyFile := filepath.Join(tmpDir, "node.key")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cliDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}

	srvSess, cliSess := newPipeYamuxPair(t)
	srvErrCh := make(chan error, 1)
	rotatedCh := make(chan struct{})
	go func() {
		defer close(rotatedCh)
		st, err := cliSess.AcceptStream()
		if err != nil {
			srvErrCh <- err
			return
		}
		defer st.Close()
		var hdr tunnelv1.StreamHeader
		if err := tunnelv1.ReadFrame(st, &hdr); err != nil {
			srvErrCh <- err
			return
		}
		var req tunnelv1.CertRenewRequest
		if err := tunnelv1.ReadFrame(st, &req); err != nil {
			srvErrCh <- err
			return
		}
		blk, _ := pem.Decode(req.CSRPEM)
		if blk == nil {
			srvErrCh <- errors.New("invalid CSR PEM")
			return
		}
		csr, err := x509.ParseCertificateRequest(blk.Bytes)
		if err != nil {
			srvErrCh <- err
			return
		}
		newExp := time.Now().Add(365 * 24 * time.Hour).UTC()
		rDER, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
			SerialNumber: big.NewInt(78),
			Subject:      csr.Subject,
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     newExp,
		}, caCert, csr.PublicKey, caPriv)
		if err != nil {
			srvErrCh <- err
			return
		}
		if err := tunnelv1.WriteFrame(st, tunnelv1.CertRenewResponse{
			Success:      true,
			CertPEM:      pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rDER}),
			NotAfterUnix: newExp.Unix(),
		}); err != nil {
			srvErrCh <- err
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	target := CoreTarget{Name: "loop-e2e", NodeID: "renew-loop-node", CertFile: certFile, KeyFile: keyFile}
	go func() {
		defer close(done)
		NewAgent(&IdentityConfig{}).certRotationLoopForTarget(ctx, srvSess, target)
	}()

	select {
	case <-rotatedCh:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for StreamTypeCertRenew exchange")
	}
	select {
	case err := <-srvErrCh:
		t.Fatalf("mock renew server failed: %v", err)
	default:
	}

	deadline := time.Now().Add(time.Second)
	for !strings.Contains(logs.String(), "rotated mTLS client certificate") {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for rotation success log, got %q", logs.String())
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for certRotationLoopForTarget shutdown")
	}

	renewedBytes, err := os.ReadFile(certFile)
	if err != nil {
		t.Fatalf("read renewed cert: %v", err)
	}
	rBlk, _ := pem.Decode(renewedBytes)
	if rBlk == nil {
		t.Fatal("invalid PEM in renewed cert")
	}
	rCert, err := x509.ParseCertificate(rBlk.Bytes)
	if err != nil {
		t.Fatalf("parse renewed cert: %v", err)
	}
	if rCert.SerialNumber.Int64() != 78 || time.Until(rCert.NotAfter) < 300*24*time.Hour {
		t.Fatalf("unexpected renewed cert serial=%s notAfter=%s", rCert.SerialNumber, rCert.NotAfter)
	}
	for _, p := range []string{certFile, keyFile} {
		if st, err := os.Stat(p); err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("expected 0600 on %s, got err=%v mode=%v", p, err, st.Mode().Perm())
		}
	}
}

func TestCertRotation_FasterRetryAndRestoreInterval(t *testing.T) {
	if DefaultCertRetryInterval != 15*time.Minute {
		t.Fatalf("DefaultCertRetryInterval = %v, want 15m", DefaultCertRetryInterval)
	}
	logs := captureLogs(t)
	sess, _ := newPipeYamuxPair(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var checks, rotates atomic.Int32
	recoveredCh, done := make(chan struct{}), make(chan struct{})
	start := time.Now()
	go func() {
		defer close(done)
		runCertRotationLoopWithRetry(
			ctx, sess, CoreTarget{Name: "retry", CertFile: "node.crt"},
			500*time.Millisecond, 4*time.Millisecond, 30*24*time.Hour,
			func(string, time.Duration) (bool, time.Time, error) {
				if checks.Add(1) == 1 {
					return false, time.Time{}, errors.New("transient check err")
				}
				return true, time.Now().Add(time.Hour), nil
			},
			func(*yamux.Session, CoreTarget) (time.Time, error) {
				if rotates.Add(1) == 1 {
					return time.Time{}, errors.New("transient rotate err")
				}
				close(recoveredCh)
				return time.Now().Add(365 * 24 * time.Hour).UTC(), nil
			},
		)
	}()
	select {
	case <-recoveredCh:
	case <-time.After(200 * time.Millisecond):
		t.Fatalf("expected fast retry recovery, checks=%d rotates=%d", checks.Load(), rotates.Load())
	}
	if time.Since(start) >= 200*time.Millisecond {
		t.Fatalf("recovery took %v, want < 200ms", time.Since(start))
	}
	time.Sleep(18 * time.Millisecond)
	if got := checks.Load(); got != 3 {
		t.Fatalf("expected ticker restored to 500ms after recovery, got checks=%d", got)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("timed out waiting for loop exit")
	}
	for _, want := range []string{"transient check err", "transient rotate err", "rotated mTLS client certificate"} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("expected log %q, got %q", want, logs.String())
		}
	}
	for _, tc := range []struct {
		interval, retry time.Duration
		wantCalls       int32
	}{
		{8 * time.Millisecond, 2 * time.Millisecond, 3},
		{2 * time.Millisecond, 50 * time.Millisecond, 2},
		{2 * time.Millisecond, 0, 2},
	} {
		s2, _ := newPipeYamuxPair(t)
		c2, cancel2 := context.WithCancel(context.Background())
		var calls atomic.Int32
		d2 := make(chan struct{})
		go func() {
			defer close(d2)
			runCertRotationLoopWithRetry(c2, s2, CoreTarget{Name: "clamp"}, tc.interval, tc.retry, 0,
				func(string, time.Duration) (bool, time.Time, error) {
					n := calls.Add(1)
					if (tc.wantCalls == 3 && n == 2) || (tc.wantCalls == 2 && n == 1) {
						return false, time.Time{}, errors.New("clamped fail")
					}
					if n >= tc.wantCalls {
						cancel2()
					}
					return false, time.Now().Add(60 * 24 * time.Hour), nil
				}, nil)
		}()
		select {
		case <-d2:
		case <-time.After(200 * time.Millisecond):
			cancel2()
			t.Fatalf("interval=%v retry=%v timed out (calls=%d)", tc.interval, tc.retry, calls.Load())
		}
	}
}

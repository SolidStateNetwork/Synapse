package panicsvc

import (
	"context"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // RFC 6238 test code generator.
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

type fakeClock struct {
	unix atomic.Int64
}

func newFakeClock(t time.Time) *fakeClock {
	fc := &fakeClock{}
	fc.unix.Store(t.UTC().Unix())
	return fc
}

func (c *fakeClock) Now() time.Time { return time.Unix(c.unix.Load(), 0).UTC() }
func (c *fakeClock) Advance(d time.Duration) {
	c.unix.Add(int64(d.Seconds()))
}

type memSecrets struct {
	mu      sync.Mutex
	data    map[string][]byte
	key     []byte
	getErr  error
	setErr  error
	keyErr  error
	getCall atomic.Int32
	setCall atomic.Int32
}

func newMemSecrets() *memSecrets {
	k := make([]byte, AES256KeyBytes)
	for i := range k {
		k[i] = byte(i + 1)
	}
	return &memSecrets{data: map[string][]byte{}, key: k}
}

func (m *memSecrets) Set(_ context.Context, purpose, scope, key string, plaintext []byte) error {
	m.setCall.Add(1)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.setErr != nil {
		return m.setErr
	}
	cp := make([]byte, len(plaintext))
	copy(cp, plaintext)
	m.data[purpose+"|"+scope+"|"+key] = cp
	return nil
}

func (m *memSecrets) Get(_ context.Context, purpose, scope, key string) ([]byte, error) {
	m.getCall.Add(1)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.getErr != nil {
		return nil, m.getErr
	}
	val, ok := m.data[purpose+"|"+scope+"|"+key]
	if !ok {
		return nil, store.ErrNotFound
	}
	cp := make([]byte, len(val))
	copy(cp, val)
	return cp, nil
}

func (m *memSecrets) Delete(_ context.Context, scope, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k := range m.data {
		if k == PurposePanicTOTP+"|"+scope+"|"+key {
			delete(m.data, k)
		}
	}
	return nil
}

func (m *memSecrets) ListKeys(_ context.Context, _ string) ([]string, error) {
	return []string{}, nil
}

func (m *memSecrets) DeriveSubkey(_ string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.keyErr != nil {
		return nil, m.keyErr
	}
	cp := make([]byte, len(m.key))
	copy(cp, m.key)
	return cp, nil
}

type fakeCaller struct {
	mu      sync.Mutex
	status  string
	circuit string
	getErr  error
	calls   atomic.Int32
	fn      func(ctx context.Context, method, path string, in, out any) error
}

func newHealthyCaller(fn func(ctx context.Context, method, path string, in, out any) error) *fakeCaller {
	return &fakeCaller{status: "healthy", circuit: "closed", fn: fn}
}

func (f *fakeCaller) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return store.ModuleStateRecord{}, f.getErr
	}
	return store.ModuleStateRecord{Name: name, Status: f.status, CircuitState: f.circuit}, nil
}

func (f *fakeCaller) CallJSONWithTimeout(ctx context.Context, _, method, path string, in, out any, _ time.Duration) error {
	f.calls.Add(1)
	if f.fn == nil {
		return errors.New("unexpected call")
	}
	return f.fn(ctx, method, path, in, out)
}

type fakeFirewall struct {
	applyCalls   atomic.Int32
	releaseCalls atomic.Int32
	applyErr     error
	releaseErr   error
	lastProfile  string
	lastPorts    []int
	lastChk      string
}

func (f *fakeFirewall) ApplyLockdown(_ context.Context, _, _, _, profile string, shieldPorts []int, _ int) (string, error) {
	n := f.applyCalls.Add(1)
	if f.applyErr != nil {
		return "", f.applyErr
	}
	f.lastProfile = profile
	f.lastPorts = append([]int{}, shieldPorts...)
	f.lastChk = fmt.Sprintf("chk-fw-%d", n)
	return f.lastChk, nil
}

func (f *fakeFirewall) ReleaseLockdown(_ context.Context, _, _, _, checkpointID string, _ int) error {
	f.releaseCalls.Add(1)
	f.lastChk = checkpointID
	return f.releaseErr
}

func newTestService(t *testing.T, caller ModuleCaller, sec SecretStore, fw FirewallCoordinator, clock *fakeClock) (*Service, *store.Store, *audit.Logger, *events.Outbox) {
	t.Helper()
	ctx := context.Background()
	st, err := store.OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	aud, err := audit.New(st)
	if err != nil {
		t.Fatal(err)
	}
	ob, err := events.New(st, events.Config{Now: clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(Config{
		Store:        st,
		Audit:        aud,
		Outbox:       ob,
		ModuleCaller: caller,
		Secrets:      sec,
		Firewall:     fw,
		Clock:        clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, st, aud, ob
}

func totpCodeAt(t *testing.T, secretBase32 string, at time.Time) string {
	t.Helper()
	raw, err := base32NoPadding.DecodeString(secretBase32)
	if err != nil {
		t.Fatal(err)
	}
	step := at.UTC().Unix() / TOTPStepSeconds
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	mac := hmac.New(sha1.New, raw) //nolint:gosec // RFC 6238 HMAC-SHA1.
	_, _ = mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	code := (uint32(sum[off]&0x7f) << 24) | (uint32(sum[off+1]) << 16) | (uint32(sum[off+2]) << 8) | uint32(sum[off+3])
	return fmt.Sprintf("%06d", code%1_000_000)
}

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/coreupdate"
	"github.com/SolidStateNetwork/Synapse/internal/minisign"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"golang.org/x/crypto/blake2b"
)

type updateCLITestSigner struct {
	keyID  uint64
	priv   ed25519.PrivateKey
	pubTxt string
	ring   minisign.KeyRing
}

func newUpdateCLITestSigner(t *testing.T) updateCLITestSigner {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var idBytes [8]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		t.Fatal(err)
	}
	keyID := binary.LittleEndian.Uint64(idBytes[:])
	wirePub := make([]byte, 2+8+ed25519.PublicKeySize)
	copy(wirePub[0:2], minisign.AlgEd)
	binary.LittleEndian.PutUint64(wirePub[2:10], keyID)
	copy(wirePub[10:], pub)
	pubLine := base64.StdEncoding.EncodeToString(wirePub)
	pk, err := minisign.ParsePublicKey(pubLine)
	if err != nil {
		t.Fatal(err)
	}
	return updateCLITestSigner{
		keyID:  keyID,
		priv:   priv,
		pubTxt: pubLine,
		ring:   minisign.KeyRing{pk},
	}
}

func (s updateCLITestSigner) signED(payload []byte, trustedComment string) []byte {
	sum := blake2b.Sum512(payload)
	primarySig := ed25519.Sign(s.priv, sum[:])
	wireSig := make([]byte, 2+8+ed25519.SignatureSize)
	copy(wireSig[0:2], minisign.AlgED)
	binary.LittleEndian.PutUint64(wireSig[2:10], s.keyID)
	copy(wireSig[10:], primarySig)
	globalIn := append(append([]byte(nil), primarySig...), []byte(trustedComment)...)
	globalSig := ed25519.Sign(s.priv, globalIn)
	var b strings.Builder
	b.WriteString("untrusted comment: cli test signature\n")
	b.WriteString(base64.StdEncoding.EncodeToString(wireSig) + "\n")
	b.WriteString("trusted comment: " + trustedComment + "\n")
	b.WriteString(base64.StdEncoding.EncodeToString(globalSig) + "\n")
	return []byte(b.String())
}

func newCLIReleaseServer(t *testing.T, signer updateCLITestSigner, version, channel string, artifact []byte, tamperSig bool) *httptest.Server {
	t.Helper()
	artName := fmt.Sprintf("synapse-%s-%s", runtime.GOOS, runtime.GOARCH)
	sum := sha256.Sum256(artifact)
	sumHex := hex.EncodeToString(sum[:])
	var baseURL string
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			m := coreupdate.ChannelManifest{
				SchemaVersion: coreupdate.SchemaVersion,
				Channel:       channel,
				GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
				Releases: []coreupdate.ChannelRelease{{
					Version:     version,
					PublishedAt: time.Now().UTC().Format(time.RFC3339),
					SumsURL:     baseURL + "/SHA256SUMS.txt",
					SumsSigURL:  baseURL + "/SHA256SUMS.txt.minisig",
					Artifacts: []coreupdate.ChannelArtifact{{
						OS: runtime.GOOS, Arch: runtime.GOARCH, Name: artName,
						URL: baseURL + "/" + artName, SHA256: sumHex, SizeBytes: int64(len(artifact)),
					}},
				}},
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(m)
		case "/SHA256SUMS.txt":
			_, _ = w.Write([]byte(sumHex + "  " + artName + "\n"))
		case "/SHA256SUMS.txt.minisig":
			sums := []byte(sumHex + "  " + artName + "\n")
			tc := fmt.Sprintf("channel:%s\tversion:%s\tfile:SHA256SUMS.txt", channel, version)
			sig := signer.signED(sums, tc)
			if tamperSig {
				sig = []byte(strings.Replace(string(sig), "\ntrusted comment: ", "\ntrusted comment: X", 1))
			}
			_, _ = w.Write(sig)
		case "/" + artName:
			_, _ = w.Write(artifact)
		default:
			http.NotFound(w, r)
		}
	}))
	baseURL = "http://" + srv.Listener.Addr().String()
	srv.Start()
	t.Cleanup(srv.Close)
	return srv
}

func TestInitCoreUpdateFromEnv(t *testing.T) {
	dataDir := t.TempDir()
	signer := newUpdateCLITestSigner(t)
	pubFile := filepath.Join(t.TempDir(), "update.pub")
	if err := os.WriteFile(pubFile, []byte("untrusted comment: test\n"+signer.pubTxt+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Empty env succeeds without keys (closed-by-default on check/stage).
	t.Setenv(CoreUpdateMinisignPubEnvVar, "")
	t.Setenv(CoreUpdateMinisignPubFileEnvVar, "")
	t.Setenv(CoreUpdateAllowLoopbackEnvVar, "")
	t.Setenv(CoreUpdateChannelEnvVar, "")
	mgr, cfg, err := initCoreUpdateFromEnv(dataDir)
	if err != nil || mgr == nil || cfg.CoreUpdateKeysConfigured || cfg.CoreUpdateAllowLoopbackHTTP || cfg.CoreUpdateChannel != coreupdate.ChannelStable {
		t.Fatalf("unexpected defaults: cfg=%+v err=%v", cfg, err)
	}

	// Valid env configures keyring, loopback, channel.
	t.Setenv(CoreUpdateMinisignPubEnvVar, signer.pubTxt)
	t.Setenv(CoreUpdateMinisignPubFileEnvVar, pubFile)
	t.Setenv(CoreUpdateAllowLoopbackEnvVar, "true")
	t.Setenv(CoreUpdateChannelEnvVar, "beta")
	mgr, cfg, err = initCoreUpdateFromEnv(dataDir)
	if err != nil || mgr == nil || !cfg.CoreUpdateKeysConfigured || !cfg.CoreUpdateAllowLoopbackHTTP || cfg.CoreUpdateChannel != "beta" {
		t.Fatalf("unexpected configured env: cfg=%+v err=%v", cfg, err)
	}

	// Two-line .pub block in SYNAPSE_COREUPDATE_MINISIGN_PUB is accepted intact.
	t.Setenv(CoreUpdateMinisignPubEnvVar, "untrusted comment: test pub\n"+signer.pubTxt+"\n")
	t.Setenv(CoreUpdateMinisignPubFileEnvVar, "")
	t.Setenv(CoreUpdateAllowLoopbackEnvVar, "0")
	t.Setenv(CoreUpdateChannelEnvVar, "stable")
	if _, cfg, err := initCoreUpdateFromEnv(dataDir); err != nil || !cfg.CoreUpdateKeysConfigured {
		t.Fatalf("two-line .pub env expected configured=true, cfg=%+v err=%v", cfg, err)
	}

	// Invalid values fail cleanly without leaking key material.
	t.Setenv(CoreUpdateChannelEnvVar, "nightly")
	if _, _, err := initCoreUpdateFromEnv(dataDir); err == nil {
		t.Fatal("expected error for invalid channel")
	}
	t.Setenv(CoreUpdateChannelEnvVar, "stable")
	t.Setenv(CoreUpdateAllowLoopbackEnvVar, "maybe")
	if _, _, err := initCoreUpdateFromEnv(dataDir); err == nil {
		t.Fatal("expected error for invalid allow-loopback value")
	}
	t.Setenv(CoreUpdateAllowLoopbackEnvVar, "0")
	badKey := "RWInvalidSyntheticKeyValue12345"
	t.Setenv(CoreUpdateMinisignPubEnvVar, badKey)
	if _, _, err := initCoreUpdateFromEnv(dataDir); err == nil || strings.Contains(err.Error(), badKey) {
		t.Fatalf("expected sanitized error for invalid pubkey, got %v", err)
	}
}

func TestUpdateCLISubcommandsNoDBAndWithDB(t *testing.T) {
	t.Setenv(CoreUpdateMinisignPubEnvVar, "")
	t.Setenv(CoreUpdateMinisignPubFileEnvVar, "")
	t.Setenv(CoreUpdateAllowLoopbackEnvVar, "")
	t.Setenv(CoreUpdateChannelEnvVar, "")

	var out, errBuf bytes.Buffer
	if code := runMain([]string{"update"}, &out, &errBuf); code != 1 {
		t.Fatalf("missing subcommand expected exit 1, got %d", code)
	}
	if code := runMain([]string{"update", "bogus"}, &out, &errBuf); code != 1 {
		t.Fatalf("unknown subcommand expected exit 1, got %d", code)
	}

	// DB-less directory: status must NOT create synapse.db.
	dataDir := t.TempDir()
	out.Reset()
	errBuf.Reset()
	if code := runMain([]string{"update", "status", "--data-dir", dataDir, "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("status on empty dir failed: code=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"state_initialized":false`) {
		t.Fatalf("unexpected status JSON: %s", out.String())
	}
	if _, err := os.Stat(filepath.Join(dataDir, "synapse.db")); !os.IsNotExist(err) {
		t.Fatalf("update status must not create synapse.db, err=%v", err)
	}

	// Check without keys fails closed (exit 1) without echoing manifest URL.
	secretURL := "https://updates.example/secret-path-token/manifest.json"
	out.Reset()
	errBuf.Reset()
	if code := runMain([]string{"update", "check", "--data-dir", dataDir, "--manifest-url", secretURL, "--json"}, &out, &errBuf); code != 1 {
		t.Fatalf("check without keys expected exit 1, got %d", code)
	}
	if strings.Contains(out.String()+errBuf.String(), "secret-path-token") {
		t.Fatalf("URL leaked: stdout=%s stderr=%s", out.String(), errBuf.String())
	}

	// Seed DB + bootstrap v2.5.1 and verify check persists an event without leaking URLs.
	dbDir := t.TempDir()
	st, err := store.OpenDataDir(context.Background(), dbDir)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()

	signer := newUpdateCLITestSigner(t)
	mgr, err := coreupdate.NewManager(coreupdate.Config{
		DataDir: dbDir, Channel: coreupdate.ChannelStable, KeyRing: signer.ring,
		AllowLoopbackHTTP: true,
		Validator:         coreupdate.BinaryValidatorFunc(func(_ context.Context, _, _ string) error { return nil }),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Bootstrap(context.Background(), coreupdate.SlotA, []byte("v251"), "v2.5.1", ""); err != nil {
		t.Fatal(err)
	}
	relSrv := newCLIReleaseServer(t, signer, "v2.5.2", coreupdate.ChannelStable, []byte("v252"), false)

	// Check succeeds and persists event to synapse.db.
	out.Reset()
	errBuf.Reset()
	if code := runMain([]string{
		"update", "check", "--data-dir", dbDir,
		"--manifest-url", relSrv.URL + "/manifest.json",
		"--pubkey", signer.pubTxt, "--allow-loopback-http", "--json",
	}, &out, &errBuf); code != 0 {
		t.Fatalf("update check failed: code=%d out=%s err=%s", code, out.String(), errBuf.String())
	}
	if !strings.Contains(out.String(), `"update_available":true`) {
		t.Fatalf("expected update_available=true, got %s", out.String())
	}

	// Verify event persisted and URL not leaked.
	st, err = store.OpenDataDir(context.Background(), dbDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	aud, err := audit.New(st)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := st.ListCoreUpdateEvents(context.Background(), "check", "ok", 10)
	if err != nil || len(evs) != 1 {
		t.Fatalf("expected 1 check ok event, got %+v err=%v", evs, err)
	}
	rep, err := aud.Verify(context.Background())
	if err != nil || !rep.Valid {
		t.Fatalf("audit chain invalid: rep=%+v err=%v", rep, err)
	}
}

func TestGateCLISubcommands(t *testing.T) {
	dataDir := t.TempDir()
	var out, errBuf bytes.Buffer

	if code := runMain([]string{"gate"}, &out, &errBuf); code != 1 {
		t.Fatalf("missing gate subcommand expected exit 1, got %d", code)
	}
	if code := runMain([]string{"gate", "unknown"}, &out, &errBuf); code != 1 {
		t.Fatalf("unknown gate subcommand expected exit 1, got %d", code)
	}

	// status on fresh dir -> exit 0, empty list.
	out.Reset()
	errBuf.Reset()
	if code := runMain([]string{"gate", "status", "--data-dir", dataDir, "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("gate status failed: code=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"cutover_allowed":false`) {
		t.Fatalf("unexpected gate status JSON: %s", out.String())
	}

	// evaluate --persist -> exits 0 even though overall_verdict is blocked.
	out.Reset()
	errBuf.Reset()
	if code := runMain([]string{"gate", "evaluate", "--data-dir", dataDir, "--persist", "--shadow-days", "14", "--panic-shadow-days", "28", "--standby-days", "30"}, &out, &errBuf); code != 0 {
		t.Fatalf("gate evaluate failed: code=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"overall_verdict": "blocked"`) {
		t.Fatalf("expected blocked verdict JSON, got %s", out.String())
	}

	// evaluate --format markdown
	out.Reset()
	errBuf.Reset()
	if code := runMain([]string{"gate", "evaluate", "--data-dir", dataDir, "--format", "markdown"}, &out, &errBuf); code != 0 {
		t.Fatalf("gate evaluate markdown failed: code=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "cutover_allowed: false") {
		t.Fatalf("expected cutover_allowed: false in markdown, got %s", out.String())
	}

	// status now includes persisted row; grab ID and export markdown.
	st, err := store.OpenDataDir(context.Background(), dataDir)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := st.ListReplacementGateEvaluations(context.Background(), "", 5)
	st.Close()
	if err != nil || len(rows) != 1 {
		t.Fatalf("expected 1 persisted gate eval, got %d err=%v", len(rows), err)
	}
	evalID := rows[0].ID

	out.Reset()
	errBuf.Reset()
	if code := runMain([]string{"gate", "export", "--data-dir", dataDir, "--evaluation-id", evalID, "--format", "markdown"}, &out, &errBuf); code != 0 {
		t.Fatalf("gate export by id failed: code=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "# Replacement Gate Readiness Report") {
		t.Fatalf("unexpected export markdown: %s", out.String())
	}

	// Fresh export JSON + invalid flags.
	out.Reset()
	if code := runMain([]string{"gate", "export", "--data-dir", dataDir, "--format", "json"}, &out, &errBuf); code != 0 {
		t.Fatalf("gate export json failed: code=%d stderr=%s", code, errBuf.String())
	}
	if code := runMain([]string{"gate", "export", "--data-dir", dataDir, "--format", "xml"}, &out, &errBuf); code != 1 {
		t.Fatalf("invalid format expected exit 1, got %d", code)
	}
	if code := runMain([]string{"gate", "export", "--data-dir", dataDir, "--evaluation-id", "../bad"}, &out, &errBuf); code != 1 {
		t.Fatalf("invalid evaluation-id expected exit 1, got %d", code)
	}
	if code := runMain([]string{"gate", "evaluate", "--data-dir", dataDir, "--shadow-days", "-1"}, &out, &errBuf); code != 1 {
		t.Fatalf("invalid shadow-days expected exit 1, got %d", code)
	}
}

package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if len(os.Args) >= 2 && os.Args[1] == "version" {
		if os.Getenv("AXON_TEST_FAIL_VERSION") == "1" {
			fmt.Fprintln(os.Stderr, "simulated broken candidate binary")
			os.Exit(2)
		}
		ver := os.Getenv("AXON_TEST_PRINT_VERSION")
		if ver == "" {
			ver = "v3.0.0"
		}
		fmt.Printf("axon %s (HEAD) [%s/%s]\n", ver, runtime.GOOS, runtime.GOARCH)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestValidateDownloadURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		rawURL  string
		wantOK  bool
		wantErr error
	}{
		{name: "valid https release url", rawURL: "https://releases.example.invalid/axon/v3.0.0/axon-linux-amd64", wantOK: true},
		{name: "valid https loopback port", rawURL: "https://127.0.0.1:8443/dl/axon", wantOK: true},
		{name: "empty url", rawURL: "", wantErr: ErrInsecureTransport},
		{name: "whitespace url", rawURL: "   ", wantErr: ErrInsecureTransport},
		{name: "plain http rejected", rawURL: "http://releases.example.invalid/axon", wantErr: ErrInsecureTransport},
		{name: "file scheme rejected", rawURL: "file:///tmp/axon", wantErr: ErrInsecureTransport},
		{name: "ftp scheme rejected", rawURL: "ftp://releases.example.invalid/axon", wantErr: ErrInsecureTransport},
		{name: "empty host rejected", rawURL: "https:///dl/axon", wantErr: ErrInsecureTransport},
		{name: "port-only host rejected", rawURL: "https://:443/dl/axon", wantErr: ErrInsecureTransport},
		{name: "userinfo user and password rejected", rawURL: "https://admin:secret@releases.example.invalid/axon", wantErr: ErrInsecureTransport},
		{name: "userinfo username only rejected", rawURL: "https://token@releases.example.invalid/axon", wantErr: ErrInsecureTransport},
		{name: "control character rejected", rawURL: "https://releases.example.invalid/axon\nheader", wantErr: ErrInsecureTransport},
		{name: "malformed bracketed host rejected", rawURL: "https://[::1/axon", wantErr: ErrInsecureTransport},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			u, err := ValidateDownloadURL(tt.rawURL)
			if tt.wantOK {
				if err != nil {
					t.Fatalf("ValidateDownloadURL(%q) unexpected error: %v", tt.rawURL, err)
				}
				if u == nil || u.Scheme != "https" {
					t.Fatalf("ValidateDownloadURL(%q) parsed = %+v", tt.rawURL, u)
				}
				return
			}
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("ValidateDownloadURL(%q) error = %v, want %v", tt.rawURL, err, tt.wantErr)
			}
		})
	}
}

func assertZeroTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%q): %v", dir, err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") || strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("leaked temporary file %q in %q", entry.Name(), dir)
		}
	}
}

func TestStageCandidateVerificationAndRedirectGuards(t *testing.T) {
	t.Parallel()

	candidateBytes := []byte("axon-v3.0.0-verified-elf-payload")
	sum := sha256.Sum256(candidateBytes)
	expectedHex := hex.EncodeToString(sum[:])

	t.Run("HTTPS to HTTP cross-scheme redirect rejected", func(t *testing.T) {
		t.Parallel()
		plainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(candidateBytes)
		}))
		t.Cleanup(plainSrv.Close)

		tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, plainSrv.URL+"/axon", http.StatusFound)
		}))
		t.Cleanup(tlsSrv.Close)

		slotDir := t.TempDir()
		destPath := filepath.Join(slotDir, "axon")
		err := stageCandidate(context.Background(), stageParams{
			client:         tlsSrv.Client(),
			downloadURL:    tlsSrv.URL + "/redirect-http",
			expectedSHA256: expectedHex,
			targetVersion:  "v3.0.0",
			slotDir:        slotDir,
			destPath:       destPath,
			maxBytes:       DefaultMaxDownloadBytes,
			validator:      BinaryValidatorFunc(func(context.Context, string, string) error { return nil }),
		})
		if !errors.Is(err, ErrInsecureTransport) {
			t.Fatalf("HTTPS->HTTP redirect error = %v, want ErrInsecureTransport", err)
		}
		if _, statErr := os.Stat(destPath); !os.IsNotExist(statErr) {
			t.Fatalf("expected no promoted binary after redirect rejection")
		}
		assertZeroTempFiles(t, slotDir)
	})

	t.Run("HTTPS to userinfo redirect rejected", func(t *testing.T) {
		t.Parallel()
		var tlsSrv *httptest.Server
		tlsSrv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			target := strings.Replace(tlsSrv.URL, "https://", "https://leak:secret@", 1) + "/final"
			http.Redirect(w, r, target, http.StatusFound)
		}))
		t.Cleanup(tlsSrv.Close)

		slotDir := t.TempDir()
		err := stageCandidate(context.Background(), stageParams{
			client:         tlsSrv.Client(),
			downloadURL:    tlsSrv.URL + "/start",
			expectedSHA256: expectedHex,
			targetVersion:  "v3.0.0",
			slotDir:        slotDir,
			destPath:       filepath.Join(slotDir, "axon"),
			maxBytes:       DefaultMaxDownloadBytes,
			validator:      BinaryValidatorFunc(func(context.Context, string, string) error { return nil }),
		})
		if !errors.Is(err, ErrInsecureTransport) {
			t.Fatalf("HTTPS->userinfo redirect error = %v, want ErrInsecureTransport", err)
		}
	})

	t.Run("checksum mismatch deletes staged temp file and leaves slot untouched", func(t *testing.T) {
		t.Parallel()
		tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("tampered-payload"))
		}))
		t.Cleanup(tlsSrv.Close)

		slotDir := t.TempDir()
		destPath := filepath.Join(slotDir, "axon")
		err := stageCandidate(context.Background(), stageParams{
			client:         tlsSrv.Client(),
			downloadURL:    tlsSrv.URL + "/axon",
			expectedSHA256: expectedHex,
			targetVersion:  "v3.0.0",
			slotDir:        slotDir,
			destPath:       destPath,
			maxBytes:       DefaultMaxDownloadBytes,
			validator:      BinaryValidatorFunc(func(context.Context, string, string) error { return nil }),
		})
		if !errors.Is(err, ErrChecksumMismatch) {
			t.Fatalf("checksum mismatch error = %v, want ErrChecksumMismatch", err)
		}
		if _, statErr := os.Stat(destPath); !os.IsNotExist(statErr) {
			t.Fatalf("expected no promoted binary on checksum mismatch")
		}
		assertZeroTempFiles(t, slotDir)
	})

	t.Run("oversized download rejected with ErrDownloadTooLarge and cleaned up", func(t *testing.T) {
		t.Parallel()
		tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/chunked" {
				w.Header().Set("Transfer-Encoding", "chunked")
			}
			_, _ = w.Write([]byte(strings.Repeat("x", 2048)))
		}))
		t.Cleanup(tlsSrv.Close)

		for _, pathSuffix := range []string{"/fixed", "/chunked"} {
			slotDir := t.TempDir()
			err := stageCandidate(context.Background(), stageParams{
				client:         tlsSrv.Client(),
				downloadURL:    tlsSrv.URL + pathSuffix,
				expectedSHA256: expectedHex,
				targetVersion:  "v3.0.0",
				slotDir:        slotDir,
				destPath:       filepath.Join(slotDir, "axon"),
				maxBytes:       1024,
				validator:      BinaryValidatorFunc(func(context.Context, string, string) error { return nil }),
			})
			if !errors.Is(err, ErrDownloadTooLarge) {
				t.Fatalf("oversized (%s) error = %v, want ErrDownloadTooLarge", pathSuffix, err)
			}
			assertZeroTempFiles(t, slotDir)
		}
	})

	t.Run("optional SignatureVerifier failure aborts and cleans up", func(t *testing.T) {
		t.Parallel()
		tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(candidateBytes)
		}))
		t.Cleanup(tlsSrv.Close)

		slotDir := t.TempDir()
		destPath := filepath.Join(slotDir, "axon")
		sigErr := errors.New("minisign: signature mismatch")
		validatorCalled := false

		err := stageCandidate(context.Background(), stageParams{
			client:         tlsSrv.Client(),
			downloadURL:    tlsSrv.URL + "/axon",
			expectedSHA256: expectedHex,
			targetVersion:  "v3.0.0",
			slotDir:        slotDir,
			destPath:       destPath,
			maxBytes:       DefaultMaxDownloadBytes,
			sigVerifier: SignatureVerifierFunc(func(_ context.Context, artifactPath, gotSHA string) error {
				if gotSHA != expectedHex {
					t.Errorf("gotSHA = %q, want %q", gotSHA, expectedHex)
				}
				if _, statErr := os.Stat(artifactPath); statErr != nil {
					t.Errorf("expected staged artifact to exist during signature check: %v", statErr)
				}
				return sigErr
			}),
			validator: BinaryValidatorFunc(func(context.Context, string, string) error {
				validatorCalled = true
				return nil
			}),
		})
		if !errors.Is(err, ErrSignatureInvalid) || !errors.Is(err, sigErr) {
			t.Fatalf("signature failure error = %v, want ErrSignatureInvalid wrapping sigErr", err)
		}
		if validatorCalled {
			t.Fatalf("BinaryValidator must not execute after signature failure")
		}
		if _, statErr := os.Stat(destPath); !os.IsNotExist(statErr) {
			t.Fatalf("expected no promoted binary after signature failure")
		}
		assertZeroTempFiles(t, slotDir)
	})

	t.Run("BinaryValidator failure aborts and cleans up", func(t *testing.T) {
		t.Parallel()
		tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(candidateBytes)
		}))
		t.Cleanup(tlsSrv.Close)

		slotDir := t.TempDir()
		destPath := filepath.Join(slotDir, "axon")
		valErr := errors.New("exit status 127")

		err := stageCandidate(context.Background(), stageParams{
			client:         tlsSrv.Client(),
			downloadURL:    tlsSrv.URL + "/axon",
			expectedSHA256: expectedHex,
			targetVersion:  "v3.0.0",
			slotDir:        slotDir,
			destPath:       destPath,
			maxBytes:       DefaultMaxDownloadBytes,
			validator: BinaryValidatorFunc(func(context.Context, string, string) error {
				return valErr
			}),
		})
		if !errors.Is(err, ErrCandidateValidation) || !errors.Is(err, valErr) {
			t.Fatalf("validator failure error = %v, want ErrCandidateValidation wrapping valErr", err)
		}
		if _, statErr := os.Stat(destPath); !os.IsNotExist(statErr) {
			t.Fatalf("expected no promoted binary after self-test failure")
		}
		assertZeroTempFiles(t, slotDir)
	})

	t.Run("valid HTTPS redirect + digest + signature + self-test promotes atomically", func(t *testing.T) {
		t.Parallel()
		var tlsSrv *httptest.Server
		tlsSrv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/latest" {
				http.Redirect(w, r, tlsSrv.URL+"/v3.0.0/axon", http.StatusFound)
				return
			}
			_, _ = w.Write(candidateBytes)
		}))
		t.Cleanup(tlsSrv.Close)

		slotDir := t.TempDir()
		destPath := filepath.Join(slotDir, "axon")
		sigVerified := false
		valVerified := false

		err := stageCandidate(context.Background(), stageParams{
			client:         tlsSrv.Client(),
			downloadURL:    tlsSrv.URL + "/latest",
			expectedSHA256: expectedHex,
			targetVersion:  "v3.0.0",
			slotDir:        slotDir,
			destPath:       destPath,
			maxBytes:       DefaultMaxDownloadBytes,
			sigVerifier: SignatureVerifierFunc(func(context.Context, string, string) error {
				sigVerified = true
				return nil
			}),
			validator: BinaryValidatorFunc(func(_ context.Context, _ string, expectedVer string) error {
				if expectedVer != "v3.0.0" {
					t.Errorf("expectedVer = %q, want v3.0.0", expectedVer)
				}
				valVerified = true
				return nil
			}),
		})
		if err != nil {
			t.Fatalf("stageCandidate valid error: %v", err)
		}
		if !sigVerified || !valVerified {
			t.Fatalf("expected both signature (%v) and binary validator (%v) to run", sigVerified, valVerified)
		}
		got, err := os.ReadFile(destPath)
		if err != nil {
			t.Fatalf("ReadFile promoted: %v", err)
		}
		if string(got) != string(candidateBytes) {
			t.Fatalf("promoted binary content mismatch")
		}
		assertZeroTempFiles(t, slotDir)
	})
}

func TestExecBinaryValidator(t *testing.T) {
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	validator := NewExecBinaryValidator(0)
	t.Setenv("AXON_TEST_PRINT_VERSION", "v3.0.0-"+strings.Repeat("x", maxValidatorOutputBytes))
	t.Setenv("AXON_TEST_FAIL_VERSION", "")

	if err := validator.Validate(context.Background(), selfExe, "v3.0.0"); err != nil {
		t.Fatalf("ExecBinaryValidator valid version error: %v", err)
	}

	if err := validator.Validate(context.Background(), selfExe, "v9.9.9"); !errors.Is(err, ErrCandidateValidation) {
		t.Fatalf("ExecBinaryValidator mismatched version error = %v, want ErrCandidateValidation", err)
	}

	t.Setenv("AXON_TEST_FAIL_VERSION", "1")
	if err := validator.Validate(context.Background(), selfExe, "v3.0.0"); !errors.Is(err, ErrCandidateValidation) {
		t.Fatalf("ExecBinaryValidator non-zero exit error = %v, want ErrCandidateValidation", err)
	}
}

func TestStageCandidateEdgeCasesAndDefaultTLSGuard(t *testing.T) {
	t.Parallel()

	payload := []byte("axon-v3")
	expectedHex := testDigest(string(payload))

	var loopSrv *httptest.Server
	loopSrv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/loop":
			http.Redirect(w, r, loopSrv.URL+"/loop", http.StatusFound)
		case "/empty":
			w.WriteHeader(http.StatusOK)
		case "/missing":
			http.NotFound(w, r)
		default:
			_, _ = w.Write(payload)
		}
	}))
	t.Cleanup(loopSrv.Close)

	noopVal := BinaryValidatorFunc(func(context.Context, string, string) error { return nil })

	// Production default client (nil) must NOT set InsecureSkipVerify and therefore rejects self-signed test TLS.
	if err := stageCandidate(context.Background(), stageParams{
		client:         nil,
		timeout:        2 * time.Second,
		downloadURL:    loopSrv.URL + "/ok",
		expectedSHA256: expectedHex,
		targetVersion:  "v3.0.0",
		slotDir:        t.TempDir(),
		destPath:       filepath.Join(t.TempDir(), "axon"),
		validator:      noopVal,
	}); err == nil {
		t.Fatalf("expected default TLS client to reject untrusted self-signed certificate")
	}

	// Redirect loop > maxDownloadRedirects rejected with ErrInsecureTransport.
	if err := stageCandidate(context.Background(), stageParams{
		client:         loopSrv.Client(),
		downloadURL:    loopSrv.URL + "/loop",
		expectedSHA256: expectedHex,
		targetVersion:  "v3.0.0",
		slotDir:        t.TempDir(),
		destPath:       filepath.Join(t.TempDir(), "axon"),
		validator:      noopVal,
	}); !errors.Is(err, ErrInsecureTransport) {
		t.Fatalf("redirect loop error = %v, want ErrInsecureTransport", err)
	}

	// Custom caller CheckRedirect policy is preserved after HTTPS validation.
	customPolicyErr := errors.New("custom redirect policy deny")
	customClient := *loopSrv.Client()
	customClient.CheckRedirect = func(*http.Request, []*http.Request) error { return customPolicyErr }
	var hopSrv *httptest.Server
	hopSrv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, hopSrv.URL+"/target", http.StatusFound)
	}))
	t.Cleanup(hopSrv.Close)
	customHopClient := *hopSrv.Client()
	customHopClient.CheckRedirect = customClient.CheckRedirect
	if err := stageCandidate(context.Background(), stageParams{
		client:         &customHopClient,
		downloadURL:    hopSrv.URL + "/start",
		expectedSHA256: expectedHex,
		targetVersion:  "v3.0.0",
		slotDir:        t.TempDir(),
		destPath:       filepath.Join(t.TempDir(), "axon"),
		validator:      noopVal,
	}); !errors.Is(err, customPolicyErr) {
		t.Fatalf("custom CheckRedirect error = %v, want %v", err, customPolicyErr)
	}

	// Parameter & HTTP status / empty-body failure paths.
	if err := stageCandidate(context.Background(), stageParams{
		downloadURL:    "http://insecure.invalid/axon",
		expectedSHA256: expectedHex,
		validator:      noopVal,
	}); !errors.Is(err, ErrInsecureTransport) {
		t.Fatalf("plain http error = %v, want ErrInsecureTransport", err)
	}
	if err := stageCandidate(context.Background(), stageParams{
		downloadURL:    loopSrv.URL + "/ok",
		expectedSHA256: "invalid",
		validator:      noopVal,
	}); !errors.Is(err, ErrInvalidChecksum) {
		t.Fatalf("invalid sha error = %v, want ErrInvalidChecksum", err)
	}
	if err := stageCandidate(context.Background(), stageParams{
		downloadURL:    loopSrv.URL + "/ok",
		expectedSHA256: expectedHex,
		validator:      nil,
	}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("nil validator error = %v, want ErrInvalidConfig", err)
	}
	if err := stageCandidate(context.Background(), stageParams{
		client:         loopSrv.Client(),
		downloadURL:    loopSrv.URL + "/missing",
		expectedSHA256: expectedHex,
		slotDir:        t.TempDir(),
		destPath:       filepath.Join(t.TempDir(), "axon"),
		validator:      noopVal,
	}); err == nil {
		t.Fatalf("expected 404 response to fail")
	}
	if err := stageCandidate(context.Background(), stageParams{
		client:         loopSrv.Client(),
		downloadURL:    loopSrv.URL + "/empty",
		expectedSHA256: expectedHex,
		slotDir:        t.TempDir(),
		destPath:       filepath.Join(t.TempDir(), "axon"),
		validator:      noopVal,
	}); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("empty body error = %v, want ErrChecksumMismatch", err)
	}
}

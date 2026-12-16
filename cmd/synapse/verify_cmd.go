package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/minisign"
)

const verifyUsageText = `usage:
  synapse verify --file <path> --sig <path.minisig> --pubkey <RW...> [--pubkey <next-RW...>] [--pubkey-file <path.pub>] [--json]
  synapse verify --sums <SHA256SUMS.txt> --sums-sig <SHA256SUMS.txt.minisig> --artifact <path> [--artifact-name <name>] --pubkey <RW...> [--pubkey-file <path.pub>] [--json]`

type stringSliceFlag []string

func (s *stringSliceFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringSliceFlag) Set(val string) error {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return errors.New("value must not be empty")
	}
	*s = append(*s, trimmed)
	return nil
}

type verifyJSONOutput struct {
	OK             bool   `json:"ok"`
	Mode           string `json:"mode"`
	KeyID          string `json:"key_id"`
	Algorithm      string `json:"algorithm"`
	TrustedComment string `json:"trusted_comment"`
	SHA256         string `json:"sha256"`
	Artifact       string `json:"artifact"`
	Error          string `json:"error,omitempty"`
}

func runVerifySubcommand(_ context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("synapse verify", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		filePath         string
		sigPath          string
		sumsPath         string
		sumsSigPath      string
		artifactPath     string
		artifactNameFlag string
		pubkeys          stringSliceFlag
		pubkeyFiles      stringSliceFlag
		jsonOut          bool
	)

	fs.StringVar(&filePath, "file", "", "Path to target file for direct .minisig verification (Mode 1)")
	fs.StringVar(&sigPath, "sig", "", "Path to detached .minisig file for --file (Mode 1)")
	fs.StringVar(&sumsPath, "sums", "", "Path to signed SHA256SUMS.txt manifest (Mode 2)")
	fs.StringVar(&sumsSigPath, "sums-sig", "", "Path to SHA256SUMS.txt.minisig detached signature (Mode 2)")
	fs.StringVar(&artifactPath, "artifact", "", "Path to release artifact verified against --sums (Mode 2)")
	fs.StringVar(&artifactNameFlag, "artifact-name", "", "Optional basename entry override in SHA256SUMS.txt (Mode 2)")
	fs.Var(&pubkeys, "pubkey", "Pinned minisign Ed25519 public key (RW...); repeatable for rotation overlap")
	fs.Var(&pubkeyFiles, "pubkey-file", "Path to minisign .pub public key file; repeatable for rotation overlap")
	fs.BoolVar(&jsonOut, "json", false, "Emit compact JSON verification result")

	if err := fs.Parse(args); err != nil {
		return err
	}

	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})

	mode, err := validateVerifyFlags(fs.NArg(), visited, filePath, sigPath, sumsPath, sumsSigPath, artifactPath, len(pubkeys)+len(pubkeyFiles))
	if err != nil {
		return failVerifyOutput(stdout, jsonOut, mode, "", err)
	}

	ring, err := loadVerifyKeyRing(pubkeys, pubkeyFiles)
	if err != nil {
		return failVerifyOutput(stdout, jsonOut, mode, "", err)
	}

	var result verifyJSONOutput
	switch mode {
	case "file":
		result, err = executeDirectFileVerify(filePath, sigPath, ring)
	case "sums":
		result, err = executeSumsManifestVerify(sumsPath, sumsSigPath, artifactPath, artifactNameFlag, ring)
	}
	if err != nil {
		artifactHint := result.Artifact
		if artifactHint == "" {
			if mode == "file" && filePath != "" {
				artifactHint = filepath.Base(filePath)
			} else if artifactNameFlag != "" {
				artifactHint = artifactNameFlag
			} else if artifactPath != "" {
				artifactHint = filepath.Base(artifactPath)
			}
		}
		return failVerifyOutput(stdout, jsonOut, mode, artifactHint, err)
	}

	if jsonOut {
		return writeVerifyJSON(stdout, result)
	}
	_, _ = fmt.Fprintf(
		stdout,
		"verified: mode=%s artifact=%q key_id=%s algorithm=%s sha256=%s trusted_comment=%q\n",
		result.Mode,
		result.Artifact,
		result.KeyID,
		result.Algorithm,
		result.SHA256,
		result.TrustedComment,
	)
	return nil
}

func validateVerifyFlags(
	nPositional int,
	visited map[string]bool,
	filePath, sigPath, sumsPath, sumsSigPath, artifactPath string,
	totalKeys int,
) (string, error) {
	if nPositional > 0 {
		return "", fmt.Errorf("unexpected positional arguments\n%s", verifyUsageText)
	}

	hasMode1 := visited["file"] || visited["sig"]
	hasMode2 := visited["sums"] || visited["sums-sig"] || visited["artifact"] || visited["artifact-name"]

	if hasMode1 && hasMode2 {
		return "", fmt.Errorf("conflicting modes: cannot combine --file/--sig with --sums/--sums-sig/--artifact\n%s", verifyUsageText)
	}
	if !hasMode1 && !hasMode2 {
		return "", fmt.Errorf("missing verification mode flags\n%s", verifyUsageText)
	}
	if totalKeys == 0 {
		return "", fmt.Errorf("at least one --pubkey or --pubkey-file must be supplied\n%s", verifyUsageText)
	}

	if hasMode1 {
		if strings.TrimSpace(filePath) == "" || strings.TrimSpace(sigPath) == "" {
			return "file", fmt.Errorf("direct file mode requires both --file and --sig\n%s", verifyUsageText)
		}
		return "file", nil
	}

	if strings.TrimSpace(sumsPath) == "" || strings.TrimSpace(sumsSigPath) == "" || strings.TrimSpace(artifactPath) == "" {
		return "sums", fmt.Errorf("manifest mode requires --sums, --sums-sig, and --artifact\n%s", verifyUsageText)
	}
	return "sums", nil
}

func loadVerifyKeyRing(inlineKeys, keyFiles []string) (minisign.KeyRing, error) {
	ring := make(minisign.KeyRing, 0, len(inlineKeys)+len(keyFiles))
	for _, raw := range inlineKeys {
		pk, err := minisign.ParsePublicKey(raw)
		if err != nil {
			return nil, fmt.Errorf("parse --pubkey: %w", err)
		}
		ring = append(ring, pk)
	}
	for _, path := range keyFiles {
		pk, err := minisign.LoadPublicKeyFile(path)
		if err != nil {
			return nil, fmt.Errorf("load --pubkey-file %q: %w", path, err)
		}
		ring = append(ring, pk)
	}
	return ring, nil
}

func executeDirectFileVerify(filePath, sigPath string, ring minisign.KeyRing) (verifyJSONOutput, error) {
	sig, err := minisign.LoadSignatureFile(sigPath)
	if err != nil {
		return verifyJSONOutput{}, err
	}
	f, err := os.Open(filePath)
	if err != nil {
		return verifyJSONOutput{}, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return verifyJSONOutput{}, err
	}
	if !info.Mode().IsRegular() {
		return verifyJSONOutput{}, fmt.Errorf("%q is not a regular file", filePath)
	}

	shaHasher := sha256.New()
	res, err := ring.VerifyReader(io.TeeReader(f, shaHasher), sig)
	if err != nil {
		return verifyJSONOutput{}, err
	}
	return verifyJSONOutput{
		OK:             true,
		Mode:           "file",
		KeyID:          res.KeyIDHex,
		Algorithm:      res.Algorithm,
		TrustedComment: res.TrustedComment,
		SHA256:         hex.EncodeToString(shaHasher.Sum(nil)),
		Artifact:       filepath.Base(filePath),
	}, nil
}

func executeSumsManifestVerify(sumsPath, sumsSigPath, artifactPath, artifactName string, ring minisign.KeyRing) (verifyJSONOutput, error) {
	res, err := minisign.VerifyArtifactWithSums(sumsPath, sumsSigPath, artifactPath, artifactName, ring)
	if err != nil {
		return verifyJSONOutput{}, err
	}
	return verifyJSONOutput{
		OK:             true,
		Mode:           "sums",
		KeyID:          res.KeyIDHex,
		Algorithm:      res.Algorithm,
		TrustedComment: res.TrustedComment,
		SHA256:         res.SHA256Hex,
		Artifact:       res.Artifact,
	}, nil
}

func failVerifyOutput(stdout io.Writer, jsonOut bool, mode, artifact string, err error) error {
	if jsonOut {
		_ = writeVerifyJSON(stdout, verifyJSONOutput{
			OK:       false,
			Mode:     mode,
			Artifact: artifact,
			Error:    err.Error(),
		})
	}
	return err
}

func writeVerifyJSON(stdout io.Writer, payload verifyJSONOutput) error {
	enc, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "%s\n", string(enc))
	return nil
}
